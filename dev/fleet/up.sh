#!/bin/sh
# Start the dev fleet. Creates dev/keys/id_ed25519 on first run.
set -e
here=$(cd "$(dirname "$0")" && pwd)
keys="$here/../keys"
mkdir -p "$keys"
[ -f "$keys/id_ed25519" ] || ssh-keygen -q -t ed25519 -N '' -C vpsmaster-dev -f "$keys/id_ed25519"
docker compose -f "$here/compose.yaml" -p vpsm-fleet up -d "$@"
echo "fleet: ssh -i $keys/id_ed25519 -p 2201..2204 root@127.0.0.1"
