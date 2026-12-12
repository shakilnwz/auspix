//go:build webserve

package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func dialTestWS(t *testing.T, urlStr string, origin string) (net.Conn, *bufio.Reader) {
	t.Helper()
	addr := strings.TrimPrefix(urlStr, "http://")
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial %s: %v", addr, err)
	}
	req := "GET /ws HTTP/1.1\r\n" +
		"Host: " + addr + "\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n" +
		"Sec-WebSocket-Version: 13\r\n"
	if origin != "" {
		req += "Origin: " + origin + "\r\n"
	}
	req += "\r\n"
	if _, err := io.WriteString(conn, req); err != nil {
		_ = conn.Close()
		t.Fatalf("write upgrade req: %v", err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		_ = conn.Close()
		t.Fatalf("read upgrade resp: %v", err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		_ = conn.Close()
		t.Fatalf("status = %d, want 101", resp.StatusCode)
	}
	if resp.Header.Get("Sec-WebSocket-Accept") != "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=" {
		_ = conn.Close()
		t.Fatalf("unexpected Sec-WebSocket-Accept: %q", resp.Header.Get("Sec-WebSocket-Accept"))
	}
	return conn, br
}

func writeMaskedClientFrame(w io.Writer, fin bool, opcode byte, payload []byte) error {
	var hdr [14]byte
	b0 := opcode & 0x0f
	if fin {
		b0 |= 0x80
	}
	hdr[0] = b0
	hdrLen := 2
	n := len(payload)
	switch {
	case n <= 125:
		hdr[1] = 0x80 | byte(n)
	case n <= 65535:
		hdr[1] = 0x80 | 126
		binary.BigEndian.PutUint16(hdr[2:4], uint16(n))
		hdrLen = 4
	default:
		hdr[1] = 0x80 | 127
		binary.BigEndian.PutUint64(hdr[2:10], uint64(n))
		hdrLen = 10
	}
	mask := [4]byte{0x37, 0xfa, 0x21, 0x3d}
	copy(hdr[hdrLen:hdrLen+4], mask[:])
	hdrLen += 4
	if err := writeAll(w, hdr[:hdrLen]); err != nil {
		return err
	}
	masked := make([]byte, len(payload))
	for i := range payload {
		masked[i] = payload[i] ^ mask[i&3]
	}
	return writeAll(w, masked)
}

func readServerFrame(r io.Reader) (byte, []byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	opcode := hdr[0] & 0x0f
	if (hdr[1] & 0x80) != 0 {
		return 0, nil, errors.New("server frame unexpectedly masked")
	}
	length := uint64(hdr[1] & 0x7f)
	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return 0, nil, err
		}
		length = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return 0, nil, err
		}
		length = binary.BigEndian.Uint64(ext[:])
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(r, payload); err != nil {
		return 0, nil, err
	}
	return opcode, payload, nil
}

func TestComputeWebSocketAcceptRFC6455(t *testing.T) {
	got := computeWebSocketAccept("dGhlIHNhbXBsZSBub25jZQ==")
	want := "s3pPLMBiTxaQ9kYGzzhZRbK+xOo="
	if got != want {
		t.Fatalf("computeWebSocketAccept = %q, want %q", got, want)
	}
}

func TestWebSocketRejectsCrossOrigin(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := UpgradeWebSocket(w, r)
		if err == nil {
			_ = ws.Close()
		}
	}))
	defer srv.Close()

	addr := strings.TrimPrefix(srv.URL, "http://")
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	req := "GET /ws HTTP/1.1\r\n" +
		"Host: " + addr + "\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n" +
		"Sec-WebSocket-Version: 13\r\n" +
		"Origin: http://evil.example\r\n\r\n"
	_, _ = io.WriteString(conn, req)
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("ReadResponse: %v", err)
	}
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin status = %d, want 403", resp.StatusCode)
	}
}

func TestWebSocketRoundTripBinaryPingAndClose(t *testing.T) {
	done := make(chan error, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := UpgradeWebSocket(w, r)
		if err != nil {
			done <- err
			return
		}
		defer ws.Close()

		pcm := bytes.Repeat([]byte{0x12, 0x34}, 1920) // 3840 bytes (16-bit extended length)
		if err := ws.WriteBinary(pcm); err != nil {
			done <- err
			return
		}
		op, msg, err := ws.ReadMessage(1024)
		if err != nil {
			done <- err
			return
		}
		if op != wsOpText || string(msg) != "hello-auspix" {
			done <- errors.New("unexpected client text message")
			return
		}
		if _, _, err := ws.ReadMessage(1024); !errors.Is(err, io.EOF) {
			done <- errors.New("expected io.EOF on close frame")
			return
		}
		done <- nil
	}))
	defer srv.Close()

	conn, br := dialTestWS(t, srv.URL, srv.URL)
	defer conn.Close()

	// Expect 3840-byte binary frame from server.
	op, payload, err := readServerFrame(br)
	if err != nil {
		t.Fatalf("readServerFrame binary: %v", err)
	}
	if op != wsOpBinary || len(payload) != 3840 {
		t.Fatalf("got op=0x%02x len=%d, want binary len=3840", op, len(payload))
	}

	// Send client Ping -> expect automatic Pong before continuing.
	if err := writeMaskedClientFrame(conn, true, wsOpPing, []byte("hb")); err != nil {
		t.Fatalf("write ping: %v", err)
	}
	op, pong, err := readServerFrame(br)
	if err != nil || op != wsOpPong || string(pong) != "hb" {
		t.Fatalf("got pong op=0x%02x payload=%q err=%v", op, string(pong), err)
	}

	// Send fragmented text frame ("hello-" + "auspix").
	if err := writeMaskedClientFrame(conn, false, wsOpText, []byte("hello-")); err != nil {
		t.Fatalf("write text frag 1: %v", err)
	}
	if err := writeMaskedClientFrame(conn, true, wsOpContinuation, []byte("auspix")); err != nil {
		t.Fatalf("write text frag 2: %v", err)
	}

	// Send Close frame -> expect echoed Close frame.
	if err := writeMaskedClientFrame(conn, true, wsOpClose, []byte{0x03, 0xe8}); err != nil {
		t.Fatalf("write close: %v", err)
	}
	op, _, err = readServerFrame(br)
	if err != nil || op != wsOpClose {
		t.Fatalf("expected close ack frame, got op=0x%02x err=%v", op, err)
	}

	if err := <-done; err != nil {
		t.Fatalf("server handler error: %v", err)
	}
}

func TestWebSocketRejectsOversizedMessage(t *testing.T) {
	done := make(chan error, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := UpgradeWebSocket(w, r)
		if err != nil {
			done <- err
			return
		}
		defer ws.Close()
		_, _, err = ws.ReadMessage(64)
		done <- err
	}))
	defer srv.Close()

	conn, br := dialTestWS(t, srv.URL, srv.URL)
	defer conn.Close()

	if err := writeMaskedClientFrame(conn, true, wsOpText, bytes.Repeat([]byte("a"), 128)); err != nil {
		t.Fatalf("write oversized frame: %v", err)
	}
	op, _, err := readServerFrame(br)
	if err != nil || op != wsOpClose {
		t.Fatalf("expected close frame on oversized payload, got op=0x%02x err=%v", op, err)
	}
	if err := <-done; err == nil {
		t.Fatal("expected server ReadMessage error on oversized payload")
	}
}
