# MediaBatch

A fast, lightweight, cross-platform desktop application for batch downloading videos, playlists, and audio — built with **Go** and **Wails**.

## Features

- **Multi-threaded downloading** — accelerated parallel downloads (`-N 8`) powered by `yt-dlp` and `ffmpeg`.
- **Zero-config first run** — automatically downloads and configures `yt-dlp` and `ffmpeg` in the background on first launch.
- **Built-in YouTube Sign-In** — click **Sign in to YouTube** once to unlock private playlists (e.g. Liked Videos, Watch Later) and age-restricted videos without browser extensions or manual cookie files.
- **Silent background mode & System Tray** — runs cleanly with no console popups; close or click **Hide to Tray** to keep downloads running quietly in the background.
- **Format & quality selector** — choose between Best Available, 1080p, 720p, or MP3 audio extraction.

## Download

Grab the latest pre-built binary for **Windows**, **Linux**, or **macOS** from the [Releases](https://github.com/x-core-lab/mediabatch/releases/latest) page.

> **Note for Windows users (SmartScreen):** Because MediaBatch is an unsigned open-source binary compiled directly via GitHub Actions, Windows Defender SmartScreen may display an unrecognized app warning on first launch. Click **More info** → **Run anyway** to start the app.

## Tech Stack

- **Backend:** Go (Golang)
- **Desktop Framework:** Wails v2
- **Engine:** `yt-dlp` + `ffmpeg`
- **CI/CD:** GitHub Actions (automated cross-platform builds & releases)

## Building from Source

```bash
git clone [https://github.com/x-core-lab/mediabatch.git](https://github.com/x-core-lab/mediabatch.git)
cd mediabatch
wails build -clean
```
