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
	if st.Status != StatusDisconnected || st.SampleRate != SampleRate || st.Channels != Channels {
		t.Fatalf("unexpected default state: %+v", st)
	}
	cfg := ReadConfig(paths)
	if cfg.LastPort != DefaultPort {
		t.Fatalf("default port = %d, want %d", cfg.LastPort, DefaultPort)
	}

	// Write live PID + connected state and read back.
	myPID := os.Getpid()
	if err := WritePID(paths, myPID); err != nil {
		t.Fatalf("WritePID: %v", err)
	}
	err := WriteState(paths, State{
		Status:     StatusConnected,
		Mode:       "wifi",
		Target:     "192.168.0.105:48210",
		DeviceName: "Pixel 8",
		PID:        myPID,
	})
	if err != nil {
		t.Fatalf("WriteState: %v", err)
	}

	live := ReadLiveState(paths)
	if live.Status != StatusConnected || live.Target != "192.168.0.105:48210" || live.PID != myPID {
		t.Fatalf("unexpected live state: %+v", live)
	}

	// Config round-trip.
	cfg.LastMode = "wifi"
	cfg.LastWifiHost = "192.168.0.105"
	cfg.LastPort = 48210
	if err := WriteConfig(paths, cfg); err != nil {
		t.Fatalf("WriteConfig: %v", err)
	}
	gotCfg := ReadConfig(paths)
	if gotCfg.LastMode != "wifi" || gotCfg.LastWifiHost != "192.168.0.105" {
		t.Fatalf("unexpected config: %+v", gotCfg)
	}
}

func TestReadLiveStateReconcilesDeadPID(t *testing.T) {
	paths := tempPaths(t)

	// PID 99999999 should not exist; ReadLiveState must reconcile to disconnected.
	deadPID := 99999999
	for IsProcessAlive(deadPID) {
		deadPID++
	}
	if err := WritePID(paths, deadPID); err != nil {
		t.Fatalf("WritePID: %v", err)
	}
	if err := WriteState(paths, State{
		Status:   StatusConnected,
		Mode:     "usb",
		Target:   "ABC123",
		ModuleID: "42",
		PrevSink: "alsa_output.pci",
		PID:      deadPID,
	}); err != nil {
		t.Fatalf("WriteState: %v", err)
	}

	reconciled := ReadLiveState(paths)
	if reconciled.Status != StatusDisconnected || reconciled.PID != 0 || reconciled.ModuleID != "" {
		t.Fatalf("expected reconciled disconnected state, got: %+v", reconciled)
	}
	if ReadPID(paths) != 0 {
		t.Fatalf("expected stale PID file to be removed")
	}
}
