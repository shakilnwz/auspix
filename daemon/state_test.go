package main

import (
	"os"
	"path/filepath"
	"testing"
)

func tempPaths(t *testing.T) Paths {
	t.Helper()
	base := t.TempDir()
	return Paths{
		StateDir:   filepath.Join(base, "state"),
		StateFile:  filepath.Join(base, "state", "state.json"),
		PIDFile:    filepath.Join(base, "state", "auspixd.pid"),
		LogFile:    filepath.Join(base, "state", "auspixd.log"),
		ConfigDir:  filepath.Join(base, "config"),
		ConfigFile: filepath.Join(base, "config", "config.json"),
	}
}

func TestStateAndConfigRoundTrip(t *testing.T) {
	paths := tempPaths(t)

	// Missing files should produce sane defaults.
	st := ReadLiveState(paths)
	if st.Status != StatusDisconnected || st.Direction != DirectionSpeaker || st.SampleRate != SampleRate || st.Channels != Channels {
		t.Fatalf("unexpected default state: %+v", st)
	}
	cfg := ReadConfig(paths)
	if cfg.LastPort != DefaultPort || cfg.LastDirection != DirectionSpeaker {
		t.Fatalf("unexpected default config: %+v", cfg)
	}

	// Write live PID + connected state and read back.
	myPID := os.Getpid()
	if err := WritePID(paths, myPID); err != nil {
		t.Fatalf("WritePID: %v", err)
	}
	err := WriteState(paths, State{
		Status:      StatusConnected,
		Mode:        "wifi",
		Direction:   DirectionBoth,
		Target:      "192.168.0.105:48210",
		DeviceName:  "Pixel 8",
		PrevSource:  "alsa_input.pci",
		MicModuleID: "77",
		PID:         myPID,
	})
	if err != nil {
		t.Fatalf("WriteState: %v", err)
	}

	live := ReadLiveState(paths)
	if live.Status != StatusConnected || live.Direction != DirectionBoth || live.MicModuleID != "77" || live.PID != myPID {
		t.Fatalf("unexpected live state: %+v", live)
	}

	// Config round-trip.
	cfg.LastMode = "wifi"
	cfg.LastDirection = DirectionMic
	cfg.LastWifiHost = "192.168.0.105"
	cfg.LastPort = 48210
	if err := WriteConfig(paths, cfg); err != nil {
		t.Fatalf("WriteConfig: %v", err)
	}
	gotCfg := ReadConfig(paths)
	if gotCfg.LastMode != "wifi" || gotCfg.LastDirection != DirectionMic || gotCfg.LastWifiHost != "192.168.0.105" {
		t.Fatalf("unexpected config: %+v", gotCfg)
	}
}

func TestReadLiveStateReconcilesDeadPID(t *testing.T) {
	paths := tempPaths(t)

	deadPID := 99999999
	for IsProcessAlive(deadPID) {
		deadPID++
	}
	if err := WritePID(paths, deadPID); err != nil {
		t.Fatalf("WritePID: %v", err)
	}
	if err := WriteState(paths, State{
		Status:      StatusConnected,
		Mode:        "usb",
		Direction:   DirectionBoth,
		Target:      "ABC123",
		ModuleID:    "42",
		PrevSink:    "alsa_output.pci",
		MicModuleID: "43",
		PrevSource:  "alsa_input.pci",
		PID:         deadPID,
	}); err != nil {
		t.Fatalf("WriteState: %v", err)
	}

	reconciled := ReadLiveState(paths)
	if reconciled.Status != StatusDisconnected || reconciled.Direction != DirectionSpeaker || reconciled.PID != 0 || reconciled.ModuleID != "" || reconciled.MicModuleID != "" || reconciled.PrevSource != "" {
		t.Fatalf("expected reconciled disconnected state, got: %+v", reconciled)
	}
	if ReadPID(paths) != 0 {
		t.Fatalf("expected stale PID file to be removed")
	}
}
