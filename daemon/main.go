package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type scanResult struct {
	USB          []USBDevice  `json:"usb"`
	Wifi         []WifiDevice `json:"wifi"`
	Config       Config       `json:"config"`
	State        State        `json:"state"`
	LocalIP      string       `json:"localIp"`
	ADBError     string       `json:"adbError,omitempty"`
	APKExists    bool         `json:"apkExists"`
	WebSupported bool         `json:"webSupported"`
}

func printUsage() {
	if webServeSupported {
		fmt.Fprint(os.Stderr, `auspix - stream audio between Omarchy and an Android device or browser

Usage:
  auspix connect --usb [serial] [--direction speaker|mic|both] [--port 48210] [--no-wait]
  auspix connect --wifi <host[:port]> [--pin 123456] [--direction speaker|mic|both] [--port 48210] [--no-wait]
  auspix connect --last [--pin 123456] [--direction speaker|mic|both] [--no-wait]
  auspix serve [--port 48211] [--pin 123456] [--no-wait]
  auspix disconnect
  auspix status [--json]
  auspix scan [--json]
  auspix install-apk [--serial <id>] [path-to-apk]
`)
		return
	}
	fmt.Fprint(os.Stderr, `auspix - stream audio between Omarchy and an Android device

Usage:
  auspix connect --usb [serial] [--direction speaker|mic|both] [--port 48210] [--no-wait]
  auspix connect --wifi <host[:port]> [--pin 123456] [--direction speaker|mic|both] [--port 48210] [--no-wait]
  auspix connect --last [--pin 123456] [--direction speaker|mic|both] [--no-wait]
  auspix disconnect
  auspix status [--json]
  auspix scan [--json]
  auspix install-apk [--serial <id>] [path-to-apk]
`)
}

func main() {
	os.Exit(runCLI(os.Args[1:]))
}

func runCLI(args []string) int {
	if len(args) == 0 {
		printUsage()
		return 1
	}

	paths, err := ResolvePaths()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}

	switch args[0] {
	case "-h", "--help", "help":
		printUsage()
		return 0
	case "connect":
		return cmdConnect(paths, args[1:])
	case "serve":
		return cmdServe(paths, args[1:])
	case "disconnect":
		return cmdDisconnect(paths)
	case "status":
		return cmdStatus(paths, args[1:])
	case "scan":
		return cmdScan(paths, args[1:])
	case "install-apk":
		return cmdInstallAPK(args[1:])
	case "_daemon":
		return cmdInternalDaemon(paths, args[1:])
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n", args[0])
		printUsage()
		return 1
	}
}

func cmdConnect(paths Paths, args []string) int {
	fs := flag.NewFlagSet("connect", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	useUSB := fs.Bool("usb", false, "connect over USB (adb)")
	wifiHost := fs.String("wifi", "", "connect over Wi-Fi host[:port]")
	useLast := fs.Bool("last", false, "reconnect using last saved target")
	directionFlag := fs.String("direction", "", "audio direction: speaker, mic, or both")
	pinFlag := fs.String("pin", "", "6-digit Wi-Fi PIN shown on Android")
	port := fs.Int("port", 0, "TCP port (default 48210)")
	noWait := fs.Bool("no-wait", false, "return immediately without waiting for connected state")
	if err := fs.Parse(args); err != nil {
		return 1
	}

	cfg := ReadConfig(paths)
	resolvedPort := cfg.LastPort
	if *port > 0 {
		resolvedPort = *port
	}
	if resolvedPort <= 0 || resolvedPort > 65535 {
		resolvedPort = DefaultPort
	}

	rawDir := *directionFlag
	if strings.TrimSpace(rawDir) == "" {
		if *useLast && cfg.LastDirection != "" {
			rawDir = cfg.LastDirection
		} else {
			rawDir = DirectionSpeaker
		}
	}
	resolvedDirection, _, dirErr := ParseDirection(rawDir)
	if dirErr != nil {
		fmt.Fprintln(os.Stderr, dirErr)
		return 1
	}

	resolvedPin, pinErr := NormalizePin(*pinFlag)
	if pinErr != nil {
		fmt.Fprintln(os.Stderr, pinErr)
		return 1
	}

	mode := ""
	serial := ""
	target := ""

	switch {
	case *useLast:
		if cfg.LastMode == ModeWeb && webServeSupported {
			if strings.TrimSpace(*directionFlag) != "" && resolvedDirection != DirectionSpeaker {
				fmt.Fprintln(os.Stderr, "web speaker supports speaker direction only")
				return 1
			}
			webPort := cfg.LastWebPort
			if *port > 0 {
				webPort = *port
			}
			if webPort <= 0 || webPort > 65535 {
				webPort = DefaultWebPort
			}
			return startServe(paths, webPort, resolvedPin, *noWait)
		} else if cfg.LastMode == "wifi" && cfg.LastWifiHost != "" {
			mode = "wifi"
			target = cfg.LastWifiHost
		} else if cfg.LastMode == "usb" {
			mode = "usb"
			serial = cfg.LastUSBSerial
		} else {
			devs, err := ListUSBDevices(context.Background())
			if err == nil {
				for _, d := range devs {
					if d.State == "device" {
						mode = "usb"
						serial = d.Serial
						break
					}
				}
			}
			if mode == "" && cfg.LastWifiHost != "" {
				mode = "wifi"
				target = cfg.LastWifiHost
			}
			if mode == "" {
				fmt.Fprintln(os.Stderr, "no previous target saved and no ready USB device found")
				return 1
			}
		}
	case *useUSB && *wifiHost != "":
		fmt.Fprintln(os.Stderr, "specify either --usb or --wifi, not both")
		return 1
	case *useUSB:
		mode = "usb"
		if fs.NArg() > 0 {
			serial = fs.Arg(0)
		}
	case *wifiHost != "":
		mode = "wifi"
		h, p, err := ValidateWifiTarget(*wifiHost, resolvedPort)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		target = h
		resolvedPort = p
	default:
		fmt.Fprintln(os.Stderr, "specify --usb, --wifi <host>, or --last")
		return 1
	}

	daemonArgs := []string{"_daemon", "--mode", mode, "--direction", resolvedDirection, "--port", strconv.Itoa(resolvedPort)}
	if serial != "" {
		daemonArgs = append(daemonArgs, "--serial", serial)
	}
	if target != "" {
		daemonArgs = append(daemonArgs, "--target", target)
	}
	if resolvedPin != "" {
		daemonArgs = append(daemonArgs, "--pin", resolvedPin)
	}

	childPID, err := spawnDetachedDaemon(paths, State{
		Status:     StatusConnecting,
		Mode:       mode,
		Direction:  resolvedDirection,
		Target:     firstNonEmpty(target, serial),
		SampleRate: SampleRate,
		Channels:   Channels,
	}, daemonArgs)
	if err != nil {
		writeErrorState(paths, mode, firstNonEmpty(target, serial), resolvedDirection, err)
		return 1
	}

	if *noWait {
		return 0
	}

	deadline := time.Now().Add(7 * time.Second)
	announcedApproval := false
	for time.Now().Before(deadline) {
		st := ReadState(paths)
		if st.Status == StatusConnected && st.PID == childPID {
			fmt.Printf("Connected (%s, %s) -> %s\n", st.Mode, st.Direction, st.Target)
			return 0
		}
		if st.Status == StatusAwaitingApproval && !announcedApproval {
			announcedApproval = true
			fmt.Println("Waiting for approval on Android device...")
			deadline = time.Now().Add(35 * time.Second)
		}
		if st.Status == StatusError {
			fmt.Fprintln(os.Stderr, st.Error)
			return 1
		}
		if !IsProcessAlive(childPID) && st.Status == StatusDisconnected {
			fmt.Fprintln(os.Stderr, "auspix daemon exited before connecting")
			return 1
		}
		time.Sleep(100 * time.Millisecond)
	}

	fmt.Fprintln(os.Stderr, "timed out waiting for connection (check ~/.local/state/auspix/auspixd.log)")
	return 1
}

func spawnDetachedDaemon(paths Paths, initialState State, daemonArgs []string) (int, error) {
	stopExistingDaemon(paths)

	if err := os.MkdirAll(paths.StateDir, 0o755); err != nil {
		return 0, err
	}
	logFile, err := os.OpenFile(paths.LogFile, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return 0, err
	}
	defer logFile.Close()

	exe, err := os.Executable()
	if err != nil {
		return 0, err
	}

	_ = WriteState(paths, initialState)

	cmd := exec.Command(exe, daemonArgs...)
	cmd.Stdin = nil
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return 0, fmt.Errorf("start auspix daemon: %w", err)
	}
	childPID := cmd.Process.Pid
	_ = cmd.Process.Release()
	return childPID, nil
}

func stopExistingDaemon(paths Paths) {
	pid := ReadPID(paths)
	if pid <= 0 {
		st := ReadState(paths)
		pid = st.PID
	}
	if pid > 0 && IsProcessAlive(pid) {
		_ = syscall.Kill(pid, syscall.SIGTERM)
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if !IsProcessAlive(pid) {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if IsProcessAlive(pid) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			time.Sleep(50 * time.Millisecond)
		}
	}

	st := ReadState(paths)
	if pid > 0 || st.ModuleID != "" || st.MicModuleID != "" || st.Status == StatusConnected || st.Status == StatusConnecting || st.Status == StatusWaiting || st.Status == StatusAwaitingApproval {
		audio := NewAudioSession()
		audio.PrevSink = st.PrevSink
		audio.ModuleID = st.ModuleID
		audio.PrevSource = st.PrevSource
		audio.MicModuleID = st.MicModuleID
		_ = audio.Cleanup()
	}
	if st.Mode == "usb" && st.Target != "" {
		cfg := ReadConfig(paths)
		_ = ADBRemoveForward(context.Background(), st.Target, cfg.LastPort)
	}
	RemovePID(paths)
}

func cmdDisconnect(paths Paths) int {
	stopExistingDaemon(paths)
	writeDisconnectedState(paths)
	fmt.Println("Disconnected")
	return 0
}

func cmdStatus(paths Paths, args []string) int {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return 1
	}

	st := ReadLiveState(paths)
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(st)
		return 0
	}

	switch st.Status {
	case StatusConnected:
		fmt.Printf("connected (%s, %s): %s\n", st.Mode, st.Direction, firstNonEmpty(st.DeviceName, st.Target))
	case StatusWaiting:
		fmt.Printf("waiting (%s, %s): %s (PIN: %s)\n", st.Mode, st.Direction, firstNonEmpty(st.WebURL, st.Target), st.WebPin)
	case StatusAwaitingApproval:
		fmt.Printf("awaiting approval on %s\n", firstNonEmpty(st.DeviceName, st.Target))
	case StatusError:
		fmt.Printf("error: %s\n", st.Error)
	default:
		fmt.Println(st.Status)
	}
	return 0
}

func cmdScan(paths Paths, args []string) int {
	fs := flag.NewFlagSet("scan", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return 1
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	var (
		usbDevs []USBDevice
		adbErr  error
		wifi    []WifiDevice
		wg      sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		usbDevs, adbErr = ListUSBDevices(ctx)
	}()
	go func() {
		defer wg.Done()
		wifi = DiscoverWifiDevices(ctx)
	}()
	wg.Wait()

	if usbDevs == nil {
		usbDevs = []USBDevice{}
	}
	if wifi == nil {
		wifi = []WifiDevice{}
	}

	res := scanResult{
		USB:          usbDevs,
		Wifi:         wifi,
		Config:       ReadConfig(paths),
		State:        ReadLiveState(paths),
		LocalIP:      LocalIPv4(),
		APKExists:    findAPKPath("") != "",
		WebSupported: webServeSupported,
	}
	if adbErr != nil {
		res.ADBError = adbErr.Error()
	}

	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(res)
		return 0
	}

	fmt.Printf("Local IP: %s\n", firstNonEmpty(res.LocalIP, "unknown"))
	fmt.Printf("USB devices: %d\n", len(res.USB))
	for _, d := range res.USB {
		fmt.Printf("  - %s (%s) [%s]\n", d.DisplayName(), d.Serial, d.State)
	}
	fmt.Printf("Wi-Fi devices: %d\n", len(res.Wifi))
	for _, w := range res.Wifi {
		fmt.Printf("  - %s (%s:%d)\n", w.Name, w.Host, w.Port)
	}
	return 0
}

func findAPKPath(explicit string) string {
	if explicit != "" {
		if _, err := os.Stat(explicit); err == nil {
			return explicit
		}
		return ""
	}
	home, _ := os.UserHomeDir()
	exe, _ := os.Executable()
	exeDir := filepath.Dir(exe)

	candidates := []string{
		filepath.Join(home, ".local", "share", "auspix", "auspix.apk"),
		filepath.Join(exeDir, "..", "android", "app", "build", "outputs", "apk", "debug", "app-debug.apk"),
		filepath.Join(exeDir, "..", "apk", "auspix.apk"),
		filepath.Join("android", "app", "build", "outputs", "apk", "debug", "app-debug.apk"),
		filepath.Join("apk", "auspix.apk"),
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return ""
}

func cmdInstallAPK(args []string) int {
	fs := flag.NewFlagSet("install-apk", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	serial := fs.String("serial", "", "target ADB device serial")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	explicitPath := ""
	if fs.NArg() > 0 {
		explicitPath = fs.Arg(0)
	}
	apkPath := findAPKPath(explicitPath)
	if apkPath == "" {
		fmt.Fprintln(os.Stderr, errors.New("APK not found (build android/ or pass path to APK)"))
		return 1
	}

	targetSerial := *serial
	if targetSerial == "" {
		dev, err := resolveUSBDevice(context.Background(), "")
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		targetSerial = dev.Serial
	}

	if err := ADBInstallAPK(context.Background(), targetSerial, apkPath); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Printf("Installed %s onto %s\n", apkPath, targetSerial)
	return 0
}

func cmdInternalDaemon(paths Paths, args []string) int {
	fs := flag.NewFlagSet("_daemon", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	mode := fs.String("mode", "", "usb, wifi, or web")
	direction := fs.String("direction", DirectionSpeaker, "speaker, mic, or both")
	serial := fs.String("serial", "", "adb serial")
	target := fs.String("target", "", "wifi host")
	pin := fs.String("pin", "", "6-digit PIN")
	port := fs.Int("port", DefaultPort, "tcp port")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if *mode == ModeWeb {
		return RunWebDaemon(paths, *pin, *port)
	}
	return RunDaemon(paths, *mode, *target, *serial, *direction, *pin, *port)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
