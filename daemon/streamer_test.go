package main

import (
	"bytes"
	"context"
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

func TestStreamPCMLoopback(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer ln.Close()

	// Send 3 full PCM chunks (11520 bytes).
	payload := make([]byte, pcmChunkBytes*3)
	for i := range payload {
		payload[i] = byte(i % 251)
	}

	receivedCh := make(chan []byte, 1)
	errCh := make(chan error, 1)
	go func() {
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			errCh <- acceptErr
			return
		}
		defer conn.Close()
		all, readErr := io.ReadAll(conn)
		if readErr != nil {
			errCh <- readErr
			return
		}
		receivedCh <- all
	}()

	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := StreamPCM(ctx, conn, bytes.NewReader(payload), SampleRate, Channels, BitsPerSample); err != nil {
		t.Fatalf("StreamPCM: %v", err)
	}
	_ = conn.Close()

	select {
	case acceptErr := <-errCh:
		t.Fatalf("server read error: %v", acceptErr)
	case received := <-receivedCh:
		if len(received) < HeaderSize {
			t.Fatalf("received too few bytes: %d", len(received))
		}
		hdr, err := DecodeHeader(received[:HeaderSize])
		if err != nil {
			t.Fatalf("DecodeHeader: %v", err)
		}
		if hdr.SampleRate != SampleRate || hdr.Channels != Channels || hdr.BitsPerSample != BitsPerSample {
			t.Fatalf("unexpected header: %+v", hdr)
		}
		pcm := received[HeaderSize:]
		if !bytes.Equal(pcm, payload) {
			t.Fatalf("PCM mismatch: got %d bytes, want %d bytes", len(pcm), len(payload))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for server payload")
	}
}

func TestStreamPCMCancel(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	// Drain header + some bytes on server side so initial write succeeds.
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
		done <- StreamPCM(ctx, c1, pr, SampleRate, Channels, BitsPerSample)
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
		t.Fatal("StreamPCM did not stop after cancellation")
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

func TestAudioSessionStartAndIdempotentCleanup(t *testing.T) {
	runner := &fakeCmd{
		out: map[string]string{
			"pactl list short modules":                                                                               "12\tmodule-null-sink\tsink_name=auspix\n",
			"pactl get-default-sink":                                                                                 "bluez_output.84_AC_60_93_2D_7C.1\n",
			"pactl load-module module-null-sink sink_name=auspix sink_properties=device.description=Auspix_Speaker rate=48000 channels=2 format=s16le": "99\n",
			"pactl list short sink-inputs":                                                                           "101\t57\tPipeWire\tfloat32le\n",
			"pactl list short sinks":                                                                                 "57\tbluez_output.84_AC_60_93_2D_7C.1\tPipeWire\n88\tauspix\tPipeWire\n",
		},
	}

	session := NewAudioSessionWithRunner(runner)
	if err := session.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if session.PrevSink != "bluez_output.84_AC_60_93_2D_7C.1" || session.ModuleID != "99" {
		t.Fatalf("unexpected session fields: PrevSink=%q ModuleID=%q", session.PrevSink, session.ModuleID)
	}

	// Make sink-inputs reflect input 101 now on auspix sink 88 before Cleanup.
	runner.out["pactl list short sink-inputs"] = "101\t88\tPipeWire\tfloat32le\n"
	runner.out["pactl list short modules"] = "99\tmodule-null-sink\tsink_name=auspix\n"

	if err := session.Cleanup(); err != nil {
		t.Fatalf("Cleanup failed: %v", err)
	}
	// Second cleanup must be a no-op.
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
		"pactl set-default-sink auspix",
		"pactl move-sink-input 101 auspix",
		"pactl set-default-sink bluez_output.84_AC_60_93_2D_7C.1",
		"pactl move-sink-input 101 bluez_output.84_AC_60_93_2D_7C.1",
		"pactl unload-module 99",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected command %q in:\n%s", want, joined)
		}
	}
}

func TestAudioSessionCleanupDoesNotTouchUnrelatedDefaultSink(t *testing.T) {
	runner := &fakeCmd{
		out: map[string]string{
			"pactl list short sinks":   "57\talsa_output.pci\tPipeWire\n90\tbluez_output\tPipeWire\n",
			"pactl list short modules": "1\tlibpipewire-module-rt\t{}\n",
		},
	}
	session := NewAudioSessionWithRunner(runner)
	if err := session.Cleanup(); err != nil {
		t.Fatalf("Cleanup failed: %v", err)
	}
	joined := strings.Join(runner.calls, "\n")
	if strings.Contains(joined, "set-default-sink") {
		t.Fatalf("Cleanup should not call set-default-sink when no auspix sink exists:\n%s", joined)
	}
}
