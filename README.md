<div align="center">

# AeroVault

**Your own cloud for files, photos and videos, on a Raspberry Pi.**<br>
Small, fast and private: your files stay at home, as normal files on your own disk.

### [▶ Try the live demo](https://reapertakumi.github.io/AeroVault/)

It runs in your browser with made-up files. No account, no server, and nothing is saved.

[Install](#install) · [Android app](#android-app) · [Guide](docs/guide.md) · [What's new](CHANGELOG.md)

[![AeroVault's home page](docs/screenshots/home.jpg)](https://reapertakumi.github.io/AeroVault/)

</div>

## What it does

| | |
|---|---|
| **Files** | Drag and drop files and whole folders, edit notes and Markdown, search by name and inside documents, tags, folder colours, trash with Undo, older versions of changed files |
| **Photos and videos** | Timeline, albums, a map, and iPhone videos that play in every browser. Edit photos (filters, light, curves, text) and videos (trim, captions) |
| **Sharing** | Links with a password, an end date or a download limit. Links where others can only drop files in. Folders shared with other users |
| **On your phone** | Android app that backs up your photos by itself, a widget, *Share → AeroVault*, and files kept for offline |
| **On your computer** | A drive letter in Windows with one click, or WebDAV in Finder, Explorer, iOS Files and rclone |
| **Safe** | Nightly backups that are test-restored, an encrypted copy off-site, 2-step login, passkeys, HTTPS, and a guard against ransomware |
| **Light** | About 25-45 MB of memory when idle, and a 30 MB image |

## A look around

| Photos | Photo editor |
|---|---|
| ![Photos by month](docs/screenshots/photos.jpg) | ![Photo editor with filters](docs/screenshots/photo-editor.jpg) |
| **Files** | **Video editor** |
| ![Folders and files](docs/screenshots/files.jpg) | ![Trimming a video](docs/screenshots/video-editor.jpg) |
| **Server health** | **Nine themes** |
| ![Temperature, memory, disks and backups](docs/screenshots/server.jpg) | ![Themes and colours](docs/screenshots/themes.jpg) |

<p align="center">
  <img src="docs/screenshots/phone-home.jpg" width="24%" alt="Home on a phone">
  <img src="docs/screenshots/phone-photos.jpg" width="24%" alt="Photos on a phone">
  <img src="docs/screenshots/phone-files.jpg" width="24%" alt="Files on a phone">
  <img src="docs/screenshots/phone-viewer.jpg" width="24%" alt="A photo on a phone">
</p>

## Install

You need [Docker](https://docs.docker.com/engine/install/) on a Raspberry Pi (made for the Pi 5), a PC or a NAS. The right image is picked by itself: `arm64` for the Pi, `amd64` for PCs and most NAS devices, `arm/v7` for older 32-bit ARM.

```bash
mkdir -p ~/aerovault && cd ~/aerovault
curl -fsSLO https://raw.githubusercontent.com/reapertakumi/AeroVault/main/docker-compose.yml
mkdir -p data backups && sudo chown -R 1000:1000 data backups
docker compose pull && docker compose up -d
```

Open `http://<pi-ip>:8080` and create your admin account. That's it.

**HTTPS** and **SFTP** (for Samsung's My Files) are in `docker-compose.yml` too, commented out. Uncomment the port and the lines under `environment` for the one you want, then run `docker compose up -d`.

**Update** to the newest version, in the same folder:

```bash
docker compose pull && docker compose up -d
```

> [!IMPORTANT]
> Don't open ports 8080, 9999 or 2022 on your router. To use AeroVault away from home, turn on [Tailscale or Cloudflare Tunnel](docs/guide.md#access-from-outside): both are ready in the compose file.

## Android app

**[Download AeroVault.apk](https://github.com/reapertakumi/AeroVault/releases/download/android/AeroVault.apk)** (Android 10 or newer), open it, and type the address of your AeroVault. Turn on *Photo backup* and new photos go up by themselves. [More about the app](docs/guide.md#android-app)

## Guide

| Set up | Use | Look after |
|---|---|---|
| [Settings](docs/guide.md#settings-environment) | [WebDAV and Windows drive](docs/guide.md#webdav) | [Backups and restore](docs/guide.md#backups) |
| [Access from outside](docs/guide.md#access-from-outside) | [Videos and memory](docs/guide.md#videos) | [Updates](docs/guide.md#updates) |
| [HTTPS](docs/guide.md#https) | [File versions](docs/guide.md#file-versions) | [Storage and server health](docs/guide.md#storage-and-server-health) |
| [2-step login](docs/guide.md#2-step-login) | [Trash](docs/guide.md#trash) | [Start over](docs/guide.md#start-over-erase-everything) |

## Under the hood

One Go program with the web app inside it, SQLite for accounts and settings, and your files as plain files on disk. No other database or service is needed. [Why it is built like this](docs/guide.md#why-go--sqlite)

```bash
docker compose build                                                  # build it yourself
docker run --rm -v "$PWD:/src" -w /src golang:1.26 go test ./...      # run the tests
node demo/build.mjs site                                              # put the live demo together
```

`main` is published as `:latest`, the `experimental` branch as `:experimental` (with [its own app](https://github.com/reapertakumi/AeroVault/releases/tag/android-experimental)), and each version as `:X.Y.Z`. Icons and other parts made by others are listed in [THIRD_PARTY_LICENSES.md](THIRD_PARTY_LICENSES.md).
