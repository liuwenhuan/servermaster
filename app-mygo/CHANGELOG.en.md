# Changelog (English)

One section per version, titled `## <version>`. The GitHub release notes are made from this file and from `CHANGELOG.md`
(the Chinese text, which is also what the update window shows). Add the English section of a new version here when you
release it; without one the release notes are Chinese only.

## 0.5.2

The app itself is unchanged in this version; only the installers are different: macOS gets separate packages for Intel and Apple silicon, and Linux gets an AppImage.

- **Two macOS packages**: `servermaster-<version>-arm64.dmg` (M-series chips) and `servermaster-<version>-amd64.dmg` (Intel processors), instead of one universal dmg.
- **AppImage for Linux**: `ServerMaster-<version>-x86_64.AppImage`. It needs no installation: make it executable and run it. It needs the same system libraries as the deb package (libsecret, libayatana-appindicator3), and it cannot update itself: to update, download the new AppImage and replace the old file.
