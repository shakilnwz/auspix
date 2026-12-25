package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed web/index.html
var webIndexHTML []byte

const (
	webChallengeTimeout = 5 * time.Second
	webPingInterval     = 5 * time.Second
	webReadTimeout      = 15 * time.Second
	webMaxClientMsgSize = 4096
	webRateWindow       = 60 * time.Second
	webRateBlockFor     = 30 * time.Second
	webMaxFailedAuths   = 10
)

type webAudioSource interface {
	Start(ctx context.Context) (pcmReader io.ReadCloser, prevSink string, moduleID string, err error)
	Cleanup() error
}

type pipewireWebAudioSource struct {
	mu      sync.Mutex
	session *AudioSession
	cmd     *exec.Cmd
	stdout  io.ReadCloser
}

func (p *pipewireWebAudioSource) Start(ctx context.Context) (io.ReadCloser, string, string, error) {
	sess := NewAudioSession()
	if err := sess.Start(ctx, true, false); err != nil {
		return nil, "", "", err
	}
	cmd := sess.CaptureCmd(ctx)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = sess.Cleanup()
		return nil, "", "", err
	}
	if err := cmd.Start(); err != nil {
		_ = stdout.Close()
		_ = sess.Cleanup()
		return nil, "", "", fmt.Errorf("start parec: %w", err)
	}

	p.mu.Lock()
	p.session = sess
	p.cmd = cmd
	p.stdout = stdout
	p.mu.Unlock()

	return stdout, sess.PrevSink, sess.ModuleID, nil
}

func (p *pipewireWebAudioSource) Cleanup() error {
	p.mu.Lock()
	stdout := p.stdout
	cmd := p.cmd
	sess := p.session
	p.stdout = nil
	p.cmd = nil
	p.session = nil
	p.mu.Unlock()

	if stdout != nil {
		_ = stdout.Close()
	}
	if cmd != nil {
		_ = cmd.Wait()
	}
	if sess != nil {
		return sess.Cleanup()
	}
	return nil
}

// GeneratePin generates a cryptographically random 6-digit PIN string.
func GeneratePin() string {
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return fmt.Sprintf("%06d", time.Now().UnixNano()%1000000)
	}
	return fmt.Sprintf("%06d", n.Int64())
}

// ComputeWebAuthMAC returns lowercase hex HMAC-SHA256(key=pin, data=nonce).
func ComputeWebAuthMAC(pin, nonce string) string {
	mac := hmac.New(sha256.New, []byte(pin))
	_, _ = mac.Write([]byte(nonce))
	return hex.EncodeToString(mac.Sum(nil))
}

func sanitizeWebLabel(raw string, maxBytes int) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		if r < 0x20 || r == 0x7f || r == '<' || r == '>' || r == '&' {
			continue
		}
		b.WriteRune(r)
	}
	return string(ClampUTF8Bytes(b.String(), maxBytes))
}

// DetectWebDeviceLabel builds a short safe device description for state.json and notifications.
func DetectWebDeviceLabel(clientHint, userAgent, remoteAddr string) string {
	if clean := sanitizeWebLabel(clientHint, 48); clean != "" {
		return clean
	}
	ua := strings.ToLower(userAgent)
	switch {
	case strings.Contains(ua, "iphone"):
		return "iPhone Safari"
	case strings.Contains(ua, "ipad"):
		return "iPad Safari"
	case strings.Contains(ua, "android"):
		if strings.Contains(ua, "firefox") {
			return "Android Firefox"
		}
		return "Android Browser"
	}
	if host, _, err := net.SplitHostPort(remoteAddr); err == nil && host != "" {
		return sanitizeWebLabel(host, 48)
	}
	if clean := sanitizeWebLabel(remoteAddr, 48); clean != "" {
		return clean
	}
	return "Web Browser"
}

type authRateLimiter struct {
	mu       sync.Mutex
	attempts map[string][]time.Time
	blocked  map[string]time.Time
}

func newAuthRateLimiter() *authRateLimiter {
	return &authRateLimiter{
		attempts: make(map[string][]time.Time),
		blocked:  make(map[string]time.Time),
	}
}

func (l *authRateLimiter) isBlocked(ip string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	until, ok := l.blocked[ip]
	if !ok {
		return false
	}
	if now.Before(until) {
		return true
	}
	delete(l.blocked, ip)
	return false
}

func (l *authRateLimiter) recordFailure(ip string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	cutoff := now.Add(-webRateWindow)
	prev := l.attempts[ip]
	kept := prev[:0]
	for _, ts := range prev {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	kept = append(kept, now)
	l.attempts[ip] = kept
	if len(kept) >= webMaxFailedAuths {
		l.blocked[ip] = now.Add(webRateBlockFor)
		delete(l.attempts, ip)
	}
}

func (l *authRateLimiter) recordSuccess(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.attempts, ip)
	delete(l.blocked, ip)
}

// WebServerConfig configures the HTTP + WebSocket speaker streamer.
type WebServerConfig struct {
	Pin            string
	HostLabel      string
	AudioFactory   func() webAudioSource
	MediaFactory   func(ctx context.Context) MediaBridge
	OnConnected    func(deviceLabel, prevSink, moduleID string)
	OnDisconnected func()
}

type wsMediaStateMsg struct {
	Type       string  `json:"type"`
	HasPlayer  bool    `json:"hasPlayer"`
	State      string  `json:"state"`
	CanPlay    bool    `json:"canPlay"`
	CanPause   bool    `json:"canPause"`
	CanSeek    bool    `json:"canSeek"`
	CanNext    bool    `json:"canNext"`
	CanPrev    bool    `json:"canPrev"`
	PositionMs int64   `json:"positionMs"`
	DurationMs int64   `json:"durationMs"`
	Rate       float64 `json:"rate"`
	Title      string  `json:"title"`
	Artist     string  `json:"artist"`
	Player     string  `json:"player"`
}

type wsClientCmdMsg struct {
	Type  string `json:"type"`
	Cmd   string `json:"cmd"`
	ArgMs int64  `json:"argMs,omitempty"`
}

var webPCMPool = sync.Pool{
	New: func() any {
		b := make([]byte, pcmChunkBytes)
		return &b
	},
}

func mediaStateToWSMsg(st MediaState) wsMediaStateMsg {
	pb := "none"
	switch st.PlaybackState {
	case PlaybackPlaying:
		pb = "playing"
	case PlaybackPaused:
		pb = "paused"
	case PlaybackStopped:
		pb = "stopped"
	}
	rate := float64(st.RateMilli) / 1000.0
	if rate <= 0 {
		rate = 1.0
	}
	return wsMediaStateMsg{
		Type:       "media",
		HasPlayer:  st.Flags&MediaFlagHasPlayer != 0,
		State:      pb,
		CanPlay:    st.Flags&MediaFlagCanPlay != 0,
		CanPause:   st.Flags&MediaFlagCanPause != 0,
		CanSeek:    st.Flags&MediaFlagCanSeek != 0,
		CanNext:    st.Flags&MediaFlagCanNext != 0,
		CanPrev:    st.Flags&MediaFlagCanPrev != 0,
		PositionMs: st.PositionUs / 1000,
		DurationMs: st.DurationUs / 1000,
		Rate:       rate,
		Title:      st.Title,
		Artist:     st.Artist,
		Player:     st.PlayerName,
	}
}

func parseWSMediaCommand(msg wsClientCmdMsg) (MediaCommand, bool) {
	switch msg.Cmd {
	case "play_pause":
		return MediaCommand{Cmd: MediaCmdPlayPause}, true
	case "play":
		return MediaCommand{Cmd: MediaCmdPlay}, true
	case "pause":
		return MediaCommand{Cmd: MediaCmdPause}, true
	case "seek_abs":
		arg := msg.ArgMs
		if arg < 0 {
			arg = 0
		}
		return MediaCommand{Cmd: MediaCmdSeekAbsolute, Arg: arg * 1000}, true
	case "seek_rel":
		return MediaCommand{Cmd: MediaCmdSeekRelative, Arg: msg.ArgMs * 1000}, true
	case "next":
		return MediaCommand{Cmd: MediaCmdNext}, true
	case "prev":
		return MediaCommand{Cmd: MediaCmdPrevious}, true
	case "sync":
		return MediaCommand{Cmd: MediaCmdRequestSync}, true
	default:
		return MediaCommand{}, false
	}
}

type activeWebSession struct {
	cancel   context.CancelFunc
	ws       *WSConn
	done     chan struct{}
	mu       sync.Mutex
	replaced bool
}

func (s *activeWebSession) markReplaced() {
	s.mu.Lock()
	s.replaced = true
	s.mu.Unlock()
}

func (s *activeWebSession) wasReplaced() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.replaced
}

// WebServer serves the browser speaker UI and authenticates/streams PCM over WebSocket.
type WebServer struct {
	cfg          WebServerConfig
	rootCtx      context.Context
	rootCancel   context.CancelFunc
	limiter      *authRateLimiter
	replaceMu    sync.Mutex
	mu           sync.Mutex
	active       *activeWebSession
	shuttingDown bool
}

// NewWebServer constructs a WebServer ready to handle HTTP and WebSocket routes.
func NewWebServer(cfg WebServerConfig) *WebServer {
	if cfg.AudioFactory == nil {
		cfg.AudioFactory = func() webAudioSource {
			return &pipewireWebAudioSource{}
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &WebServer{
		cfg:        cfg,
		rootCtx:    ctx,
		rootCancel: cancel,
		limiter:    newAuthRateLimiter(),
	}
}

// Handler returns the HTTP multiplexer for /, /health, and /ws.
func (s *WebServer) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/health", s.handleHealth)
	mux.HandleFunc("/ws", s.handleWS)
	return mux
}

// Close shuts down any active WebSocket session and waits for its audio cleanup to finish.
func (s *WebServer) Close() {
	s.mu.Lock()
	s.shuttingDown = true
	active := s.active
	s.mu.Unlock()

	s.rootCancel()
	if active != nil {
		active.markReplaced()
		active.cancel()
		_ = active.ws.Close()
		<-active.done
	}
}

func (s *WebServer) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(webIndexHTML)
}

func (s *WebServer) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(`{"status":"ok","mode":"web","direction":"speaker"}`))
}

type wsChallengeMsg struct {
	Type       string `json:"type"`
	Nonce      string `json:"nonce"`
	Host       string `json:"host"`
	SampleRate uint32 `json:"sampleRate"`
	Channels   uint8  `json:"channels"`
	Bits       uint8  `json:"bits"`
}

type wsAuthMsg struct {
	Type   string `json:"type"`
	MAC    string `json:"mac"`
	Device string `json:"device"`
}

type wsServerMsg struct {
	Type    string `json:"type"`
	Message string `json:"message,omitempty"`
}

func writeWSJSON(ws *WSConn, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return ws.WriteText(string(b))
}

func clientIPFromAddr(remoteAddr string) string {
	if host, _, err := net.SplitHostPort(remoteAddr); err == nil && host != "" {
		return host
	}
	return remoteAddr
}

func (s *WebServer) handleWS(w http.ResponseWriter, r *http.Request) {
	ip := clientIPFromAddr(r.RemoteAddr)
	if s.limiter.isBlocked(ip, time.Now()) {
		http.Error(w, "too many failed PIN attempts; try again shortly", http.StatusTooManyRequests)
		return
	}

	ws, err := UpgradeWebSocket(w, r)
	if err != nil {
		return
	}

	var nonceRaw [NonceSize]byte
	if _, err := rand.Read(nonceRaw[:]); err != nil {
		_ = ws.Close()
		return
	}
	nonce := hex.EncodeToString(nonceRaw[:])

	if err := writeWSJSON(ws, wsChallengeMsg{
		Type:       "challenge",
		Nonce:      nonce,
		Host:       s.cfg.HostLabel,
		SampleRate: SampleRate,
		Channels:   Channels,
		Bits:       BitsPerSample,
	}); err != nil {
		_ = ws.Close()
		return
	}

	_ = ws.SetReadDeadline(time.Now().Add(webChallengeTimeout))
	op, payload, err := ws.ReadMessage(webMaxClientMsgSize)
	if err != nil || op != wsOpText {
		_ = ws.Close()
		return
	}

	var authMsg wsAuthMsg
	if err := json.Unmarshal(payload, &authMsg); err != nil || authMsg.Type != "auth" {
		_ = writeWSJSON(ws, wsServerMsg{Type: "error", Message: "Invalid authentication message"})
		_ = ws.WriteClose(4002, "invalid auth")
		_ = ws.Close()
		return
	}

	gotMAC, hexErr := hex.DecodeString(strings.TrimSpace(authMsg.MAC))
	wantMAC, _ := hex.DecodeString(ComputeWebAuthMAC(s.cfg.Pin, nonce))
	if hexErr != nil || !hmac.Equal(gotMAC, wantMAC) {
		s.limiter.recordFailure(ip, time.Now())
		_ = writeWSJSON(ws, wsServerMsg{Type: "error", Message: "Invalid PIN"})
		_ = ws.WriteClose(4001, "invalid pin")
		_ = ws.Close()
		return
	}

	s.limiter.recordSuccess(ip)
	deviceLabel := DetectWebDeviceLabel(authMsg.Device, r.UserAgent(), r.RemoteAddr)

	// Serialize session handoff so any prior session finishes PipeWire Cleanup() before a new one starts.
	s.replaceMu.Lock()
	s.mu.Lock()
	if s.shuttingDown {
		s.mu.Unlock()
		s.replaceMu.Unlock()
		_ = ws.WriteClose(1001, "server shutting down")
		_ = ws.Close()
		return
	}
	prev := s.active
	s.mu.Unlock()

	if prev != nil {
		prev.markReplaced()
		_ = writeWSJSON(prev.ws, wsServerMsg{Type: "replaced"})
		_ = prev.ws.WriteClose(4000, "replaced")
		prev.cancel()
		_ = prev.ws.Close()
		<-prev.done
	}

	sessCtx, sessCancel := context.WithCancel(s.rootCtx)
	audioSrc := s.cfg.AudioFactory()
	pcmReader, prevSink, moduleID, err := audioSrc.Start(sessCtx)
	if err != nil {
		sessCancel()
		s.replaceMu.Unlock()
		_ = writeWSJSON(ws, wsServerMsg{Type: "error", Message: "Failed to initialize desktop audio: " + err.Error()})
		_ = ws.WriteClose(1011, "audio init failed")
		_ = ws.Close()
		return
	}

	cur := &activeWebSession{
		cancel: sessCancel,
		ws:     ws,
		done:   make(chan struct{}),
	}

	s.mu.Lock()
	if s.shuttingDown {
		s.mu.Unlock()
		s.replaceMu.Unlock()
		sessCancel()
		_ = audioSrc.Cleanup()
		_ = ws.Close()
		close(cur.done)
		return
	}
	s.active = cur
	s.mu.Unlock()
	s.replaceMu.Unlock()

	if err := writeWSJSON(ws, wsServerMsg{Type: "ok"}); err != nil {
		sessCancel()
		_ = ws.Close()
		_ = audioSrc.Cleanup()
		s.finishSession(cur)
		return
	}

	if s.cfg.OnConnected != nil {
		s.cfg.OnConnected(deviceLabel, prevSink, moduleID)
	}

	s.streamSession(sessCtx, cur, pcmReader, audioSrc)
}

func (s *WebServer) finishSession(cur *activeWebSession) {
	notifyDisconnected := false
	s.mu.Lock()
	if s.active == cur {
		s.active = nil
		if !s.shuttingDown && !cur.wasReplaced() {
			notifyDisconnected = true
		}
	}
	s.mu.Unlock()

	if notifyDisconnected && s.cfg.OnDisconnected != nil {
		s.cfg.OnDisconnected()
	}
	close(cur.done)
}

func (s *WebServer) streamSession(sessCtx context.Context, cur *activeWebSession, pcmReader io.ReadCloser, audioSrc webAudioSource) {
	ws := cur.ws
	tuneAudioTCPSocket(ws.conn)
	var media MediaBridge
	if s.cfg.MediaFactory != nil {
		media = s.cfg.MediaFactory(sessCtx)
	}
	defer func() {
		cur.cancel()
		if media != nil {
			media.Close()
		}
		_ = ws.Close()
		_ = pcmReader.Close()
		_ = audioSrc.Cleanup()
		s.finishSession(cur)
	}()

	pcmCh := make(chan pooledPacket, maxQueueDepth)
	var wg sync.WaitGroup

	// Unblock any pending socket read or PCM read when session context cancels.
	stopWatch := make(chan struct{})
	defer close(stopWatch)
	go func() {
		select {
		case <-sessCtx.Done():
			_ = ws.Close()
			_ = pcmReader.Close()
		case <-stopWatch:
		}
	}()

	var mediaCmdCh chan MediaCommand
	if media != nil {
		mediaCmdCh = make(chan MediaCommand, 16)
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-sessCtx.Done():
					return
				case cmd, ok := <-mediaCmdCh:
					if !ok {
						return
					}
					media.HandleCommand(cmd)
				}
			}
		}()
	}

	// Reader goroutine parses browser media commands and detects dead links via 15s read deadline.
	wg.Add(1)
	go func() {
		defer wg.Done()
		if mediaCmdCh != nil {
			defer close(mediaCmdCh)
		}
		for {
			if sessCtx.Err() != nil {
				return
			}
			_ = ws.SetReadDeadline(time.Now().Add(webReadTimeout))
			op, payload, err := ws.ReadMessage(webMaxClientMsgSize)
			if err != nil {
				cur.cancel()
				return
			}
			if op == wsOpText && mediaCmdCh != nil && len(payload) > 0 {
				var msg wsClientCmdMsg
				if json.Unmarshal(payload, &msg) == nil && msg.Type == "cmd" {
					if cmd, ok := parseWSMediaCommand(msg); ok {
						select {
						case mediaCmdCh <- cmd:
						default:
						}
					}
				}
			}
		}
	}()

	// Keepalive Ping ticker.
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(webPingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-sessCtx.Done():
				return
			case <-ticker.C:
				if err := ws.WritePing([]byte("auspix")); err != nil {
					cur.cancel()
					return
				}
			}
		}
	}()

	// Read fixed 20ms PCM frames from PipeWire capture into pooled buffers and drop oldest on stall.
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer close(pcmCh)
		frameAlign := int(Channels) * int(BitsPerSample/8)
		for {
			if sessCtx.Err() != nil {
				return
			}
			rawPtr := webPCMPool.Get().(*[]byte)
			buf := *rawPtr
			n, err := io.ReadFull(pcmReader, buf[:pcmChunkBytes])
			if n > 0 {
				if frameAlign > 0 {
					n -= n % frameAlign
				}
				if n > 0 {
					enqueueDropOldestPacket(pcmCh, pooledPacket{raw: rawPtr, size: n}, &webPCMPool)
					rawPtr = nil
				}
			}
			if rawPtr != nil {
				webPCMPool.Put(rawPtr)
			}
			if err != nil {
				cur.cancel()
				return
			}
		}
	}()

	// Forward prioritized MPRIS2 media state JSON and queued PCM binary frames to the browser.
	var mediaUpdates <-chan MediaState
	if media != nil {
		mediaUpdates = media.Updates()
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		defer func() {
			for pkt := range pcmCh {
				if pkt.raw != nil {
					webPCMPool.Put(pkt.raw)
				}
			}
		}()
		for {
			if mediaUpdates != nil {
				select {
				case st, ok := <-mediaUpdates:
					if !ok {
						mediaUpdates = nil
						continue
					}
					if err := writeWSJSON(ws, mediaStateToWSMsg(st)); err != nil {
						cur.cancel()
						return
					}
					continue
				default:
				}
			}

			select {
			case <-sessCtx.Done():
				return
			case st, ok := <-mediaUpdates:
				if !ok {
					mediaUpdates = nil
					continue
				}
				if err := writeWSJSON(ws, mediaStateToWSMsg(st)); err != nil {
					cur.cancel()
					return
				}
			case pkt, ok := <-pcmCh:
				if !ok {
					cur.cancel()
					return
				}
				err := ws.WriteBinary((*pkt.raw)[:pkt.size])
				webPCMPool.Put(pkt.raw)
				if err != nil {
					cur.cancel()
					return
				}
			}
		}
	}()

	wg.Wait()
}

// RunWebDaemon runs the Wi-Fi-only Web Speaker HTTP + WebSocket server until stopped.
func RunWebDaemon(paths Paths, rawPin string, port int) int {
	pin, pinErr := NormalizePin(rawPin)
	if pinErr != nil {
		writeErrorState(paths, ModeWeb, "", DirectionSpeaker, pinErr)
		return 1
	}
	if pin == "" {
		pin = GeneratePin()
	}
	if port <= 0 || port > 65535 {
		port = DefaultWebPort
	}

	hostIP := LocalIPv4()
	if hostIP == "" {
		hostIP = "127.0.0.1"
	}
	target := net.JoinHostPort(hostIP, strconv.Itoa(port))

	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		writeErrorState(paths, ModeWeb, target, DirectionSpeaker, fmt.Errorf("listen on port %d: %w", port, err))
		return 1
	}
	defer ln.Close()

	ctx, stopSignals := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stopSignals()

	pid := os.Getpid()
	_ = WritePID(paths, pid)
	defer RemovePID(paths)

	cfg := EnsureClientIdentity(paths)
	cfg.LastMode = ModeWeb
	cfg.LastWebPort = port
	_ = WriteConfig(paths, cfg)

	webURL := fmt.Sprintf("http://%s:%d", hostIP, port)
	qrRows, _ := GenerateQR(webURL + "/#pin=" + pin)

	baseState := State{
		Status:     StatusWaiting,
		Mode:       ModeWeb,
		Direction:  DirectionSpeaker,
		Target:     target,
		SampleRate: SampleRate,
		Channels:   Channels,
		WebURL:     webURL,
		WebPin:     pin,
		WebQR:      qrRows,
		PID:        pid,
	}
	_ = WriteState(paths, baseState)

	var stateMu sync.Mutex
	webSrv := NewWebServer(WebServerConfig{
		Pin:       pin,
		HostLabel: cfg.ClientName,
		MediaFactory: func(mCtx context.Context) MediaBridge {
			mpris, mErr := StartMPRISBridge(mCtx)
			if mErr != nil {
				return nil
			}
			return mpris
		},
		OnConnected: func(deviceLabel, prevSink, moduleID string) {
			stateMu.Lock()
			defer stateMu.Unlock()
			st := baseState
			st.Status = StatusConnected
			st.DeviceName = deviceLabel
			st.PrevSink = prevSink
			st.ModuleID = moduleID
			_ = WriteState(paths, st)
		},
		OnDisconnected: func() {
			stateMu.Lock()
			defer stateMu.Unlock()
			_ = WriteState(paths, baseState)
		},
	})

	httpSrv := &http.Server{
		Handler:           webSrv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       30 * time.Second,
	}

	serveErrCh := make(chan error, 1)
	go func() {
		serveErrCh <- httpSrv.Serve(ln)
	}()

	select {
	case <-ctx.Done():
	case err := <-serveErrCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			webSrv.Close()
			writeErrorState(paths, ModeWeb, target, DirectionSpeaker, err)
			return 1
		}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
	webSrv.Close()
	writeDisconnectedState(paths)
	return 0
}
