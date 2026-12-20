# ServerMaster website

Static site, six languages (zh-CN, zh-TW, en, es, pt, ru). No web fonts, no CDN, no framework: upload the whole
folder to any web server (or GitHub Pages) and it works. All links are relative.

```
website/
  index.html            picks the language of the visitor (assets/redirect.js), links to every language
  <lang>/               index, features, download, manual (+ manual-<chapter>.html), generated
  assets/               site.css, site.js, favicon, img/<zh|en>/*.webp (app screenshots)
                        video/promo-<zh|en>.mp4 + .jpg poster (60 s promo, 1280x720; full-quality masters are not in the repo)
  download/             the installers (you put them here), SHA256SUMS (generated)
  config/downloads.json version and the file name of each installer
  src/                  site.<lang>.json (page texts), manual.<lang>.json (the manual): edit these
  tools/                build.py, process_shots.py, fetch-release.sh, capture_shots_test.go.txt
```

## Change something
- Texts: edit `src/site.<lang>.json` or `src/manual.<lang>.json` (keep the same structure in all six manuals), then
  `python3 website/tools/build.py`. The build stops if a manual's chapters or blocks differ from `manual.zh-CN.json`.
- New version: change `version` and the file names in `config/downloads.json`, put the installers in `download/`, build.
- Screenshots: see the header of `tools/capture_shots_test.go.txt` and `tools/process_shots.py`.

## Download page
Links point to `../download/<file>` (the `download/` folder next to the language folders). Names are listed in
`download/README.txt`. `tools/fetch-release.sh` copies what the GitHub release has (exe, deb, rpm, AppImage, and the arm64 and amd64 dmg) into
that folder. Releases up to v0.5.1 have a single universal dmg and no AppImage: those two need a newer release.
