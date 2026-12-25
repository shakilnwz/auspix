// Pure state parsing, validation, and markup sanitization for Auspix.
// Deliberately free of QML imports so unit tests can evaluate it in Node.js.

var MAX_DEVICES = 16;
var MAX_SAVED_PINS = 32;
var MAX_TEXT_LEN = 80;
var MAX_ERROR_LEN = 160;
var DEFAULT_PORT = 48210;
var DEFAULT_WEB_PORT = 48211;

function normalizeDirection(value) {
  var dir = String(value === undefined || value === null ? "" : value).toLowerCase().trim();
  if (dir === "mic" || dir === "both" || dir === "speaker") {
    return dir;
  }
  return "speaker";
}

function sanitizeText(value, maxLen) {
  var limit = maxLen && maxLen > 0 ? maxLen : MAX_TEXT_LEN;
  var str = String(value === undefined || value === null ? "" : value);
  // Strip ASCII control characters and neutralize markup delimiters so dynamic
  // device names or error lines can never activate Qt.AutoText rich-text sinks.
  str = str.replace(/[\x00-\x1f\x7f]/g, " ");
  str = str.replace(/</g, "\u2039").replace(/>/g, "\u203a").replace(/&/g, "+");
  str = str.replace(/\s+/g, " ").trim();
  if (str.length > limit) {
    str = str.slice(0, limit - 1) + "\u2026";
  }
  return str;
}

function validatePin(raw) {
  var text = String(raw === undefined || raw === null ? "" : raw).trim().replace(/[\s-]+/g, "");
  if (text === "") {
    return { valid: true, pin: "" };
  }
  if (!/^\d{6}$/.test(text)) {
    return { valid: false, pin: "" };
  }
  return { valid: true, pin: text };
}

function extractHost(rawTarget) {
  var text = String(rawTarget === undefined || rawTarget === null ? "" : rawTarget).trim();
  if (!text) return "";
  var idx = text.indexOf(":");
  if (idx !== -1 && text.indexOf(":", idx + 1) === -1) {
    return text.slice(0, idx);
  }
  return text;
}

function sanitizeWebUrl(raw) {
  var str = String(raw === undefined || raw === null ? "" : raw).trim();
  if (!str || str.length > 120) return "";
  if (/[\x00-\x1f\x7f\s<>"'&]/.test(str)) return "";
  if (!/^https?:\/\/[A-Za-z0-9._:\[\]-]+(?::\d{1,5})?(?:\/[^\s<>"'&]*)?$/.test(str)) {
    return "";
  }
  return str;
}

function extractWebPort(rawUrl) {
  var clean = sanitizeWebUrl(rawUrl);
  if (!clean) return DEFAULT_WEB_PORT;
  var m = clean.match(/^https?:\/\/[^\/]+:(\d{1,5})(?:\/|$)/);
  if (!m) return DEFAULT_WEB_PORT;
  var p = Number(m[1]);
  if (!isFinite(p) || p < 1 || p > 65535) return DEFAULT_WEB_PORT;
  return Math.floor(p);
}

function ufwSubnetForUrl(rawUrl) {
  var clean = sanitizeWebUrl(rawUrl);
  var m = clean.match(/^https?:\/\/(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})(?::\d{1,5})?(?:\/|$)/);
  if (m) {
    var a = Number(m[1]);
    var b = Number(m[2]);
    if (a === 10) return "10.0.0.0/8";
    if (a === 172 && b >= 16 && b <= 31) return "172.16.0.0/12";
    if (a === 192 && b === 168) return "192.168.0.0/16";
  }
  return "192.168.0.0/16";
}

function buildUfwAllowSpec(rawUrl) {
  var port = extractWebPort(rawUrl);
  var subnet = ufwSubnetForUrl(rawUrl);
  return {
    port: port,
    subnet: subnet,
    command: "sudo ufw allow proto tcp from " + subnet + " to any port " + port + " comment Auspix"
  };
}

function sanitizeWebQr(raw) {
  if (!Array.isArray(raw)) return [];
  var n = raw.length;
  if (n < 21 || n > 45) return [];
  var rows = [];
  for (var i = 0; i < n; i++) {
    var row = String(raw[i] === undefined || raw[i] === null ? "" : raw[i]);
    if (row.length !== n || !/^[01]+$/.test(row)) {
      return [];
    }
    rows.push(row);
  }
  return rows;
}

function defaultState() {
  return {
    status: "disconnected",
    mode: "",
    direction: "speaker",
    target: "",
    deviceName: "",
    error: "",
    sampleRate: 48000,
    channels: 2,
    webUrl: "",
    webPin: "",
    webQr: [],
    pid: 0
  };
}

function parseState(raw) {
  var fallback = defaultState();
  if (!raw || typeof raw !== "string") return fallback;
  var parsed;
  try {
    parsed = JSON.parse(raw);
  } catch (e) {
    return fallback;
  }
  if (!parsed || typeof parsed !== "object") return fallback;

  var status = String(parsed.status || "disconnected");
  if (
    status !== "disconnected" &&
    status !== "connecting" &&
    status !== "waiting" &&
    status !== "awaiting_approval" &&
    status !== "connected" &&
    status !== "error"
  ) {
    status = "disconnected";
  }

  var mode = String(parsed.mode || "");
  if (mode !== "usb" && mode !== "wifi" && mode !== "web") {
    mode = "";
  }

  var sampleRate = Number(parsed.sampleRate) || 48000;
  if (sampleRate < 8000 || sampleRate > 384000) sampleRate = 48000;

  var channels = Number(parsed.channels) || 2;
  if (channels !== 1 && channels !== 2) channels = 2;

  var pinCheck = validatePin(parsed.webPin);
  var webPin = (pinCheck.valid && pinCheck.pin.length === 6) ? pinCheck.pin : "";

  return {
    status: status,
    mode: mode,
    direction: normalizeDirection(parsed.direction),
    target: sanitizeText(parsed.target, MAX_TEXT_LEN),
    deviceName: sanitizeText(parsed.deviceName, MAX_TEXT_LEN),
    error: sanitizeText(parsed.error, MAX_ERROR_LEN),
    sampleRate: sampleRate,
    channels: channels,
    webUrl: sanitizeWebUrl(parsed.webUrl),
    webPin: webPin,
    webQr: sanitizeWebQr(parsed.webQr),
    pid: Number(parsed.pid) || 0
  };
}

function parseScan(raw) {
  var empty = {
    usb: [],
    wifi: [],
    lastMode: "",
    lastDirection: "speaker",
    lastWifiHost: "",
    lastPort: DEFAULT_PORT,
    lastUsbSerial: "",
    savedPins: {},
    apkExists: false,
    webSupported: false,
    adbError: ""
  };
  if (!raw || typeof raw !== "string") return empty;

  var parsed;
  try {
    parsed = JSON.parse(raw);
  } catch (e) {
    return empty;
  }
  if (!parsed || typeof parsed !== "object") return empty;

  var usb = [];
  if (Array.isArray(parsed.usb)) {
    for (var i = 0; i < parsed.usb.length && usb.length < MAX_DEVICES; i++) {
      var d = parsed.usb[i];
      if (!d || typeof d !== "object") continue;
      var serial = sanitizeText(d.serial, MAX_TEXT_LEN);
      if (!serial) continue;
      var model = sanitizeText(d.model, MAX_TEXT_LEN).replace(/_/g, " ");
      var product = sanitizeText(d.product, MAX_TEXT_LEN).replace(/_/g, " ");
      var state = sanitizeText(d.state || "device", 24);
      usb.push({
        serial: serial,
        state: state,
        label: model || product || serial
      });
    }
  }

  var wifi = [];
  if (Array.isArray(parsed.wifi)) {
    for (var j = 0; j < parsed.wifi.length && wifi.length < MAX_DEVICES; j++) {
      var w = parsed.wifi[j];
      if (!w || typeof w !== "object") continue;
      var host = sanitizeText(w.host, MAX_TEXT_LEN);
      var port = Number(w.port) || DEFAULT_PORT;
      if (!host || port < 1 || port > 65535) continue;
      wifi.push({
        name: sanitizeText(w.name, MAX_TEXT_LEN) || host,
        host: host,
        port: port
      });
    }
  }

  var cfg = (parsed.config && typeof parsed.config === "object") ? parsed.config : {};
  var lastPort = Number(cfg.lastPort) || DEFAULT_PORT;
  if (lastPort < 1 || lastPort > 65535) lastPort = DEFAULT_PORT;

  var savedPins = {};
  if (cfg.savedPins && typeof cfg.savedPins === "object") {
    var keys = Object.keys(cfg.savedPins);
    for (var k = 0; k < keys.length && k < MAX_SAVED_PINS; k++) {
      var pinHost = sanitizeText(keys[k], MAX_TEXT_LEN);
      var pinCheck = validatePin(cfg.savedPins[keys[k]]);
      if (pinHost && pinCheck.valid && pinCheck.pin !== "") {
        savedPins[pinHost] = pinCheck.pin;
      }
    }
  }

  return {
    usb: usb,
    wifi: wifi,
    lastMode: sanitizeText(cfg.lastMode, 16),
    lastDirection: normalizeDirection(cfg.lastDirection),
    lastWifiHost: sanitizeText(cfg.lastWifiHost, MAX_TEXT_LEN),
    lastPort: lastPort,
    lastUsbSerial: sanitizeText(cfg.lastUsbSerial, MAX_TEXT_LEN),
    savedPins: savedPins,
    apkExists: parsed.apkExists === true,
    webSupported: parsed.webSupported === true,
    adbError: sanitizeText(parsed.adbError, MAX_ERROR_LEN)
  };
}

function validateWifiHost(raw) {
  var text = String(raw === undefined || raw === null ? "" : raw).trim();
  if (!text) {
    return { valid: false, host: "", port: DEFAULT_PORT, target: "" };
  }
  if (/[\s\/\\<>;&|`$"'()\[\]{}]/.test(text)) {
    return { valid: false, host: "", port: DEFAULT_PORT, target: "" };
  }

  var host = text;
  var port = DEFAULT_PORT;
  var colonIdx = text.indexOf(":");
  if (colonIdx !== -1) {
    if (text.indexOf(":", colonIdx + 1) !== -1) {
      return { valid: false, host: "", port: DEFAULT_PORT, target: "" };
    }
    host = text.slice(0, colonIdx);
    var portStr = text.slice(colonIdx + 1);
    if (!/^\d{1,5}$/.test(portStr)) {
      return { valid: false, host: "", port: DEFAULT_PORT, target: "" };
    }
    port = Number(portStr);
    if (port < 1 || port > 65535) {
      return { valid: false, host: "", port: DEFAULT_PORT, target: "" };
    }
  }

  if (!host || host.length > 253 || host.charAt(0) === "-" || host.charAt(0) === ".") {
    return { valid: false, host: "", port: DEFAULT_PORT, target: "" };
  }
  if (!/^[A-Za-z0-9.-]+$/.test(host)) {
    return { valid: false, host: "", port: DEFAULT_PORT, target: "" };
  }

  return {
    valid: true,
    host: host,
    port: port,
    target: port === DEFAULT_PORT ? host : host + ":" + port
  };
}
