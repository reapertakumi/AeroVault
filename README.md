# AeroVault

A small, fast self-hosted cloud for the Raspberry Pi 5. One Go binary, SQLite, Docker Compose.

- Dark, visual web UI: thumbnail grid or list view, real file/folder icons, drag-and-drop upload (files and whole folders), drag items onto folders to move them, multi-select, search across all folders
- **Photos & videos** timeline grouped by month, a full-screen viewer (swipe/arrow keys) for photos, videos, audio, PDFs and text files
- Thumbnails made on the Pi in pure Go (EXIF rotation, memory-capped so big phone photos can't exhaust RAM); video posters are captured by your browser once and cached
- Chunked parallel uploads with retry; uploads keep the file's original date
- WebDAV at `/dav/` with a setup page in the UI (Windows Explorer, macOS Finder, iOS Files, Android apps, rclone)
- Multi-user: the first account is admin, the admin creates the others, optional per-user quotas
- Backups: nightly incremental snapshots, a "Backup now" button, `.tar.zst` download, optional rclone push to S3/B2/Drive
- About 15 MB image, about 20–30 MB RAM idle

Every push to GitHub is tested. Images for `linux/arm64` are published to `ghcr.io/reapertakumi/aerovault` as `:latest` (from `main`) and `:experimental` (from the `experimental` branch), plus `:X.Y.Z` for `vX.Y.Z` tags. To try experimental builds, use `image: ghcr.io/reapertakumi/aerovault:experimental` in `docker-compose.yml`.

## Why Go + SQLite

| | Choice | Why |
|---|---|---|
| Language | **Go** | Static binary, ~20 MB RAM, streaming I/O with almost no CPU, quick arm64 cross-compile, mature WebDAV library. Rust would save a few MB at most. |
| Database | **SQLite** (WAL) | Stores only users, sessions and the backup log. Your files are plain files on disk. There's no extra database server: PostgreSQL alone uses 50–100 MB RAM. `VACUUM INTO` takes consistent backups while the app runs. |

## Install on the Pi

```bash
mkdir -p ~/aerovault && cd ~/aerovault
curl -fsSLO https://raw.githubusercontent.com/reapertakumi/AeroVault/main/docker-compose.yml
mkdir -p data backups && sudo chown -R 1000:1000 data backups
docker compose pull && docker compose up -d
```

Open `http://<pi-ip>:8080`. The first visit asks you to create the admin account.

Update to the newest build:

```bash
docker compose pull && docker compose up -d
```

### Settings (environment)

| Variable | Default | Meaning |
|---|---|---|
| `AV_ADDR` | `:8080` | Listen address |
| `AV_DATA_DIR` | `/data` | Database + files |
| `AV_BACKUP_DIR` | `/backups` | Snapshot destination |
| `AV_BACKUP_TIME` | `03:00` | Daily snapshot time (uses `TZ`), or `off` |
| `AV_BACKUP_KEEP` | `7` | Snapshots kept |
| `AV_SECURE_COOKIE` | `false` | Force the `Secure` cookie flag (use with HTTPS) |
| `AV_TRUST_PROXY` | `false` | Trust `X-Forwarded-For/Proto/Host` from a reverse proxy |
| `AV_MAX_CHUNK_MB` | `64` | Max size of one upload chunk request |

Put AeroVault behind a reverse proxy with HTTPS (Caddy, Nginx Proxy Manager, Cloudflare Tunnel) before exposing it to the internet. Then set `AV_SECURE_COOKIE=true` and `AV_TRUST_PROXY=true`, and raise the proxy's body size limit to at least 64 MB.

### CLI

```bash
docker compose exec aerovault /aerovault create-admin alice 'a-long-password'
docker compose exec aerovault /aerovault reset-password alice 'new-password'
docker compose exec aerovault /aerovault backup
docker compose exec aerovault /aerovault version
docker compose exec aerovault /aerovault bench    # how fast this Pi makes photo thumbnails
```

## WebDAV

URL: `http://<pi-ip>:8080/dav/`. Log in with your normal username and password.

- **rclone:** `rclone config` → type `webdav`, vendor `other`, url as above
- **macOS Finder:** Go → Connect to Server → the URL
- **Windows Explorer:** "Map network drive" → the URL. Windows only allows Basic auth over **HTTPS** by default. Either use HTTPS via a reverse proxy, or set `BasicAuthLevel` to `2` under `HKLM\SYSTEM\CurrentControlSet\Services\WebClient\Parameters` and restart the WebClient service.
- **Android/iOS:** any WebDAV client (e.g. Solid Explorer, Documents by Readdle)

## Thumbnails

Thumbnails and previews are cached in `./data/thumbs/`. They are not part of backups and can be deleted at any time; they are rebuilt on demand. JPEG, PNG, GIF and WebP get server-side thumbnails. AVIF/HEIC are shown by browsers that support them. Videos play directly in the browser. Tested in Chromium: H.264 (MP4, MOV, MKV), VP9 and AV1 play; AVI/XviD does not (you get a download button). HEVC/H.265, the iPhone default, only shows a picture in Safari or in Chrome/Edge on computers with hardware HEVC decoding; elsewhere the viewer explains this and plays the sound. MKV files with AC3/DTS audio play without sound in Chrome.

## Icons

UI icons are [Lucide](https://lucide.dev) (ISC), file and folder icons are [Material Icon Theme](https://github.com/material-extensions/vscode-material-icon-theme) (MIT), bundled into `internal/web/static/icons.svg` by `scripts/build-icons.mjs`. See `THIRD_PARTY_LICENSES.md`.

## Backups

Each snapshot is a folder in `./backups/<date_time>/`:

```
aerovault.db   consistent copy of the database
files/<userID>/...   full copy of every user's files
```

Files that haven't changed since the previous snapshot are **hard links**, so each snapshot looks like a full copy but only stores what changed. Deleting old snapshots never breaks newer ones. Point `./backups` at a USB drive formatted ext4 for real safety (exFAT works, but without hard links every snapshot is a full copy).

- **Scheduled:** daily at `AV_BACKUP_TIME`, keeping the last `AV_BACKUP_KEEP`
- **Manual:** Admin → Backups → *Backup now*. Any snapshot can be downloaded as `.tar.zst`.
- **Remote (off-site):** put an `rclone.conf` with a remote called `remote` into `./rclone/`, then run `docker compose --profile remote up -d`. Every 6 hours the newest snapshot is mirrored to `remote:aerovault-backups/current`. Files changed or deleted since the last sync are kept under `history/`.

### Restore

```bash
docker compose stop aerovault
mv data data.old                          # keep the broken copy until you're sure
mkdir data
cp -a backups/<snapshot>/aerovault.db data/
cp -a backups/<snapshot>/files data/
sudo chown -R 1000:1000 data
docker compose start aerovault
```

From a downloaded archive: `tar --zstd -xf aerovault-<snapshot>.tar.zst`, then copy the files the same way.

## Migrating from OxiCloud

1. Create the same users in AeroVault (Admin → Users). Note each user's id from `data/files/` (the first admin is `1`).
2. Copy the files into the user's folder, e.g. `sudo cp -a /path/to/oxicloud/storage/<user>/. data/files/1/`, then run `sudo chown -R 1000:1000 data`.
   You can also upload everything over WebDAV with `rclone copy`.
3. Stop OxiCloud and its PostgreSQL container once you've checked everything is there.

## Development

```bash
docker compose build               # local image for your machine's arch
docker compose up
# tests (no Go install needed)
docker run --rm -v "$PWD:/src" -w /src golang:1.26 go test ./...
```

Layout: `cmd/aerovault` (entry), `internal/{auth,backup,config,dav,db,files,web}`, with the UI in `internal/web/static` (embedded in the binary).
