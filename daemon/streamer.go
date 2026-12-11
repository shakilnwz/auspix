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
	// 20ms of 48kHz 16-bit stereo PCM = 48000 * 2ch * 2bytes * 0.02s = 3840 bytes.
	pcmChunkBytes = 3840
	// 20ms of 48kHz 16-bit mono mic PCM = 48000 * 1ch * 2bytes * 0.02s = 1920 bytes.
	micChunkBytes = 1920
	maxQueueDepth = 6
)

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

// StreamAudio performs the Auspix v2 handshake and streams speaker and/or microphone PCM over conn.
func StreamAudio(
	ctx context.Context,
	conn net.Conn,
	speakerReader io.Reader,
	micWriter io.Writer,
	sampleRate uint32,
	speakerChannels, bits, flags, micChannels uint8,
) error {
	if tcpConn, ok := conn.(*net.TCPConn); ok {
		_ = tcpConn.SetNoDelay(true)
	}

	hdr := EncodeHeader(sampleRate, speakerChannels, bits, flags, micChannels)
	_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
	if _, err := conn.Write(hdr[:]); err != nil {
		return fmt.Errorf("write header: %w", err)
	}
	_ = conn.SetWriteDeadline(time.Time{})

	var ackBuf [1]byte
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.ReadFull(conn, ackBuf[:]); err != nil {
		return fmt.Errorf("read handshake ack: %w", err)
	}
	_ = conn.SetReadDeadline(time.Time{})
	if err := AckError(ackBuf[0]); err != nil {
		return err
	}

	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()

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

	if flags&FlagSpeaker != 0 && speakerReader != nil {
		spkQueue := make(chan []byte, maxQueueDepth)
		frameAlign := int(speakerChannels) * int(bits/8)

		// Speaker reader -> bounded drop-oldest queue.
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer close(spkQueue)
			for {
				if streamCtx.Err() != nil {
					return
				}
				buf := make([]byte, pcmChunkBytes)
				n, err := io.ReadFull(speakerReader, buf)
				if n > 0 {
					if frameAlign > 0 {
						n -= n % frameAlign
					}
					if n > 0 {
						enqueueDropOldest(spkQueue, buf[:n])
					}
				}
				if err != nil {
					if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) && streamCtx.Err() == nil {
						reportErr(err)
					}
					return
				}
			}
		}()

		// Speaker queue -> TCP socket.
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-streamCtx.Done():
					return
				case frame, ok := <-spkQueue:
					if !ok {
						if flags&FlagMic == 0 {
							cancel()
						}
						return
					}
					_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
					if _, err := conn.Write(frame); err != nil {
						if streamCtx.Err() == nil {
							reportErr(err)
						}
						return
					}
				}
			}
		}()
	}

	if flags&FlagMic != 0 && micWriter != nil {
		micQueue := make(chan []byte, maxQueueDepth)
		micAlign := int(micChannels) * int(bits/8)
		if micAlign <= 0 {
			micAlign = 2
		}

		// TCP socket -> bounded drop-oldest queue (preserving sample alignment across partial reads).
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer close(micQueue)
			var carry []byte
			buf := make([]byte, micChunkBytes)
			for {
				if streamCtx.Err() != nil {
					return
				}
				n, err := conn.Read(buf)
				if n > 0 {
					total := len(carry) + n
					usable := total - (total % micAlign)
					if usable > 0 {
						frame := make([]byte, usable)
						copied := copy(frame, carry)
						needFromBuf := usable - copied
						copy(frame[copied:], buf[:needFromBuf])
						carry = append(carry[:0], buf[needFromBuf:n]...)
						enqueueDropOldest(micQueue, frame)
					} else {
						carry = append(carry, buf[:n]...)
					}
				}
				if err != nil {
					if !errors.Is(err, io.EOF) && streamCtx.Err() == nil {
						reportErr(err)
					}
					return
				}
			}
		}()

		// Mic queue -> PipeWire playback writer.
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
	} else {
		// In speaker-only mode, watch for remote socket closure even if parec is silent.
		wg.Add(1)
		go func() {
			defer wg.Done()
			var drain [64]byte
			for {
				if _, err := conn.Read(drain[:]); err != nil {
					if !errors.Is(err, io.EOF) && streamCtx.Err() == nil {
						reportErr(err)
					} else {
						cancel()
					}
					return
				}
			}
		}()
	}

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

func dialUSBWithAutoLaunch(ctx context.Context, serial string, port int) (net.Conn, error) {
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	if err := ADBForward(ctx, serial, port, port); err != nil {
		return nil, err
	}

	dialer := net.Dialer{Timeout: 1500 * time.Millisecond}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err == nil {
		return conn, nil
	}

	// App may not be running or listening yet; try launching it once and wait briefly.
	if launchErr := ADBLaunchApp(ctx, serial); launchErr == nil {
		for i := 0; i < 6; i++ {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(500 * time.Millisecond):
			}
			c, retryErr := dialer.DialContext(ctx, "tcp", addr)
			if retryErr == nil {
				return c, nil
			}
			err = retryErr
		}
	}

	return nil, fmt.Errorf("could not reach Auspix on Android (%v) — open Auspix on the phone and tap Start", err)
}

// RunDaemon executes the foreground audio-capture/playback and TCP-streaming loop until cancelled or disconnected.
func RunDaemon(paths Paths, mode, wifiTarget, serial, direction string, port int) int {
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
		deviceName string
		targetStr  string
		err        error
	)

	defer func() {
		if usbSerial != "" {
			_ = ADBRemoveForward(context.Background(), usbSerial, port)
		}
	}()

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

		conn, err = dialUSBWithAutoLaunch(ctx, usbSerial, port)
		if err != nil {
			writeErrorState(paths, mode, targetStr, normDir, err)
			return 1
		}
	case "wifi":
		var host string
		host, port, err = ValidateWifiTarget(wifiTarget, port)
		if err != nil {
			writeErrorState(paths, mode, wifiTarget, normDir, err)
			return 1
		}
		targetStr = net.JoinHostPort(host, strconv.Itoa(port))
		deviceName = host
		st.Target = targetStr
		st.DeviceName = deviceName
		_ = WriteState(paths, st)

		dialer := net.Dialer{Timeout: 4 * time.Second}
		conn, err = dialer.DialContext(ctx, "tcp", targetStr)
		if err != nil {
			writeErrorState(paths, mode, targetStr, normDir, fmt.Errorf("connect to %s: %w (ensure Auspix is started on the phone)", targetStr, err))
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

	// Persist config for `--last` / quick toggle.
	cfg := ReadConfig(paths)
	cfg.LastMode = mode
	cfg.LastDirection = normDir
	cfg.LastPort = port
	if mode == "wifi" {
		hostOnly, _, _ := net.SplitHostPort(targetStr)
		if hostOnly != "" {
			cfg.LastWifiHost = hostOnly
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

	streamErr := StreamAudio(ctx, conn, spkStdout, micStdin, SampleRate, Channels, BitsPerSample, flags, MicChannels)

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

	// Handshake failures (like missing Android mic permission) happen before streaming starts;
	// surface them as StatusError so the user sees why the connection closed.
	if streamErr != nil && ctx.Err() == nil {
		fmt.Fprintf(os.Stderr, "stream ended: %v\n", streamErr)
		if strings.Contains(streamErr.Error(), "handshake") || strings.Contains(streamErr.Error(), "microphone permission") || strings.Contains(streamErr.Error(), "initialize audio") {
			writeErrorState(paths, mode, targetStr, normDir, streamErr)
			return 1
		}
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
