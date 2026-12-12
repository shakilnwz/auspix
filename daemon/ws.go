//go:build webserve

package main

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

	wsOpContinuation byte = 0x0
	wsOpText         byte = 0x1
	wsOpBinary       byte = 0x2
	wsOpClose        byte = 0x8
	wsOpPing         byte = 0x9
	wsOpPong         byte = 0xA

	wsWriteTimeout = 5 * time.Second
)

// WSConn represents an upgraded RFC 6455 WebSocket server connection.
type WSConn struct {
	conn    net.Conn
	r       *bufio.Reader
	writeMu sync.Mutex
	closeMu sync.Mutex
	closed  bool
}

func computeWebSocketAccept(key string) string {
	h := sha1.New()
	_, _ = io.WriteString(h, key)
	_, _ = io.WriteString(h, wsGUID)
	return base64.StdEncoding.EncodeToString(h.Sum(nil))
}

func headerContainsToken(h http.Header, name, token string) bool {
	for _, v := range h.Values(name) {
		for _, part := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return true
			}
		}
	}
	return false
}

// UpgradeWebSocket validates the RFC 6455 upgrade and Origin headers, hijacks the TCP socket,
// and completes the 101 Switching Protocols handshake.
func UpgradeWebSocket(w http.ResponseWriter, r *http.Request) (*WSConn, error) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return nil, errors.New("websocket upgrade requires GET")
	}
	if !headerContainsToken(r.Header, "Upgrade", "websocket") || !headerContainsToken(r.Header, "Connection", "upgrade") {
		http.Error(w, "upgrade required", http.StatusUpgradeRequired)
		return nil, errors.New("missing Upgrade/Connection websocket headers")
	}
	if strings.TrimSpace(r.Header.Get("Sec-WebSocket-Version")) != "13" {
		w.Header().Set("Sec-WebSocket-Version", "13")
		http.Error(w, "unsupported websocket version", http.StatusUpgradeRequired)
		return nil, errors.New("unsupported Sec-WebSocket-Version")
	}
	key := strings.TrimSpace(r.Header.Get("Sec-WebSocket-Key"))
	if key == "" {
		http.Error(w, "missing Sec-WebSocket-Key", http.StatusBadRequest)
		return nil, errors.New("missing Sec-WebSocket-Key")
	}

	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || !strings.EqualFold(u.Host, r.Host) {
			http.Error(w, "origin not allowed", http.StatusForbidden)
			return nil, fmt.Errorf("rejected cross-origin websocket request: %q (host %q)", origin, r.Host)
		}
	}

	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "websocket hijack unsupported", http.StatusInternalServerError)
		return nil, errors.New("response writer does not implement http.Hijacker")
	}
	conn, bufrw, err := hj.Hijack()
	if err != nil {
		return nil, fmt.Errorf("hijack websocket connection: %w", err)
	}
	if tcpConn, ok := conn.(*net.TCPConn); ok {
		_ = tcpConn.SetNoDelay(true)
	}

	accept := computeWebSocketAccept(key)
	resp := "HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + accept + "\r\n\r\n"

	_ = conn.SetWriteDeadline(time.Now().Add(wsWriteTimeout))
	if _, err := bufrw.WriteString(resp); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("write websocket handshake: %w", err)
	}
	if err := bufrw.Flush(); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("flush websocket handshake: %w", err)
	}
	_ = conn.SetWriteDeadline(time.Time{})

	return &WSConn{
		conn: conn,
		r:    bufrw.Reader,
	}, nil
}

func (c *WSConn) writeFrame(opcode byte, payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	c.closeMu.Lock()
	isClosed := c.closed
	c.closeMu.Unlock()
	if isClosed {
		return net.ErrClosed
	}

	var header [10]byte
	header[0] = 0x80 | (opcode & 0x0f)
	n := len(payload)
	headerLen := 2

	switch {
	case n <= 125:
		header[1] = byte(n)
	case n <= 65535:
		header[1] = 126
		binary.BigEndian.PutUint16(header[2:4], uint16(n))
		headerLen = 4
	default:
		header[1] = 127
		binary.BigEndian.PutUint64(header[2:10], uint64(n))
		headerLen = 10
	}

	_ = c.conn.SetWriteDeadline(time.Now().Add(wsWriteTimeout))
	defer func() { _ = c.conn.SetWriteDeadline(time.Time{}) }()

	if err := writeAll(c.conn, header[:headerLen]); err != nil {
		return err
	}
	if n > 0 {
		if err := writeAll(c.conn, payload); err != nil {
			return err
		}
	}
	return nil
}

func writeAll(w io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := w.Write(data)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}

// WriteBinary sends an unmasked FIN binary frame.
func (c *WSConn) WriteBinary(data []byte) error {
	return c.writeFrame(wsOpBinary, data)
}

// WriteText sends an unmasked FIN UTF-8 text frame.
func (c *WSConn) WriteText(msg string) error {
	return c.writeFrame(wsOpText, []byte(msg))
}

// WritePing sends an unmasked Ping control frame (payload truncated to 125 bytes).
func (c *WSConn) WritePing(payload []byte) error {
	if len(payload) > 125 {
		payload = payload[:125]
	}
	return c.writeFrame(wsOpPing, payload)
}

// WritePong sends an unmasked Pong control frame (payload truncated to 125 bytes).
func (c *WSConn) WritePong(payload []byte) error {
	if len(payload) > 125 {
		payload = payload[:125]
	}
	return c.writeFrame(wsOpPong, payload)
}

// WriteClose sends a WebSocket Close frame with status code and optional reason.
func (c *WSConn) WriteClose(code uint16, reason string) error {
	reasonBytes := []byte(reason)
	if len(reasonBytes) > 123 {
		reasonBytes = reasonBytes[:123]
	}
	payload := make([]byte, 2+len(reasonBytes))
	binary.BigEndian.PutUint16(payload[0:2], code)
	copy(payload[2:], reasonBytes)
	return c.writeFrame(wsOpClose, payload)
}

// SetReadDeadline sets the read deadline on the underlying socket.
func (c *WSConn) SetReadDeadline(t time.Time) error {
	return c.conn.SetReadDeadline(t)
}

// Close closes the underlying WebSocket connection once.
func (c *WSConn) Close() error {
	c.closeMu.Lock()
	if c.closed {
		c.closeMu.Unlock()
		return nil
	}
	c.closed = true
	c.closeMu.Unlock()
	return c.conn.Close()
}

// ReadMessage reads the next complete WebSocket message from the client, enforcing masking and maxBytes.
// Incoming Ping frames are automatically answered with Pong; Close frames echo Close and return io.EOF.
func (c *WSConn) ReadMessage(maxBytes int) (byte, []byte, error) {
	var msgOpcode byte
	var assembled []byte
	inFragment := false

	for {
		var hdr [2]byte
		if _, err := io.ReadFull(c.r, hdr[:]); err != nil {
			return 0, nil, err
		}

		fin := (hdr[0] & 0x80) != 0
		rsv := hdr[0] & 0x70
		opcode := hdr[0] & 0x0f
		masked := (hdr[1] & 0x80) != 0
		payloadLen := uint64(hdr[1] & 0x7f)

		if rsv != 0 {
			_ = c.WriteClose(1002, "reserved bits unsupported")
			return 0, nil, errors.New("websocket frame has non-zero RSV bits")
		}
		if !masked {
			_ = c.WriteClose(1002, "client frames must be masked")
			return 0, nil, errors.New("unmasked client websocket frame")
		}

		isControl := opcode >= 0x8
		if isControl {
			if !fin || payloadLen > 125 {
				_ = c.WriteClose(1002, "invalid control frame")
				return 0, nil, errors.New("invalid websocket control frame")
			}
		}

		switch payloadLen {
		case 126:
			var ext [2]byte
			if _, err := io.ReadFull(c.r, ext[:]); err != nil {
				return 0, nil, err
			}
			payloadLen = uint64(binary.BigEndian.Uint16(ext[:]))
		case 127:
			var ext [8]byte
			if _, err := io.ReadFull(c.r, ext[:]); err != nil {
				return 0, nil, err
			}
			payloadLen = binary.BigEndian.Uint64(ext[:])
			if (payloadLen & (1 << 63)) != 0 {
				_ = c.WriteClose(1002, "invalid 64-bit length")
				return 0, nil, errors.New("invalid websocket 64-bit length")
			}
		}

		if maxBytes > 0 && !isControl {
			if payloadLen > uint64(maxBytes) || uint64(len(assembled))+payloadLen > uint64(maxBytes) {
				_ = c.WriteClose(1009, "message too big")
				return 0, nil, fmt.Errorf("websocket message exceeds %d bytes", maxBytes)
			}
		}

		var maskKey [4]byte
		if _, err := io.ReadFull(c.r, maskKey[:]); err != nil {
			return 0, nil, err
		}

		var payload []byte
		if payloadLen > 0 {
			payload = make([]byte, payloadLen)
			if _, err := io.ReadFull(c.r, payload); err != nil {
				return 0, nil, err
			}
			for i := range payload {
				payload[i] ^= maskKey[i&3]
			}
		}

		switch opcode {
		case wsOpClose:
			_ = c.WriteClose(1000, "")
			return wsOpClose, nil, io.EOF
		case wsOpPing:
			if err := c.WritePong(payload); err != nil {
				return 0, nil, err
			}
			continue
		case wsOpPong:
			return wsOpPong, payload, nil
		case wsOpText, wsOpBinary:
			if inFragment {
				_ = c.WriteClose(1002, "unexpected data frame during fragment")
				return 0, nil, errors.New("unexpected data frame inside fragmented message")
			}
			if fin {
				return opcode, payload, nil
			}
			inFragment = true
			msgOpcode = opcode
			assembled = append(assembled, payload...)
		case wsOpContinuation:
			if !inFragment {
				_ = c.WriteClose(1002, "unexpected continuation frame")
				return 0, nil, errors.New("unexpected continuation frame")
			}
			assembled = append(assembled, payload...)
			if fin {
				return msgOpcode, assembled, nil
			}
		default:
			_ = c.WriteClose(1002, "unsupported opcode")
			return 0, nil, fmt.Errorf("unsupported websocket opcode 0x%02x", opcode)
		}
	}
}
