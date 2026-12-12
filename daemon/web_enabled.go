//go:build webserve

package main

import (
	"flag"
	"fmt"
	"os"
	"strconv"
	"time"
)

const webServeSupported = true

func formatDisplayPin(pin string) string {
	if len(pin) == 6 {
		return pin[:3] + " " + pin[3:]
	}
	return pin
}

func cmdServe(paths Paths, args []string) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	port := fs.Int("port", 0, "HTTP/WebSocket port (default 48211)")
	pinFlag := fs.String("pin", "", "optional 6-digit session PIN")
	noWait := fs.Bool("no-wait", false, "return immediately without waiting for server startup")
	if err := fs.Parse(args); err != nil {
		return 1
	}

	if *port < 0 || *port > 65535 {
		fmt.Fprintf(os.Stderr, "invalid port %d\n", *port)
		return 1
	}

	cfg := ReadConfig(paths)
	resolvedPort := cfg.LastWebPort
	if *port > 0 {
		resolvedPort = *port
	}
	if resolvedPort <= 0 || resolvedPort > 65535 {
		resolvedPort = DefaultWebPort
	}

	resolvedPin, pinErr := NormalizePin(*pinFlag)
	if pinErr != nil {
		fmt.Fprintln(os.Stderr, pinErr)
		return 1
	}

	return startServe(paths, resolvedPort, resolvedPin, *noWait)
}

func startServe(paths Paths, port int, pin string, noWait bool) int {
	daemonArgs := []string{"_daemon", "--mode", ModeWeb, "--direction", DirectionSpeaker, "--port", strconv.Itoa(port)}
	if pin != "" {
		daemonArgs = append(daemonArgs, "--pin", pin)
	}

	childPID, err := spawnDetachedDaemon(paths, State{
		Status:     StatusConnecting,
		Mode:       ModeWeb,
		Direction:  DirectionSpeaker,
		SampleRate: SampleRate,
		Channels:   Channels,
	}, daemonArgs)
	if err != nil {
		writeErrorState(paths, ModeWeb, "", DirectionSpeaker, err)
		return 1
	}

	if noWait {
		return 0
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st := ReadState(paths)
		if (st.Status == StatusWaiting || st.Status == StatusConnected) && st.PID == childPID {
			fmt.Printf("Web Speaker listening at %s\n", st.WebURL)
			fmt.Printf("PIN: %s\n", formatDisplayPin(st.WebPin))
			if qr := RenderQRUnicode(st.WebQR); qr != "" {
				fmt.Println()
				fmt.Print(qr)
			}
			fmt.Printf("\nIf blocked by UFW firewall (one-time LAN rule):\n")
			fmt.Printf("  sudo ufw allow proto tcp from 192.168.0.0/16 to any port %d\n", port)
			fmt.Println("Run 'auspix disconnect' to stop.")
			return 0
		}
		if st.Status == StatusError {
			fmt.Fprintln(os.Stderr, st.Error)
			return 1
		}
		if !IsProcessAlive(childPID) && st.Status == StatusDisconnected {
			fmt.Fprintln(os.Stderr, "auspix web server exited before listening")
			return 1
		}
		time.Sleep(50 * time.Millisecond)
	}

	fmt.Fprintln(os.Stderr, "timed out waiting for web server startup (check ~/.local/state/auspix/auspixd.log)")
	return 1
}
