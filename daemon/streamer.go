package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	// 10ms of 48kHz 16-bit stereo PCM = 48000 * 2ch * 2bytes * 0.01s = 1920 bytes.
	pcmChunkBytes = 1920
	// 10ms of 48kHz 16-bit mono mic PCM = 48000 * 1ch * 2bytes * 0.01s = 960 bytes.
	micChunkBytes = 960
	// Cap in-process backlog to 30ms (3 x 10ms) before dropping oldest frames.
	maxQueueDepth = 3
	// Cap kernel TCP send/recv buffers to prevent multi-hundred-ms bufferbloat on Wi-Fi/clock drift.
	tcpAudioBufBytes = 16384
	// DSCP Expedited Forwarding (EF = 46 << 2 = 0xB8) for Wi-Fi WMM high-priority audio queue.
	dscpEF = 0xB8
)

// tuneAudioTCPSocket minimizes TCP latency and prevents kernel bufferbloat on audio streams.
func tuneAudioTCPSocket(conn net.Conn) {
	tcpConn, ok := conn.(*net.TCPConn)
	if !ok {
		return
	}
	_ = tcpConn.SetNoDelay(true)
	_ = tcpConn.SetWriteBuffer(tcpAudioBufBytes)
	_ = tcpConn.SetReadBuffer(tcpAudioBufBytes)
	if rawConn, err := tcpConn.SyscallConn(); err == nil {
		_ = rawConn.Control(func(fd uintptr) {
			_ = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IP, syscall.IP_TOS, dscpEF)
			_ = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IPV6, syscall.IPV6_TCLASS, dscpEF)
		})
	}
}

// HandshakeConfig specifies the client identity and optional PIN for authenticating with Android.
type HandshakeConfig struct {
	SampleRate      uint32
	SpeakerChannels uint8
	BitsPerSample   uint8
	Flags           uint8
	MicChannels     uint8
	ClientID        string
	ClientName      string
	Pin             string
}

// ValidateWifiTarget parses a host or host:port string and validates host and port bounds.
func ValidateWifiTarget(raw string, defaultPort int) (host string, port int, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", 0, errors.New("empty Wi-Fi host")
	}
	if strings.ContainsAny(trimmed, "\r\n\t /\\") {
		return "", 0, errors.New("invalid characters in Wi-Fi host")
	}
	if defaultPort <= 0 || defaultPort > 65535 {
		defaultPort = DefaultPort
	}

	if strings.HasPrefix(trimmed, "[") || strings.Count(trimmed, ":") == 1 {
		h, pStr, splitErr := net.SplitHostPort(trimmed)
		if splitErr != nil {
			return "", 0, fmt.Errorf("invalid host:port %q: %w", trimmed, splitErr)
		}
		p, convErr := strconv.Atoi(pStr)
		if convErr != nil || p <= 0 || p > 65535 {
			return "", 0, fmt.Errorf("invalid port %q", pStr)
		}
		if !isValidHost(h) {
			return "", 0, fmt.Errorf("invalid host %q", h)
		}
		return h, p, nil
	}

	if !isValidHost(trimmed) {
		return "", 0, fmt.Errorf("invalid host %q", trimmed)
	}
	return trimmed, defaultPort, nil
}

func isValidHost(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}
	if net.ParseIP(host) != nil {
		return true
	}
	for i := 0; i < len(host); i++ {
		c := host[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '-' {
			continue
		}
		return false
	}
	return !strings.HasPrefix(host, "-") && !strings.HasPrefix(host, ".")
}

// pooledPacket carries a complete framed wire packet backed by a sync.Pool slice.
type pooledPacket struct {
	raw  *[]byte
	size int
}

var speakerFramePool = sync.Pool{
	New: func() any {
		b := make([]byte, FrameHeaderSize+pcmChunkBytes)
		return &b
	},
}

func enqueueDropOldestPacket(q chan pooledPacket, pkt pooledPacket, pool *sync.Pool) {
	select {
	case q <- pkt:
	default:
		select {
		case dropped := <-q:
			if dropped.raw != nil && pool != nil {
				pool.Put(dropped.raw)
			}
		default:
		}
		select {
		case q <- pkt:
		default:
			if pkt.raw != nil && pool != nil {
				pool.Put(pkt.raw)
			}
		}
	}
}

func enqueueDropOldest(q chan []byte, frame []byte) {
	select {
	case q <- frame:
	default:
		select {
		case <-q:
		default:
		}
		select {
		case q <- frame:
		default:
		}
	}
}

// PerformHandshake completes the Auspix v4 challenge-response and optional Allow/Deny wait.
func PerformHandshake(ctx context.Context, conn net.Conn, hc HandshakeConfig, onPending func()) error {
	tuneAudioTCPSocket(conn)

	doneWatch := make(chan struct{})
	defer close(doneWatch)
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-doneWatch:
		}
	}()

	preamble := EncodeHandshake(
		hc.SampleRate,
		hc.SpeakerChannels,
		hc.BitsPerSample,
		hc.Flags,
		hc.MicChannels,
		hc.ClientID,
		hc.ClientName,
	)
	_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
	if _, err := conn.Write(preamble); err != nil {
		return fmt.Errorf("write handshake: %w", err)
	}
	_ = conn.SetWriteDeadline(time.Time{})

	var challenge [1 + NonceSize]byte
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.ReadFull(conn, challenge[:]); err != nil {
		return fmt.Errorf("read auth challenge: %w", err)
	}
	_ = conn.SetReadDeadline(time.Time{})

	authMode := challenge[0]
	nonce := challenge[1:]

	var response [AuthMACSize]byte
	switch authMode {
	case AuthNone:
		// USB loopback bypasses PIN; send zeroed 32-byte response.
	case AuthPinRequired:
		if hc.Pin == "" {
			return errors.New("PIN required — enter the 6-digit PIN shown in Auspix on your phone")
		}
		response = ComputeAuthMAC(hc.Pin, nonce, hc.ClientID, hc.Flags)
	default:
		return fmt.Errorf("unsupported auth mode: 0x%02x", authMode)
	}

	_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
	if _, err := conn.Write(response[:]); err != nil {
		return fmt.Errorf("write auth response: %w", err)
	}
	_ = conn.SetWriteDeadline(time.Time{})

	ackDeadline := 5 * time.Second
	for {
		var ackBuf [1]byte
		_ = conn.SetReadDeadline(time.Now().Add(ackDeadline))
		if _, err := io.ReadFull(conn, ackBuf[:]); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("read handshake ack: %w", err)
		}
		if ackBuf[0] == AckApprovalPending {
			if onPending != nil {
				onPending()
			}
			ackDeadline = 35 * time.Second
			continue
		}
		_ = conn.SetReadDeadline(time.Time{})
		return AckError(ackBuf[0])
	}
}

// StreamPCMStreams runs speaker and/or microphone PCM streaming plus optional MPRIS2 control frames
// over an authenticated Protocol v4 connection.
func StreamPCMStreams(
	ctx context.Context,
	conn net.Conn,
	speakerReader io.Reader,
	micWriter io.Writer,
	sampleRate uint32,
	speakerChannels, bits, flags, micChannels uint8,
	media MediaBridge,
) error {
	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	tuneAudioTCPSocket(conn)

	// Closing conn unblocks any pending socket read or write when streamCtx cancels.
	go func() {
		<-streamCtx.Done()
		_ = conn.Close()
	}()

	var wg sync.WaitGroup
	errCh := make(chan error, 4)
	reportErr := func(err error) {
		if err != nil {
			select {
			case errCh <- err:
			default:
			}
		}
		cancel()
	}

	var spkQueue chan pooledPacket
	if flags&FlagSpeaker != 0 && speakerReader != nil {
		spkQueue = make(chan pooledPacket, maxQueueDepth)
		frameAlign := int(speakerChannels) * int(bits/8)

		wg.Add(1)
		go func() {
			defer wg.Done()
			defer close(spkQueue)
			for {
				if streamCtx.Err() != nil {
					return
				}
				rawPtr := speakerFramePool.Get().(*[]byte)
				buf := *rawPtr
				n, err := io.ReadFull(speakerReader, buf[FrameHeaderSize:FrameHeaderSize+pcmChunkBytes])
				if n > 0 {
					if frameAlign > 0 {
						n -= n % frameAlign
					}
					if n > 0 {
						PutFrameHeader(buf, FrameAudioSpeaker, n)
						enqueueDropOldestPacket(spkQueue, pooledPacket{raw: rawPtr, size: FrameHeaderSize + n}, &speakerFramePool)
						rawPtr = nil
					}
				}
				if rawPtr != nil {
					speakerFramePool.Put(rawPtr)
				}
				if err != nil {
					if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) && streamCtx.Err() == nil {
						reportErr(err)
					}
					return
				}
			}
		}()
	}

	var mediaUpdates <-chan MediaState
	if media != nil {
		mediaUpdates = media.Updates()
	}

	// Single outgoing TCP writer multiplexes speaker audio frames and prioritized media state updates.
	if spkQueue != nil || mediaUpdates != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if spkQueue != nil {
					for pkt := range spkQueue {
						if pkt.raw != nil {
							speakerFramePool.Put(pkt.raw)
						}
					}
				}
			}()

			writeMedia := func(st MediaState) error {
				payload := EncodeMediaState(st)
				_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
				return WriteFrame(conn, FrameMediaState, payload)
			}

			for {
				// Prioritize pending media state updates ahead of audio frames.
				if mediaUpdates != nil {
					select {
					case st, ok := <-mediaUpdates:
						if !ok {
							mediaUpdates = nil
							continue
						}
						if err := writeMedia(st); err != nil {
							if streamCtx.Err() == nil {
								reportErr(err)
							}
							return
						}
						continue
					default:
					}
				}

				if spkQueue == nil && mediaUpdates == nil {
					return
				}

				select {
				case <-streamCtx.Done():
					return
				case st, ok := <-mediaUpdates:
					if !ok {
						mediaUpdates = nil
						continue
					}
					if err := writeMedia(st); err != nil {
						if streamCtx.Err() == nil {
							reportErr(err)
						}
						return
					}
				case pkt, ok := <-spkQueue:
					if !ok {
						spkQueue = nil
						if flags&FlagMic == 0 {
							cancel()
							return
						}
						continue
					}
					_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
					_, err := conn.Write((*pkt.raw)[:pkt.size])
					speakerFramePool.Put(pkt.raw)
					if err != nil {
						if streamCtx.Err() == nil {
							reportErr(err)
						}
						return
					}
				}
			}
		}()
	}

	var micQueue chan []byte
	micAlign := int(micChannels) * int(bits/8)
	if micAlign <= 0 {
		micAlign = 2
	}
	if flags&FlagMic != 0 && micWriter != nil {
		micQueue = make(chan []byte, maxQueueDepth)
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-streamCtx.Done():
					return
				case frame, ok := <-micQueue:
					if !ok {
						cancel()
						return
					}
					if _, err := micWriter.Write(frame); err != nil {
						if streamCtx.Err() == nil {
							reportErr(err)
						}
						return
					}
				}
			}
		}()
	}

	var mediaCmdCh chan MediaCommand
	if media != nil {
		mediaCmdCh = make(chan MediaCommand, 16)
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-streamCtx.Done():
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

	// Single incoming TCP reader parses Protocol v4 frames (mic audio and media control commands)
	// and detects remote socket closure in every audio direction.
	wg.Add(1)
	go func() {
		defer wg.Done()
		if micQueue != nil {
			defer close(micQueue)
		}
		if mediaCmdCh != nil {
			defer close(mediaCmdCh)
		}
		var carry []byte
		readBuf := make([]byte, MaxFramePayload)
		for {
			if streamCtx.Err() != nil {
				return
			}
			frameType, payloadLen, err := ReadFrameHeader(conn)
			if err != nil {
				if !errors.Is(err, io.EOF) && streamCtx.Err() == nil {
					reportErr(err)
				} else {
					cancel()
				}
				return
			}
			payload := readBuf[:payloadLen]
			if payloadLen > 0 {
				if _, err := io.ReadFull(conn, payload); err != nil {
					if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) && streamCtx.Err() == nil {
						reportErr(err)
					} else {
						cancel()
					}
					return
				}
			}

			switch frameType {
			case FrameAudioMic:
				if micQueue == nil || payloadLen == 0 {
					continue
				}
				total := len(carry) + payloadLen
				usable := total - (total % micAlign)
				if usable > 0 {
					frame := make([]byte, usable)
					copied := copy(frame, carry)
					needFromBuf := usable - copied
					copy(frame[copied:], payload[:needFromBuf])
					carry = append(carry[:0], payload[needFromBuf:payloadLen]...)
					enqueueDropOldest(micQueue, frame)
				} else {
					carry = append(carry, payload...)
				}

			case FrameMediaCmd:
				if mediaCmdCh == nil {
					continue
				}
				cmd, err := DecodeMediaCommand(payload)
				if err != nil {
					continue
				}
				select {
				case mediaCmdCh <- cmd:
				default:
				}
			}
		}
	}()

	wg.Wait()
	if ctx.Err() != nil {
		return nil
	}
	select {
	case err := <-errCh:
		return err
	default:
		return nil
	}
}

func resolveUSBDevice(ctx context.Context, requestedSerial string) (USBDevice, error) {
	devices, err := ListUSBDevices(ctx)
	if err != nil {
		return USBDevice{}, err
	}
	if requestedSerial != "" {
		for _, d := range devices {
			if d.Serial == requestedSerial {
				if d.State != "device" {
					return USBDevice{}, fmt.Errorf("USB device %s is %s (unlock phone and allow USB debugging)", d.Serial, d.State)
				}
				return d, nil
			}
		}
		return USBDevice{}, fmt.Errorf("USB device %s not found", requestedSerial)
	}
	for _, d := range devices {
		if d.State == "device" {
			return d, nil
		}
	}
	for _, d := range devices {
		return USBDevice{}, fmt.Errorf("USB device %s is %s (allow USB debugging on phone)", d.Serial, d.State)
	}
	return USBDevice{}, errors.New("no Android USB device found (connect cable and enable USB debugging)")
}

func connectUSBWithHandshake(ctx context.Context, serial string, port int, hc HandshakeConfig, onPending func()) (net.Conn, error) {
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	if err := ADBForward(ctx, serial, port, port); err != nil {
		return nil, err
	}

	dialer := net.Dialer{Timeout: 1500 * time.Millisecond}
	tryConnect := func() (net.Conn, error) {
		c, err := dialer.DialContext(ctx, "tcp", addr)
		if err != nil {
			return nil, err
		}
		if hsErr := PerformHandshake(ctx, c, hc, onPending); hsErr != nil {
			_ = c.Close()
			return nil, hsErr
		}
		return c, nil
	}

	conn, err := tryConnect()
	if err == nil {
		return conn, nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	// adb forward accepts localhost TCP even if Auspix isn't listening on the phone yet,
	// resulting in EOF / connection reset during handshake. Auto-launch the app and retry.
	if launchErr := ADBLaunchApp(ctx, serial); launchErr == nil {
		for i := 0; i < 8; i++ {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(500 * time.Millisecond):
			}
			c, retryErr := tryConnect()
			if retryErr == nil {
				return c, nil
			}
			err = retryErr
		}
	}

	return nil, fmt.Errorf("could not reach Auspix on Android (%v) — open Auspix on the phone and tap Start", err)
}

// RunDaemon authenticates with Android first, then starts PipeWire audio capture/playback until stopped.
func RunDaemon(paths Paths, mode, wifiTarget, serial, direction, rawPin string, port int) int {
	if port <= 0 || port > 65535 {
		port = DefaultPort
	}
	normDir, flags, dirErr := ParseDirection(direction)
	if dirErr != nil {
		writeErrorState(paths, mode, firstNonEmpty(wifiTarget, serial), DirectionSpeaker, dirErr)
		return 1
	}
	speakerOn := flags&FlagSpeaker != 0
	micOn := flags&FlagMic != 0

	cfg := EnsureClientIdentity(paths)
	pin, pinErr := NormalizePin(rawPin)
	if pinErr != nil {
		writeErrorState(paths, mode, firstNonEmpty(wifiTarget, serial), normDir, pinErr)
		return 1
	}

	ctx, stopSignals := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stopSignals()

	pid := os.Getpid()
	_ = WritePID(paths, pid)
	defer RemovePID(paths)

	st := State{
		Status:     StatusConnecting,
		Mode:       mode,
		Direction:  normDir,
		Target:     wifiTarget,
		SampleRate: SampleRate,
		Channels:   Channels,
		PID:        pid,
	}
	if mode == "usb" {
		st.Target = serial
	}
	_ = WriteState(paths, st)

	var (
		conn       net.Conn
		usbSerial  string
		wifiHost   string
		deviceName string
		targetStr  string
		err        error
	)

	defer func() {
		if usbSerial != "" {
			_ = ADBRemoveForward(context.Background(), usbSerial, port)
		}
	}()

	wireFlags := flags | FlagControl
	hc := HandshakeConfig{
		SampleRate:      SampleRate,
		SpeakerChannels: Channels,
		BitsPerSample:   BitsPerSample,
		Flags:           wireFlags,
		MicChannels:     MicChannels,
		ClientID:        cfg.ClientID,
		ClientName:      cfg.ClientName,
		Pin:             pin,
	}
	onPending := func() {
		st.Status = StatusAwaitingApproval
		_ = WriteState(paths, st)
	}

	switch mode {
	case "usb":
		var dev USBDevice
		dev, err = resolveUSBDevice(ctx, serial)
		if err != nil {
			writeErrorState(paths, mode, serial, normDir, err)
			return 1
		}
		usbSerial = dev.Serial
		deviceName = dev.DisplayName()
		targetStr = dev.Serial
		st.Target = targetStr
		st.DeviceName = deviceName
		_ = WriteState(paths, st)

		conn, err = connectUSBWithHandshake(ctx, usbSerial, port, hc, onPending)
		if err != nil {
			if ctx.Err() != nil {
				writeDisconnectedState(paths)
				return 0
			}
			writeErrorState(paths, mode, targetStr, normDir, err)
			return 1
		}
	case "wifi":
		wifiHost, port, err = ValidateWifiTarget(wifiTarget, port)
		if err != nil {
			writeErrorState(paths, mode, wifiTarget, normDir, err)
			return 1
		}
		if pin == "" {
			pin = cfg.SavedPins[wifiHost]
		}
		hc.Pin = pin
		targetStr = net.JoinHostPort(wifiHost, strconv.Itoa(port))
		deviceName = wifiHost
		st.Target = targetStr
		st.DeviceName = deviceName
		_ = WriteState(paths, st)

		dialer := net.Dialer{Timeout: 4 * time.Second}
		conn, err = dialer.DialContext(ctx, "tcp", targetStr)
		if err != nil {
			writeErrorState(paths, mode, targetStr, normDir, fmt.Errorf("connect to %s: %w (ensure Auspix is started on the phone)", targetStr, err))
			return 1
		}
		if hsErr := PerformHandshake(ctx, conn, hc, onPending); hsErr != nil {
			_ = conn.Close()
			if ctx.Err() != nil {
				writeDisconnectedState(paths)
				return 0
			}
			// Forget stale saved PIN if the phone rejected it after a PIN rotation.
			if wifiHost != "" && strings.Contains(hsErr.Error(), "invalid PIN") {
				latest := ReadConfig(paths)
				if _, ok := latest.SavedPins[wifiHost]; ok {
					delete(latest.SavedPins, wifiHost)
					_ = WriteConfig(paths, latest)
				}
			}
			writeErrorState(paths, mode, targetStr, normDir, hsErr)
			return 1
		}
	default:
		writeErrorState(paths, mode, wifiTarget, normDir, fmt.Errorf("unknown mode %q", mode))
		return 1
	}
	defer conn.Close()

	audio := NewAudioSession()
	if err := audio.Start(ctx, speakerOn, micOn); err != nil {
		writeErrorState(paths, mode, targetStr, normDir, err)
		return 1
	}
	defer func() {
		_ = audio.Cleanup()
	}()

	var (
		spkCmd    *exec.Cmd
		spkStdout io.ReadCloser
		micCmd    *exec.Cmd
		micStdin  io.WriteCloser
	)

	if speakerOn {
		spkCmd = audio.CaptureCmd(ctx)
		spkStdout, err = spkCmd.StdoutPipe()
		if err != nil {
			writeErrorState(paths, mode, targetStr, normDir, err)
			return 1
		}
		if err := spkCmd.Start(); err != nil {
			writeErrorState(paths, mode, targetStr, normDir, fmt.Errorf("start parec: %w", err))
			return 1
		}
	}

	if micOn {
		micCmd = audio.MicPlaybackCmd(ctx)
		micStdin, err = micCmd.StdinPipe()
		if err != nil {
			if spkStdout != nil {
				_ = spkStdout.Close()
			}
			if spkCmd != nil {
				_ = spkCmd.Wait()
			}
			writeErrorState(paths, mode, targetStr, normDir, err)
			return 1
		}
		if err := micCmd.Start(); err != nil {
			if spkStdout != nil {
				_ = spkStdout.Close()
			}
			if spkCmd != nil {
				_ = spkCmd.Wait()
			}
			writeErrorState(paths, mode, targetStr, normDir, fmt.Errorf("start pw-cat: %w", err))
			return 1
		}
		if err := audio.LinkMicFeeder(ctx); err != nil {
			_ = micStdin.Close()
			_ = micCmd.Wait()
			if spkStdout != nil {
				_ = spkStdout.Close()
			}
			if spkCmd != nil {
				_ = spkCmd.Wait()
			}
			writeErrorState(paths, mode, targetStr, normDir, err)
			return 1
		}
	}

	// Persist config for `--last`, quick toggle, and per-host PIN reuse.
	cfg = ReadConfig(paths)
	cfg.LastMode = mode
	cfg.LastDirection = normDir
	cfg.LastPort = port
	if mode == "wifi" {
		if wifiHost != "" {
			cfg.LastWifiHost = wifiHost
			if pin != "" {
				cfg.SavedPins[wifiHost] = pin
			}
		}
	} else if mode == "usb" {
		cfg.LastUSBSerial = usbSerial
	}
	_ = WriteConfig(paths, cfg)

	st.Status = StatusConnected
	st.Error = ""
	st.PrevSink = audio.PrevSink
	st.ModuleID = audio.ModuleID
	st.PrevSource = audio.PrevSource
	st.MicModuleID = audio.MicModuleID
	_ = WriteState(paths, st)

	var media MediaBridge
	if mpris, mErr := StartMPRISBridge(ctx); mErr == nil {
		media = mpris
		defer mpris.Close()
	}

	streamErr := StreamPCMStreams(ctx, conn, spkStdout, micStdin, SampleRate, Channels, BitsPerSample, wireFlags, MicChannels, media)

	if spkStdout != nil {
		_ = spkStdout.Close()
	}
	if micStdin != nil {
		_ = micStdin.Close()
	}
	_ = conn.Close()
	if spkCmd != nil {
		_ = spkCmd.Wait()
	}
	if micCmd != nil {
		_ = micCmd.Wait()
	}
	_ = audio.Cleanup()
	if usbSerial != "" {
		_ = ADBRemoveForward(context.Background(), usbSerial, port)
		usbSerial = ""
	}

	if streamErr != nil && ctx.Err() == nil {
		fmt.Fprintf(os.Stderr, "stream ended: %v\n", streamErr)
	}
	writeDisconnectedState(paths)
	return 0
}

func writeErrorState(paths Paths, mode, target, direction string, err error) {
	if direction == "" {
		direction = DirectionSpeaker
	}
	_ = WriteState(paths, State{
		Status:     StatusError,
		Mode:       mode,
		Direction:  direction,
		Target:     target,
		Error:      err.Error(),
		SampleRate: SampleRate,
		Channels:   Channels,
	})
	fmt.Fprintln(os.Stderr, err.Error())
}

func writeDisconnectedState(paths Paths) {
	_ = WriteState(paths, State{
		Status:     StatusDisconnected,
		Direction:  DirectionSpeaker,
		SampleRate: SampleRate,
		Channels:   Channels,
	})
}
