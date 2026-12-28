<div align="center">
  <img src="assets/icon.svg" width="100" alt="LocalLink icon"/>
  <h1>LocalLink</h1>
  <p><strong>Your PC. Your Mac. One local network.</strong></p>
  <p>Native Windows desktop streaming, remote input and file transfer for Apple Silicon Macs.</p>
  <a href="https://github.com/gusev1alex/LocalLink/releases/latest"><img alt="Latest release" src="https://img.shields.io/github/v/release/gusev1alex/LocalLink?style=flat-square&color=b37b5e"/></a>
  <img alt="Windows x64" src="https://img.shields.io/badge/Windows-x64-343632?style=flat-square"/>
  <img alt="macOS Apple Silicon" src="https://img.shields.io/badge/macOS-Apple%20Silicon-343632?style=flat-square"/>
  <img alt="Go and Swift" src="https://img.shields.io/badge/Go%20%2B%20Swift-native-789581?style=flat-square"/>
  <p><a href="#download">Download</a> · <a href="#features">Features</a> · <a href="#interface">Interface</a> · <a href="#developer-mode">Developer mode</a> · <a href="#build">Build</a> · <a href="docs/START-HERE.md">Русская инструкция</a></p>
</div>

## About

LocalLink connects an interactive Windows desktop to an Apple Silicon Mac directly over a trusted LAN. It aims to keep latency low, preserve image quality and make desktop control and file transfers available in one native app. No account or cloud relay is needed for the connection.

<p align="center"><img src="assets/architecture.svg" alt="LocalLink architecture" width="850"/></p>

## Download

| Platform | Package |
| --- | --- |
| macOS · Apple Silicon | [LocalLink 0.11.14 · ZIP](https://github.com/gusev1alex/LocalLink/releases/download/v0.11.14/LocalLink-0.11.14-macOS-arm64.zip) |
| Windows · x64 | [LocalLink 0.11.14 · installer](https://github.com/gusev1alex/LocalLink/releases/download/v0.11.14/LocalLink-0.11.14-x64.exe) |
| Windows · portable + corresponding FFmpeg sources | [LocalLink 0.11.14 · ZIP](https://github.com/gusev1alex/LocalLink/releases/download/v0.11.14/LocalLink-0.11.14-Windows-x64.zip) |

[All releases](https://github.com/gusev1alex/LocalLink/releases) · [Release notes](docs/RELEASE-0.11.14.md) · [Signed manifest](https://github.com/gusev1alex/LocalLink/releases/download/v0.11.14/manifest.json) · [Manifest signature](https://github.com/gusev1alex/LocalLink/releases/download/v0.11.14/manifest.sig)

**First connection**

1. Install the Windows host and launch it in an ordinary signed-in Windows session.
2. Extract the Mac app and move it to Applications.
3. On the same trusted local network, pair the devices, compare the code on both screens and authorize only the required capabilities.
4. Choose the computer on Mac and connect using the Auto display profile. Use **Ctrl + Option + Shift + M** to open the session menu.

The Mac package is ad-hoc signed, not notarized; the Windows installer is not Authenticode signed. Preserve OS security checks. Drivers are not bundled. The previous 0.11.10 build needs a one-time manual installation before the signed update mechanism is available.

## Features

| Feature | Behavior |
| --- | --- |
| Native desktop | Windows capture with DXGI / D3D11 and NVENC, Mac decode with VideoToolbox. H.264 and HEVC; actual resolution and bit depth depend on hardware. |
| Remote control | Mouse and keyboard forwarding with explicit device permissions. |
| Sound | Desktop audio and microphone return path; requires compatible configured hardware/software. |
| File transfer | Direct local transfers, resumable downloads and SHA-256 checks. |
| Display profile | Auto profile follows the Mac display; virtual displays require a separate supported driver. |
| Appearance | Six monochrome, accent and multicolor themes; configurable accent and session panel opacity. |
| Diagnostics | Developer mode with timing plots, sample statistics and transferable timestamped diagnostic logs. |
| Updates | Automatic GitHub check and verified package download. User confirms installation; no background execution of downloads. |

## Interface

The main Mac and Windows pages use one native drawing module with embedded PT Serif. Two file panes show the local queue and paired transfer history. There is no remote filesystem browser.

The UI uses neutral backgrounds, restrained accents, soft depth, fine-grain texture and floating Screen and Files tabs. Both desktop shells keep settings in the same window.

<table>
<tr>
<td align="center"><img src="assets/screens/connections-2.png" alt="Light connections screen" width="430"/><br/><sub>Light · single accent</sub></td>
<td align="center"><img src="assets/screens/connections-3.png" alt="Dark connections screen" width="430"/><br/><sub>Dark · single accent</sub></td>
</tr>
<tr>
<td align="center"><img src="assets/screens/files-2.png" alt="File transfer" width="430"/><br/><sub>Files · transfer progress</sub></td>
<td align="center"><img src="assets/screens/settings-2.png" alt="Appearance settings" width="430"/><br/><sub>Settings · theme and panel opacity</sub></td>
</tr>
</table>

These previews use the shared 0.11.14 desktop renderer with synthetic data. [All six themes and design review](docs/INTERFACE.md).

Closing the window keeps LocalLink in the Mac menu bar or Windows notification area. Click the menu bar icon or right-click the tray icon for Settings, Stop, Check for Updates and Quit. Use Quit before replacing the app. A closed window can still receive authorized transfers.

## Developer mode

Open the gear → Diagnostics and display → Developer mode on Mac. Choose local or both devices before connecting. For Windows recording, authorize the same session ID on the host. Export matching logs after the session.

- **P50 (median):** half of measured values are at or below it.
- **P95:** 95% of samples are at or below it; useful for intermittent stalls.
- **P99:** 99% of samples are at or below it; highlights rarer spikes.

Frame intervals measure cadence, not mouse-to-screen delay. Packet counts include repeats. GPU load, physical scanout and full click-to-photon timing are not yet available in the overlay. See [recording instructions](docs/RELEASE-0.11.12.md).

### 0.11.14 performance checks

The Mac parser scans Annex B chunks in bulk. Auto uses the lower median of 4–6 recent RTT samples to avoid reacting to one spike. The existing two low-throughput windows and safe input handoff still apply. A queued heartbeat yields to real input. A stalled microphone pipe can discard unsent whole samples and reports those losses in developer mode.

| Synthetic Mac stage | 0.11.13 | 0.11.14 |
| --- | ---: | ---: |
| H.264 parse and sample creation, P50 / P95 | 41.21 / 64.88 µs | 16.08 / 33.25 µs |
| HEVC Main10 parse and sample creation, P50 / P95 | 27.29 / 38.33 µs | 9.79 / 17.00 µs |
| PCM retained after a single 70 ms burst at 48 kHz, initial lead | 62.5 ms | 30 ms |

Each codec used the same 24 synthetic 2560×1440 frames for 40 passes in both builds, with up to 32 KiB per read. Timing ends before decoding. Run `bash scripts/probe-latency.sh --parse-only` with FFmpeg installed. The audio test uses in-memory samples. Trimming a burst trades stale audio for a possible gap. Startup remains at 20 ms, with adaptive recovery up to 40 ms.

### Earlier measurements

| Measurement | Before | After |
| --- | ---: | ---: |
| H.264 frame preparation, synthetic Mac test (median) | 7.30 ms | 0.10 ms |
| HEVC frame preparation, synthetic Mac test (median) | 7.16 ms | 0.17 ms |
| Initial Mac audio queue, synthetic test | 40 ms | 20 ms |

The 0.11.12 video test uses 24 synthetic 2560×1440 frames per codec and a target cadence of 165 Hz. Decoder time itself increased slightly in this short test. These are isolated stage measurements, not gaming latency. Real Windows/Mac 0.11.14 streaming, gaming FPS, 10-bit capture, physical input and audio remain unverified.

## Network and security

Media, input and files travel directly using TLS with paired certificate fingerprints. Discovery uses UDP 43134; files and pairing TCP 43134; media/control TCP 43135; optional boot status UDP 43136. Do not expose the ports to the Internet. Remote control does not bypass Windows login.

Update checks are separate HTTPS requests to GitHub. The client verifies an Ed25519-signed manifest, version, platform, file size and SHA-256 before staging downloads. Installation remains explicit. Manifest signing is not an OS publisher signature.

## Build

- `cmd/` — Go host, client commands and release tooling.
- `internal/` — transport, authentication, diagnostics and update logic.
- `platform/mac/` — native SwiftUI/AppKit interface and VideoToolbox decoder.
- `scripts/` — build, packaging, diagnostics and verification.
- `docs/` — usage, release notes, build/release procedure and notices.

Apple Silicon Mac, Xcode Command Line Tools and Go 1.25+. Full Windows packaging also requires Zig and additional tools. See [complete Russian build and release guide](docs/BUILD-AND-RELEASE.ru.md).

```sh
git clone https://github.com/gusev1alex/LocalLink.git
cd LocalLink
go test ./internal/update ./internal/transfer -run 'TestReleaseChecks|TestRedirectAndVersions|TestUpdateWhileViewing'
bash scripts/build.sh
```

[Third-party notices](docs/THIRD-PARTY-NOTICES.md) · [FFmpeg licensing](https://ffmpeg.org/legal.html)

LocalLink is a public source repository; no separate project-wide software license has been declared here. Third-party components retain their respective licenses.
