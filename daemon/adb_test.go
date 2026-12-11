package main

import "testing"

func TestParseADBDevices(t *testing.T) {
	sample := `* daemon not running; starting now at tcp:5037
* daemon started successfully
List of devices attached
R5CT12345AB            device usb:1-2 product:panther model:Pixel_7 device:panther transport_id:4
192.168.0.105:5555     unauthorized transport_id:7
emulator-5554          offline product:sdk_gphone model:sdk_gphone64_x86_64
`
	devs := ParseADBDevices(sample)
	if len(devs) != 3 {
		t.Fatalf("got %d devices, want 3", len(devs))
	}

	if devs[0].Serial != "R5CT12345AB" || devs[0].State != "device" || devs[0].Model != "Pixel_7" || devs[0].Product != "panther" {
		t.Fatalf("unexpected device 0: %+v", devs[0])
	}
	if got := devs[0].DisplayName(); got != "Pixel 7" {
		t.Fatalf("DisplayName = %q, want %q", got, "Pixel 7")
	}

	if devs[1].Serial != "192.168.0.105:5555" || devs[1].State != "unauthorized" {
		t.Fatalf("unexpected device 1: %+v", devs[1])
	}
	if got := devs[1].DisplayName(); got != "192.168.0.105:5555" {
		t.Fatalf("DisplayName fallback = %q", got)
	}

	if devs[2].Serial != "emulator-5554" || devs[2].State != "offline" {
		t.Fatalf("unexpected device 2: %+v", devs[2])
	}
}

func TestParseADBDevicesEmpty(t *testing.T) {
	devs := ParseADBDevices("List of devices attached\n\n")
	if len(devs) != 0 {
		t.Fatalf("expected 0 devices, got %d", len(devs))
	}
}
