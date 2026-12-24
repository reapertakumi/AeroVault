# AeroVault

A small, fast self-hosted cloud for the Raspberry Pi 5. One Go binary, SQLite, Docker Compose.

- **Home screen**: your starred files and folders, the newest photos and videos, and the files you added or changed most recently
- Dark, visual web UI: thumbnail grid or list view, real file/folder icons, drag-and-drop upload (files and whole folders; big folders start uploading while they are still being read, with a cancel button per file and Cancel all), drag items onto folders to move them, multi-select
- **Share links** for files and folders (password, expiry, download limit, uploads allowed), **file requests** where others can only drop files in, and **sharing with other users**; see everything under *Shared*
- **Photo albums** and a **photo map** of where your photos were taken (from the camera's GPS; map pictures from OpenStreetMap)
- **Activity** log: uploads, changes, moves, deletes and shares, from the web, WebDAV and the apps
- **Passkeys** (fingerprint, face, phone) as well as passwords, **sign-in alerts** to your phone through [ntfy](https://ntfy.sh), and a **ransomware guard** that stops a WebDAV device deleting or overwriting hundreds of files
- **Extract here** for zip files, **bulk rename** with preview, paste (Ctrl+V) to upload, and a one-click script to **use AeroVault as a Windows drive**
- **Photos & videos** timeline grouped by month, a full-screen viewer (swipe/arrow keys) for photos, videos, audio, PDFs and text files; zoom photos with the mouse wheel, pinch, double-click or +/−, and drag to look around
- Thumbnails made on the Pi in pure Go (EXIF rotation, memory-capped so big phone photos can't exhaust RAM), made in the background right after each upload so folders show pictures at once; video posters are taken from the file by your browser while it uploads
- Fast uploads: photos and other files up to 16 MB go in a single request, bigger files in parallel 16 MB chunks; several files at once, automatic retry, and if the connection drops (Wi-Fi out of reach) uploads wait and carry on by themselves; original file dates kept
- **Text editor with Markdown**: edit notes, config files and code in the browser (*New → Markdown note*, or *Edit* on any text file). Markdown gets a toolbar, live preview side by side, checklists you can tick, tables and code blocks; `.md` files open rendered in the viewer. Saving keeps the old copy as a version and warns if the file changed somewhere else meanwhile
- **Devices & sessions**: see every signed-in browser and phone, sign out a lost one, and a sign-in history with failed attempts (you are told about them when you sign in)
- **2-step login** with any authenticator app (Google/Microsoft Authenticator, 2FAS, Aegis, 1Password, Bitwarden), 10 one-time recovery codes, and **app passwords** for WebDAV
- **Update notice**: admins see when a newer image is out, with the list of changes and the command to update
- WebDAV at `/dav/` with a setup page in the UI (Windows Explorer, macOS Finder, iOS Files, Android apps, rclone)
- **Upload check**: after an upload every file is compared with the original on your computer (size and a content hash), so missing, cut-short or damaged files are found and can be sent again. *Check against my computer* on any folder (right-click) compares it with the same folder on your computer: missing, damaged, newer here or newer on AeroVault
- **Trash with Undo**: deleting (in the UI or over WebDAV) moves items to the trash (30 days by default, adjustable per user); the toast has an Undo button
- **File versions** like Syncthing: when a file is overwritten (web, WebDAV, apps that save by rename) the old copy is kept. Modes: off, trash can, simple (keep N) and staggered. Open **Versions…** on a file to preview, download or restore one
- **Storage page**: what is using your space by type (photos, videos, music, documents, archives), versions, trash, the largest files, disk space, and a duplicate finder
- **Server health** (admin): CPU, Pi temperature and throttling/under-voltage, memory against the container limit, disks, uptime and backup status, with plain-language warnings
- **HTTPS out of the box** next to HTTP, with a self-signed certificate you can download and trust once (so Windows WebDAV works without registry changes), or your own certificate
- **Settings**: nine themes (Midnight, Adapt, which takes its colours from the picture at the top, Light, System, Black, Nord, Forest, Sepia, High contrast), an accent colour, compact or roomy spacing, text size and corner style, saved to your account; each folder remembers grid or list and its sort order
- **Your own name, logo and wallpaper** (Server → Name and look) on the sign-in page, in the menu and at the top of every page
- **Tags** on files and folders, with a page per tag in the sidebar, and **auto-sort** rules (off until you turn them on in Settings) that move new files where they belong, like PDFs from Downloads into Documents/<year>
- **Folder colours and icons**: give any folder a colour and an icon (Color & icon… in its menu); they follow the folder when it is moved or renamed
- Multi-user: the first account is admin, the admin creates the others, optional per-user quotas
- **Search** across all folders: every word must match in any order, accents and capitals ignored, matches in folder names count; filter by type, date, size and folder. It also looks **inside files** (text, Markdown, CSV, code, Word, Excel, PowerPoint, OpenDocument) using a full-text index kept up to date in the background, so it stays fast with thousands of documents
- Backups: nightly incremental snapshots, a "Backup now" button, `.tar.zst` download, an **encrypted off-site copy** to any S3-compatible storage, optional rclone push to S3/B2/Drive. Every backup is **test-restored** automatically
- **Access from outside** safely with Tailscale or Cloudflare Tunnel (ready-made in `docker-compose.yml`), and a built-in check with speed test to confirm it works from your phone
- About 30 MB image (half of it ffmpeg, for videos), about 20–30 MB RAM idle

Every push to GitHub is tested. Images for `linux/arm64` are published to `ghcr.io/reapertakumi/aerovault` as `:latest` (from `main`) and `:experimental` (from the `experimental` branch), plus `:X.Y.Z` for `vX.Y.Z` tags. To try experimental builds, use `image: ghcr.io/reapertakumi/aerovault:experimental` in `docker-compose.yml`. The matching Android app is on the [android-experimental](https://github.com/reapertakumi/AeroVault/releases/tag/android-experimental) release.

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

Open `http://<pi-ip>:8080` (or `https://<pi-ip>:9999`). The first visit asks you to create the admin account.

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
| `AV_TRUST_PROXY` | `false` (`true` in docker-compose.yml) | Trust `X-Forwarded-For/Proto/Host` and `Cf-Connecting-Ip` from a reverse proxy. Only believed when the proxy connects from this machine or the local network, so nobody on the internet can fake them |
| `AV_MAX_CHUNK_MB` | `64` | Max size of one upload chunk request |
| `AV_HTTPS_ADDR` | `:9999` | HTTPS listen address, or `off` |
| `AV_HTTPS_PORT` | port of `AV_HTTPS_ADDR` | HTTPS port people use, if Docker maps it to another one |
| `AV_HTTP_PORT` | port of `AV_ADDR` | HTTP port people use, if Docker maps it to another one |
| `AV_TLS_HOSTS` | | Extra names and IPs for the self-signed certificate, comma-separated (e.g. `raspberrypi.local,192.168.1.50`) |
| `AV_TLS_CERT`, `AV_TLS_KEY` | | Use your own certificate and key (PEM files) instead of the self-signed one |
| `AV_HTTPS_REDIRECT` | `false` | Redirect every `http://` request to HTTPS |
| `AV_UPDATE_CHECK` | `true` | Ask GitHub twice a day whether a newer image is out (only the public API is contacted, nothing about your server is sent) |
| `AV_UPDATE_REPO` | `reapertakumi/aerovault` | Repository the images are built from, if you build your own |

Never forward ports 8080/9999 on your router. To reach AeroVault from outside, see [Access from outside](#access-from-outside).

### CLI

```bash
docker compose exec aerovault /aerovault create-admin alice 'a-long-password'
docker compose exec aerovault /aerovault reset-password alice 'new-password'
docker compose exec aerovault /aerovault backup
docker compose exec aerovault /aerovault offsite-restore /data/restore   # see Encrypted off-site copy
docker compose exec aerovault /aerovault version
docker compose exec aerovault /aerovault bench    # how fast this Pi makes photo thumbnails
```

## Access from outside

Two ready-made options in `docker-compose.yml`, both without opening anything on your router. Both need `AV_TRUST_PROXY: "true"` (the default in the compose file).

**Tailscale (recommended).** Private: only your own devices, signed in to your Tailscale account, can reach it. Real HTTPS certificate, WebDAV works, no upload limits.

1. Make a free account at tailscale.com and install the Tailscale app on your phone and computers.
2. In the Tailscale admin console → DNS, turn on **MagicDNS** and **HTTPS Certificates**.
3. On the Pi: `docker compose --profile tailscale up -d`, then `docker compose logs tailscale` and open the sign-in link (or put `TS_AUTHKEY=tskey-…` in a `.env` file next to `docker-compose.yml` first).
4. Open `https://aerovault.<your-tailnet>.ts.net`. WebDAV is the same address plus `/dav/`.

`tailscale/serve.json` forwards HTTPS to AeroVault and keeps Funnel (public access) off. Tailscale's state is kept in `./tailscale/state/`.

**Cloudflare Tunnel.** A public address on your own domain (the domain must use Cloudflare's DNS).

1. Cloudflare dashboard → Zero Trust → Networks → Tunnels → create a tunnel (cloudflared) and copy the token.
2. Add a public hostname (e.g. `cloud.example.com`) with service **HTTP** → `aerovault:8080`.
3. Put `CF_TUNNEL_TOKEN=…` in `.env` and run `docker compose --profile cloudflare up -d`.
4. Recommended: Zero Trust → Access → Applications → add one for that hostname so only your email addresses reach the sign-in page.

Cloudflare limits each request to 100 MB. The web app uploads in 16 MB pieces, so that works, but WebDAV copies of bigger files fail through Cloudflare: use Tailscale or your home network for those.

**Test it.** Server → *Outside access* → **Run check**. Do it on your phone with Wi-Fi off, through your Tailscale or Cloudflare address. It shows how you are connected, whether the connection is encrypted with a trusted certificate, whether AeroVault sees your real address (so wrong-password lockouts hit only you), whether the sign-in cookie is secure, and warns if you reached it through a forwarded router port or Tailscale Funnel. It also measures response time, download and upload speed from where you are.

## 2-step login

Settings → Security → **2-step login** → *Turn on*. Scan the QR code with an authenticator app, type the 6-digit code and your password. You get 10 recovery codes: save them (Copy or *Save as file*). Each one lets you in once if you lose your phone. Turning it on signs you out on every other device.

From then on WebDAV no longer takes your account password (it can't ask for a code), only **app passwords**: Settings → Security → *App passwords* → *Create app password*, one per app or computer, so you can take one back without changing your password. They work with 2-step login off too.

Lost your phone *and* the recovery codes? An admin can turn it off for you: Server → Users → fingerprint button.

## Updates

AeroVault has version numbers (1.0.0, 1.1.0, …); what changed in each is in [CHANGELOG.md](CHANGELOG.md) and on the [Releases](https://github.com/reapertakumi/AeroVault/releases) page. Your version is at the bottom of *Settings*. `:latest` follows `main`; to stay on a version, use `image: ghcr.io/reapertakumi/aerovault:1.0.0` in `docker-compose.yml`.

Admins see a notice on the Home screen and in Server → *Overview* when a newer AeroVault is out, with what changed. To update, on the Pi in the AeroVault folder:

```sh
docker compose pull && docker compose up -d
```

## Android app

Download **[AeroVault.apk](https://github.com/reapertakumi/AeroVault/releases/download/android/AeroVault.apk)** on your phone (or tap *Get the Android app* in the menu when you open AeroVault in Chrome on Android), open it and allow installing apps from your browser. It needs Android 10 or newer.

- Type the address you use in the browser (for example `http://192.168.1.10:8080`). For the Pi's own HTTPS certificate the app shows its fingerprint and asks once whether to trust it; after that it only accepts that certificate.
- It is the same AeroVault as in the browser, plus **Phone backup** in the menu: your camera photos and videos are uploaded automatically to `Camera/<year>/<month>`, with their original date and location. Choose all photos already on the phone or only new ones, include videos or not, and whether to upload only on Wi-Fi or while charging.
- **Photo folders**: choose which of the phone's photo folders are backed up (Camera, Screenshots, WhatsApp...). Folders other than the camera go to `Camera/<folder>/<year>/<month>`.
- **Other folders**: add any folder of the phone (Documents, Download...); its files go to `Phone/<folder>` with the folders inside, and a file you change is uploaded again and replaces the old copy.
- **Widget**: add *Photo backup* to the home screen to see how the backup is doing, with a *Back up now* button.
- New photos go up shortly after you take them. When the phone cannot reach AeroVault (away from home, Pi off) they wait, and go up by themselves once it can. Photos already uploaded are recognised, so reinstalling the app does not upload everything twice.
- **Share → AeroVault**: in any app (Gallery, Files, WhatsApp, a browser) choose *Share → AeroVault*, pick the folder (`/From phone` at first) and the files go up, now or as soon as AeroVault can be reached. Shared text is saved as a `.txt` file.
- **Keep on this phone**: in a file's menu, *Keep on this phone* downloads it so it opens without a connection (menu → *On this phone*, or the button on the "can't reach" screen). Kept files are updated when they change on AeroVault.
- **Updates**: the app checks once a day and tells you when a new version is out; *Settings* shows the app's version and *Check for app update*.
- The app shows up under *Settings → Security → Devices*; signing it out there stops its backup until you sign in again.

Numbered versions are on the [Releases](https://github.com/reapertakumi/AeroVault/releases) page with their changes. The link above is always the newest build from `main`. Every version is signed with the same key, so updates install over the old app. (If you installed a test build from before 1.0, uninstall it once first: it was signed with a different key.)

## WebDAV

URL: `http://<pi-ip>:8080/dav/` or `https://<pi-ip>:9999/dav/`. Log in with your username and your password or an app password (only app passwords once 2-step login is on). Files deleted over WebDAV go to the trash too (except macOS `._*`/`.DS_Store` and Office `~$` lock files).

- **rclone:** `rclone config` → type `webdav`, vendor `other`, url as above
- **macOS Finder:** Go → Connect to Server → the URL
- **Windows drive (easiest):** under Server → Connect apps pick a letter and a connection (automatic, HTTPS or HTTP), download the set-up file and double-click it. It mounts AeroVault with rclone, and starts it again if it stops. If the drive no longer connects, download the file again and run it; it replaces the old drive. Its log is `%LOCALAPPDATA%\AeroVault\drive.log`
- **Windows Explorer:** Windows only sends passwords to WebDAV over **HTTPS**. Download the certificate under Server → Connect apps (or from `/api/tls/cert`), open it → *Install Certificate* → *Local Machine* → *Trusted Root Certification Authorities*, then "Map network drive" → `https://<pi-ip>:9999/dav/`. Put the address you use in `AV_TLS_HOSTS` first, so the certificate matches it. (Over plain http you would have to set `BasicAuthLevel` to `2` under `HKLM\SYSTEM\CurrentControlSet\Services\WebClient\Parameters`.)
- **Android/iOS:** any WebDAV client (e.g. Solid Explorer, Documents by Readdle)

## HTTPS

AeroVault serves HTTPS on port 9999 next to HTTP on 8080. Opening `http://` on port 9999 redirects to `https://` on the same port. On first start it makes a self-signed certificate in `./data/tls/` (valid 2 years, renewed automatically a month before it runs out, and remade when `AV_TLS_HOSTS` changes). Browsers warn about it until you trust it; the WebDAV page has the download and steps for Windows, macOS, iPhone and Android. If you already have a reverse proxy with a real certificate, set `AV_HTTPS_ADDR=off`.

## Trash

Deleted files and folders go to `./data/trash/` and are listed under **Trash**, where you can restore them (if the name is taken again, they come back as `name (restored)`) or delete them for good. Items older than 30 days are removed automatically; each user can change this in **Settings → Trash** (0 = keep until you empty it). The trash counts towards the user's quota and is not part of backups.

## File versions

When a file is replaced, AeroVault keeps the old copy in `./data/versions/` (a hard link, so it costs no extra time or I/O). This covers uploads in the web UI, WebDAV PUT, and apps such as Word or LibreOffice that save to a temporary file and rename it over the original. Each user picks a mode in **Settings → File versions**, modelled on Syncthing:

| Mode | What is kept |
|---|---|
| Off | No new versions (existing ones stay until you delete them) |
| Trash can | The most recently replaced copy of each file, for N days (0 = forever) |
| Simple (default) | The last N copies of each file (default 5), each for up to N days |
| Staggered | One copy per 30 s for the first hour, one per hour for the first day, one per day for 30 days, then one per week up to the maximum age (default 365 days) |

Restoring a version keeps the current file as a new version, so it can be undone. Versions follow a file when it is moved or renamed, count towards the user's quota, are shown on the Storage page (with a Delete all button) and are not part of backups. Empty files and temporary files (`~$*`, `._*`, `*.tmp`, `.DS_Store`) are not versioned.

## Storage and server health

**Storage** shows a breakdown of your files by type, versions and trash, your 10 largest files and how full the disk is. **Find duplicates** compares files of the same size by content (SHA-256) and lets you move extra copies to the trash.

**Server → Overview** reads `/proc`, `/sys` and the container's cgroup, so it needs no extra tools or privileges. It refreshes every 5 seconds while open and warns about full disks, temperatures of 70 °C and above, current or past throttling and under-voltage (use the official 27 W supply), memory close to the container limit, and failed or missing backups.

## Thumbnails

Thumbnails and previews are cached in `./data/thumbs/`. They are not part of backups and can be deleted at any time; they are rebuilt on demand.

To make them fast on a Pi:
- JPEGs are decoded straight at 1/2, 1/4 or 1/8 size (as the JPEG format allows), so a 12 MP phone photo needs about 1/64 of the memory and much less work. 48 MP photos now get previews too.
- Every photo you upload, in the web app or over WebDAV, gets its thumbnail made in the background right away. A few minutes after start, AeroVault also makes the missing ones for photos already there (once; it yields to anyone browsing). Renders run one per CPU core at most.
- When you upload a video in the web app, your browser grabs a frame from the file on your device and stores it as the poster, so the video is never downloaded again for it. Videos added another way get their poster the first time you see them. JPEG, PNG, GIF and WebP get server-side thumbnails. AVIF/HEIC are shown by browsers that support them. Videos play directly in the browser. Tested in Chromium: H.264 (MP4, MOV, MKV), VP9 and AV1 play; AVI/XviD does not (you get a download button). HEVC/H.265, the iPhone default, only shows a picture in Safari or in Chrome/Edge on computers with hardware HEVC decoding; elsewhere the viewer explains this and plays the sound. MKV files with AC3/DTS audio play without sound in Chrome.

## Videos

iPhones record HEVC (H.265), which many browsers can't show. The first time you open such a video where it doesn't play, AeroVault makes an H.264 copy (at most 1600 pixels on the long side) with ffmpeg and plays that; after that it opens at once. Your original is never touched. The copies live in `<data>/playable`, are not part of backups, and are deleted after 60 days without use or beyond 10 GB.

*Edit* on a video trims it and adds captions, *Edit* on photos has filters, light, colour, curves and text, also for several photos at once. Both save as a copy or over the original; the old one then goes to *Versions* (if you keep versions). A trim without captions keeps the exact quality. Captions are drawn into the picture, so the video is encoded again.

One video is worked on at a time, at low priority and with at most 80% of one CPU core (of the four a Pi has). `AV_VIDEO_CPU` changes that: `200` is faster and busier, `0` is no limit. The memory it needs for that time depends on the video:

| | RAM |
|---|---|
| Copy to play of a 1080p video | about 100 MB |
| Copy to play of a 4K video | 130-250 MB (most for HDR) |
| Captions, saved in 1080p | 120-260 MB |
| Captions on a 4K video, saved in 4K | 320-400 MB |

A trim without captions encodes nothing. With `mem_limit: 256m` every video can be converted for playing and 1080p ones get captions; captions on 4K videos need `512m`. The compose file has `1g`, which leaves room for more. The image brings its own small ffmpeg (`scripts/build-ffmpeg.sh`); `AV_FFMPEG` points to another one, and `AV_FFMPEG=off` turns this off.

## Icons

UI icons are [Lucide](https://lucide.dev) (ISC), file and folder icons are [Material Icon Theme](https://github.com/material-extensions/vscode-material-icon-theme) (MIT), bundled into `internal/web/static/icons.svg` by `scripts/build-icons.mjs`. See `THIRD_PARTY_LICENSES.md`.

## Backups

Each snapshot is a folder in `./backups/<date_time>/`:

```
aerovault.db   consistent copy of the database
files/<userID>/...   full copy of every user's files
```

Files that haven't changed since the previous snapshot are **hard links**, so each snapshot looks like a full copy but only stores what changed. Deleting old snapshots never breaks newer ones. Point `./backups` at a USB drive formatted ext4 for real safety (exFAT works, but without hard links every snapshot is a full copy).

- **Scheduled:** daily at `AV_BACKUP_TIME`, keeping the last `AV_BACKUP_KEEP` (older snapshots and unfinished ones left by a power cut are deleted)
- **Manual:** Server → Backups → *Backup now*. Any snapshot can be downloaded as `.tar.zst`.
- **Remote (off-site):** put an `rclone.conf` with a remote called `remote` into `./rclone/`, then run `docker compose --profile remote up -d`. Every 6 hours the newest snapshot is mirrored to `remote:aerovault-backups/current`. Files changed or deleted since the last sync are kept under `history/`; history older than `HISTORY_DAYS` (default 30, set in `docker-compose.yml`) is deleted automatically.

### Encrypted off-site copy

Server → Backups → *Off-site copy*: give an S3-compatible bucket (Backblaze B2, Wasabi, Cloudflare R2, AWS, MinIO...) and a passphrase. After each backup the snapshot is copied there, **encrypted on the Pi** (XChaCha20-Poly1305, key derived from the passphrase with Argon2id), so the storage provider cannot read your files or their names. Only files that changed are sent. Keep the passphrase somewhere safe: without it the copy cannot be read.

To restore on a new Pi (the old database is gone, so give the settings as variables):

```bash
docker compose run --rm -e AV_OFFSITE_ENDPOINT=https://s3.eu-central-003.backblazeb2.com \
  -e AV_OFFSITE_BUCKET=my-bucket -e AV_OFFSITE_ACCESS_KEY=... -e AV_OFFSITE_SECRET_KEY=... \
  -e AV_OFFSITE_PASSPHRASE='...' aerovault offsite-restore /data/restore
```

Then stop AeroVault and move `restore/aerovault.db` and `restore/files` into the data folder (as in *Restore* below). `AV_OFFSITE_REGION` and `AV_OFFSITE_PREFIX` are there if your setup uses them.

### Restore check

A backup that was never restored is not known to work, so after every backup AeroVault test-restores it:

- the database copy is copied aside and opened exactly as after a restore (including migrations to the current version), then checked with SQLite's `integrity_check` and `foreign_key_check`, and must contain the user accounts;
- every account that has files must have them in the snapshot;
- files are read back from the snapshot: everything new in this snapshot first, then a random sample of older files (about 2 GB per check); files that haven't changed since are compared with your live files byte for byte (SHA-256).

The result shows under Server → Backups (*Verified* or *Problem*), and a failed check is a red warning in Server health. Each snapshot also has a shield button for a quick check or a **full check** that reads every file.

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

## Start over (erase everything)

This deletes every account, file, trash, version and setting. Backups in `./backups` are kept unless you delete them too.

```sh
cd ~/aerovault
docker compose down
sudo rm -rf ./data            # everything: database, files, thumbnails, HTTPS keys
# sudo rm -rf ./backups       # only if you also want the snapshots gone
mkdir -p data && sudo chown 1000:1000 data
docker compose up -d
```

Open the web page again and it asks you to create the admin account, like the first time.

## Migrating from OxiCloud

1. Create the same users in AeroVault (Server → Users). Note each user's id from `data/files/` (the first admin is `1`).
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
