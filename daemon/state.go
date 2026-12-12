package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	StatusDisconnected     = "disconnected"
	StatusConnecting       = "connecting"
	StatusWaiting          = "waiting"
	StatusAwaitingApproval = "awaiting_approval"
	StatusConnected        = "connected"
	StatusError            = "error"

	ModeWeb = "web"
)

// Paths holds resolved XDG state and config locations for Auspix.
type Paths struct {
	StateDir   string
	StateFile  string
	PIDFile    string
	LogFile    string
	ConfigDir  string
	ConfigFile string
}

// State represents the persisted runtime state read by CLI and the Omarchy bar plugin.
type State struct {
	Status      string `json:"status"`
	Mode        string `json:"mode"`
	Direction   string `json:"direction"`
	Target      string `json:"target"`
	DeviceName  string `json:"deviceName"`
	Error       string `json:"error"`
	SampleRate  uint32 `json:"sampleRate"`
	Channels    uint8  `json:"channels"`
	PrevSink    string `json:"prevSink"`
	ModuleID    string `json:"moduleId"`
	PrevSource  string   `json:"prevSource"`
	MicModuleID string   `json:"micModuleId"`
	WebURL      string   `json:"webUrl,omitempty"`
	WebPin      string   `json:"webPin,omitempty"`
	WebQR       []string `json:"webQr,omitempty"`
	PID         int      `json:"pid"`
	UpdatedAt   string   `json:"updatedAt"`
}

// Config remembers the user's last connection preferences, client identity, and saved Wi-Fi PINs.
type Config struct {
	LastMode      string            `json:"lastMode"`
	LastDirection string            `json:"lastDirection"`
	LastWifiHost  string            `json:"lastWifiHost"`
	LastPort      int               `json:"lastPort"`
	LastWebPort   int               `json:"lastWebPort,omitempty"`
	LastUSBSerial string            `json:"lastUsbSerial"`
	ClientID      string            `json:"clientId"`
	ClientName    string            `json:"clientName"`
	SavedPins     map[string]string `json:"savedPins"`
}

// ResolvePaths computes XDG-compliant state and config paths.
func ResolvePaths() (Paths, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Paths{}, fmt.Errorf("resolve home directory: %w", err)
	}
	stateBase := strings.TrimSpace(os.Getenv("XDG_STATE_HOME"))
	if stateBase == "" {
		stateBase = filepath.Join(home, ".local", "state")
	}
	configBase := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME"))
	if configBase == "" {
		configBase = filepath.Join(home, ".config")
	}
	stateDir := filepath.Join(stateBase, "auspix")
	configDir := filepath.Join(configBase, "auspix")
	return Paths{
		StateDir:   stateDir,
		StateFile:  filepath.Join(stateDir, "state.json"),
		PIDFile:    filepath.Join(stateDir, "auspixd.pid"),
		LogFile:    filepath.Join(stateDir, "auspixd.log"),
		ConfigDir:  configDir,
		ConfigFile: filepath.Join(configDir, "config.json"),
	}, nil
}

func defaultState() State {
	return State{
		Status:     StatusDisconnected,
		Direction:  DirectionSpeaker,
		SampleRate: SampleRate,
		Channels:   Channels,
		UpdatedAt:  time.Now().UTC().Format(time.RFC3339),
	}
}

func defaultConfig() Config {
	return Config{
		LastDirection: DirectionSpeaker,
		LastPort:      DefaultPort,
		LastWebPort:   DefaultWebPort,
		SavedPins:     make(map[string]string),
	}
}

// WriteFileAtomic writes data via a temporary sibling file and atomic rename.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create directory %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp file in %s: %w", dir, err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Chmod(perm); err != nil {
		cleanup()
		return fmt.Errorf("chmod temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("close temp file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("rename temp file to %s: %w", path, err)
	}
	return nil
}

// WriteState persists state atomically to disk.
func WriteState(paths Paths, st State) error {
	if st.Status == "" {
		st.Status = StatusDisconnected
	}
	if dir, _, err := ParseDirection(st.Direction); err == nil {
		st.Direction = dir
	} else {
		st.Direction = DirectionSpeaker
	}
	if st.SampleRate == 0 {
		st.SampleRate = SampleRate
	}
	if st.Channels == 0 {
		st.Channels = Channels
	}
	st.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	// Use 0600 because state.json can contain an active web session PIN.
	return WriteFileAtomic(paths.StateFile, b, 0o600)
}

// ReadState reads the raw persisted state, returning a clean disconnected default if missing.
func ReadState(paths Paths) State {
	b, err := os.ReadFile(paths.StateFile)
	if err != nil {
		return defaultState()
	}
	var st State
	if err := json.Unmarshal(b, &st); err != nil {
		return defaultState()
	}
	if st.Status == "" {
		st.Status = StatusDisconnected
	}
	if dir, _, err := ParseDirection(st.Direction); err == nil {
		st.Direction = dir
	} else {
		st.Direction = DirectionSpeaker
	}
	if st.SampleRate == 0 {
		st.SampleRate = SampleRate
	}
	if st.Channels == 0 {
		st.Channels = Channels
	}
	return st
}

// IsProcessAlive checks whether a process with the given PID currently exists.
func IsProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	return syscall.Kill(pid, 0) == nil
}

// ReadPID returns the daemon PID from auspixd.pid, or 0 if absent/invalid.
func ReadPID(paths Paths) int {
	b, err := os.ReadFile(paths.PIDFile)
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 0 {
		return 0
	}
	return pid
}

// WritePID stores the daemon PID atomically.
func WritePID(paths Paths, pid int) error {
	return WriteFileAtomic(paths.PIDFile, []byte(strconv.Itoa(pid)+"\n"), 0o644)
}

// RemovePID deletes the daemon PID file if present.
func RemovePID(paths Paths) {
	_ = os.Remove(paths.PIDFile)
}

// ReadLiveState reads state.json and reconciles stale active states if the daemon PID died.
func ReadLiveState(paths Paths) State {
	st := ReadState(paths)
	if st.Status == StatusConnected || st.Status == StatusConnecting || st.Status == StatusWaiting || st.Status == StatusAwaitingApproval {
		pid := st.PID
		if pid <= 0 {
			pid = ReadPID(paths)
		}
		if !IsProcessAlive(pid) {
			st.Status = StatusDisconnected
			st.Mode = ""
			st.Direction = DirectionSpeaker
			st.Target = ""
			st.DeviceName = ""
			st.PID = 0
			st.ModuleID = ""
			st.PrevSink = ""
			st.MicModuleID = ""
			st.PrevSource = ""
			st.WebURL = ""
			st.WebPin = ""
			st.WebQR = nil
			st.Error = ""
			_ = WriteState(paths, st)
			RemovePID(paths)
		}
	}
	return st
}

// ReadConfig loads config.json, returning defaults if absent or invalid.
func ReadConfig(paths Paths) Config {
	cfg := defaultConfig()
	b, err := os.ReadFile(paths.ConfigFile)
	if err != nil {
		return cfg
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		return defaultConfig()
	}
	if dir, _, err := ParseDirection(cfg.LastDirection); err == nil {
		cfg.LastDirection = dir
	} else {
		cfg.LastDirection = DirectionSpeaker
	}
	if cfg.LastPort <= 0 || cfg.LastPort > 65535 {
		cfg.LastPort = DefaultPort
	}
	if cfg.LastWebPort <= 0 || cfg.LastWebPort > 65535 {
		cfg.LastWebPort = DefaultWebPort
	}
	if cfg.SavedPins == nil {
		cfg.SavedPins = make(map[string]string)
	}
	return cfg
}

// WriteConfig persists config.json atomically.
func WriteConfig(paths Paths, cfg Config) error {
	if dir, _, err := ParseDirection(cfg.LastDirection); err == nil {
		cfg.LastDirection = dir
	} else {
		cfg.LastDirection = DirectionSpeaker
	}
	if cfg.LastPort <= 0 || cfg.LastPort > 65535 {
		cfg.LastPort = DefaultPort
	}
	if cfg.LastWebPort <= 0 || cfg.LastWebPort > 65535 {
		cfg.LastWebPort = DefaultWebPort
	}
	if cfg.SavedPins == nil {
		cfg.SavedPins = make(map[string]string)
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	// Use 0600 because config.json holds saved per-device Wi-Fi PINs.
	return WriteFileAtomic(paths.ConfigFile, b, 0o600)
}

// EnsureClientIdentity returns config with a persistent random ClientID and hostname ClientName.
func EnsureClientIdentity(paths Paths) Config {
	cfg := ReadConfig(paths)
	changed := false

	if strings.TrimSpace(cfg.ClientID) == "" {
		var buf [16]byte
		if _, err := rand.Read(buf[:]); err == nil {
			cfg.ClientID = hex.EncodeToString(buf[:])
		} else {
			cfg.ClientID = fmt.Sprintf("auspix-%d", time.Now().UnixNano())
		}
		changed = true
	}
	if strings.TrimSpace(cfg.ClientName) == "" {
		host, err := os.Hostname()
		host = strings.TrimSpace(host)
		if err != nil || host == "" {
			host = "Omarchy PC"
		}
		cfg.ClientName = string(ClampUTF8Bytes(host, MaxIdentityLen))
		changed = true
	}
	if cfg.SavedPins == nil {
		cfg.SavedPins = make(map[string]string)
		changed = true
	}

	if changed {
		_ = WriteConfig(paths, cfg)
	}
	return cfg
}

func isNoSuchFile(err error) bool {
	return errors.Is(err, os.ErrNotExist)
}
