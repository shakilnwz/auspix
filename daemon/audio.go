package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
)

const VirtualSinkName = "auspix"

// CmdRunner abstracts command execution so AudioSession can be tested without touching PipeWire.
type CmdRunner interface {
	Run(ctx context.Context, name string, args ...string) (string, error)
}

type execCmdRunner struct{}

func (execCmdRunner) Run(ctx context.Context, name string, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			return string(out), err
		}
		return string(out), fmt.Errorf("%s %s: %w (%s)", name, strings.Join(args, " "), err, msg)
	}
	return string(out), nil
}

// AudioSession manages the temporary PipeWire/PulseAudio virtual sink lifecycle.
type AudioSession struct {
	runner   CmdRunner
	mu       sync.Mutex
	PrevSink string
	ModuleID string
	cleaned  bool
}

// NewAudioSession constructs an AudioSession backed by real pactl calls.
func NewAudioSession() *AudioSession {
	return &AudioSession{runner: execCmdRunner{}}
}

// NewAudioSessionWithRunner constructs an AudioSession with a custom runner for tests.
func NewAudioSessionWithRunner(r CmdRunner) *AudioSession {
	return &AudioSession{runner: r}
}

func parseModuleIDsForSink(modulesOut, sinkName string) []string {
	var ids []string
	needle := "sink_name=" + sinkName
	for _, line := range strings.Split(modulesOut, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if strings.Contains(line, needle) {
			ids = append(ids, fields[0])
		}
	}
	return ids
}

func parseSinkInputIDs(inputsOut string, onlySinkID string) []string {
	var ids []string
	for _, line := range strings.Split(inputsOut, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if onlySinkID != "" && fields[1] != onlySinkID {
			continue
		}
		ids = append(ids, fields[0])
	}
	return ids
}

func parseSinkIDByName(sinksOut, sinkName string) string {
	for _, line := range strings.Split(sinksOut, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[1] == sinkName {
			return fields[0]
		}
	}
	return ""
}

func parseFirstOtherSinkName(sinksOut, excludeName string) string {
	for _, line := range strings.Split(sinksOut, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[1] != excludeName {
			return fields[1]
		}
	}
	return ""
}

// Start creates the virtual Auspix sink, switches default output to it, and moves active streams.
func (a *AudioSession) Start(ctx context.Context) error {
	if _, err := exec.LookPath("pactl"); a.runner == (execCmdRunner{}) && err != nil {
		return errors.New("pactl is not installed")
	}
	if _, err := exec.LookPath("parec"); a.runner == (execCmdRunner{}) && err != nil {
		return errors.New("parec is not installed")
	}

	// Clean up any stale auspix sink left behind by a killed process.
	if modsOut, err := a.runner.Run(ctx, "pactl", "list", "short", "modules"); err == nil {
		for _, id := range parseModuleIDsForSink(modsOut, VirtualSinkName) {
			_, _ = a.runner.Run(ctx, "pactl", "unload-module", id)
		}
	}

	prev, err := a.runner.Run(ctx, "pactl", "get-default-sink")
	if err == nil {
		prev = strings.TrimSpace(prev)
		if prev != "" && prev != VirtualSinkName {
			a.PrevSink = prev
		}
	}

	modOut, err := a.runner.Run(
		ctx,
		"pactl",
		"load-module",
		"module-null-sink",
		"sink_name="+VirtualSinkName,
		"sink_properties=device.description=Auspix_Speaker",
		fmt.Sprintf("rate=%d", SampleRate),
		fmt.Sprintf("channels=%d", Channels),
		"format=s16le",
	)
	if err != nil {
		return fmt.Errorf("create virtual audio sink: %w", err)
	}

	a.mu.Lock()
	a.ModuleID = strings.TrimSpace(modOut)
	a.cleaned = false
	a.mu.Unlock()

	if _, err := a.runner.Run(ctx, "pactl", "set-default-sink", VirtualSinkName); err != nil {
		_ = a.Cleanup()
		return fmt.Errorf("set default sink to %s: %w", VirtualSinkName, err)
	}

	if inputsOut, err := a.runner.Run(ctx, "pactl", "list", "short", "sink-inputs"); err == nil {
		for _, id := range parseSinkInputIDs(inputsOut, "") {
			_, _ = a.runner.Run(ctx, "pactl", "move-sink-input", id, VirtualSinkName)
		}
	}

	return nil
}

// CaptureCmd builds the `parec` process that reads 48kHz stereo 16-bit PCM from the virtual sink monitor.
func (a *AudioSession) CaptureCmd(ctx context.Context) *exec.Cmd {
	return exec.CommandContext(
		ctx,
		"parec",
		"--raw",
		"--format=s16le",
		fmt.Sprintf("--rate=%d", SampleRate),
		fmt.Sprintf("--channels=%d", Channels),
		"--latency-msec=20",
		"--process-time-msec=10",
		"-d", VirtualSinkName+".monitor",
	)
}

// Cleanup restores the previous default audio sink, moves streams back, and unloads the virtual sink.
func (a *AudioSession) Cleanup() error {
	a.mu.Lock()
	if a.cleaned {
		a.mu.Unlock()
		return nil
	}
	a.cleaned = true
	modID := a.ModuleID
	prev := a.PrevSink
	a.mu.Unlock()

	ctx := context.Background()

	sinksOut, sinksErr := a.runner.Run(ctx, "pactl", "list", "short", "sinks")
	auspixSinkID := ""
	if sinksErr == nil {
		auspixSinkID = parseSinkIDByName(sinksOut, VirtualSinkName)
	}
	modsOut, modsErr := a.runner.Run(ctx, "pactl", "list", "short", "modules")
	staleModIDs := []string(nil)
	if modsErr == nil {
		staleModIDs = parseModuleIDsForSink(modsOut, VirtualSinkName)
	}

	// Nothing to restore if no Auspix virtual sink or module is active.
	if modID == "" && auspixSinkID == "" && len(staleModIDs) == 0 && prev == "" {
		return nil
	}

	if prev == "" || prev == VirtualSinkName {
		if curDefault, err := a.runner.Run(ctx, "pactl", "get-default-sink"); err == nil && strings.TrimSpace(curDefault) == VirtualSinkName {
			if sinksErr == nil {
				prev = parseFirstOtherSinkName(sinksOut, VirtualSinkName)
			}
		} else {
			prev = ""
		}
	}

	if prev != "" && prev != VirtualSinkName {
		_, _ = a.runner.Run(ctx, "pactl", "set-default-sink", prev)

		if auspixSinkID != "" {
			if inputsOut, err := a.runner.Run(ctx, "pactl", "list", "short", "sink-inputs"); err == nil {
				for _, id := range parseSinkInputIDs(inputsOut, auspixSinkID) {
					_, _ = a.runner.Run(ctx, "pactl", "move-sink-input", id, prev)
				}
			}
		}
	}

	if modID != "" {
		_, _ = a.runner.Run(ctx, "pactl", "unload-module", modID)
	}
	for _, id := range staleModIDs {
		if id != modID {
			_, _ = a.runner.Run(ctx, "pactl", "unload-module", id)
		}
	}

	return nil
}
