# Auspix

Use your Android device as a desktop **speaker**, **microphone**, or **both** over USB or Wi-Fi from Omarchy.

Auspix consists of three minimal components:
- **`daemon/`** (`auspix`): a Go CLI and detached audio daemon that creates temporary PipeWire/PulseAudio virtual devices (`Auspix_Speaker` sink and/or `Auspix_Mic` source), captures/plays 48 kHz 16-bit PCM, and streams bidirectionally over a single TCP connection.
- **`plugin/`** (`shakilnwz.auspix`): an Omarchy shell bar widget that follows your theme and lets you choose `Speaker`, `Mic`, or `Both` and connect over USB or Wi-Fi.
- **`android/`** (`dev.auspix.speaker`): a lightweight Kotlin Android app that listens on TCP port `48210`, advertises itself via mDNS (`_auspix._tcp.`), guards Wi-Fi connections with a 6-digit PIN + per-PC Allow/Deny approval, plays incoming speaker audio with `AudioTrack`, and captures phone mic audio with `AudioRecord` (using `VOICE_COMMUNICATION` + Android's `AcousticEchoCanceler` and `NoiseSuppressor` when both speaker and mic are active).

## Security & Multi-Device Behavior

- **6-digit Wi-Fi PIN (HMAC-SHA256)**: Your phone generates a 6-digit PIN shown in the Android app (tap **New PIN** anytime to rotate it). The PC proves knowledge of the PIN via challenge-response (`HMAC-SHA256`) so the PIN is never sent in plaintext over Wi-Fi, and Auspix remembers the PIN per phone IP after connecting.
- **Allow / Deny for New PCs**: The first time a PC connects over Wi-Fi, your phone prompts **Allow PC to connect?** (both in the app and as an actionable notification) before any audio starts or any existing session is displaced. Once allowed, that PC is remembered under **Trusted PCs** (tap **Forget** anytime to clear trusted PCs).
- **USB Bypass**: Connections over USB (`adb forward` on `127.0.0.1`) rely on ADB authorization and connect without needing a PIN or prompt.
- **No UFW Firewall Rules Needed**: The Android app opens TCP port `48210` and your PC connects outward, so Omarchy's UFW firewall stays locked down.

## Quick Install

Install the latest release on Linux (`amd64` / `arm64`) without cloning the repository or installing Go:

```bash
curl -fsSL https://github.com/shakilnwz/auspix/releases/latest/download/install.sh | sh
```

To pin a specific release version:

```bash
curl -fsSL https://github.com/shakilnwz/auspix/releases/latest/download/install.sh | sh -s -- --version v1.2.0
```

This downloads the prebuilt static `auspix` binary, Omarchy plugin, and Android APK for your architecture, verifies SHA-256 checksums against `checksums.txt`, installs `auspix` to `~/.local/bin/auspix`, copies the APK to `~/.local/share/auspix/auspix.apk`, installs `plugin/` into `~/.config/omarchy/plugins/shakilnwz.auspix`, validates it, and places it on the right side of the Omarchy bar.

### Install from Source

```bash
git clone https://github.com/shakilnwz/auspix.git
cd auspix
./install.sh
```

This builds `daemon/auspix` with Go, installs the binary, APK copy, and Omarchy plugin, validates the plugin, and places it on the Omarchy bar.

## Installing the Android App (Prebuilt APK)

A prebuilt APK is already included in [`apk/auspix.apk`](apk/auspix.apk) and on [GitHub Releases](https://github.com/shakilnwz/auspix/releases/latest) — you do **not** need Android Studio or Gradle to use Auspix.

- **Over USB** (with USB debugging enabled):
  ```bash
  auspix install-apk
  ```
  (Or click **Install APK on phone** directly in the Omarchy bar popup.)
- **Manually on your phone**: download `auspix.apk` from [Releases](https://github.com/shakilnwz/auspix/releases/latest) (or copy `~/.local/share/auspix/auspix.apk` / `apk/auspix.apk`) and install it.

When prompted on Android, allow **Microphone** permission if you plan to use `Mic` or `Both` mode (speaker-only still works without microphone permission).

## Usage

### Omarchy Bar Widget
- **Left click**: open the Auspix popup panel to pick **Speaker / Mic / Both**, connect to USB or Wi-Fi devices, enter a phone IP + 6-digit PIN, or install the APK.
- **Right click**: toggle quick connect (using last target and direction) / disconnect.
- **Keyboard inside panel**: `r` refreshes device scan, `Escape` closes the panel (or leaves the IP/PIN text fields first).

### USB Mode
1. Enable **USB debugging** on your Android device and plug in the USB cable.
2. Pick **Speaker**, **Mic**, or **Both** in the Auspix bar popup and click **Connect** on the USB device (or run `auspix connect --usb --direction both`).
3. Auspix sets up `adb forward`, launches the app if needed, and switches your desktop speaker/microphone cleanly (restoring your previous devices on disconnect).

### Wi-Fi Mode
1. Open **Auspix** on your Android phone (same Wi-Fi network) and tap **Start Auspix**.
2. Pick the discovered device (or enter its IP) and the 6-digit PIN shown on your phone in the Omarchy bar popup, then click **Connect** (or run `auspix connect --wifi 192.168.0.105 --pin 482913 --direction mic`).
3. On a new PC, tap **Allow** on the phone when prompted. Subsequent connects from the same PC remember both trust and the PIN.

## CLI Commands

| Command | Description |
|---|---|
| `auspix connect --usb [serial] [--direction speaker\|mic\|both]` | Stream audio over USB (`adb forward`) |
| `auspix connect --wifi <host[:port]> [--pin 123456] [--direction speaker\|mic\|both]` | Stream audio over Wi-Fi |
| `auspix connect --last [--pin 123456] [--direction speaker\|mic\|both]` | Reconnect using last saved target |
| `auspix disconnect` | Stop streaming and restore previous sink/source |
| `auspix status [--json]` | Print live connection state |
| `auspix scan [--json]` | List detected USB and mDNS Wi-Fi devices |
| `auspix install-apk [--serial <id>]` | Install the Auspix APK over ADB |

## Building from Source & Testing

```bash
# Go daemon unit + auth + bidirectional loopback tests
cd daemon && go test -count=1 -race -v ./...

# Plugin JS model & sanitization tests
node plugin/test/test_model.mjs

# Rebuild the Android APK from source (optional)
cd android && JAVA_HOME=$(mise where java@temurin-21.0.13.1+2.0.LTS) ANDROID_HOME=$HOME/Android/Sdk ./gradlew assembleDebug
```
