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

	st := ReadLiveState(paths)
	if st.Status != StatusDisconnected || st.Direction != DirectionSpeaker || st.SampleRate != SampleRate || st.Channels != Channels {
		t.Fatalf("unexpected default state: %+v", st)
	}

	cfg := EnsureClientIdentity(paths)
	if cfg.ClientID == "" || cfg.ClientName == "" || cfg.SavedPins == nil {
		t.Fatalf("expected initialized client identity and SavedPins: %+v", cfg)
	}
	// Calling EnsureClientIdentity again must keep the same ClientID.
	cfgAgain := EnsureClientIdentity(paths)
	if cfgAgain.ClientID != cfg.ClientID {
		t.Fatalf("ClientID changed across calls: %q != %q", cfgAgain.ClientID, cfg.ClientID)
	}

	myPID := os.Getpid()
	if err := WritePID(paths, myPID); err != nil {
		t.Fatalf("WritePID: %v", err)
	}
	err := WriteState(paths, State{
		Status:      StatusAwaitingApproval,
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
	if live.Status != StatusAwaitingApproval || live.Direction != DirectionBoth || live.MicModuleID != "77" || live.PID != myPID {
		t.Fatalf("unexpected live state: %+v", live)
	}

	cfg.LastMode = "wifi"
	cfg.LastDirection = DirectionMic
	cfg.LastWifiHost = "192.168.0.105"
	cfg.LastPort = 48210
	cfg.SavedPins["192.168.0.105"] = "482913"
	if err := WriteConfig(paths, cfg); err != nil {
		t.Fatalf("WriteConfig: %v", err)
	}
	gotCfg := ReadConfig(paths)
	if gotCfg.LastMode != "wifi" || gotCfg.LastDirection != DirectionMic || gotCfg.SavedPins["192.168.0.105"] != "482913" {
		t.Fatalf("unexpected config: %+v", gotCfg)
	}
}

func TestReadLiveStateReconcilesDeadPIDIncludingAwaitingApproval(t *testing.T) {
	paths := tempPaths(t)

	deadPID := 99999999
	for IsProcessAlive(deadPID) {
		deadPID++
	}
	if err := WritePID(paths, deadPID); err != nil {
		t.Fatalf("WritePID: %v", err)
	}
	if err := WriteState(paths, State{
		Status:      StatusAwaitingApproval,
		Mode:        "wifi",
		Direction:   DirectionBoth,
		Target:      "192.168.0.105:48210",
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

func TestReadLiveStateReconcilesDeadPIDWaitingAndWebFields(t *testing.T) {
	paths := tempPaths(t)

	myPID := os.Getpid()
	if err := WritePID(paths, myPID); err != nil {
		t.Fatalf("WritePID: %v", err)
	}
	qr := []string{"101", "010", "101"}
	if err := WriteState(paths, State{
		Status:    StatusWaiting,
		Mode:      ModeWeb,
		Direction: DirectionSpeaker,
		Target:    "192.168.0.10:48211",
		WebURL:    "http://192.168.0.10:48211",
		WebPin:    "482913",
		WebQR:     qr,
		PID:       myPID,
	}); err != nil {
		t.Fatalf("WriteState: %v", err)
	}

	info, err := os.Stat(paths.StateFile)
	if err != nil {
		t.Fatalf("stat state file: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("state.json perm = %o, want 0600", info.Mode().Perm())
	}

	live := ReadLiveState(paths)
	if live.Status != StatusWaiting || live.Mode != ModeWeb || live.WebURL != "http://192.168.0.10:48211" || live.WebPin != "482913" || len(live.WebQR) != 3 {
		t.Fatalf("unexpected live web state: %+v", live)
	}

	deadPID := 99999999
	for IsProcessAlive(deadPID) {
		deadPID++
	}
	if err := WritePID(paths, deadPID); err != nil {
		t.Fatalf("WritePID dead: %v", err)
	}
	live.PID = deadPID
	if err := WriteState(paths, live); err != nil {
		t.Fatalf("WriteState dead: %v", err)
	}

	reconciled := ReadLiveState(paths)
	if reconciled.Status != StatusDisconnected || reconciled.WebURL != "" || reconciled.WebPin != "" || len(reconciled.WebQR) != 0 {
		t.Fatalf("expected reconciled state with cleared web fields, got: %+v", reconciled)
	}
}
