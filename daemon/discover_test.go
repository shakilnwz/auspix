package main

import "testing"

func TestParseAvahiBrowse(t *testing.T) {
	sample := `+;wlan0;IPv4;Auspix-Pixel\0328;_auspix._tcp;local
=;wlan0;IPv4;Auspix-Pixel\0328;_auspix._tcp;local;pixel8.local;192.168.0.105;48210;
=;wlan0;IPv4;Auspix-Pixel\0328;_auspix._tcp;local;pixel8.local;192.168.0.105;48210;
=;wlan0;IPv6;Auspix-Pixel\0328;_auspix._tcp;local;pixel8.local;fe80::1234;48210;
=;wlan0;IPv4;Loopback;_auspix._tcp;local;localhost;127.0.0.1;48210;
=;wlan0;IPv4;Auspix-Galaxy;_auspix._tcp;local;galaxy.local;192.168.0.120;48210;"ver=1"
`
	devs := ParseAvahiBrowse(sample)
	if len(devs) != 2 {
		t.Fatalf("got %d devices, want 2: %+v", len(devs), devs)
	}

	if devs[0].Name != "Auspix-Pixel 8" || devs[0].Host != "192.168.0.105" || devs[0].Port != 48210 {
		t.Fatalf("unexpected device 0: %+v", devs[0])
	}
	if devs[1].Name != "Auspix-Galaxy" || devs[1].Host != "192.168.0.120" || devs[1].Port != 48210 {
		t.Fatalf("unexpected device 1: %+v", devs[1])
	}
}
