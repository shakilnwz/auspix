package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	// 20ms of 48kHz 16-bit stereo PCM = 48000 * 2ch * 2bytes * 0.02s = 3840 bytes.
	pcmChunkBytes = 3840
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

// StreamPCM writes the 12-byte Auspix header and streams PCM chunks over conn, dropping oldest
// queued frames if the network stalls so audio latency stays bounded.
func StreamPCM(ctx context.Context, conn net.Conn, audioReader io.Reader, sampleRate uint32, channels, bits uint8) error {
	if tcpConn, ok := conn.(*net.TCPConn); ok {
		_ = tcpConn.SetNoDelay(true)
	}

	hdr := EncodeHeader(sampleRate, channels, bits)
	_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
	if _, err := conn.Write(hdr[:]); err != nil {
		return fmt.Errorf("write header: %w", err)
	}
	_ = conn.SetWriteDeadline(time.Time{})

	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Closing conn unblocks any pending write if ctx cancels.
	go func() {
		<-streamCtx.Done()
		_ = conn.Close()
	}()

	queue := make(chan []byte, maxQueueDepth)
	writeErrCh := make(chan error, 1)

	go func() {
		for {
			select {
			case <-streamCtx.Done():
				writeErrCh <- nil
				return
			case frame, ok := <-queue:
				if !ok {
					writeErrCh <- nil
					return
				}
				_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
				_, err := conn.Write(frame)
				if err != nil {
					cancel()
					writeErrCh <- err
					return
				}
			}
		}
	}()

	var readErr error
	for {
		if streamCtx.Err() != nil {
			break
		}
		buf := make([]byte, pcmChunkBytes)
		n, err := io.ReadFull(audioReader, buf)
		if n > 0 {
			// Align to 4-byte frame boundary (stereo 16-bit) on short trailing reads.
			frameAlign := int(channels) * int(bits/8)
			if frameAlign > 0 {
				n -= n % frameAlign
			}
			if n > 0 {
				chunk := buf[:n]
				select {
				case queue <- chunk:
				default:
					// Drop oldest frame so latency never accumulates.
					select {
					case <-queue:
					default:
					}
					select {
					case queue <- chunk:
					default:
					}
				}
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
				readErr = err
			}
			break
		}
	}

	close(queue)
	writeErr := <-writeErrCh
	if ctx.Err() != nil {
		return nil
	}
	if writeErr != nil {
		return writeErr
	}
	return readErr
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

// RunDaemon executes the foreground audio-capture and TCP-streaming loop until cancelled or disconnected.
func RunDaemon(paths Paths, mode, wifiTarget, serial string, port int) int {
	if port <= 0 || port > 65535 {
		port = DefaultPort
	}

	ctx, stopSignals := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stopSignals()

	pid := os.Getpid()
	_ = WritePID(paths, pid)
	defer RemovePID(paths)

	st := State{
		Status:     StatusConnecting,
		Mode:       mode,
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
			writeErrorState(paths, mode, serial, err)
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
			writeErrorState(paths, mode, targetStr, err)
			return 1
		}
	case "wifi":
		var host string
		host, port, err = ValidateWifiTarget(wifiTarget, port)
		if err != nil {
			writeErrorState(paths, mode, wifiTarget, err)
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
			writeErrorState(paths, mode, targetStr, fmt.Errorf("connect to %s: %w (ensure Auspix is started on the phone)", targetStr, err))
			return 1
		}
	default:
		writeErrorState(paths, mode, wifiTarget, fmt.Errorf("unknown mode %q", mode))
		return 1
	}
	defer conn.Close()

	audio := NewAudioSession()
	if err := audio.Start(ctx); err != nil {
		writeErrorState(paths, mode, targetStr, err)
		return 1
	}
	defer func() {
		_ = audio.Cleanup()
	}()

	// Persist config for `--last` / quick toggle.
	cfg := ReadConfig(paths)
	cfg.LastMode = mode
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
	_ = WriteState(paths, st)

	cmd := audio.CaptureCmd(ctx)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		writeDisconnectedState(paths)
		return 1
	}
	if err := cmd.Start(); err != nil {
		writeErrorState(paths, mode, targetStr, fmt.Errorf("start parec: %w", err))
		return 1
	}

	streamErr := StreamPCM(ctx, conn, stdout, SampleRate, Channels, BitsPerSample)
	_ = stdout.Close()
	_ = conn.Close()
	_ = cmd.Wait()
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

func writeErrorState(paths Paths, mode, target string, err error) {
	_ = WriteState(paths, State{
		Status:     StatusError,
		Mode:       mode,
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
		SampleRate: SampleRate,
		Channels:   Channels,
	})
}
