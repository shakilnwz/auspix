import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const source = readFileSync(new URL("../Model.js", import.meta.url), "utf8");
const Model = new Function(
  source + "; return { normalizeDirection, sanitizeText, validatePin, extractHost, defaultState, parseState, parseScan, validateWifiHost };"
)();

test("normalizeDirection handles valid and invalid directions", () => {
  assert.equal(Model.normalizeDirection("speaker"), "speaker");
  assert.equal(Model.normalizeDirection("MIC"), "mic");
  assert.equal(Model.normalizeDirection("both"), "both");
  assert.equal(Model.normalizeDirection("bogus"), "speaker");
  assert.equal(Model.normalizeDirection(""), "speaker");
});

test("validatePin handles empty, formatted 6-digit, and invalid PINs", () => {
  assert.deepEqual(Model.validatePin(""), { valid: true, pin: "" });
  assert.deepEqual(Model.validatePin("482 913"), { valid: true, pin: "482913" });
  assert.deepEqual(Model.validatePin("482-913"), { valid: true, pin: "482913" });
  assert.equal(Model.validatePin("12345").valid, false);
  assert.equal(Model.validatePin("12a456").valid, false);
  assert.equal(Model.validatePin("1234567").valid, false);
});

test("extractHost strips optional port cleanly", () => {
  assert.equal(Model.extractHost("192.168.0.105:48210"), "192.168.0.105");
  assert.equal(Model.extractHost("192.168.0.105"), "192.168.0.105");
  assert.equal(Model.extractHost(""), "");
});

test("sanitizeText neutralizes markup-shaped input and control characters", () => {
  const malicious = '<img src="https://example.invalid/tracker">\n\t<b>Pixel & Phone</b>';
  const safe = Model.sanitizeText(malicious, 80);
  assert.equal(safe.includes("<"), false);
  assert.equal(safe.includes(">"), false);
  assert.equal(safe.includes("&"), false);
  assert.equal(safe.includes("\n"), false);
  assert.equal(safe.includes("\t"), false);
  assert.ok(safe.includes("Pixel + Phone"));
});

test("sanitizeText clamps overly long strings", () => {
  const longText = "A".repeat(120);
  const safe = Model.sanitizeText(longText, 80);
  assert.equal(safe.length, 80);
  assert.ok(safe.endsWith("\u2026"));
});

test("parseState handles awaiting_approval, direction, and malformed JSON", () => {
  assert.deepEqual(Model.parseState(""), Model.defaultState());
  assert.deepEqual(Model.parseState("{not json"), Model.defaultState());

  const pending = Model.parseState(JSON.stringify({
    status: "awaiting_approval",
    mode: "wifi",
    direction: "both",
    target: "192.168.0.105:48210"
  }));
  assert.equal(pending.status, "awaiting_approval");
  assert.equal(pending.direction, "both");

  const parsed = Model.parseState(JSON.stringify({
    status: "connected",
    mode: "wifi",
    direction: "mic",
    target: "192.168.0.105:48210",
    deviceName: "<script>alert(1)</script>",
    error: "",
    sampleRate: 48000,
    channels: 2,
    pid: 1234
  }));

  assert.equal(parsed.status, "connected");
  assert.equal(parsed.mode, "wifi");
  assert.equal(parsed.direction, "mic");
  assert.equal(parsed.deviceName.includes("<"), false);

  const unknownStatus = Model.parseState(JSON.stringify({ status: "bogus", mode: "bt", direction: "nope" }));
  assert.equal(unknownStatus.status, "disconnected");
  assert.equal(unknownStatus.mode, "");
  assert.equal(unknownStatus.direction, "speaker");
});

test("parseScan bounds collection sizes, sanitizes labels, and filters savedPins", () => {
  const manyUsb = Array.from({ length: 30 }, (_, i) => ({
    serial: `SER${i}`,
    state: "device",
    model: `Pixel_${i}_<b>`
  }));
  const scan = Model.parseScan(JSON.stringify({
    usb: manyUsb,
    wifi: [
      { name: 'Auspix-<img src="x">', host: "192.168.0.105", port: 48210 },
      { name: "InvalidPort", host: "192.168.0.106", port: 70000 }
    ],
    config: {
      lastMode: "usb",
      lastDirection: "mic",
      lastWifiHost: "192.168.0.105",
      lastPort: 48210,
      savedPins: {
        "192.168.0.105": "482913",
        "192.168.0.106": "badpin"
      }
    },
    apkExists: true
  }));

  assert.equal(scan.usb.length, 16);
  assert.equal(scan.usb[0].label.includes("<"), false);
  assert.equal(scan.usb[0].label.includes("_"), false);
  assert.equal(scan.wifi.length, 1);
  assert.equal(scan.wifi[0].name.includes("<"), false);
  assert.equal(scan.apkExists, true);
  assert.equal(scan.lastWifiHost, "192.168.0.105");
  assert.equal(scan.lastDirection, "mic");
  assert.deepEqual(scan.savedPins, { "192.168.0.105": "482913" });
});

test("validateWifiHost accepts valid IPs/hosts and rejects unsafe strings", () => {
  assert.deepEqual(Model.validateWifiHost("192.168.0.105"), {
    valid: true,
    host: "192.168.0.105",
    port: 48210,
    target: "192.168.0.105"
  });

  assert.deepEqual(Model.validateWifiHost("192.168.0.105:49000"), {
    valid: true,
    host: "192.168.0.105",
    port: 49000,
    target: "192.168.0.105:49000"
  });

  for (const bad of ["", "   ", "192.168.0.1;rm", "192.168.0.1:0", "192.168.0.1:70000", "bad host", "-bad", "a/b"]) {
    assert.equal(Model.validateWifiHost(bad).valid, false, `Expected invalid for ${bad}`);
  }
});
