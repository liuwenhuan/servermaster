Put the installers of the current version in this folder; the download page links to them by these exact names
(the names come from website/config/downloads.json):

  servermaster-setup-0.5.2-amd64.exe        Windows x64 installer
  servermaster-0.5.2-amd64.dmg              macOS, Intel
  servermaster-0.5.2-arm64.dmg              macOS, Apple silicon
  servermaster_0.5.2_amd64.deb              Linux deb
  servermaster-0.5.2-1.x86_64.rpm           Linux rpm
  ServerMaster-0.5.2-x86_64.AppImage        Linux AppImage
  servermaster-0.5.2.apk                    Android (arm64)

After copying the files run  python3 website/tools/build.py  : it writes SHA256SUMS here and shows each file's size
on the download page. To fetch what the GitHub release already has, run website/tools/fetch-release.sh
(the .dmg of the arm64 and amd64 builds, the AppImage and the other packages come with the names above).
