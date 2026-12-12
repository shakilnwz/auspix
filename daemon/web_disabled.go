//go:build !webserve

package main

import (
	"errors"
	"fmt"
	"os"
)

const webServeSupported = false

func cmdServe(paths Paths, args []string) int {
	return startServe(paths, 0, "", false)
}

func startServe(paths Paths, port int, pin string, noWait bool) int {
	fmt.Fprint(os.Stderr, "auspix: Web Speaker is not included in the lean build.\nReinstall with '--webserve' (e.g. ./install.sh --webserve) to enable it.\n")
	return 1
}

// RunWebDaemon reports that Web Speaker is unavailable in the lean build.
func RunWebDaemon(paths Paths, rawPin string, port int) int {
	writeErrorState(paths, ModeWeb, "", DirectionSpeaker, errors.New("Web Speaker is not included in the lean build (reinstall with --webserve)"))
	return 1
}
