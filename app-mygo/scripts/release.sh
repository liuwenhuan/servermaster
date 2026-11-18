#!/usr/bin/env bash
# Builds a release of ServerMaster and, with --publish, uploads it to the Cloudflare R2 bucket that serves updates.
# See spec/design/auto-update.md.
#
#   scripts/release.sh                 # dry run: checks, tests, builds and signs; uploads nothing
#   scripts/release.sh --publish       # the same, then lists what it will upload, asks for "yes" and uploads
#
# Options:
#   --publish                 upload to R2 (needs the R2 keys in the keychain, see below)
#   --platforms LIST          default linux/amd64,windows/amd64
#   --skip-tests              dry run only: skip go vet / go test
#   --allow-dirty             dry run only: build from a working tree with uncommitted changes
#
# Secrets (never in the repository, never printed):
#   R2 access key:   secret-tool store --label='ServerMaster release R2 key id' service servermaster-release key r2-access-key-id
#                    secret-tool store --label='ServerMaster release R2 secret' service servermaster-release key r2-secret-access-key
#   signing key:     the file of `go tool mygo keygen`, default ~/.config/mygo/update-keys/mygo-update.key,
#                    or MYGO_UPDATE_KEY_FILE=/path/to/mygo-update.key
#
# The update channel (public key, URL, bucket, endpoint) comes from mygo.json's "updates", or, while mygo.json has
# none, from scripts/updates.json, which is merged into mygo.json for the build and taken out again afterwards.
set -euo pipefail
set +x # never trace: the commands below carry keys in their environment

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
app="$(dirname "$here")"
cd "$app"
export PATH="$HOME/.local/go/bin:$PATH"

publish=0
platforms="linux/amd64,windows/amd64"
skip_tests=0
allow_dirty=0
while [ $# -gt 0 ]; do
	case "$1" in
	--publish) publish=1 ;;
	--platforms) platforms="$2"; shift ;;
	--skip-tests) skip_tests=1 ;;
	--allow-dirty) allow_dirty=1 ;;
	-h | --help) sed -n '2,24p' "$0"; exit 0 ;;
	*) echo "unknown option: $1" >&2; exit 2 ;;
	esac
	shift
done
if [ "$publish" = 1 ] && { [ "$skip_tests" = 1 ] || [ "$allow_dirty" = 1 ]; }; then
	echo "--publish cannot be combined with --skip-tests or --allow-dirty" >&2
	exit 2
fi

step() { printf '\n==> %s\n' "$*"; }
die() { printf 'error: %s\n' "$*" >&2; exit 1; }
need() { command -v "$1" >/dev/null || die "$1 is not installed"; }
need jq
need git
need go

version="$(jq -r '.version' mygo.json)"
slug="$(jq -r '.slug // empty' mygo.json)"
[ -n "$slug" ] || die "mygo.json has no slug"
echo "ServerMaster $version ($platforms)$([ "$publish" = 1 ] && echo ', publish' || echo ', dry run')"
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]] || die "version $version is not semantic (x.y.z)"

step "working tree"
dirty="$(git -C "$app/.." status --porcelain -- app-mygo shared)"
if [ -n "$dirty" ]; then
	if [ "$allow_dirty" = 1 ]; then
		echo "warning: uncommitted changes (allowed for a dry run):"
		echo "$dirty" | head -20
	else
		echo "$dirty" | head -20
		die "commit or stash the changes first (a release is built from a commit)"
	fi
fi
echo "commit $(git rev-parse --short HEAD)"

step "CHANGELOG.md"
grep -Eq "^## \[?${version//./\\.}\]?( |$)" CHANGELOG.md || die "CHANGELOG.md has no '## $version' section"
echo "has the section of $version"

step "gofmt / vet / tests"
unformatted="$(gofmt -l . || true)"
[ -z "$unformatted" ] || die "not gofmt'ed: $unformatted"
if [ "$skip_tests" = 1 ]; then
	echo "skipped (--skip-tests)"
else
	go vet ./...
	go test ./... || die "tests failed (nettest's TestFleetRouteAndBench is flaky under load: rerun it alone, then this script)"
fi

step "update channel"
restore=""
cleanup() {
	if [ -n "$restore" ] && [ -f "$restore" ]; then
		cp "$restore" mygo.json && rm -f "$restore"
	fi
}
trap cleanup EXIT
trap 'exit 130' INT TERM
if jq -e '.updates' mygo.json >/dev/null; then
	cfg="$(jq -c '.updates' mygo.json)"
	echo "from mygo.json"
else
	cfg="$(jq -c 'del(.comment)' scripts/updates.json)"
	echo "from scripts/updates.json (merged into mygo.json for this build)"
fi
pub="$(jq -r '.publicKey // ""' <<<"$cfg")"
url="$(jq -r '.url // ""' <<<"$cfg")"
bucket="$(jq -r '.s3.bucket // ""' <<<"$cfg")"
endpoint="$(jq -r '.s3.endpoint // ""' <<<"$cfg")"
prefix="$(jq -r '.s3.prefix // ""' <<<"$cfg")"
[ -n "$pub" ] || die "updates.publicKey is empty: put the contents of mygo-update.pub there"
[[ "$url" == https://* ]] || die "updates.url must be the https:// address that serves the bucket"
[ -n "$bucket" ] || die "updates.s3.bucket is empty"
[[ "$endpoint" == https://*.r2.cloudflarestorage.com ]] || die "updates.s3.endpoint must be https://<account id>.r2.cloudflarestorage.com"
echo "url      $url"
echo "bucket   $bucket/$prefix"
echo "endpoint $endpoint"
if ! jq -e '.updates' mygo.json >/dev/null; then
	restore="$(mktemp "$app/.mygo.json.XXXXXX")"
	cp mygo.json "$restore"
	jq --argjson u "$cfg" '.updates = $u' "$restore" >mygo.json
fi

step "signing key"
keyfile="${MYGO_UPDATE_KEY_FILE:-${XDG_CONFIG_HOME:-$HOME/.config}/mygo/update-keys/mygo-update.key}"
if [ -f "$keyfile" ]; then
	perms="$(stat -c %a "$keyfile")"
	[ "$perms" = 600 ] || [ "$perms" = 400 ] || echo "warning: $keyfile is mode $perms; chmod 600 it"
	echo "$keyfile"
else
	[ "$publish" = 0 ] || die "no signing key at $keyfile (set MYGO_UPDATE_KEY_FILE)"
	echo "warning: no signing key at $keyfile: the dry run builds without update files"
	keyfile=""
fi

# build runs mygo build with the signing key in its environment only.
build() {
	if [ -n "$keyfile" ]; then
		MYGO_UPDATER_PRIVATE_KEY="$(cat "$keyfile")" go tool mygo build -platform "$platforms" "$@"
	else
		go tool mygo build -platform "$platforms" "$@"
	fi
}

step "build"
command -v makensis >/dev/null || [[ "$platforms" != *windows* ]] ||
	echo "note: makensis (NSIS) is not installed: no Windows installer; the Windows update archive is still built"
build

# The files mygo build -upload takes (cmd/mygo/publish.go uploads): installers, packages, archives, deltas, install
# scripts, SHA256SUMS, and the manifests last.
step "files"
files=()
for p in ${platforms//,/ }; do
	dir="build/${p/\//-}"
	[ -d "$dir" ] || continue
	while IFS= read -r f; do files+=("$f"); done < <(find "$dir" -maxdepth 1 -type f \( -name '*.deb' -o -name '*.rpm' -o -name '*.tar.gz' -o -name '*.zip' -o -name '*.delta' -o -name '*-setup-*.exe' -o -name 'install.sh' -o -name 'install.ps1' -o -name 'SHA256SUMS' -o -name 'update-*.json' \) | sort)
done
[ -f build/SHA256SUMS ] && files+=("build/SHA256SUMS")
for f in "${files[@]}"; do
	printf '  %-70s %s\n' "$f" "$(du -h "$f" | cut -f1)"
done
manifests=$(printf '%s\n' "${files[@]}" | grep -c '/update-.*\.json$' || true)
if [ "$manifests" = 0 ] && [ -n "$keyfile" ]; then
	die "the build wrote no update manifest"
fi

if [ "$publish" = 0 ]; then
	step "dry run: nothing uploaded"
	echo "Run with --publish to upload to $bucket/$prefix (served at $url)."
	exit 0
fi

step "publish"
echo "The files above (rebuilt by mygo build -upload) go to s3://$bucket/$prefix at $endpoint, the update manifests last:"
echo "installed copies of ServerMaster see $version as soon as the manifests are up."
read -r -p 'Type yes to upload: ' answer
[ "$answer" = yes ] || die "not uploaded"

need secret-tool
key_id="$(secret-tool lookup service servermaster-release key r2-access-key-id || true)"
[ -n "$key_id" ] || die "no R2 access key id in the keychain (service servermaster-release key r2-access-key-id)"
key_secret="$(secret-tool lookup service servermaster-release key r2-secret-access-key || true)"
[ -n "$key_secret" ] || die "no R2 secret access key in the keychain (service servermaster-release key r2-secret-access-key)"
AWS_ACCESS_KEY_ID="$key_id" AWS_SECRET_ACCESS_KEY="$key_secret" build -upload
unset key_id key_secret

step "done"
echo "ServerMaster $version is published at $url"
for p in ${platforms//,/ }; do
	echo "  manifest: $url/update-${p/\//-}.json"
done
echo "  install:  curl -fsSL $url/install.sh | sh"
echo "  deb:      $url/${slug}_${version/-/\~}_amd64.deb"
