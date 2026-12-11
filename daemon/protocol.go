package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
)

const (
	DefaultPort            = 48210
	SampleRate      uint32 = 48000
	Channels        uint8  = 2
	MicChannels     uint8  = 1
	BitsPerSample   uint8  = 16
	Magic                  = "ASPX"
	ProtocolVersion uint16 = 2
	HeaderSize             = 16

	FlagSpeaker uint8 = 1 << 0
	FlagMic     uint8 = 1 << 1

	AckOK                  byte = 0x00
	AckMicPermissionDenied byte = 0x01
	AckAudioInitFailed     byte = 0x02

	DirectionSpeaker = "speaker"
	DirectionMic     = "mic"
	DirectionBoth    = "both"
)

// Header describes the 16-byte big-endian stream preamble sent before audio frames.
type Header struct {
	Magic           [4]byte
	Version         uint16
	SampleRate      uint32
	SpeakerChannels uint8
	BitsPerSample   uint8
	Flags           uint8
	MicChannels     uint8
}

// ParseDirection normalizes an audio route string and returns its wire flags.
func ParseDirection(s string) (direction string, flags uint8, err error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", DirectionSpeaker:
		return DirectionSpeaker, FlagSpeaker, nil
	case DirectionMic:
		return DirectionMic, FlagMic, nil
	case DirectionBoth:
		return DirectionBoth, FlagSpeaker | FlagMic, nil
	default:
		return "", 0, fmt.Errorf("invalid direction %q (expected speaker, mic, or both)", s)
	}
}

// EncodeHeader serializes an Auspix v2 stream header into a 16-byte big-endian frame.
func EncodeHeader(sampleRate uint32, speakerChannels, bits, flags, micChannels uint8) [HeaderSize]byte {
	var b [HeaderSize]byte
	copy(b[0:4], Magic)
	binary.BigEndian.PutUint16(b[4:6], ProtocolVersion)
	binary.BigEndian.PutUint32(b[6:10], sampleRate)
	b[10] = speakerChannels
	b[11] = bits
	b[12] = flags
	b[13] = micChannels
	return b
}

// DecodeHeader parses and validates a 16-byte Auspix v2 stream header.
func DecodeHeader(b []byte) (Header, error) {
	if len(b) < HeaderSize {
		return Header{}, fmt.Errorf("header too short: got %d bytes, want %d", len(b), HeaderSize)
	}
	var h Header
	copy(h.Magic[:], b[0:4])
	if string(h.Magic[:]) != Magic {
		return Header{}, fmt.Errorf("invalid magic: %q", string(h.Magic[:]))
	}
	h.Version = binary.BigEndian.Uint16(b[4:6])
	if h.Version != ProtocolVersion {
		return Header{}, fmt.Errorf("unsupported protocol version: %d", h.Version)
	}
	h.SampleRate = binary.BigEndian.Uint32(b[6:10])
	if h.SampleRate == 0 || h.SampleRate > 384000 {
		return Header{}, fmt.Errorf("invalid sample rate: %d", h.SampleRate)
	}
	h.SpeakerChannels = b[10]
	h.BitsPerSample = b[11]
	if h.BitsPerSample != 16 {
		return Header{}, fmt.Errorf("unsupported sample bit depth: %d", h.BitsPerSample)
	}
	h.Flags = b[12]
	if h.Flags == 0 || (h.Flags & ^(FlagSpeaker|FlagMic)) != 0 {
		return Header{}, fmt.Errorf("invalid direction flags: 0x%02x", h.Flags)
	}
	if h.Flags&FlagSpeaker != 0 && (h.SpeakerChannels == 0 || h.SpeakerChannels > 8) {
		return Header{}, fmt.Errorf("invalid speaker channel count: %d", h.SpeakerChannels)
	}
	h.MicChannels = b[13]
	if h.Flags&FlagMic != 0 && (h.MicChannels == 0 || h.MicChannels > 2) {
		return Header{}, fmt.Errorf("invalid mic channel count: %d", h.MicChannels)
	}
	return h, nil
}

// AckError maps the 1-byte Android handshake reply into a user-facing error.
func AckError(ack byte) error {
	switch ack {
	case AckOK:
		return nil
	case AckMicPermissionDenied:
		return errors.New("microphone permission not granted in Auspix on Android — open Auspix on phone and allow Microphone access")
	case AckAudioInitFailed:
		return errors.New("Android device failed to initialize audio stream")
	default:
		return fmt.Errorf("unexpected Android handshake status: 0x%02x", ack)
	}
}
