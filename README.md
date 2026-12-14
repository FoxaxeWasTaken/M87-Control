<p align="center">
  <img src="docs/logo.png" width="96" alt="M87 Control logo">
</p>

<h1 align="center">M87 Control</h1>

<p align="center">
  A lightweight Windows tray app for the <b>Royal Kludge RK M87</b> keyboard.<br>
  Keeps the screen clock and volume in sync, and controls lighting, debounce and sleep without the official software.
</p>

<p align="center">
  <img alt="Windows 10/11" src="https://img.shields.io/badge/Windows-10%20%7C%2011-0a0a0b?logo=windows&logoColor=d4af37">
  <img alt="Go" src="https://img.shields.io/badge/Go-1.24-0a0a0b?logo=go&logoColor=d4af37">
  <img alt="License: MIT" src="https://img.shields.io/badge/license-MIT-0a0a0b?labelColor=d0142f">
  <img alt="Languages" src="https://img.shields.io/badge/UI-English%20%7C%20Fran%C3%A7ais-0a0a0b">
</p>

<p align="center">
  <img src="docs/screenshots/clock.png" width="24%" alt="Clock tab">
  <img src="docs/screenshots/screen.png" width="24%" alt="Screen tab">
  <img src="docs/screenshots/lighting.png" width="24%" alt="Lighting tab">
  <img src="docs/screenshots/keyboard.png" width="24%" alt="Keyboard tab">
</p>

---

## Why

The RK M87's little screen shows the time and the system volume, but its clock drifts quickly and the volume only updates when the official software is running. M87 Control is a small app that sits in the system tray and keeps both right, with a clean UI in the keyboard's own colors.

## Features

- **Clock sync**: sends the PC's time to the keyboard on a schedule (presets from 1 min to 24 h, or any custom duration up to 7 days), as soon as the keyboard is plugged in or woken up, or on demand. Automatic sync can be turned off. The time is sent on the exact second boundary.
- **Volume on the screen**: mirrors the Windows master volume (and mute) live, every 1 / 5 / 15 min or a custom duration, or not at all. The app shows the volume instantly; the keyboard gets it once the knob is released.
- **Custom screen image**: drop any animated GIF or picture (up to 100 frames), choose fill / fit / stretch, preview it, and send it to the 240 × 135 screen over the USB cable, with progress, time left and cancel. Long GIFs can be sent with every 2nd or 3rd frame to cut the upload time (the animation keeps its length). The last image sent is remembered (the keyboard can't be read back) and can be exported.
- **Lighting**: live animated preview of the keyboard, 17 built-in effects, 7 preset colors, multicolor or any custom color, brightness and speed.
- **Keyboard settings**: key debounce (Gaming 1 ms / Office 4 ms), wireless sleep delay and the **screen page** (clock or your image/GIF). Current settings are read from the keyboard, with a ↻ button to reload them.
- **Connection status**: USB cable, 2.4 GHz dongle, Bluetooth, or *dongle plugged in but keyboard off/asleep*. Over Bluetooth the M87 doesn't expose its configuration interface, so the app only shows the status there.
- **Tray app**: lives in the notification area, optional start with Windows, one-click sync from the tray menu.
- **English / Français**, switchable at any time.
- No admin rights, no background service, no telemetry. A single ~6 MB executable.

### Support by connection

| | USB cable | 2.4 GHz dongle | Bluetooth |
|---|:---:|:---:|:---:|
| Connection detection | ✅ | ✅ (incl. keyboard off) | ✅ |
| Clock & volume | ✅ | ✅ | ❌ |
| Lighting & settings | ✅ | ✅ | ❌ |
| Screen image / GIF | ✅ | ❌ | ❌ |

✅ works (verified on real hardware) · ❌ not possible: image uploads need the USB cable, and over Bluetooth the keyboard doesn't expose its configuration interface at all

Developed with an RK M87 reporting USB IDs `258A:01D6` (cable) and `258A:0150` (dongle). Other M87 revisions (`01A2`…) use the same protocol and should work.

## Install

1. Download **`M87-Control-Setup.exe`** from the [latest release](../../releases/latest).
2. Run it. Windows SmartScreen may warn because the installer is not code-signed: click **More info → Run anyway**.
3. The app opens and its icon appears in the system tray (in the hidden icons by default; drag it to the taskbar to keep it visible).

> Close the official RK software while using M87 Control: both cannot talk to the keyboard at the same time.

The settings window uses Microsoft Edge WebView2, which ships with Windows 11 and up-to-date Windows 10.

**Uninstall**: *Settings → Apps → Installed apps → M87 Control*.

## How it works

The M87 exposes a vendor-defined HID interface. M87 Control talks to it directly through the Windows HID API (SetupAPI + `hid.dll`), without any driver:

- **USB cable**: 520-byte feature reports, report ID `0x09`.
- **2.4 GHz dongle**: 20-byte output/input reports, report ID `0x13`, 14-byte payload chunks + checksum. Command `0x07` asks the dongle whether the keyboard is awake.
- **Screen**: command `0x0B` carries date, time and volume in one 14-byte payload. That's why every volume update also refreshes the clock.
- **Screen image**: GIFs are decoded in the UI by a small built-in decoder (WebView2 pages loaded from memory don't get `ImageDecoder`), framed and encoded as 240 × 135 RGB565 (big-endian), then streamed with `0x0D` (start / finish / abort) and `0x0C` (512-byte pages with an inverted checksum). Each frame is 127 pages and the screen controller acknowledges every page through an input report, so the keyboard sets the pace: count roughly 25 s per frame.
- **Lighting / settings**: 128-byte profile (`0x04` write / `0x84` or `0x44` read) and a 420-byte color table. Mapped bytes include debounce (2–3), effect (6–10), sleep (24), displayed screen page (51: 1 = clock, 2 = image) and screen language (53: 0 = Chinese, 1 = English; the keyboard reports it but ignores writes, so the app doesn't change it); a valid profile ends with `5a a5`. The other bytes are undocumented, so M87 Control only changes the ones it knows and refuses to write unless it has first read an intact profile (*Keyboard → Support → Raw profile* dumps it as hex to help map new settings).

All I/O is asynchronous with timeouts, so an unresponsive keyboard can never freeze the app. Protocol constants and packet builders live in [`protocol.go`](protocol.go) and are covered by unit tests.

## Build from source

Requirements: Go 1.24+, `windres` (MinGW binutils) and NSIS. Works natively on Windows or by cross-compiling from Linux:

```bash
# Debian/Ubuntu
sudo apt install golang binutils-mingw-w64-x86-64 nsis
./build.sh
```

This produces `M87Control.exe` and `M87-Control-Setup.exe`.

| File | Role |
|---|---|
| `protocol.go` | Packet formats, lighting profile encode/decode (platform-independent, tested) |
| `hid_windows.go` | HID enumeration, connection detection, async I/O with timeouts |
| `main_windows.go` | Tray icon, schedulers, WebView2 window and JS bindings |
| `ui.html` | The whole settings UI (HTML/CSS/JS, embedded in the exe) |
| `i18n.go` | English/French strings for the tray, notifications and errors |
| `screen_windows.go` | Remembers the last screen image and exports it (native Save dialog) |
| `system_windows.go` | Windows volume (Core Audio), config, autostart, log |
| `installer.nsi` | Per-user NSIS installer |

Logs and settings are stored in `%APPDATA%\M87 Control`.

## Troubleshooting

- **"Keyboard not detected"**: use the USB cable or the dongle; check that the official RK software is closed.
- **Dongle: "keyboard off"**: the keyboard is asleep or off. Press any key.
- **Lighting doesn't change**: open the *Keyboard* tab → *Diagnostics → Copy* and paste the result in an [issue](../../issues).
- **GIF upload takes a long time**: that's the keyboard acknowledging every 512-byte page. Send every 2nd or 3rd frame, or use a shorter GIF. The estimated time is shown before sending; the per-chunk timing of each upload is written to `%APPDATA%\M87 Control\journal.txt`.

## Credits

- Protocol based on the excellent reverse-engineering work in [rkm87-linux](https://github.com/vyrgozunqk/rkm87-linux) (MIT).
- [Kludge Knight](https://github.com/vinc3m1/kludgeknight) was a useful reference for the RK keyboard family.

## Disclaimer

This is an unofficial project, not affiliated with, endorsed by or connected to Royal Kludge. Use at your own risk.

## License

[MIT](LICENSE) © Axel
