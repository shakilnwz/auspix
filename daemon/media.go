package main

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	mprisBusPrefix     = "org.mpris.MediaPlayer2."
	mprisObjectPath    = dbus.ObjectPath("/org/mpris/MediaPlayer2")
	mprisRootIface     = "org.mpris.MediaPlayer2"
	mprisPlayerIface   = "org.mpris.MediaPlayer2.Player"
	dbusPropsIface     = "org.freedesktop.DBus.Properties"
	dbusCoreIface      = "org.freedesktop.DBus"
	dbusCoreObjectPath = dbus.ObjectPath("/org/freedesktop/DBus")
)

// MediaBridge abstracts Linux media state observation and remote command execution.
type MediaBridge interface {
	// Updates returns a channel that emits updated MediaState snapshots whenever playback changes.
	Updates() <-chan MediaState
	// HandleCommand applies a media command received from Android.
	HandleCommand(cmd MediaCommand)
	// Close stops listening and releases any underlying D-Bus resources.
	Close()
}

type mprisPlayerInfo struct {
	busName    string
	identity   string
	trackID    dbus.ObjectPath
	state      MediaState
	lastActive time.Time
}

// MPRISBridge watches Linux MPRIS2 media players over the user's session D-Bus without polling.
type MPRISBridge struct {
	conn    *dbus.Conn
	updates chan MediaState

	mu           sync.Mutex
	players      map[string]*mprisPlayerInfo
	activeBus    string
	lastEmitted  MediaState
	hasEmitted   bool
	closed       bool
	stopCh       chan struct{}
	sigCh        chan *dbus.Signal
	refreshTimer *time.Timer
}

// StartMPRISBridge connects to the user session D-Bus and starts listening for MPRIS2 changes.
// If D-Bus is unavailable, it returns nil and an error so audio streaming can continue uninterrupted.
func StartMPRISBridge(ctx context.Context) (*MPRISBridge, error) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, fmt.Errorf("connect session dbus: %w", err)
	}

	b := &MPRISBridge{
		conn:    conn,
		updates: make(chan MediaState, 8),
		players: make(map[string]*mprisPlayerInfo),
		stopCh:  make(chan struct{}),
		sigCh:   make(chan *dbus.Signal, 32),
	}

	// Register lightweight signal matches so the daemon wakes only on real MPRIS events.
	_ = conn.AddMatchSignal(
		dbus.WithMatchObjectPath(mprisObjectPath),
		dbus.WithMatchInterface(dbusPropsIface),
		dbus.WithMatchMember("PropertiesChanged"),
	)
	_ = conn.AddMatchSignal(
		dbus.WithMatchObjectPath(mprisObjectPath),
		dbus.WithMatchInterface(mprisPlayerIface),
		dbus.WithMatchMember("Seeked"),
	)
	_ = conn.AddMatchSignal(
		dbus.WithMatchInterface(dbusCoreIface),
		dbus.WithMatchMember("NameOwnerChanged"),
	)
	conn.Signal(b.sigCh)

	b.discoverAllPlayers()
	b.emitActiveStateLocked(true)

	go b.eventLoop(ctx)
	return b, nil
}

func (b *MPRISBridge) Updates() <-chan MediaState {
	return b.updates
}

func (b *MPRISBridge) Close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	if b.refreshTimer != nil {
		b.refreshTimer.Stop()
		b.refreshTimer = nil
	}
	close(b.stopCh)
	b.mu.Unlock()

	b.conn.RemoveSignal(b.sigCh)
	_ = b.conn.Close()
}

func (b *MPRISBridge) eventLoop(ctx context.Context) {
	defer func() {
		b.Close()
	}()

	for {
		select {
		case <-ctx.Done():
			return
		case <-b.stopCh:
			return
		case sig, ok := <-b.sigCh:
			if !ok || sig == nil {
				return
			}
			b.handleSignal(sig)
		}
	}
}

func (b *MPRISBridge) handleSignal(sig *dbus.Signal) {
	switch sig.Name {
	case dbusCoreIface + ".NameOwnerChanged":
		if len(sig.Body) < 3 {
			return
		}
		name, ok := sig.Body[0].(string)
		if !ok || !strings.HasPrefix(name, mprisBusPrefix) {
			return
		}
		newOwner, _ := sig.Body[2].(string)
		b.mu.Lock()
		if newOwner == "" {
			delete(b.players, name)
			if b.activeBus == name {
				b.activeBus = ""
			}
		} else {
			b.refreshPlayerLocked(name)
		}
		b.emitActiveStateLocked(false)
		b.mu.Unlock()

	case dbusPropsIface + ".PropertiesChanged":
		if len(sig.Body) < 2 {
			return
		}
		iface, ok := sig.Body[0].(string)
		if !ok || (iface != mprisPlayerIface && iface != mprisRootIface) {
			return
		}
		b.refreshSender(sig.Sender)

	case mprisPlayerIface + ".Seeked":
		b.refreshSender(sig.Sender)
	}
}

func (b *MPRISBridge) refreshSender(sender string) {
	// Resolve which well-known MPRIS bus name owns this sender, or re-scan if unknown.
	busName := b.resolveBusNameForOwner(sender)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	if busName != "" {
		b.refreshPlayerLocked(busName)
		if p := b.players[busName]; p != nil && p.state.PlaybackState == PlaybackPlaying {
			b.activeBus = busName
		}
	} else {
		b.discoverAllPlayersLocked()
	}
	b.emitActiveStateLocked(false)
}

func (b *MPRISBridge) resolveBusNameForOwner(owner string) string {
	if owner == "" {
		return ""
	}
	b.mu.Lock()
	candidates := make([]string, 0, len(b.players))
	for name := range b.players {
		candidates = append(candidates, name)
	}
	b.mu.Unlock()

	busObj := b.conn.BusObject()
	for _, name := range candidates {
		var curOwner string
		if err := busObj.Call(dbusCoreIface+".GetNameOwner", 0, name).Store(&curOwner); err == nil && curOwner == owner {
			return name
		}
	}
	return ""
}

func (b *MPRISBridge) discoverAllPlayers() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.discoverAllPlayersLocked()
}

func (b *MPRISBridge) discoverAllPlayersLocked() {
	var names []string
	if err := b.conn.BusObject().Call(dbusCoreIface+".ListNames", 0).Store(&names); err != nil {
		return
	}
	seen := make(map[string]bool)
	for _, name := range names {
		if strings.HasPrefix(name, mprisBusPrefix) {
			seen[name] = true
			b.refreshPlayerLocked(name)
		}
	}
	for name := range b.players {
		if !seen[name] {
			delete(b.players, name)
			if b.activeBus == name {
				b.activeBus = ""
			}
		}
	}
}

func (b *MPRISBridge) refreshPlayerLocked(busName string) {
	obj := b.conn.Object(busName, mprisObjectPath)

	var props map[string]dbus.Variant
	if err := obj.Call(dbusPropsIface+".GetAll", 0, mprisPlayerIface).Store(&props); err != nil {
		delete(b.players, busName)
		if b.activeBus == busName {
			b.activeBus = ""
		}
		return
	}

	info := b.players[busName]
	if info == nil {
		info = &mprisPlayerInfo{busName: busName}
		b.players[busName] = info
	}

	if info.identity == "" {
		var idVar dbus.Variant
		if err := obj.Call(dbusPropsIface+".Get", 0, mprisRootIface, "Identity").Store(&idVar); err == nil {
			if s, ok := idVar.Value().(string); ok && strings.TrimSpace(s) != "" {
				info.identity = strings.TrimSpace(s)
			}
		}
		if info.identity == "" {
			info.identity = friendlyMPRISName(busName)
		}
	}

	st := MediaState{
		Flags:      MediaFlagHasPlayer,
		RateMilli:  1000,
		PlayerName: info.identity,
	}

	if v, ok := props["PlaybackStatus"]; ok {
		if s, ok := v.Value().(string); ok {
			st.PlaybackState = parsePlaybackStatus(s)
		}
	}
	if boolProp(props, "CanPlay", false) {
		st.Flags |= MediaFlagCanPlay
	}
	if boolProp(props, "CanPause", false) {
		st.Flags |= MediaFlagCanPause
	}
	if boolProp(props, "CanSeek", false) {
		st.Flags |= MediaFlagCanSeek
	}
	if boolProp(props, "CanGoNext", false) {
		st.Flags |= MediaFlagCanNext
	}
	if boolProp(props, "CanGoPrevious", false) {
		st.Flags |= MediaFlagCanPrev
	}

	if v, ok := props["Rate"]; ok {
		if f, ok := variantFloat64(v); ok && f > 0 {
			st.RateMilli = int32(math.Round(f * 1000.0))
		}
	}

	if v, ok := props["Position"]; ok {
		if pos, ok := variantInt64(v); ok && pos >= 0 {
			st.PositionUs = pos
		}
	} else {
		// Some players omit Position from GetAll; fetch explicitly.
		var posVar dbus.Variant
		if err := obj.Call(dbusPropsIface+".Get", 0, mprisPlayerIface, "Position").Store(&posVar); err == nil {
			if pos, ok := variantInt64(posVar); ok && pos >= 0 {
				st.PositionUs = pos
			}
		}
	}

	if v, ok := props["Metadata"]; ok {
		if meta, ok := v.Value().(map[string]dbus.Variant); ok {
			if tv, ok := meta["xesam:title"]; ok {
				if s, ok := tv.Value().(string); ok {
					st.Title = strings.TrimSpace(s)
				}
			}
			if av, ok := meta["xesam:artist"]; ok {
				st.Artist = extractArtistString(av)
			}
			if lv, ok := meta["mpris:length"]; ok {
				if dur, ok := variantInt64(lv); ok && dur > 0 {
					st.DurationUs = dur
				}
			}
			if tid, ok := meta["mpris:trackid"]; ok {
				switch val := tid.Value().(type) {
				case dbus.ObjectPath:
					info.trackID = val
				case string:
					info.trackID = dbus.ObjectPath(val)
				}
			}
		}
	}

	if st.PlaybackState == PlaybackPlaying || info.lastActive.IsZero() {
		info.lastActive = time.Now()
	}
	info.state = st
}

func (b *MPRISBridge) selectActivePlayerLocked() *mprisPlayerInfo {
	// 1. Prefer any player that is currently Playing (sticking to activeBus if it is playing).
	if cur := b.players[b.activeBus]; cur != nil && cur.state.PlaybackState == PlaybackPlaying {
		return cur
	}
	var bestPlaying *mprisPlayerInfo
	for _, p := range b.players {
		if p.state.PlaybackState == PlaybackPlaying {
			if bestPlaying == nil || p.lastActive.After(bestPlaying.lastActive) {
				bestPlaying = p
			}
		}
	}
	if bestPlaying != nil {
		b.activeBus = bestPlaying.busName
		return bestPlaying
	}

	// 2. Keep sticky active player if it still exists (e.g. just paused).
	if cur := b.players[b.activeBus]; cur != nil {
		return cur
	}

	// 3. Otherwise pick the most recently active paused/stopped player.
	var best *mprisPlayerInfo
	for _, p := range b.players {
		if best == nil ||
			(p.state.PlaybackState == PlaybackPaused && best.state.PlaybackState != PlaybackPaused) ||
			(p.state.PlaybackState == best.state.PlaybackState && p.lastActive.After(best.lastActive)) {
			best = p
		}
	}
	if best != nil {
		b.activeBus = best.busName
	}
	return best
}

func (b *MPRISBridge) emitActiveStateLocked(force bool) {
	if b.closed {
		return
	}
	var st MediaState
	if active := b.selectActivePlayerLocked(); active != nil {
		st = active.state
	}
	if !force && b.hasEmitted && st == b.lastEmitted {
		return
	}
	b.lastEmitted = st
	b.hasEmitted = true

	// Non-blocking enqueue, dropping stale queued snapshot if Android hasn't drained yet.
	select {
	case b.updates <- st:
	default:
		select {
		case <-b.updates:
		default:
		}
		select {
		case b.updates <- st:
		default:
		}
	}
}

// HandleCommand dispatches a MediaCommand from Android to the active MPRIS2 player.
func (b *MPRISBridge) HandleCommand(cmd MediaCommand) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	if cmd.Cmd == MediaCmdRequestSync {
		b.discoverAllPlayersLocked()
		b.emitActiveStateLocked(true)
		b.mu.Unlock()
		return
	}

	active := b.selectActivePlayerLocked()
	if active == nil {
		b.discoverAllPlayersLocked()
		active = b.selectActivePlayerLocked()
	}
	if active == nil {
		b.emitActiveStateLocked(true)
		b.mu.Unlock()
		return
	}

	busName := active.busName
	trackID := active.trackID
	curPosUs := active.state.PositionUs
	canSeek := active.state.Flags&MediaFlagCanSeek != 0
	b.mu.Unlock()

	obj := b.conn.Object(busName, mprisObjectPath)

	switch cmd.Cmd {
	case MediaCmdPlayPause:
		_ = obj.Call(mprisPlayerIface+".PlayPause", 0).Err
	case MediaCmdPlay:
		_ = obj.Call(mprisPlayerIface+".Play", 0).Err
	case MediaCmdPause:
		_ = obj.Call(mprisPlayerIface+".Pause", 0).Err
	case MediaCmdNext:
		_ = obj.Call(mprisPlayerIface+".Next", 0).Err
	case MediaCmdPrevious:
		_ = obj.Call(mprisPlayerIface+".Previous", 0).Err
	case MediaCmdSeekAbsolute:
		if !canSeek {
			return
		}
		target := cmd.Arg
		if target < 0 {
			target = 0
		}
		var callErr error
		if trackID != "" {
			callErr = obj.Call(mprisPlayerIface+".SetPosition", 0, trackID, target).Err
		} else {
			callErr = fmt.Errorf("missing trackid")
		}
		if callErr != nil {
			// Fallback to relative Seek using a fresh position read.
			var posVar dbus.Variant
			if err := obj.Call(dbusPropsIface+".Get", 0, mprisPlayerIface, "Position").Store(&posVar); err == nil {
				if freshPos, ok := variantInt64(posVar); ok {
					curPosUs = freshPos
				}
			}
			_ = obj.Call(mprisPlayerIface+".Seek", 0, target-curPosUs).Err
		}
	case MediaCmdSeekRelative:
		if !canSeek {
			return
		}
		_ = obj.Call(mprisPlayerIface+".Seek", 0, cmd.Arg).Err
	default:
		return
	}

	// Schedule a short follow-up sync so Android receives the exact post-command position & state.
	b.mu.Lock()
	if !b.closed {
		if b.refreshTimer != nil {
			b.refreshTimer.Stop()
		}
		b.refreshTimer = time.AfterFunc(90*time.Millisecond, func() {
			b.mu.Lock()
			defer b.mu.Unlock()
			if b.closed {
				return
			}
			b.refreshPlayerLocked(busName)
			b.emitActiveStateLocked(true)
		})
	}
	b.mu.Unlock()
}

func parsePlaybackStatus(status string) uint8 {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "playing":
		return PlaybackPlaying
	case "paused":
		return PlaybackPaused
	case "stopped":
		return PlaybackStopped
	default:
		return PlaybackNone
	}
}

func friendlyMPRISName(busName string) string {
	trimmed := strings.TrimPrefix(busName, mprisBusPrefix)
	if idx := strings.Index(trimmed, ".instance"); idx > 0 {
		trimmed = trimmed[:idx]
	}
	if idx := strings.Index(trimmed, "."); idx > 0 {
		trimmed = trimmed[:idx]
	}
	trimmed = strings.TrimSpace(trimmed)
	if trimmed == "" {
		return "Media"
	}
	return strings.ToUpper(trimmed[:1]) + trimmed[1:]
}

func boolProp(props map[string]dbus.Variant, key string, fallback bool) bool {
	v, ok := props[key]
	if !ok {
		return fallback
	}
	if b, ok := v.Value().(bool); ok {
		return b
	}
	return fallback
}

func variantInt64(v dbus.Variant) (int64, bool) {
	switch n := v.Value().(type) {
	case int64:
		return n, true
	case uint64:
		return int64(n), true
	case int32:
		return int64(n), true
	case uint32:
		return int64(n), true
	case int:
		return int64(n), true
	default:
		return 0, false
	}
}

func variantFloat64(v dbus.Variant) (float64, bool) {
	switch n := v.Value().(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int64:
		return float64(n), true
	case int32:
		return float64(n), true
	default:
		return 0, false
	}
}

func extractArtistString(v dbus.Variant) string {
	switch val := v.Value().(type) {
	case []string:
		var clean []string
		for _, s := range val {
			s = strings.TrimSpace(s)
			if s != "" {
				clean = append(clean, s)
			}
		}
		return strings.Join(clean, ", ")
	case string:
		return strings.TrimSpace(val)
	default:
		return ""
	}
}
