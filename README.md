# Auspix

Use your Android device as a desktop **speaker**, **microphone**, or **both** over USB or Wi-Fi from Omarchy.

Auspix consists of three minimal components:
- **`daemon/`** (`auspix`): a Go CLI and detached audio daemon that creates temporary PipeWire/PulseAudio virtual devices (`Auspix_Speaker` sink and/or `Auspix_Mic` source), captures/plays 48 kHz 16-bit PCM, and streams bidirectionally over a single TCP connection.
- **`plugin/`** (`shakilnwz.auspix`): an Omarchy shell bar widget that follows your theme and lets you choose `Speaker`, `Mic`, or `Both` and connect over USB or Wi-Fi.
- **`android/`** (`dev.auspix.speaker`): a lightweight Kotlin Android app that listens on TCP port `48210`, advertises itself via mDNS (`_auspix._tcp.`), plays incoming speaker audio with `AudioTrack`, and captures phone mic audio with `AudioRecord` (using `VOICE_COMMUNICATION` + Android's `AcousticEchoCanceler` and `NoiseSuppressor` when both speaker and mic are active).

## Why Reverse TCP?

The Android app opens the listening TCP socket (`48210`) and the PC connects outward:
- **Over Wi-Fi**: Omarchy's active UFW firewall does not block outbound TCP connections, so zero firewall rules are required on your PC.
- **Over USB**: `auspix` forwards `127.0.0.1:48210` over `adb forward` and launches the Android app automatically.

## Quick Install

```bash
git clone https://github.com/shakilnwz/auspix.git
cd auspix
./install.sh
```

This builds `daemon/auspix` to `~/.local/bin/auspix`, installs the prebuilt Android APK (`apk/auspix.apk`) to `~/.local/share/auspix/auspix.apk`, installs `plugin/` into `~/.config/omarchy/plugins/shakilnwz.auspix`, validates it, and places it on the right side of the Omarchy bar.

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
- **Left click**: open the Auspix popup panel to pick **Speaker / Mic / Both**, connect to USB or Wi-Fi devices, enter a phone IP address, or install the APK.
- **Right click**: toggle quick connect (using last target and direction) / disconnect.
- **Keyboard inside panel**: `r` refreshes device scan, `Escape` closes the panel (or leaves the IP text field first).

### USB Mode
1. Enable **USB debugging** on your Android device and plug in the USB cable.
2. Pick **Speaker**, **Mic**, or **Both** in the Auspix bar popup and click **Connect** on the USB device (or run `auspix connect --usb --direction both`).
3. Auspix sets up `adb forward`, launches the app if needed, and switches your desktop speaker/microphone cleanly (restoring your previous devices on disconnect).

### Wi-Fi Mode
1. Open **Auspix** on your Android phone (same Wi-Fi network) and tap **Start Auspix**.
2. Pick the discovered device in the Omarchy bar popup or enter the IP shown on the phone (e.g. `192.168.0.105`) and press `Enter` (or run `auspix connect --wifi 192.168.0.105 --direction mic`).

## CLI Commands

| Command | Description |
|---|---|
| `auspix connect --usb [serial] [--direction speaker\|mic\|both]` | Stream audio over USB (`adb forward`) |
| `auspix connect --wifi <host[:port]> [--direction speaker\|mic\|both]` | Stream audio over Wi-Fi |
| `auspix connect --last [--direction speaker\|mic\|both]` | Reconnect using last saved target |
| `auspix disconnect` | Stop streaming and restore previous sink/source |
| `auspix status [--json]` | Print live connection state |
| `auspix scan [--json]` | List detected USB and mDNS Wi-Fi devices |
| `auspix install-apk [--serial <id>]` | Install the Auspix APK over ADB |

## Building from Source & Testing

```bash
# Go daemon unit + bidirectional loopback tests
cd daemon && go test -count=1 -race -v ./...

# Plugin JS model & sanitization tests
node plugin/test/test_model.mjs

# Rebuild the Android APK from source (optional)
cd android && JAVA_HOME=$(mise where java@temurin-21.0.13.1+2.0.LTS) ANDROID_HOME=$HOME/Android/Sdk ./gradlew assembleDebug
```
