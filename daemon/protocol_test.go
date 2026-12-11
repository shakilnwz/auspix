package main

import "testing"

func TestEncodeDecodeHeaderRoundTrip(t *testing.T) {
	hdr := EncodeHeader(48000, 2, 16)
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
	if got.Channels != 2 {
		t.Fatalf("channels = %d, want 2", got.Channels)
	}
	if got.BitsPerSample != 16 {
		t.Fatalf("bits = %d, want 16", got.BitsPerSample)
	}
}

func TestDecodeHeaderRejectsInvalidInputs(t *testing.T) {
	valid := EncodeHeader(48000, 2, 16)

	cases := []struct {
		name string
		data []byte
	}{
		{"too short", valid[:8]},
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
		{"zero channels", func() []byte {
			b := valid
			b[10] = 0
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
