package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func TestValidateWifiTarget(t *testing.T) {
	h, p, err := ValidateWifiTarget("192.168.0.105", 48210)
	if err != nil || h != "192.168.0.105" || p != 48210 {
		t.Fatalf("got (%q, %d, %v)", h, p, err)
	}

	h, p, err = ValidateWifiTarget("192.168.0.105:50000", 48210)
	if err != nil || h != "192.168.0.105" || p != 50000 {
		t.Fatalf("got (%q, %d, %v)", h, p, err)
	}

	for _, bad := range []string{"", "192.168.0.105:99999", "192.168.0.105:0", "bad host", "192.168.0.1;rm"} {
		if _, _, err := ValidateWifiTarget(bad, 48210); err == nil {
			t.Fatalf("expected error for %q, got nil", bad)
		}
	}
}

func TestPerformHandshakeAuthFlows(t *testing.T) {
	const testPin = "482913"
	nonce := []byte("0123456789abcdef")

	t.Run("valid PIN with approval pending then OK", func(t *testing.T) {
		c1, c2 := net.Pipe()
		defer c1.Close()
		defer c2.Close()

		go func() {
			hdr, err := DecodeHandshake(c2)
			if err != nil {
				return
			}
			_, _ = c2.Write(append([]byte{AuthPinRequired}, nonce...))
			var macBuf [AuthMACSize]byte
			if _, err := io.ReadFull(c2, macBuf[:]); err != nil {
				return
			}
			expected := ComputeAuthMAC(testPin, nonce, hdr.ClientID, hdr.Flags)
			if !hmac.Equal(macBuf[:], expected[:]) {
				_, _ = c2.Write([]byte{AckInvalidPin})
				return
			}
			_, _ = c2.Write([]byte{AckApprovalPending})
			time.Sleep(20 * time.Millisecond)
			_, _ = c2.Write([]byte{AckOK})
		}()

		pendingCalled := false
		hc := HandshakeConfig{
			SampleRate:      SampleRate,
			SpeakerChannels: Channels,
			BitsPerSample:   BitsPerSample,
			Flags:           FlagSpeaker | FlagMic,
			MicChannels:     MicChannels,
			ClientID:        "pc-1",
			ClientName:      "Omarchy",
			Pin:             testPin,
		}
		if err := PerformHandshake(context.Background(), c1, hc, func() { pendingCalled = true }); err != nil {
			t.Fatalf("PerformHandshake failed: %v", err)
		}
		if !pendingCalled {
			t.Fatal("expected onPending callback to run")
		}
	})

	t.Run("invalid PIN rejected", func(t *testing.T) {
		c1, c2 := net.Pipe()
		defer c1.Close()
		defer c2.Close()

		go func() {
			hdr, err := DecodeHandshake(c2)
			if err != nil {
				return
			}
			_, _ = c2.Write(append([]byte{AuthPinRequired}, nonce...))
			var macBuf [AuthMACSize]byte
			_, _ = io.ReadFull(c2, macBuf[:])
			expected := ComputeAuthMAC(testPin, nonce, hdr.ClientID, hdr.Flags)
			if !hmac.Equal(macBuf[:], expected[:]) {
				_, _ = c2.Write([]byte{AckInvalidPin})
				return
			}
			_, _ = c2.Write([]byte{AckOK})
		}()

		hc := HandshakeConfig{
			SampleRate:      SampleRate,
			SpeakerChannels: Channels,
			BitsPerSample:   BitsPerSample,
			Flags:           FlagSpeaker,
			MicChannels:     MicChannels,
			ClientID:        "pc-1",
			ClientName:      "Omarchy",
			Pin:             "000000",
		}
		err := PerformHandshake(context.Background(), c1, hc, nil)
		if err == nil || !strings.Contains(err.Error(), "invalid PIN") {
			t.Fatalf("expected invalid PIN error, got %v", err)
		}
	})

	t.Run("missing PIN on AuthPinRequired rejected client-side", func(t *testing.T) {
		c1, c2 := net.Pipe()
		defer c1.Close()
		defer c2.Close()

		go func() {
			_, _ = DecodeHandshake(c2)
			_, _ = c2.Write(append([]byte{AuthPinRequired}, nonce...))
		}()

		hc := HandshakeConfig{
			SampleRate:      SampleRate,
			SpeakerChannels: Channels,
			BitsPerSample:   BitsPerSample,
			Flags:           FlagSpeaker,
			MicChannels:     MicChannels,
			ClientID:        "pc-1",
			ClientName:      "Omarchy",
			Pin:             "",
		}
		err := PerformHandshake(context.Background(), c1, hc, nil)
		if err == nil || !strings.Contains(err.Error(), "PIN required") {
			t.Fatalf("expected PIN required error, got %v", err)
		}
	})

	t.Run("approval denied returns rejected error", func(t *testing.T) {
		c1, c2 := net.Pipe()
		defer c1.Close()
		defer c2.Close()

		go func() {
			_, _ = DecodeHandshake(c2)
			_, _ = c2.Write(append([]byte{AuthPinRequired}, nonce...))
			var macBuf [AuthMACSize]byte
			_, _ = io.ReadFull(c2, macBuf[:])
			_, _ = c2.Write([]byte{AckApprovalPending})
			_, _ = c2.Write([]byte{AckRejected})
		}()

		hc := HandshakeConfig{
			SampleRate:      SampleRate,
			SpeakerChannels: Channels,
			BitsPerSample:   BitsPerSample,
			Flags:           FlagSpeaker,
			MicChannels:     MicChannels,
			ClientID:        "pc-1",
			ClientName:      "Omarchy",
			Pin:             testPin,
		}
		err := PerformHandshake(context.Background(), c1, hc, nil)
		if err == nil || !strings.Contains(err.Error(), "denied") {
			t.Fatalf("expected denied error, got %v", err)
		}
	})

	t.Run("USB AuthNone bypasses PIN", func(t *testing.T) {
		c1, c2 := net.Pipe()
		defer c1.Close()
		defer c2.Close()

		go func() {
			_, _ = DecodeHandshake(c2)
			_, _ = c2.Write(append([]byte{AuthNone}, nonce...))
			var macBuf [AuthMACSize]byte
			_, _ = io.ReadFull(c2, macBuf[:])
			_, _ = c2.Write([]byte{AckOK})
		}()

		hc := HandshakeConfig{
			SampleRate:      SampleRate,
			SpeakerChannels: Channels,
			BitsPerSample:   BitsPerSample,
			Flags:           FlagSpeaker,
			MicChannels:     MicChannels,
			ClientID:        "pc-1",
			ClientName:      "Omarchy",
			Pin:             "",
		}
		if err := PerformHandshake(context.Background(), c1, hc, nil); err != nil {
			t.Fatalf("USB AuthNone failed: %v", err)
		}
	})
}

func TestStreamAudioBidirectionalLoopback(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer ln.Close()

	spkPayload := make([]byte, pcmChunkBytes*2)
	for i := range spkPayload {
		spkPayload[i] = byte((i + 7) % 251)
	}
	micPayload := make([]byte, micChunkBytes*2)
	for i := range micPayload {
		micPayload[i] = byte((i + 31) % 241)
	}

	const testPin = "482913"
	nonce := []byte("fedcba9876543210")

	serverHdrCh := make(chan Header, 1)
	serverSpkCh := make(chan []byte, 1)
	serverErrCh := make(chan error, 1)

	go func() {
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			serverErrCh <- acceptErr
			return
		}
		defer conn.Close()

		hdr, hErr := DecodeHandshake(conn)
		if hErr != nil {
			serverErrCh <- hErr
			return
		}
		serverHdrCh <- hdr

		if _, wErr := conn.Write(append([]byte{AuthPinRequired}, nonce...)); wErr != nil {
			serverErrCh <- wErr
			return
		}
		var macBuf [AuthMACSize]byte
		if _, rErr := io.ReadFull(conn, macBuf[:]); rErr != nil {
			serverErrCh <- rErr
			return
		}
		expected := ComputeAuthMAC(testPin, nonce, hdr.ClientID, hdr.Flags)
		if !hmac.Equal(macBuf[:], expected[:]) {
			_, _ = conn.Write([]byte{AckInvalidPin})
			return
		}
		if _, wErr := conn.Write([]byte{AckOK}); wErr != nil {
			serverErrCh <- wErr
			return
		}

		// Send mic frames in an odd-sized split first to exercise sample alignment carry,
		// interleaved with a media PlayPause command frame.
		if wErr := WriteFrame(conn, FrameAudioMic, micPayload[:3]); wErr != nil {
			serverErrCh <- wErr
			return
		}
		cmdBytes := EncodeMediaCommand(MediaCommand{Cmd: MediaCmdPlayPause, Arg: 0})
		if wErr := WriteFrame(conn, FrameMediaCmd, cmdBytes[:]); wErr != nil {
			serverErrCh <- wErr
			return
		}
		if wErr := WriteFrame(conn, FrameAudioMic, micPayload[3:]); wErr != nil {
			serverErrCh <- wErr
			return
		}

		var gotSpk []byte
		var gotMediaState bool
		for len(gotSpk) < len(spkPayload) || !gotMediaState {
			ft, n, rErr := ReadFrameHeader(conn)
			if rErr != nil {
				serverErrCh <- rErr
				return
			}
			body := make([]byte, n)
			if _, rErr := io.ReadFull(conn, body); rErr != nil {
				serverErrCh <- rErr
				return
			}
			switch ft {
			case FrameAudioSpeaker:
				gotSpk = append(gotSpk, body...)
			case FrameMediaState:
				if st, decErr := DecodeMediaState(body); decErr == nil && st.Title == "Test Song" {
					gotMediaState = true
				}
			}
		}
		serverSpkCh <- gotSpk
	}()

	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	hc := HandshakeConfig{
		SampleRate:      SampleRate,
		SpeakerChannels: Channels,
		BitsPerSample:   BitsPerSample,
		Flags:           FlagSpeaker | FlagMic | FlagControl,
		MicChannels:     MicChannels,
		ClientID:        "client-abc",
		ClientName:      "omarchy",
		Pin:             testPin,
	}
	if err := PerformHandshake(ctx, conn, hc, nil); err != nil {
		t.Fatalf("PerformHandshake: %v", err)
	}

	fakeMedia := newFakeMediaBridge(MediaState{
		Flags:         MediaFlagHasPlayer | MediaFlagCanPlay | MediaFlagCanPause | MediaFlagCanSeek,
		PlaybackState: PlaybackPlaying,
		DurationUs:    180_000_000,
		RateMilli:     1000,
		Title:         "Test Song",
		Artist:        "Test Artist",
		PlayerName:    "MockPlayer",
	})

	var micOut bytes.Buffer
	if err := StreamPCMStreams(ctx, conn, bytes.NewReader(spkPayload), &micOut, SampleRate, Channels, BitsPerSample, FlagSpeaker|FlagMic|FlagControl, MicChannels, fakeMedia); err != nil {
		t.Fatalf("StreamPCMStreams: %v", err)
	}
	_ = conn.Close()

	select {
	case sErr := <-serverErrCh:
		t.Fatalf("server error: %v", sErr)
	case hdr := <-serverHdrCh:
		if hdr.Flags != (FlagSpeaker|FlagMic|FlagControl) || hdr.MicChannels != MicChannels || hdr.ClientID != "client-abc" {
			t.Fatalf("unexpected header: %+v", hdr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for server header")
	}

	select {
	case sErr := <-serverErrCh:
		t.Fatalf("server error: %v", sErr)
	case gotSpk := <-serverSpkCh:
		if !bytes.Equal(gotSpk, spkPayload) {
			t.Fatalf("speaker PCM mismatch: got %d bytes, want %d bytes", len(gotSpk), len(spkPayload))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for server speaker PCM")
	}

	if !bytes.Equal(micOut.Bytes(), micPayload) {
		t.Fatalf("mic PCM mismatch: got %d bytes, want %d bytes", micOut.Len(), len(micPayload))
	}

	select {
	case cmd := <-fakeMedia.cmds:
		if cmd.Cmd != MediaCmdPlayPause {
			t.Fatalf("expected PlayPause command, got %+v", cmd)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for forwarded PlayPause command")
	}
}

func TestStreamPCMStreamsCancel(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	go func() {
		buf := make([]byte, 4096)
		for {
			if _, err := c2.Read(buf); err != nil {
				return
			}
		}
	}()

	pr, pw := io.Pipe()
	defer pw.Close()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- StreamPCMStreams(ctx, c1, pr, nil, SampleRate, Channels, BitsPerSample, FlagSpeaker|FlagControl, MicChannels, nil)
	}()

	time.Sleep(50 * time.Millisecond)
	cancel()
	_ = pr.Close()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("expected nil error on clean cancel, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("StreamPCMStreams did not stop after cancellation")
	}
}

type fakeCmd struct {
	calls []string
	out   map[string]string
}

func (f *fakeCmd) Run(_ context.Context, name string, args ...string) (string, error) {
	cmdLine := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, cmdLine)
	if v, ok := f.out[cmdLine]; ok {
		return v, nil
	}
	return "", nil
}

func TestAudioSessionBothAndIdempotentCleanup(t *testing.T) {
	runner := &fakeCmd{
		out: map[string]string{
			"pactl list short modules":                                                                                                                                                       "12\tmodule-null-sink\tsink_name=auspix\n13\tmodule-null-sink\tsink_name=auspix_mic\n",
			"pactl get-default-sink":                                                                                                                                                         "bluez_output.84_AC_60_93_2D_7C.1\n",
			"pactl get-default-source":                                                                                                                                                       "alsa_input.pci-0000_00_1f.3.analog-stereo\n",
			"pactl load-module module-null-sink sink_name=auspix sink_properties=device.description=Auspix_Speaker rate=48000 channels=2 format=s16le":                                           "99\n",
			"pactl load-module module-null-sink media.class=Audio/Source/Virtual sink_name=auspix_mic channel_map=mono rate=48000 format=s16le sink_properties=device.description=Auspix_Mic": "100\n",
			"pactl list short sink-inputs":                                                                                                                                                   "101\t57\tPipeWire\tfloat32le\n",
			"pactl list short source-outputs":                                                                                                                                                "201\t60\tPipeWire\ts16le\n",
			"pactl list short sinks":                                                                                                                                                         "57\tbluez_output.84_AC_60_93_2D_7C.1\tPipeWire\n88\tauspix\tPipeWire\n",
			"pactl list short sources":                                                                                                                                                       "60\talsa_input.pci-0000_00_1f.3.analog-stereo\tPipeWire\n89\tauspix_mic\tPipeWire\n",
		},
	}

	session := NewAudioSessionWithRunner(runner)
	if err := session.Start(context.Background(), true, true); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if session.PrevSink != "bluez_output.84_AC_60_93_2D_7C.1" || session.ModuleID != "99" {
		t.Fatalf("unexpected speaker session fields: PrevSink=%q ModuleID=%q", session.PrevSink, session.ModuleID)
	}
	if session.PrevSource != "alsa_input.pci-0000_00_1f.3.analog-stereo" || session.MicModuleID != "100" {
		t.Fatalf("unexpected mic session fields: PrevSource=%q MicModuleID=%q", session.PrevSource, session.MicModuleID)
	}

	runner.out["pactl list short sink-inputs"] = "101\t88\tPipeWire\tfloat32le\n"
	runner.out["pactl list short source-outputs"] = "201\t89\tPipeWire\ts16le\n"
	runner.out["pactl list short modules"] = "99\tmodule-null-sink\tsink_name=auspix\n100\tmodule-null-sink\tsink_name=auspix_mic\n"

	if err := session.Cleanup(); err != nil {
		t.Fatalf("Cleanup failed: %v", err)
	}
	callsBeforeSecond := len(runner.calls)
	if err := session.Cleanup(); err != nil {
		t.Fatalf("second Cleanup failed: %v", err)
	}
	if len(runner.calls) != callsBeforeSecond {
		t.Fatalf("expected second Cleanup to be idempotent")
	}

	joined := strings.Join(runner.calls, "\n")
	for _, want := range []string{
		"pactl unload-module 12",
		"pactl unload-module 13",
		"pactl set-default-sink auspix",
		"pactl move-sink-input 101 auspix",
		"pactl set-default-source auspix_mic",
		"pactl move-source-output 201 auspix_mic",
		"pactl set-default-sink bluez_output.84_AC_60_93_2D_7C.1",
		"pactl move-sink-input 101 bluez_output.84_AC_60_93_2D_7C.1",
		"pactl set-default-source alsa_input.pci-0000_00_1f.3.analog-stereo",
		"pactl move-source-output 201 alsa_input.pci-0000_00_1f.3.analog-stereo",
		"pactl unload-module 99",
		"pactl unload-module 100",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected command %q in:\n%s", want, joined)
		}
	}
}

func TestAudioSessionMicOnlyAndCleanupGuard(t *testing.T) {
	runner := &fakeCmd{
		out: map[string]string{
			"pactl list short modules": "1\tlibpipewire-module-rt\t{}\n",
			"pactl get-default-source": "bluez_input.84:AC:60:93:2D:7C\n",
			"pactl load-module module-null-sink media.class=Audio/Source/Virtual sink_name=auspix_mic channel_map=mono rate=48000 format=s16le sink_properties=device.description=Auspix_Mic": "111\n",
			"pactl list short sinks":   "57\talsa_output.pci\tPipeWire\n",
			"pactl list short sources": "60\tbluez_input.84:AC:60:93:2D:7C\tPipeWire\n112\tauspix_mic\tPipeWire\n",
		},
	}

	session := NewAudioSessionWithRunner(runner)
	if err := session.Start(context.Background(), false, true); err != nil {
		t.Fatalf("Start mic-only failed: %v", err)
	}
	if err := session.Cleanup(); err != nil {
		t.Fatalf("Cleanup failed: %v", err)
	}
	joined := strings.Join(runner.calls, "\n")
	if strings.Contains(joined, "set-default-sink") {
		t.Fatalf("mic-only mode must not call set-default-sink:\n%s", joined)
	}

	runner2 := &fakeCmd{
		out: map[string]string{
			"pactl list short sinks":   "57\talsa_output.pci\tPipeWire\n",
			"pactl list short sources": "60\tbluez_input\tPipeWire\n",
			"pactl list short modules": "1\tlibpipewire-module-rt\t{}\n",
		},
	}
	session2 := NewAudioSessionWithRunner(runner2)
	if err := session2.Cleanup(); err != nil {
		t.Fatalf("Cleanup failed: %v", err)
	}
	joined2 := strings.Join(runner2.calls, "\n")
	if strings.Contains(joined2, "set-default-sink") || strings.Contains(joined2, "set-default-source") {
		t.Fatalf("Cleanup should not touch unrelated default sink/source:\n%s", joined2)
	}
}
