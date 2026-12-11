package main

import (
	"context"
	"fmt"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// WifiDevice represents an Auspix Android speaker discovered over mDNS.
type WifiDevice struct {
	Name string `json:"name"`
	Host string `json:"host"`
	Port int    `json:"port"`
}

func unescapeAvahi(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) &&
			s[i+1] >= '0' && s[i+1] <= '9' &&
			s[i+2] >= '0' && s[i+2] <= '9' &&
			s[i+3] >= '0' && s[i+3] <= '9' {
			code, err := strconv.Atoi(s[i+1 : i+4])
			if err == nil && code >= 0 && code <= 255 {
				b.WriteByte(byte(code))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// ParseAvahiBrowse parses `avahi-browse -t -r -p _auspix._tcp` output into deduplicated IPv4 devices.
func ParseAvahiBrowse(out string) []WifiDevice {
	var devices []WifiDevice
	seen := make(map[string]bool)

	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "=;") {
			continue
		}
		parts := strings.Split(line, ";")
		// Format: =;iface;protocol;name;type;domain;hostname;address;port;txt
		if len(parts) < 9 {
			continue
		}
		proto := parts[2]
		if proto != "IPv4" {
			continue
		}
		name := unescapeAvahi(parts[3])
		addr := strings.TrimSpace(parts[7])
		portStr := strings.TrimSpace(parts[8])
		if addr == "" || strings.HasPrefix(addr, "fe80:") {
			continue
		}
		ip := net.ParseIP(addr)
		if ip == nil || ip.To4() == nil || ip.IsLoopback() {
			continue
		}
		port, err := strconv.Atoi(portStr)
		if err != nil || port <= 0 || port > 65535 {
			continue
		}
		key := fmt.Sprintf("%s:%d", addr, port)
		if seen[key] {
			continue
		}
		seen[key] = true
		if name == "" {
			name = addr
		}
		devices = append(devices, WifiDevice{
			Name: name,
			Host: addr,
			Port: port,
		})
	}
	return devices
}

// DiscoverWifiDevices queries local mDNS for _auspix._tcp services with a short timeout.
func DiscoverWifiDevices(ctx context.Context) []WifiDevice {
	if _, err := exec.LookPath("avahi-browse"); err != nil {
		return nil
	}
	scanCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()

	out, err := exec.CommandContext(scanCtx, "avahi-browse", "-t", "-r", "-p", "_auspix._tcp").Output()
	if err != nil && len(out) == 0 {
		return nil
	}
	return ParseAvahiBrowse(string(out))
}

// LocalIPv4 returns the first non-loopback private IPv4 address for diagnostics.
func LocalIPv4() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() {
				continue
			}
			if ip4.IsPrivate() {
				return ip4.String()
			}
		}
	}
	return ""
}
