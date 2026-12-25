package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const (
	VirtualSinkName   = "auspix"
	VirtualMicName    = "auspix_mic"
	MicFeederNodeName = "auspix_mic_feeder"
)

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

// AudioSession manages temporary PipeWire/PulseAudio virtual speaker sink and mic source lifecycles.
type AudioSession struct {
	runner         CmdRunner
	mu             sync.Mutex
	SpeakerEnabled bool
	MicEnabled     bool
	PrevSink       string
	ModuleID       string
	PrevSource     string
	MicModuleID    string
	cleaned        bool
}

// NewAudioSession constructs an AudioSession backed by real pactl/pw-link calls.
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
		// Match exact sink_name token so "auspix" never matches "auspix_mic".
		matched := false
		for _, f := range fields[2:] {
			if f == needle {
				matched = true
				break
			}
		}
		if matched {
			ids = append(ids, fields[0])
		}
	}
	return ids
}

func parseStreamIDs(listOut string, onlyNodeID string) []string {
	var ids []string
	for _, line := range strings.Split(listOut, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if onlyNodeID != "" && fields[1] != onlyNodeID {
			continue
		}
		ids = append(ids, fields[0])
	}
	return ids
}

func parseNodeIDByName(listOut, nodeName string) string {
	for _, line := range strings.Split(listOut, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[1] == nodeName {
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

func parseFirstOtherSourceName(sourcesOut, excludeName string) string {
	fallback := ""
	for _, line := range strings.Split(sourcesOut, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		name := fields[1]
		if name == excludeName || name == VirtualSinkName+".monitor" || name == VirtualMicName+".monitor" {
			continue
		}
		if !strings.HasSuffix(name, ".monitor") {
			return name
		}
		if fallback == "" {
			fallback = name
		}
	}
	return fallback
}

// Start provisions the requested PipeWire virtual devices (speaker sink, mic source, or both).
func (a *AudioSession) Start(ctx context.Context, speakerEnabled, micEnabled bool) error {
	if !speakerEnabled && !micEnabled {
		return errors.New("at least one audio direction must be enabled")
	}

	if a.runner == (execCmdRunner{}) {
		if _, err := exec.LookPath("pactl"); err != nil {
			return errors.New("pactl is not installed")
		}
		if speakerEnabled {
			if _, err := exec.LookPath("pw-cat"); err != nil {
				if _, pErr := exec.LookPath("parec"); pErr != nil {
					return errors.New("neither pw-cat nor parec is installed")
				}
			}
		}
		if micEnabled {
			if _, err := exec.LookPath("pw-cat"); err != nil {
				return errors.New("pw-cat is not installed")
			}
			if _, err := exec.LookPath("pw-link"); err != nil {
				return errors.New("pw-link is not installed")
			}
		}
	}

	a.mu.Lock()
	a.SpeakerEnabled = speakerEnabled
	a.MicEnabled = micEnabled
	a.cleaned = false
	a.mu.Unlock()

	// Clean up any stale auspix modules left behind by a killed process.
	if modsOut, err := a.runner.Run(ctx, "pactl", "list", "short", "modules"); err == nil {
		if speakerEnabled {
			for _, id := range parseModuleIDsForSink(modsOut, VirtualSinkName) {
				_, _ = a.runner.Run(ctx, "pactl", "unload-module", id)
			}
		}
		if micEnabled {
			for _, id := range parseModuleIDsForSink(modsOut, VirtualMicName) {
				_, _ = a.runner.Run(ctx, "pactl", "unload-module", id)
			}
		}
	}

	if speakerEnabled {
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
		a.mu.Unlock()

		if _, err := a.runner.Run(ctx, "pactl", "set-default-sink", VirtualSinkName); err != nil {
			_ = a.Cleanup()
			return fmt.Errorf("set default sink to %s: %w", VirtualSinkName, err)
		}

		if inputsOut, err := a.runner.Run(ctx, "pactl", "list", "short", "sink-inputs"); err == nil {
			for _, id := range parseStreamIDs(inputsOut, "") {
				_, _ = a.runner.Run(ctx, "pactl", "move-sink-input", id, VirtualSinkName)
			}
		}
	}

	if micEnabled {
		prevSrc, err := a.runner.Run(ctx, "pactl", "get-default-source")
		if err == nil {
			prevSrc = strings.TrimSpace(prevSrc)
			if prevSrc != "" && prevSrc != VirtualMicName {
				a.PrevSource = prevSrc
			}
		}

		micModOut, err := a.runner.Run(
			ctx,
			"pactl",
			"load-module",
			"module-null-sink",
			"media.class=Audio/Source/Virtual",
			"sink_name="+VirtualMicName,
			"channel_map=mono",
			fmt.Sprintf("rate=%d", SampleRate),
			"format=s16le",
			"sink_properties=device.description=Auspix_Mic",
		)
		if err != nil {
			_ = a.Cleanup()
			return fmt.Errorf("create virtual microphone source: %w", err)
		}

		a.mu.Lock()
		a.MicModuleID = strings.TrimSpace(micModOut)
		a.mu.Unlock()

		if _, err := a.runner.Run(ctx, "pactl", "set-default-source", VirtualMicName); err != nil {
			_ = a.Cleanup()
			return fmt.Errorf("set default source to %s: %w", VirtualMicName, err)
		}

		if outputsOut, err := a.runner.Run(ctx, "pactl", "list", "short", "source-outputs"); err == nil {
			for _, id := range parseStreamIDs(outputsOut, "") {
				_, _ = a.runner.Run(ctx, "pactl", "move-source-output", id, VirtualMicName)
			}
		}
	}

	return nil
}

// CaptureCmd builds a native low-latency `pw-cat --record` process (falling back to `parec`)
// that reads 48kHz stereo 16-bit PCM from the virtual sink monitor.
func (a *AudioSession) CaptureCmd(ctx context.Context) *exec.Cmd {
	if _, err := exec.LookPath("pw-cat"); err == nil {
		return exec.CommandContext(
			ctx,
			"pw-cat",
			"--record",
			"--raw",
			"--format=s16",
			fmt.Sprintf("--rate=%d", SampleRate),
			fmt.Sprintf("--channels=%d", Channels),
			"--latency=10ms",
			"--target="+VirtualSinkName,
			"-P", "stream.capture.sink=true",
			"-",
		)
	}
	return exec.CommandContext(
		ctx,
		"parec",
		"--raw",
		"--format=s16le",
		fmt.Sprintf("--rate=%d", SampleRate),
		fmt.Sprintf("--channels=%d", Channels),
		"--latency-msec=10",
		"--process-time-msec=5",
		"-d", VirtualSinkName+".monitor",
	)
}

// MicPlaybackCmd builds the `pw-cat` process that feeds incoming mono 48kHz PCM into our virtual mic via pw-link.
func (a *AudioSession) MicPlaybackCmd(ctx context.Context) *exec.Cmd {
	return exec.CommandContext(
		ctx,
		"pw-cat",
		"--playback",
		"--raw",
		"--target=0",
		"-P", "node.name="+MicFeederNodeName+" node.autoconnect=false",
		"--format=s16",
		fmt.Sprintf("--rate=%d", SampleRate),
		fmt.Sprintf("--channels=%d", MicChannels),
		"--channel-map=MONO",
		"--latency=10ms",
		"-",
	)
}

// LinkMicFeeder links the pw-cat playback node's mono output directly into the virtual microphone input port.
func (a *AudioSession) LinkMicFeeder(ctx context.Context) error {
	srcPort := MicFeederNodeName + ":output_MONO"
	dstPort := VirtualMicName + ":input_MONO"

	var lastErr error
	for i := 0; i < 40; i++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		_, err := a.runner.Run(ctx, "pw-link", srcPort, dstPort)
		if err == nil {
			return nil
		}
		lastErr = err
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	return fmt.Errorf("link virtual mic feeder (%s -> %s): %w", srcPort, dstPort, lastErr)
}

// Cleanup restores previous default audio devices, moves streams back, and unloads Auspix virtual devices.
func (a *AudioSession) Cleanup() error {
	a.mu.Lock()
	if a.cleaned {
		a.mu.Unlock()
		return nil
	}
	a.cleaned = true
	modID := a.ModuleID
	prevSink := a.PrevSink
	micModID := a.MicModuleID
	prevSource := a.PrevSource
	a.mu.Unlock()

	ctx := context.Background()

	sinksOut, sinksErr := a.runner.Run(ctx, "pactl", "list", "short", "sinks")
	sourcesOut, sourcesErr := a.runner.Run(ctx, "pactl", "list", "short", "sources")
	modsOut, modsErr := a.runner.Run(ctx, "pactl", "list", "short", "modules")

	auspixSinkID := ""
	if sinksErr == nil {
		auspixSinkID = parseNodeIDByName(sinksOut, VirtualSinkName)
	}
	auspixMicID := ""
	if sourcesErr == nil {
		auspixMicID = parseNodeIDByName(sourcesOut, VirtualMicName)
	}

	var staleSinkModIDs, staleMicModIDs []string
	if modsErr == nil {
		staleSinkModIDs = parseModuleIDsForSink(modsOut, VirtualSinkName)
		staleMicModIDs = parseModuleIDsForSink(modsOut, VirtualMicName)
	}

	// Restore speaker sink only if an Auspix speaker sink or module existed.
	if modID != "" || auspixSinkID != "" || len(staleSinkModIDs) > 0 || prevSink != "" {
		if prevSink == "" || prevSink == VirtualSinkName {
			if curDefault, err := a.runner.Run(ctx, "pactl", "get-default-sink"); err == nil && strings.TrimSpace(curDefault) == VirtualSinkName {
				if sinksErr == nil {
					prevSink = parseFirstOtherSinkName(sinksOut, VirtualSinkName)
				}
			} else {
				prevSink = ""
			}
		}

		if prevSink != "" && prevSink != VirtualSinkName {
			_, _ = a.runner.Run(ctx, "pactl", "set-default-sink", prevSink)
			if auspixSinkID != "" {
				if inputsOut, err := a.runner.Run(ctx, "pactl", "list", "short", "sink-inputs"); err == nil {
					for _, id := range parseStreamIDs(inputsOut, auspixSinkID) {
						_, _ = a.runner.Run(ctx, "pactl", "move-sink-input", id, prevSink)
					}
				}
			}
		}

		if modID != "" {
			_, _ = a.runner.Run(ctx, "pactl", "unload-module", modID)
		}
		for _, id := range staleSinkModIDs {
			if id != modID {
				_, _ = a.runner.Run(ctx, "pactl", "unload-module", id)
			}
		}
	}

	// Restore microphone source only if an Auspix mic source or module existed.
	if micModID != "" || auspixMicID != "" || len(staleMicModIDs) > 0 || prevSource != "" {
		if prevSource == "" || prevSource == VirtualMicName {
			if curSource, err := a.runner.Run(ctx, "pactl", "get-default-source"); err == nil && strings.TrimSpace(curSource) == VirtualMicName {
				if sourcesErr == nil {
					prevSource = parseFirstOtherSourceName(sourcesOut, VirtualMicName)
				}
			} else {
				prevSource = ""
			}
		}

		if prevSource != "" && prevSource != VirtualMicName {
			_, _ = a.runner.Run(ctx, "pactl", "set-default-source", prevSource)
			if auspixMicID != "" {
				if outputsOut, err := a.runner.Run(ctx, "pactl", "list", "short", "source-outputs"); err == nil {
					for _, id := range parseStreamIDs(outputsOut, auspixMicID) {
						_, _ = a.runner.Run(ctx, "pactl", "move-source-output", id, prevSource)
					}
				}
			}
		}

		if micModID != "" {
			_, _ = a.runner.Run(ctx, "pactl", "unload-module", micModID)
		}
		for _, id := range staleMicModIDs {
			if id != micModID {
				_, _ = a.runner.Run(ctx, "pactl", "unload-module", id)
			}
		}
	}

	return nil
}
