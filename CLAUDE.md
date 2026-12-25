# Working on AeroVault

## Every push to main gets a release

The owner wants a GitHub release each time changes go into `main`, once they have said they are fine with the changes going in. Do it without being asked again:

1. Before merging, pick the next version ([SemVer](https://semver.org): new features 1.x.0, only fixes 1.x.y). In `CHANGELOG.md`, move what is under `## [Unreleased]` to `## [X.Y.Z] - YYYY-MM-DD` and leave `## [Unreleased]` empty above it. The release notes are made from that section.
2. Wait until the checks have passed, then get the change into `main`.
3. Right after that, release the tag `vX.Y.Z` on `main`, titled `AeroVault X.Y.Z`. The tag starts the workflows that build the `:X.Y.Z` image, fill in the notes and attach the Android app; when the images are built, `release-files` attaches them (the Pi's first, then PC/NAS and 32-bit ARM) and `docker-compose.yml`. The `experimental` branch does the same for the `android-experimental` pre-release. If the tag comes later than the `:latest` build, that image shows a version like `0.0.0-gabc1234`.
4. Check that the image and the release are there, and tell the owner.

Claude Code cloud sessions may be refused (403) when they push to `main` or make tags or releases. Don't work around that: open a pull request, and give the owner this link to press *Publish release* right after merging:
`https://github.com/reapertakumi/AeroVault/releases/new?tag=vX.Y.Z&target=main&title=AeroVault%20X.Y.Z`
