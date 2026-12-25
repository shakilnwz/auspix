package main

import (
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

type fakeMediaBridge struct {
	updates chan MediaState
	cmds    chan MediaCommand
}

func newFakeMediaBridge(initial MediaState) *fakeMediaBridge {
	f := &fakeMediaBridge{
		updates: make(chan MediaState, 8),
		cmds:    make(chan MediaCommand, 8),
	}
	f.updates <- initial
	return f
}

func (f *fakeMediaBridge) Updates() <-chan MediaState { return f.updates }
func (f *fakeMediaBridge) HandleCommand(cmd MediaCommand) {
	select {
	case f.cmds <- cmd:
	default:
	}
}
func (f *fakeMediaBridge) Close() {}

func TestFriendlyMPRISNameAndParsers(t *testing.T) {
	if got := friendlyMPRISName("org.mpris.MediaPlayer2.firefox.instance_1_179"); got != "Firefox" {
		t.Fatalf("got %q, want Firefox", got)
	}
	if got := friendlyMPRISName("org.mpris.MediaPlayer2.spotify"); got != "Spotify" {
		t.Fatalf("got %q, want Spotify", got)
	}
	if parsePlaybackStatus("Playing") != PlaybackPlaying ||
		parsePlaybackStatus("Paused") != PlaybackPaused ||
		parsePlaybackStatus("Stopped") != PlaybackStopped ||
		parsePlaybackStatus("") != PlaybackNone {
		t.Fatal("unexpected parsePlaybackStatus result")
	}
	if got := extractArtistString(dbus.MakeVariant([]string{"Alice", " ", "Bob"})); got != "Alice, Bob" {
		t.Fatalf("got %q, want Alice, Bob", got)
	}
}

func TestSelectActivePlayerPrefersPlayingThenSticky(t *testing.T) {
	now := time.Now()
	b := &MPRISBridge{
		players: map[string]*mprisPlayerInfo{
			"org.mpris.MediaPlayer2.a": {
				busName:    "org.mpris.MediaPlayer2.a",
				state:      MediaState{PlaybackState: PlaybackPaused, Title: "A"},
				lastActive: now.Add(-10 * time.Second),
			},
			"org.mpris.MediaPlayer2.b": {
				busName:    "org.mpris.MediaPlayer2.b",
				state:      MediaState{PlaybackState: PlaybackPlaying, Title: "B"},
				lastActive: now.Add(-5 * time.Second),
			},
		},
	}

	got := b.selectActivePlayerLocked()
	if got == nil || got.busName != "org.mpris.MediaPlayer2.b" {
		t.Fatalf("expected playing player b, got %+v", got)
	}

	// Pause B: sticky selection should keep B active instead of jumping to A.
	b.players["org.mpris.MediaPlayer2.b"].state.PlaybackState = PlaybackPaused
	got = b.selectActivePlayerLocked()
	if got == nil || got.busName != "org.mpris.MediaPlayer2.b" {
		t.Fatalf("expected sticky paused player b, got %+v", got)
	}

	// Start playing A: should switch to A immediately.
	b.players["org.mpris.MediaPlayer2.a"].state.PlaybackState = PlaybackPlaying
	got = b.selectActivePlayerLocked()
	if got == nil || got.busName != "org.mpris.MediaPlayer2.a" {
		t.Fatalf("expected newly playing player a, got %+v", got)
	}
}
