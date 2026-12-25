# Changelog

AeroVault's versions and what changed in each. Numbers follow [Semantic Versioning](https://semver.org): 1.x updates keep your files, settings and the Android app working as they are.

The Pi image is `ghcr.io/reapertakumi/aerovault:<version>` (and `:latest`), the Android app is attached to each [release](https://github.com/reapertakumi/AeroVault/releases).

## [Unreleased]

## [1.2.0] - 2026-12-25

### Pi server and web app
- **Also for PCs and NAS devices**: besides the Raspberry Pi (`arm64`), the image now comes for `amd64` (PCs, most NAS) and `arm/v7` (older 32-bit ARM). Docker picks the right one by itself
- **Docker images as files**: each release has the images and `docker-compose.yml` attached, to install with `docker load` without a registry

## [1.1.0] - 2026-12-25

### Pi server and web app
- **SFTP**, so Samsung's My Files can add AeroVault under *Network storage*. Same accounts, trash, versions and ransomware guard as WebDAV. Off until you turn it on: see [the guide](docs/guide.md#sftp-samsung-my-files)
- Docker: HTTPS and SFTP are in `docker-compose.yml`, commented out, so you turn on only what you use. **HTTPS is now off in a newly downloaded compose file**; the one you already have keeps working as it is
- **Live demo**: try the web app in your browser at [reapertakumi.github.io/AeroVault](https://reapertakumi.github.io/AeroVault/), with made-up files. New README with screenshots; the details are in [docs/guide.md](docs/guide.md)
- **New look**: a midnight theme with a picture at the top of every page (yours, or the mountain that comes with it), folders as slim cards that say how many items they hold, and one set of line icons. Hide the picture in Settings → Appearance
- **iPhone videos play in every browser**: when a browser can't show HEVC (H.265), AeroVault makes a copy that it can, once, and keeps your original as it is. Previews of videos are made by the Pi now
- **Photo editor**: filters, light and colour sliders (brightness, contrast, shadows, sharpness and more), curves for all colours or red, green and blue on their own, and text. Works on several photos at once
- **Video editor**: trim a video and add captions. Both editors save as a copy or over the original, with the old one under *Versions*
- **Select in Photos**: tick photos and videos (or a whole month) in All, Photos and Videos to download, edit, move, copy, tag, add to an album or delete them together. New *Copy to…* for files and folders
- Docker: `mem_limit` is `1g` now, because converting a video needs more memory. `256m` still works for playing videos; captions on 4K videos need `512m`
- **Converting videos is lighter**: about 100 MB of memory for a 1080p iPhone video (it was 240 MB), and at most 80% of one CPU core, so the Pi stays cool and quick. It takes longer for that; `AV_VIDEO_CPU` changes the limit. When memory runs out it tries again by itself, and previews wait while a 4K video is converted. The copies for playing are at most 1600 pixels wide or high
- **Shorter menu**: Home, Files, Photos and Shared first, then your tags, then Activity, Trash, Storage and Server. *Server* holds health, WebDAV (*Connect apps*), users, backups, outside access, and name and look, each on its own tab. Settings is a page with tabs now
- **One Add button** for new folders, notes, uploads and file requests. **Home** shows the space you use and, for admins, how the Pi is doing. New *Restore all* in the trash and *New share* on Shared
- **On phones**: a bar at the bottom with Home, Files, Add, Photos and More; menus open from the bottom, and *Take a photo* uploads a picture straight from the camera
- **Adapt**, a theme that takes its colours from the picture at the top and changes with it
- **Smoother**: the mark in the menu, tabs and choices slides to what you pick, pages fade in, and scrollbars are thin. Photos and videos open out of their preview and go back into it, and on phones they follow your finger when you swipe. Menus, dialogs, lists and buttons move too, and on phones *More* and *Add* stay open until you tap outside them. A page now loads out of sight and comes in complete, and the filter in Photos no longer loads the pictures again. Dropdowns are the app's own
- **Photos open straight to their own size**, small or big, without a jump at the end. *Rename* and the other dialogs no longer stutter over a photo or a video
- **More styles**: eight themes (Midnight, Light, System, Black for OLED screens, Nord, Forest, Sepia, High contrast), compact or roomy spacing, small or large text, square or round corners. Each folder remembers grid or list and its sort order
- **Your own name, logo and wallpaper** (Admin): shown in the menu, the browser tab, the sign-in page and on Home
- **Old backups are cleaned up everywhere**: unfinished snapshots left by a crash or power cut are deleted, and the optional rclone copy now deletes `history/` folders older than `HISTORY_DAYS` (30 days) instead of growing forever
- **Tags**: label files and folders (like *Taxes* or *Kids*) with coloured tags, from the menu or for many items at once; each tag has its own page in the sidebar. Tags follow items when they are moved or renamed, and to the trash and back
- **Auto-sort** (Settings, off until you turn it on): rules like "PDFs that land in Downloads go to Documents/<year>", applied a few seconds after a file arrives (web, WebDAV or the apps), with *Sort now* for the files already there
- **Share links**: share a file or folder with a link, with an optional password, expiry date and download limit; folder links can let visitors upload too. **File requests**: a link where others can only drop files into one of your folders. **Share with other users** of your AeroVault, read-only or with editing. Everything you shared or got is under *Shared*, with view and download counts
- **Photo albums**: put photos from any folder into albums (*Add to album…*), without copying them. **Photo map**: photos with a location (from the camera's GPS) shown on a map, grouped when they are close
- **Activity**: a log of what happened to your files (uploads, changes, moves, deletes, shares), from the web, WebDAV and the apps, with filters
- **Passkeys**: sign in with your fingerprint, face or phone instead of a password (needs HTTPS or localhost)
- **Sign-in alerts** to your phone through ntfy: a sign-in from a new device, repeated failed passwords, a share opened, the ransomware guard
- **Ransomware guard**: when one WebDAV device or app deletes or overwrites hundreds of files within minutes, it is stopped until you let it go on, and you get an alert
- **Encrypted off-site copy**: each backup is also copied, encrypted on the Pi, to any S3-compatible storage (Backblaze B2, Wasabi, Cloudflare R2, MinIO...). Only changed files are sent, and `aerovault offsite-restore` gets everything back on a new Pi
- **Extract here** for zip files (safe against zip bombs and paths that escape the folder) and **bulk rename** (find and replace, regular expressions, numbering, upper/lower case, with a preview)
- **Use as a drive on Windows**: one downloadable script that sets AeroVault up as a drive letter with rclone, cached and fast, started with Windows
- **Windows drive connects over HTTP or HTTPS**: choose one, or let the set-up file try HTTPS and then HTTP. It says why it can't connect, replaces an older AeroVault drive instead of clashing with it, starts the drive again if it stops, and recovers sooner after sleep or a lost connection
- Fixed: a device with an old password could lock every other device at the same address out of WebDAV; app passwords now still work
- Paste files or screenshots (Ctrl+V) to upload them into the open folder
- Faster: the web app's files are sent compressed and cached by the browser, very big folders load in pages, and WebDAV listings are lighter
- **Uploads are checked**: when everything is uploaded, each file is compared with the original on your computer (size and content hash). Missing, cut-short or changed files are listed with *Upload again*
- **Check against my computer** (right-click a folder, or an empty spot): compares a folder on AeroVault with the same folder on your computer and shows what is missing, damaged, newer here or newer on AeroVault, with one button to upload what is missing or changed
- **Right-click on an empty spot** of a folder: new folder, Markdown note or text file, upload, refresh, select all, list/grid
- Upload folder opens the folder directly in Chrome and Edge and starts uploading while it is still being read; elsewhere the panel says it is reading the folder. The Upload button spins while the file window is open, so it can't be started twice
- Replacing files that are already there is much faster: each file is sent once (it used to be sent, refused, then sent again)
- Enter creates the folder or file in *New folder* and the other small dialogs; menus close when you click anywhere else
- On phones, the ⋮ button of each file in a list is next to the file again (it could end up in a corner of the page)
- Fixed, **files that could get lost**: restoring the oldest version of a file deleted it; a WebDAV move or copy that failed took the file at the destination away, and an upload that was cut off left half a file; two uploads of one name to a share link could replace each other; `aerovault backup`, `create-admin` and `reset-password` broke uploads that were running
- Fixed, **off-site copy**: after changing the bucket or folder, files already sent to the old one were left out; changing the passphrase never worked (now a new copy is made, and the old one is removed when it is complete); `aerovault backup` makes the off-site copy too; a connection that hangs is given up after 5 minutes
- Fixed: a new user could get the id of a deleted one, and with it the old activity, tags and kept files
- Fixed: stars and album photos follow a file to the trash and back; albums count only photos that are there and keep their cover; the star is right in Photos, albums, search and on the map; the map no longer misses photos
- Fixed: deleting or restoring several items goes on when one fails, and offers *Undo*; *Upload again* finds files that auto-sort has moved; lists no longer show old or double entries when you switch quickly; a photo replaced by one with the same date shows the new picture
- Fixed: download limits of share links also count downloads in parts; the storage limit holds for WebDAV uploads of unknown size; thumbnails nobody needs are removed; a backup cut off by a restart is shown as failed; passkeys are named in the sign-in history; your own name in the title of share pages

### Android app
- **New colours** to match the web app, and *Add → Take a photo*
- **Choose which photo folders to back up** (Camera, Screenshots, WhatsApp, Downloads...), not only the camera. Other folders go to `Camera/<folder>/<year>/<month>`
- **Back up any folder of the phone** (Documents, Download...) picked with Android's folder picker; its files go to `Phone/<folder>`, and a file you change is uploaded again
- **Home-screen widget** with the backup status and a *Back up now* button
- **Check for app update works**: it always says what it found, and downloads and installs the new app itself. Apps from the main and experimental builds look for newer ones of the same kind
- **Back** closes what is on top first (a menu, a dialog, a photo) and only then goes a page back. Videos can fill the screen, the bars take the theme's colours, and Photo backup, Connect, On this phone and Share look like the rest of the app
- Fixed: a photo AeroVault refuses no longer holds up all the others; files shared to AeroVault are kept when you are signed out or the storage is full, and sent when you open the app again; downloads go on after the app is closed, with their progress in a notification; one file that fails no longer stops the other kept files; the backup status no longer gets stuck
- When you connect to another address, the app asks whether it is a different AeroVault, and then uploads your photos there too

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
