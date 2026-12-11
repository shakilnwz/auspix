package main

import "testing"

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

func TestEncodeDecodeHeaderRoundTrip(t *testing.T) {
	hdr := EncodeHeader(48000, 2, 16, FlagSpeaker|FlagMic, 1)
	if len(hdr) != HeaderSize {
		t.Fatalf("expected header size %d, got %d", HeaderSize, len(hdr))
	}

	got, err := DecodeHeader(hdr[:])
	if err != nil {
		t.Fatalf("DecodeHeader failed: %v", err)
	}
	if string(got.Magic[:]) != Magic {
		t.Fatalf("magic = %q, want %q", got.Magic, Magic)
	}
	if got.Version != ProtocolVersion {
		t.Fatalf("version = %d, want %d", got.Version, ProtocolVersion)
	}
	if got.SampleRate != 48000 {
		t.Fatalf("sampleRate = %d, want 48000", got.SampleRate)
	}
	if got.SpeakerChannels != 2 {
		t.Fatalf("speakerChannels = %d, want 2", got.SpeakerChannels)
	}
	if got.BitsPerSample != 16 {
		t.Fatalf("bits = %d, want 16", got.BitsPerSample)
	}
	if got.Flags != (FlagSpeaker | FlagMic) {
		t.Fatalf("flags = 0x%02x, want 0x%02x", got.Flags, FlagSpeaker|FlagMic)
	}
	if got.MicChannels != 1 {
		t.Fatalf("micChannels = %d, want 1", got.MicChannels)
	}
}

func TestDecodeHeaderRejectsInvalidInputs(t *testing.T) {
	valid := EncodeHeader(48000, 2, 16, FlagSpeaker|FlagMic, 1)

	cases := []struct {
		name string
		data []byte
	}{
		{"too short", valid[:12]},
		{"bad magic", func() []byte {
			b := valid
			copy(b[:4], "NOPE")
			return b[:]
		}()},
		{"bad version", func() []byte {
			b := valid
			b[5] = 9
			return b[:]
		}()},
		{"zero sample rate", func() []byte {
			b := valid
			b[6], b[7], b[8], b[9] = 0, 0, 0, 0
			return b[:]
		}()},
		{"zero flags", func() []byte {
			b := valid
			b[12] = 0
			return b[:]
		}()},
		{"unknown flags", func() []byte {
			b := valid
			b[12] = 0x80
			return b[:]
		}()},
		{"zero speaker channels when speaker flagged", func() []byte {
			b := valid
			b[10] = 0
			return b[:]
		}()},
		{"zero mic channels when mic flagged", func() []byte {
			b := valid
			b[13] = 0
			return b[:]
		}()},
		{"bad bit depth", func() []byte {
			b := valid
			b[11] = 24
			return b[:]
		}()},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := DecodeHeader(tc.data); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestAckError(t *testing.T) {
	if err := AckError(AckOK); err != nil {
		t.Fatalf("AckOK returned error: %v", err)
	}
	if err := AckError(AckMicPermissionDenied); err == nil {
		t.Fatal("expected error for AckMicPermissionDenied")
	}
	if err := AckError(AckAudioInitFailed); err == nil {
		t.Fatal("expected error for AckAudioInitFailed")
	}
	if err := AckError(0x7f); err == nil {
		t.Fatal("expected error for unknown ack byte")
	}
}
