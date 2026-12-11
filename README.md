# Auspix

Use your Android device as a desktop speaker over USB or Wi-Fi from Omarchy.

Auspix consists of three minimal components:
- **`daemon/`** (`auspix`): a Go CLI and detached audio daemon that creates a temporary PipeWire/PulseAudio virtual sink (`Auspix_Speaker`), captures 48 kHz 16-bit stereo PCM via `parec`, and streams it over TCP.
- **`plugin/`** (`shakilnwz.auspix`): an Omarchy shell bar widget that follows your theme and lets you connect or disconnect over USB or Wi-Fi.
- **`android/`** (`dev.auspix.speaker`): a lightweight Kotlin Android speaker app that listens on TCP port `48210`, advertises itself via mDNS (`_auspix._tcp.`), and plays audio through a low-latency foreground `AudioTrack`.

## Why Reverse TCP?

The Android app opens the listening TCP socket (`48210`) and the PC connects outward:
- **Over Wi-Fi**: Omarchy's active UFW firewall does not block outbound TCP connections, so zero firewall rules are required on your PC.
- **Over USB**: `auspix` forwards `127.0.0.1:48210` over `adb forward` and launches the Android app automatically.

## Quick Install

```bash
./install.sh
```

This builds `daemon/auspix` to `~/.local/bin/auspix`, copies the built Android APK (if present) to `~/.local/share/auspix/auspix.apk`, installs `plugin/` into `~/.config/omarchy/plugins/shakilnwz.auspix`, validates it, and places it on the right side of the Omarchy bar.

## Installing the Android App

If you haven't built the APK yet:

```bash
cd android
JAVA_HOME=$(mise where java@temurin-21.0.13.1+2.0.LTS) ANDROID_HOME=$HOME/Android/Sdk ./gradlew assembleDebug
```

Then install onto a USB-connected phone (with USB debugging enabled):

```bash
auspix install-apk
```

Or copy `~/.local/share/auspix/auspix.apk` (or `android/app/build/outputs/apk/debug/app-debug.apk`) to your phone and install it manually.

## Usage

### Omarchy Bar Widget
- **Left click**: open the Auspix popup panel to see detected USB/Wi-Fi devices, enter a phone IP address, install the APK, or connect/disconnect.
- **Right click**: toggle quick connect (using last target) / disconnect.
- **Keyboard inside panel**: `r` refreshes device scan, `Escape` closes the panel (or leaves the IP text field first).

### USB Mode
1. Enable **USB debugging** on your Android device and plug in the USB cable.
2. Click the USB device in the Auspix bar popup (or run `auspix connect --usb`).
3. Auspix sets up `adb forward`, launches the app if needed, and switches desktop audio to your phone.

### Wi-Fi Mode
1. Open **Auspix** on your Android phone (same Wi-Fi network) and tap **Start Speaker**.
2. Pick the discovered device in the Omarchy bar popup or enter the IP shown on the phone (e.g. `192.168.0.105`) and press `Enter` (or run `auspix connect --wifi 192.168.0.105`).

## CLI Commands

| Command | Description |
|---|---|
| `auspix connect --usb [serial]` | Stream audio to a USB-connected Android device |
| `auspix connect --wifi <host[:port]>` | Stream audio to an Android device over Wi-Fi |
| `auspix connect --last` | Reconnect to the last used target |
| `auspix disconnect` | Stop streaming and restore the previous audio sink |
| `auspix status [--json]` | Print live connection state |
| `auspix scan [--json]` | List detected USB and mDNS Wi-Fi devices |
| `auspix install-apk [--serial <id>]` | Install the Auspix APK over ADB |

## Building & Testing

```bash
# Go daemon unit + loopback tests
cd daemon && go test -race -v ./...

# Plugin JS model & sanitization tests
node plugin/test/test_model.mjs

# Android APK
cd android && ./gradlew assembleDebug
```
