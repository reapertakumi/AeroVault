# Changelog

AeroVault's versions and what changed in each. Numbers follow [Semantic Versioning](https://semver.org): 1.x updates keep your files, settings and the Android app working as they are.

The Pi image is `ghcr.io/reapertakumi/aerovault:<version>` (and `:latest`), the Android app is attached to each [release](https://github.com/reapertakumi/AeroVault/releases).

## [Unreleased]

## [1.0.0] - 2026-12-08

The first numbered release.

### Pi server and web app
- **Files**: grid and list views, drag-and-drop upload of files and whole folders (big folders start at once, with a ✕ per file and Cancel all), moving by drag and drop, multi-select, folder colours and icons, stars and a Home screen
- **Uploads that wait**: when the connection drops, uploads pause and carry on by themselves when it is back
- **Photos & videos** timeline and a full-screen viewer that fits every picture and video, with zoom (wheel, pinch, double-click) and video controls
- **Search inside files** (text, Markdown, code, Word, Excel, PowerPoint, OpenDocument) with a full-text index kept up to date in the background
- **Text and Markdown editor** with live preview, checklists and safe saving
- **Trash with Undo**, **file versions** (Syncthing-style), a **Storage** page with a duplicate finder
- **Devices & sessions**: every signed-in browser and phone, sign out a lost one, sign-in history and failed attempts
- **2-step login**, recovery codes and **app passwords** for WebDAV
- **WebDAV** for Windows, macOS, iOS, Android apps and rclone
- **HTTPS** out of the box with a certificate you trust once
- **Backups**: nightly incremental snapshots, each one test-restored, optional rclone copy off the Pi
- **Server health** and an **update notice** for admins
- Thumbnails made in the background right after each upload
- Version number in Settings (and in Admin → Updates)

### Android app
- The whole web app, plus **automatic photo and video backup** to `Camera/<year>/<month>`, with original dates and places, Wi-Fi only or while charging if you like, waiting for AeroVault when it is out of reach
- **Share → AeroVault** from any app: photos, documents, several files at once, or text; it uploads when AeroVault can be reached
- **Keep on this phone**: chosen files are downloaded, open without a connection (*On this phone* in the menu) and are updated when they change on AeroVault
- **Update notice**: the app tells you when a new version is out
- Signed with the same key for every version, so updates install over the old app
