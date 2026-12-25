package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type mockWebAudioSource struct {
	mu       sync.Mutex
	pcmData  []byte
	started  int
	cleaned  int
	cleanCh  chan struct{}
	startErr error
}

func newMockWebAudioSource(pcm []byte) *mockWebAudioSource {
	return &mockWebAudioSource{
		pcmData: pcm,
		cleanCh: make(chan struct{}, 4),
	}
}

func (m *mockWebAudioSource) Start(ctx context.Context) (io.ReadCloser, string, string, error) {
	m.mu.Lock()
	m.started++
	err := m.startErr
	pcm := m.pcmData
	m.mu.Unlock()
	if err != nil {
		return nil, "", "", err
	}

	pr, pw := io.Pipe()
	go func() {
		defer pw.Close()
		off := 0
		for off < len(pcm) {
			if ctx.Err() != nil {
				return
			}
			end := off + pcmChunkBytes
			if end > len(pcm) {
				end = len(pcm)
			}
			if _, err := pw.Write(pcm[off:end]); err != nil {
				return
			}
			off = end
		}
		<-ctx.Done()
	}()

	return pr, "alsa_output.pci", "99", nil
}

func (m *mockWebAudioSource) Cleanup() error {
	m.mu.Lock()
	m.cleaned++
	m.mu.Unlock()
	select {
	case m.cleanCh <- struct{}{}:
	default:
	}
	return nil
}

func TestWebServerServesIndexWithoutLeakingPin(t *testing.T) {
	wsrv := NewWebServer(WebServerConfig{
		Pin:       "739204",
		HostLabel: "test-pc",
	})
	defer wsrv.Close()

	srv := httptest.NewServer(wsrv.Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	html := string(body)
	if !strings.Contains(html, "Auspix Web Speaker") {
		t.Fatal("missing title in served index.html")
	}
	if strings.Contains(html, "739204") {
		t.Fatal("served HTML leaked active PIN")
	}

	healthResp, err := http.Get(srv.URL + "/health")
	if err != nil {
		t.Fatalf("GET /health: %v", err)
	}
	defer healthResp.Body.Close()
	if healthResp.StatusCode != http.StatusOK {
		t.Fatalf("/health status = %d, want 200", healthResp.StatusCode)
	}
}

func TestWebServerInvalidPinAndRateLimiting(t *testing.T) {
	wsrv := NewWebServer(WebServerConfig{
		Pin:       "482913",
		HostLabel: "test-pc",
		AudioFactory: func() webAudioSource {
			return newMockWebAudioSource(nil)
		},
	})
	defer wsrv.Close()

	srv := httptest.NewServer(wsrv.Handler())
	defer srv.Close()

	for attempt := 0; attempt < webMaxFailedAuths; attempt++ {
		conn, br := dialTestWS(t, srv.URL, srv.URL)
		op, payload, err := readServerFrame(br)
		if err != nil || op != wsOpText {
			_ = conn.Close()
			t.Fatalf("attempt %d read challenge: op=%d err=%v", attempt, op, err)
		}
		var ch wsChallengeMsg
		if err := json.Unmarshal(payload, &ch); err != nil || ch.Type != "challenge" {
			_ = conn.Close()
			t.Fatalf("attempt %d bad challenge: %s", attempt, string(payload))
		}

		badMAC := ComputeWebAuthMAC("000000", ch.Nonce)
		authBytes, _ := json.Marshal(wsAuthMsg{Type: "auth", MAC: badMAC, Device: "TestPhone"})
		if err := writeMaskedClientFrame(conn, true, wsOpText, authBytes); err != nil {
			_ = conn.Close()
			t.Fatalf("attempt %d write auth: %v", attempt, err)
		}

		op, errPayload, err := readServerFrame(br)
		_ = conn.Close()
		if err != nil || op != wsOpText || !strings.Contains(string(errPayload), "Invalid PIN") {
			t.Fatalf("attempt %d expected Invalid PIN error, got op=%d payload=%q err=%v", attempt, op, string(errPayload), err)
		}
	}

	// Next request from the same IP should be rate limited with 429 before upgrading.
	resp, err := http.Get(srv.URL + "/ws")
	if err != nil {
		t.Fatalf("GET /ws after rate limit: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("rate-limited status = %d, want 429", resp.StatusCode)
	}
}

func TestWebServerStreamsPCMAndCleansUpAndReplacesClient(t *testing.T) {
	pcm := bytes.Repeat([]byte{0x11, 0x22, 0x33, 0x44}, 1920) // 2 x 3840-byte chunks
	src1 := newMockWebAudioSource(pcm)
	src2 := newMockWebAudioSource(pcm)
	var mu sync.Mutex
	sources := []*mockWebAudioSource{src1, src2}
	idx := 0

	connectedCh := make(chan string, 4)
	disconnectedCh := make(chan struct{}, 4)

	wsrv := NewWebServer(WebServerConfig{
		Pin:       "482913",
		HostLabel: "test-pc",
		AudioFactory: func() webAudioSource {
			mu.Lock()
			defer mu.Unlock()
			s := sources[idx]
			idx++
			return s
		},
		OnConnected: func(deviceLabel, prevSink, moduleID string) {
			connectedCh <- deviceLabel
		},
		OnDisconnected: func() {
			disconnectedCh <- struct{}{}
		},
	})
	defer wsrv.Close()

	srv := httptest.NewServer(wsrv.Handler())
	defer srv.Close()

	authenticateClient := func(device string) (io.ReadWriteCloser, func() []byte, <-chan struct{}) {
		conn, br := dialTestWS(t, srv.URL, srv.URL)
		_, payload, err := readServerFrame(br)
		if err != nil {
			t.Fatalf("read challenge: %v", err)
		}
		var ch wsChallengeMsg
		if err := json.Unmarshal(payload, &ch); err != nil {
			t.Fatalf("unmarshal challenge: %v", err)
		}
		mac := ComputeWebAuthMAC("482913", ch.Nonce)
		authBytes, _ := json.Marshal(wsAuthMsg{Type: "auth", MAC: mac, Device: device})
		if err := writeMaskedClientFrame(conn, true, wsOpText, authBytes); err != nil {
			t.Fatalf("write auth: %v", err)
		}
		op, okPayload, err := readServerFrame(br)
		if err != nil || op != wsOpText || !strings.Contains(string(okPayload), `"ok"`) {
			t.Fatalf("expected ok msg, got op=%d payload=%q err=%v", op, string(okPayload), err)
		}

		var pcmMu sync.Mutex
		var gotPCM bytes.Buffer
		replaced := make(chan struct{}, 1)
		go func() {
			for {
				op, frame, err := readServerFrame(br)
				if err != nil {
					return
				}
				switch op {
				case wsOpBinary:
					pcmMu.Lock()
					gotPCM.Write(frame)
					pcmMu.Unlock()
				case wsOpText:
					if strings.Contains(string(frame), `"replaced"`) {
						select {
						case replaced <- struct{}{}:
						default:
						}
					}
				}
			}
		}()
		readPCM := func() []byte {
			pcmMu.Lock()
			defer pcmMu.Unlock()
			return append([]byte(nil), gotPCM.Bytes()...)
		}
		return conn, readPCM, replaced
	}

	conn1, readPCM1, replaced1 := authenticateClient("Phone One")
	if label := <-connectedCh; label != "Phone One" {
		t.Fatalf("connected label = %q, want Phone One", label)
	}

	// Wait briefly for PCM chunks to stream to client 1.
	deadline := time.Now().Add(2 * time.Second)
	var received []byte
	for time.Now().Before(deadline) {
		received = readPCM1()
		if len(received) >= pcmChunkBytes {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(received) < pcmChunkBytes {
		t.Fatalf("client 1 received %d PCM bytes, want >= %d", len(received), pcmChunkBytes)
	}
	if !bytes.Equal(received[:pcmChunkBytes], pcm[:pcmChunkBytes]) {
		t.Fatal("client 1 PCM payload mismatch")
	}

	// Connect second authenticated client; client 1 must be replaced and src1 cleaned up before src2 starts.
	conn2, _, _ := authenticateClient("Phone Two")
	select {
	case <-src1.cleanCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for src1 cleanup on replacement")
	}
	select {
	case <-replaced1:
	case <-time.After(2 * time.Second):
		t.Fatal("client 1 did not receive replaced notice")
	}
	_ = conn1.Close()

	if label := <-connectedCh; label != "Phone Two" {
		t.Fatalf("second connected label = %q, want Phone Two", label)
	}

	// Disconnect client 2 and verify src2 cleanup + OnDisconnected callback.
	_ = conn2.Close()
	select {
	case <-src2.cleanCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for src2 cleanup on disconnect")
	}
	select {
	case <-disconnectedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for OnDisconnected callback")
	}
}

func TestWebServerMediaControlsRoundTrip(t *testing.T) {
	pcm := bytes.Repeat([]byte{0x01, 0x02, 0x03, 0x04}, 960)
	src := newMockWebAudioSource(pcm)
	fakeMedia := newFakeMediaBridge(MediaState{
		Flags:         MediaFlagHasPlayer | MediaFlagCanPlay | MediaFlagCanPause | MediaFlagCanSeek | MediaFlagCanNext,
		PlaybackState: PlaybackPlaying,
		PositionUs:    15_000_000,
		DurationUs:    120_000_000,
		RateMilli:     1000,
		Title:         "Web Track",
		Artist:        "Web Artist",
		PlayerName:    "Browser",
	})

	wsrv := NewWebServer(WebServerConfig{
		Pin:          "482913",
		HostLabel:    "test-pc",
		AudioFactory: func() webAudioSource { return src },
		MediaFactory: func(context.Context) MediaBridge { return fakeMedia },
	})
	defer wsrv.Close()

	srv := httptest.NewServer(wsrv.Handler())
	defer srv.Close()

	conn, br := dialTestWS(t, srv.URL, srv.URL)
	defer conn.Close()

	_, payload, err := readServerFrame(br)
	if err != nil {
		t.Fatalf("read challenge: %v", err)
	}
	var ch wsChallengeMsg
	if err := json.Unmarshal(payload, &ch); err != nil {
		t.Fatalf("unmarshal challenge: %v", err)
	}
	authBytes, _ := json.Marshal(wsAuthMsg{
		Type:   "auth",
		MAC:    ComputeWebAuthMAC("482913", ch.Nonce),
		Device: "Test Browser",
	})
	if err := writeMaskedClientFrame(conn, true, wsOpText, authBytes); err != nil {
		t.Fatalf("write auth: %v", err)
	}
	op, okPayload, err := readServerFrame(br)
	if err != nil || op != wsOpText || !strings.Contains(string(okPayload), `"ok"`) {
		t.Fatalf("expected ok, got op=%d payload=%q err=%v", op, string(okPayload), err)
	}

	// Send play_pause and seek_abs commands from browser.
	cmd1, _ := json.Marshal(wsClientCmdMsg{Type: "cmd", Cmd: "play_pause"})
	if err := writeMaskedClientFrame(conn, true, wsOpText, cmd1); err != nil {
		t.Fatalf("write play_pause: %v", err)
	}
	cmd2, _ := json.Marshal(wsClientCmdMsg{Type: "cmd", Cmd: "seek_abs", ArgMs: 42000})
	if err := writeMaskedClientFrame(conn, true, wsOpText, cmd2); err != nil {
		t.Fatalf("write seek_abs: %v", err)
	}

	// Verify browser receives media JSON frame alongside binary PCM.
	gotMedia := false
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !gotMedia {
		op, frame, err := readServerFrame(br)
		if err != nil {
			t.Fatalf("read frame: %v", err)
		}
		if op == wsOpText && strings.Contains(string(frame), `"media"`) {
			var m wsMediaStateMsg
			if err := json.Unmarshal(frame, &m); err != nil {
				t.Fatalf("unmarshal media: %v", err)
			}
			if m.Title == "Web Track" && m.State == "playing" && m.CanSeek && m.DurationMs == 120000 {
				gotMedia = true
			}
		}
	}
	if !gotMedia {
		t.Fatal("did not receive expected media state JSON over WebSocket")
	}

	// Verify both commands reached MediaBridge.
	gotPlayPause := false
	gotSeek := false
	for i := 0; i < 2; i++ {
		select {
		case c := <-fakeMedia.cmds:
			if c.Cmd == MediaCmdPlayPause {
				gotPlayPause = true
			}
			if c.Cmd == MediaCmdSeekAbsolute && c.Arg == 42_000_000 {
				gotSeek = true
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for WebSocket media commands")
		}
	}
	if !gotPlayPause || !gotSeek {
		t.Fatalf("expected play_pause=%v seek=%v", gotPlayPause, gotSeek)
	}
}
