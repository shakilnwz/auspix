import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { createHmac } from "node:crypto";

const source = readFileSync(new URL("../Model.js", import.meta.url), "utf8");
const Model = new Function(
  source + "; return { normalizeDirection, sanitizeText, sanitizeWebUrl, sanitizeWebQr, extractWebPort, ufwSubnetForUrl, buildUfwAllowSpec, validatePin, extractHost, defaultState, parseState, parseScan, validateWifiHost };"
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
    apkExists: true,
    webSupported: true
  }));

  assert.equal(scan.usb.length, 16);
  assert.equal(scan.usb[0].label.includes("<"), false);
  assert.equal(scan.usb[0].label.includes("_"), false);
  assert.equal(scan.wifi.length, 1);
  assert.equal(scan.wifi[0].name.includes("<"), false);
  assert.equal(scan.apkExists, true);
  assert.equal(scan.webSupported, true);
  assert.equal(scan.lastWifiHost, "192.168.0.105");
  assert.equal(scan.lastDirection, "mic");
  assert.deepEqual(scan.savedPins, { "192.168.0.105": "482913" });

  assert.equal(Model.parseScan(JSON.stringify({ webSupported: false })).webSupported, false);
  assert.equal(Model.parseScan(JSON.stringify({})).webSupported, false);
  assert.equal(Model.parseScan("").webSupported, false);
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

test("parseState validates web mode, waiting status, webUrl, webPin, and webQr", () => {
  const validQr = Array.from({ length: 29 }, (_, r) =>
    Array.from({ length: 29 }, (_, c) => ((r + c) % 2 === 0 ? "1" : "0")).join("")
  );

  const waiting = Model.parseState(JSON.stringify({
    status: "waiting",
    mode: "web",
    direction: "speaker",
    target: "192.168.0.10:48211",
    webUrl: "http://192.168.0.10:48211",
    webPin: "482 913",
    webQr: validQr,
    pid: 42
  }));

  assert.equal(waiting.status, "waiting");
  assert.equal(waiting.mode, "web");
  assert.equal(waiting.webUrl, "http://192.168.0.10:48211");
  assert.equal(waiting.webPin, "482913");
  assert.equal(waiting.webQr.length, 29);

  // Reject unsafe URLs, malformed PINs, and invalid/non-square QR matrices.
  const bad = Model.parseState(JSON.stringify({
    status: "waiting",
    mode: "web",
    webUrl: "javascript:alert(1)",
    webPin: "12ab56",
    webQr: ["101", "010", "101"]
  }));
  assert.equal(bad.webUrl, "");
  assert.equal(bad.webPin, "");
  assert.deepEqual(bad.webQr, []);

  assert.equal(Model.sanitizeWebUrl('http://192.168.0.10:48211/<script>'), "");
  assert.equal(Model.sanitizeWebUrl("ftp://192.168.0.10:48211"), "");
  assert.deepEqual(Model.sanitizeWebQr(Array.from({ length: 21 }, () => "1".repeat(20))), []);
  assert.deepEqual(Model.sanitizeWebQr(Array.from({ length: 21 }, () => "x".repeat(21))), []);
});

test("web UI hmacSha256Hex matches Node crypto HMAC-SHA256", () => {
  const html = readFileSync(new URL("../../daemon/web/index.html", import.meta.url), "utf8");
  const start = html.indexOf("var SHA256_K = [");
  const end = html.indexOf("var hostLabel =");
  assert.ok(start !== -1 && end > start, "Could not locate SHA-256 / HMAC block in index.html");

  const hmacFn = new Function(html.slice(start, end) + "; return hmacSha256Hex;")();
  const vectors = [
    ["482913", "0123456789abcdef0123456789abcdef"],
    ["000000", "deadbeefcafebabe1122334455667788"],
    ["999999", "a".repeat(64)],
    ["" + "123456", "utf8-\u2713-nonce"]
  ];

  for (const [pin, nonce] of vectors) {
    const expected = createHmac("sha256", pin).update(nonce, "utf8").digest("hex");
    assert.equal(hmacFn(pin, nonce), expected, `HMAC mismatch for pin=${pin} nonce=${nonce}`);
  }
});

test("buildUfwAllowSpec derives safe RFC1918 subnet and bounded port", () => {
  assert.deepEqual(Model.buildUfwAllowSpec("http://192.168.0.104:48211"), {
    port: 48211,
    subnet: "192.168.0.0/16",
    command: "sudo ufw allow proto tcp from 192.168.0.0/16 to any port 48211 comment Auspix"
  });

  assert.deepEqual(Model.buildUfwAllowSpec("http://10.0.1.55:49000"), {
    port: 49000,
    subnet: "10.0.0.0/8",
    command: "sudo ufw allow proto tcp from 10.0.0.0/8 to any port 49000 comment Auspix"
  });

  assert.deepEqual(Model.buildUfwAllowSpec("http://172.20.10.2:48211"), {
    port: 48211,
    subnet: "172.16.0.0/12",
    command: "sudo ufw allow proto tcp from 172.16.0.0/12 to any port 48211 comment Auspix"
  });

  // Malicious / invalid input falls back strictly to safe defaults.
  assert.deepEqual(Model.buildUfwAllowSpec("http://192.168.0.1:48211;rm -rf /"), {
    port: 48211,
    subnet: "192.168.0.0/16",
    command: "sudo ufw allow proto tcp from 192.168.0.0/16 to any port 48211 comment Auspix"
  });
});
