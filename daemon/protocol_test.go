package main

import (
	"bytes"
	"testing"
)

func TestParseDirection(t *testing.T) {
	cases := []struct {
		in    string
		dir   string
		flags uint8
	}{
		{"", DirectionSpeaker, FlagSpeaker},
		{"speaker", DirectionSpeaker, FlagSpeaker},
		{"MIC", DirectionMic, FlagMic},
		{"both", DirectionBoth, FlagSpeaker | FlagMic},
	}

	for _, tc := range cases {
		dir, flags, err := ParseDirection(tc.in)
		if err != nil || dir != tc.dir || flags != tc.flags {
			t.Fatalf("ParseDirection(%q) = (%q, 0x%02x, %v), want (%q, 0x%02x, nil)", tc.in, dir, flags, err, tc.dir, tc.flags)
		}
	}

	if _, _, err := ParseDirection("invalid"); err == nil {
		t.Fatal("expected error for invalid direction, got nil")
	}
}

func TestNormalizePin(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{"482913", "482913"},
		{"482 913", "482913"},
		{"482-913", "482913"},
	} {
		got, err := NormalizePin(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("NormalizePin(%q) = (%q, %v), want (%q, nil)", tc.in, got, err, tc.want)
		}
	}

	for _, bad := range []string{"12345", "1234567", "12a456", "abcdef"} {
		if _, err := NormalizePin(bad); err == nil {
			t.Fatalf("expected error for %q, got nil", bad)
		}
	}
}

func TestEncodeDecodeHandshakeRoundTrip(t *testing.T) {
	pkt := EncodeHandshake(48000, 2, 16, FlagSpeaker|FlagMic|FlagControl, 1, "client-123", "Omarchy Laptop")
	got, err := DecodeHandshake(bytes.NewReader(pkt))
	if err != nil {
		t.Fatalf("DecodeHandshake failed: %v", err)
	}
	if string(got.Magic[:]) != Magic || got.Version != ProtocolVersion {
		t.Fatalf("unexpected header magic/version: %+v", got)
	}
	if got.SampleRate != 48000 || got.SpeakerChannels != 2 || got.BitsPerSample != 16 {
		t.Fatalf("unexpected audio fields: %+v", got)
	}
	if got.Flags != (FlagSpeaker|FlagMic|FlagControl) || got.MicChannels != 1 {
		t.Fatalf("unexpected flags/mic: %+v", got)
	}
	if got.ClientID != "client-123" || got.ClientName != "Omarchy Laptop" {
		t.Fatalf("unexpected identity: id=%q name=%q", got.ClientID, got.ClientName)
	}
}

func TestEncodeHandshakeClampsIdentity(t *testing.T) {
	longID := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	pkt := EncodeHandshake(48000, 2, 16, FlagSpeaker, 1, longID, longID)
	got, err := DecodeHandshake(bytes.NewReader(pkt))
	if err != nil {
		t.Fatalf("DecodeHandshake failed: %v", err)
	}
	if len(got.ClientID) != MaxIdentityLen || len(got.ClientName) != MaxIdentityLen {
		t.Fatalf("expected clamped lengths %d, got id=%d name=%d", MaxIdentityLen, len(got.ClientID), len(got.ClientName))
	}
}

func TestDecodeHandshakeRejectsInvalidInputs(t *testing.T) {
	valid := EncodeHandshake(48000, 2, 16, FlagSpeaker|FlagMic, 1, "cid", "cname")

	cases := []struct {
		name string
		data []byte
	}{
		{"too short", valid[:12]},
		{"bad magic", func() []byte {
			b := append([]byte(nil), valid...)
			copy(b[:4], "NOPE")
			return b
		}()},
		{"bad version", func() []byte {
			b := append([]byte(nil), valid...)
			b[5] = 2
			return b
		}()},
		{"zero flags", func() []byte {
			b := append([]byte(nil), valid...)
			b[12] = 0
			return b
		}()},
		{"too long client id", func() []byte {
			b := append([]byte(nil), valid...)
			b[14] = 99
			return b
		}()},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := DecodeHandshake(bytes.NewReader(tc.data)); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestComputeAuthMACDeterministicAndBound(t *testing.T) {
	nonce := []byte("0123456789abcdef")
	m1 := ComputeAuthMAC("482913", nonce, "pc-1", FlagSpeaker)
	m2 := ComputeAuthMAC("482913", nonce, "pc-1", FlagSpeaker)
	if m1 != m2 {
		t.Fatal("ComputeAuthMAC not deterministic")
	}
	if m1 == ComputeAuthMAC("000000", nonce, "pc-1", FlagSpeaker) {
		t.Fatal("expected different PIN to yield different MAC")
	}
	if m1 == ComputeAuthMAC("482913", nonce, "pc-1", FlagMic) {
		t.Fatal("expected different flags to yield different MAC")
	}
}

func TestAckError(t *testing.T) {
	if err := AckError(AckOK); err != nil {
		t.Fatalf("AckOK returned error: %v", err)
	}
	for _, code := range []byte{AckMicPermissionDenied, AckAudioInitFailed, AckInvalidPin, AckRejected, AckApprovalTimeout, 0x7f} {
		if err := AckError(code); err == nil {
			t.Fatalf("expected error for ack 0x%02x", code)
		}
	}
}

func TestFrameAndMediaEncodeDecodeRoundTrip(t *testing.T) {
	wantState := MediaState{
		Flags:         MediaFlagHasPlayer | MediaFlagCanPlay | MediaFlagCanPause | MediaFlagCanSeek | MediaFlagCanNext,
		PlaybackState: PlaybackPlaying,
		PositionUs:    12_345_678,
		DurationUs:    240_000_000,
		RateMilli:     1250,
		Title:         "Track Title 🎵",
		Artist:        "Artist A, Artist B",
		PlayerName:    "Zen Browser",
	}
	encoded := EncodeMediaState(wantState)
	var wire bytes.Buffer
	if err := WriteFrame(&wire, FrameMediaState, encoded); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
	ft, n, err := ReadFrameHeader(&wire)
	if err != nil {
		t.Fatalf("ReadFrameHeader: %v", err)
	}
	if ft != FrameMediaState || n != len(encoded) {
		t.Fatalf("unexpected header: type=0x%02x len=%d", ft, n)
	}
	buf := make([]byte, n)
	if _, err := wire.Read(buf); err != nil {
		t.Fatalf("read payload: %v", err)
	}
	gotState, err := DecodeMediaState(buf)
	if err != nil {
		t.Fatalf("DecodeMediaState: %v", err)
	}
	if gotState != wantState {
		t.Fatalf("MediaState mismatch:\ngot  %+v\nwant %+v", gotState, wantState)
	}

	wantCmd := MediaCommand{Cmd: MediaCmdSeekRelative, Arg: -10_000_000}
	cmdBytes := EncodeMediaCommand(wantCmd)
	gotCmd, err := DecodeMediaCommand(cmdBytes[:])
	if err != nil {
		t.Fatalf("DecodeMediaCommand: %v", err)
	}
	if gotCmd != wantCmd {
		t.Fatalf("MediaCommand mismatch: got %+v, want %+v", gotCmd, wantCmd)
	}
}
