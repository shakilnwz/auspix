package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// USBDevice represents one row from `adb devices -l`.
type USBDevice struct {
	Serial  string `json:"serial"`
	State   string `json:"state"`
	Model   string `json:"model"`
	Product string `json:"product"`
}

// DisplayName returns a concise human-friendly device label.
func (d USBDevice) DisplayName() string {
	if d.Model != "" {
		return strings.ReplaceAll(d.Model, "_", " ")
	}
	if d.Product != "" {
		return strings.ReplaceAll(d.Product, "_", " ")
	}
	return d.Serial
}

// ParseADBDevices parses the output of `adb devices -l`.
func ParseADBDevices(out string) []USBDevice {
	var devices []USBDevice
	lines := strings.Split(out, "\n")
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "List of devices attached") || strings.HasPrefix(trimmed, "*") {
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) < 2 {
			continue
		}
		dev := USBDevice{
			Serial: fields[0],
			State:  fields[1],
		}
		for _, tok := range fields[2:] {
			if k, v, ok := strings.Cut(tok, ":"); ok {
				switch k {
				case "model":
					dev.Model = v
				case "product":
					dev.Product = v
				}
			}
		}
		devices = append(devices, dev)
	}
	return devices
}

// ListUSBDevices queries connected Android devices via `adb devices -l`.
func ListUSBDevices(ctx context.Context) ([]USBDevice, error) {
	if _, err := exec.LookPath("adb"); err != nil {
		return nil, errors.New("adb is not installed")
	}
	out, err := exec.CommandContext(ctx, "adb", "devices", "-l").CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("adb devices failed: %s", strings.TrimSpace(string(out)))
	}
	return ParseADBDevices(string(out)), nil
}

// ADBForward maps a local TCP port to the device's remote port over USB.
func ADBForward(ctx context.Context, serial string, localPort, remotePort int) error {
	if _, err := exec.LookPath("adb"); err != nil {
		return errors.New("adb is not installed")
	}
	args := make([]string, 0, 6)
	if serial != "" {
		args = append(args, "-s", serial)
	}
	args = append(args, "forward", "tcp:"+strconv.Itoa(localPort), "tcp:"+strconv.Itoa(remotePort))
	out, err := exec.CommandContext(ctx, "adb", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("adb forward failed: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

// ADBRemoveForward removes a previously created ADB TCP port forward.
func ADBRemoveForward(ctx context.Context, serial string, localPort int) error {
	if _, err := exec.LookPath("adb"); err != nil {
		return nil
	}
	args := make([]string, 0, 5)
	if serial != "" {
		args = append(args, "-s", serial)
	}
	args = append(args, "forward", "--remove", "tcp:"+strconv.Itoa(localPort))
	_ = exec.CommandContext(ctx, "adb", args...).Run()
	return nil
}

// ADBLaunchApp starts the Auspix speaker app on the device with auto_start enabled.
func ADBLaunchApp(ctx context.Context, serial string) error {
	if _, err := exec.LookPath("adb"); err != nil {
		return errors.New("adb is not installed")
	}
	args := make([]string, 0, 10)
	if serial != "" {
		args = append(args, "-s", serial)
	}
	args = append(args, "shell", "am", "start", "-n", "dev.auspix.speaker/.MainActivity", "--ez", "auto_start", "true")
	out, err := exec.CommandContext(ctx, "adb", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("launch Android app via adb: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

// ADBInstallAPK installs or updates the Auspix Android APK over ADB.
func ADBInstallAPK(ctx context.Context, serial, apkPath string) error {
	if _, err := exec.LookPath("adb"); err != nil {
		return errors.New("adb is not installed")
	}
	args := make([]string, 0, 6)
	if serial != "" {
		args = append(args, "-s", serial)
	}
	args = append(args, "install", "-r", apkPath)
	out, err := exec.CommandContext(ctx, "adb", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("adb install failed: %s", strings.TrimSpace(string(out)))
	}
	return nil
}
