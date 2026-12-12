package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

const (
	DefaultPort            = 48210
	DefaultWebPort         = 48211
	SampleRate      uint32 = 48000
	Channels        uint8  = 2
	MicChannels     uint8  = 1
	BitsPerSample   uint8  = 16
	Magic                  = "ASPX"
	ProtocolVersion uint16 = 3
	HeaderSize             = 16
	MaxIdentityLen         = 64

	FlagSpeaker uint8 = 1 << 0
	FlagMic     uint8 = 1 << 1

	AuthNone        byte = 0x00
	AuthPinRequired byte = 0x01
	NonceSize            = 16
	AuthMACSize          = 32

	AckOK                  byte = 0x00
	AckMicPermissionDenied byte = 0x01
	AckAudioInitFailed     byte = 0x02
	AckInvalidPin          byte = 0x03
	AckApprovalPending     byte = 0x04
	AckRejected            byte = 0x05
	AckApprovalTimeout     byte = 0x06

	DirectionSpeaker = "speaker"
	DirectionMic     = "mic"
	DirectionBoth    = "both"
)

// Header describes the 16-byte big-endian stream preamble plus variable-length client identity.
type Header struct {
	Magic           [4]byte
	Version         uint16
	SampleRate      uint32
	SpeakerChannels uint8
	BitsPerSample   uint8
	Flags           uint8
	MicChannels     uint8
	ClientIDLen     uint8
	ClientNameLen   uint8
	ClientID        string
	ClientName      string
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

// NormalizePin strips spaces and dashes; empty input returns "", nil, otherwise must be 6 ASCII digits.
func NormalizePin(raw string) (string, error) {
	cleaned := strings.ReplaceAll(strings.TrimSpace(raw), " ", "")
	cleaned = strings.ReplaceAll(cleaned, "-", "")
	if cleaned == "" {
		return "", nil
	}
	if len(cleaned) != 6 {
		return "", errors.New("PIN must be exactly 6 digits")
	}
	for i := 0; i < len(cleaned); i++ {
		if cleaned[i] < '0' || cleaned[i] > '9' {
			return "", errors.New("PIN must contain digits 0-9 only")
		}
	}
	return cleaned, nil
}

// ClampUTF8Bytes truncates s at valid UTF-8 rune boundaries so its byte length does not exceed maxBytes.
func ClampUTF8Bytes(s string, maxBytes int) []byte {
	s = strings.TrimSpace(s)
	if len(s) <= maxBytes {
		return []byte(s)
	}
	b := []byte(s)[:maxBytes]
	for len(b) > 0 && !utf8.Valid(b) {
		b = b[:len(b)-1]
	}
	return b
}

// EncodeHandshake serializes an Auspix v3 preamble followed by clamped clientID and clientName bytes.
func EncodeHandshake(sampleRate uint32, speakerChannels, bits, flags, micChannels uint8, clientID, clientName string) []byte {
	idBytes := ClampUTF8Bytes(clientID, MaxIdentityLen)
	nameBytes := ClampUTF8Bytes(clientName, MaxIdentityLen)

	out := make([]byte, HeaderSize+len(idBytes)+len(nameBytes))
	copy(out[0:4], Magic)
	binary.BigEndian.PutUint16(out[4:6], ProtocolVersion)
	binary.BigEndian.PutUint32(out[6:10], sampleRate)
	out[10] = speakerChannels
	out[11] = bits
	out[12] = flags
	out[13] = micChannels
	out[14] = uint8(len(idBytes))
	out[15] = uint8(len(nameBytes))
	copy(out[HeaderSize:], idBytes)
	copy(out[HeaderSize+len(idBytes):], nameBytes)
	return out
}

// DecodeHandshake reads and validates a v3 preamble and trailing client identity from r.
func DecodeHandshake(r io.Reader) (Header, error) {
	var b [HeaderSize]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return Header{}, fmt.Errorf("read header: %w", err)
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
	h.ClientIDLen = b[14]
	h.ClientNameLen = b[15]
	if int(h.ClientIDLen) > MaxIdentityLen || int(h.ClientNameLen) > MaxIdentityLen {
		return Header{}, fmt.Errorf("identity field too long (%d, %d)", h.ClientIDLen, h.ClientNameLen)
	}
	if h.ClientIDLen > 0 {
		idBuf := make([]byte, h.ClientIDLen)
		if _, err := io.ReadFull(r, idBuf); err != nil {
			return Header{}, fmt.Errorf("read client id: %w", err)
		}
		h.ClientID = string(idBuf)
	}
	if h.ClientNameLen > 0 {
		nameBuf := make([]byte, h.ClientNameLen)
		if _, err := io.ReadFull(r, nameBuf); err != nil {
			return Header{}, fmt.Errorf("read client name: %w", err)
		}
		h.ClientName = string(nameBuf)
	}
	return h, nil
}

// ComputeAuthMAC returns HMAC-SHA256(key=pin, data=nonce || clientID || flags).
func ComputeAuthMAC(pin string, nonce []byte, clientID string, flags uint8) [AuthMACSize]byte {
	idBytes := ClampUTF8Bytes(clientID, MaxIdentityLen)
	mac := hmac.New(sha256.New, []byte(pin))
	mac.Write(nonce)
	mac.Write(idBytes)
	mac.Write([]byte{flags})
	var out [AuthMACSize]byte
	copy(out[:], mac.Sum(nil))
	return out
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
	case AckInvalidPin:
		return errors.New("invalid PIN — enter the 6-digit PIN shown in Auspix on your phone")
	case AckRejected:
		return errors.New("connection denied on your Android device")
	case AckApprovalTimeout:
		return errors.New("approval timed out — tap Allow on your phone when prompted")
	default:
		return fmt.Errorf("unexpected Android handshake status: 0x%02x", ack)
	}
}
