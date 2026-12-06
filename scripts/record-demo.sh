#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-only
#
# Records the "any device in 10 s" demo of the README and the landing page:
# starts a throwaway hub, adds a fresh device through the web UI with the real
# command the "Add device" dialog gives, records the UI and the device's
# terminal (scripts/record-demo.cjs), and writes site/public/demo/any-device.
# {mp4,webm,gif,jpg}.
#
#   scripts/record-demo.sh            # device: a fresh debian:12 container (Docker),
#                                     # running the "Install and join" command
#   DEMO_MODE=local scripts/record-demo.sh
#                                     # device: this machine, unprivileged: the
#                                     # "Join only" command with a fresh data dir
#
# Env: HEARTH_BIN (a hearth binary for this machine; default: download
# VERSION's release), VERSION (default: the newest docs version), CHROMIUM
# (browser for Playwright; default: Playwright's own). Needs node, npm and ffmpeg.
#
# The hub listens on loopback only. In docker mode its certificate names
# hearth-hub, which the container resolves to the Docker host (host-gateway:
# Docker Desktop and colima forward it to the host's loopback).
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"
repo=$PWD
mode=${DEMO_MODE:-docker}
version=${VERSION:-$(grep -o 'VERSION=[0-9][^ ]*' docs/getting-started.md | head -1 | cut -d= -f2)}
out=$repo/site/public/demo
work=$(mktemp -d)
hub_pid=
container=hearth-demo-device

cleanup() {
  [ -n "$hub_pid" ] && kill "$hub_pid" 2>/dev/null || true
  [ "$mode" = docker ] && docker rm -f "$container" >/dev/null 2>&1 || true
  rm -rf "$work"
}
trap cleanup EXIT

for tool in node npm ffmpeg; do command -v "$tool" >/dev/null || { echo "record-demo: needs $tool" >&2; exit 1; }; done

if [ -z "${HEARTH_BIN:-}" ]; then
  os=$(uname -s | tr '[:upper:]' '[:lower:]')
  arch=$(uname -m)
  case "$arch" in x86_64) arch=amd64 ;; aarch64) arch=arm64 ;; esac
  echo "record-demo: downloading hearth v$version for ${os}_$arch"
  curl -fsSL "https://github.com/gvart/hearth/releases/download/v$version/hearth_${version}_${os}_${arch}.tar.gz" | tar -xz -C "$work" hearth
  HEARTH_BIN=$work/hearth
fi

echo "record-demo: installing Playwright in $work/node"
(cd "$work" && mkdir node && cd node && npm init -y >/dev/null && npm install --silent playwright >/dev/null)
[ -n "${CHROMIUM:-}" ] || (cd "$work/node" && npx playwright install chromium >/dev/null)

password=demo-$RANDOM-$RANDOM
if [ "$mode" = docker ]; then
  listen=(--listen 127.0.0.1:17443 --http-listen 127.0.0.1:17080 --host hearth-hub)
  hub_url=http://127.0.0.1:17080
  echo "record-demo: starting a fresh debian:12 container with curl"
  docker run -d --rm --name "$container" --add-host hearth-hub:host-gateway debian:12 sleep infinity >/dev/null
  docker exec "$container" sh -c 'apt-get update -qq && apt-get install -y -qq curl ca-certificates >/dev/null'
else
  # hub.localhost resolves to loopback without touching /etc/hosts.
  listen=(--listen 127.0.0.1:17443 --http-listen 127.0.0.1:17080 --host hub.localhost)
  hub_url=http://hub.localhost:17080
fi

echo "record-demo: starting the hub"
HEARTH_BUILTIN_PLUGIN_INDEXES=off HEARTH_ADMIN_PASSWORD=$password "$HEARTH_BIN" hub \
  --data-dir "$work/hub" --cluster-listen 127.0.0.1:17444 --no-lan-name --telemetry off "${listen[@]}" \
  >"$work/hub.log" 2>&1 &
hub_pid=$!
for _ in $(seq 50); do curl -fsS "$hub_url/" >/dev/null 2>&1 && break; sleep 0.2; done

echo "record-demo: recording"
(cd "$work" && NODE_PATH=$work/node/node_modules HUB_URL=$hub_url ADMIN_PASSWORD=$password OUT=$work/rec \
  DEMO_MODE=$mode DEMO_CONTAINER=$container HEARTH_BIN=$HEARTH_BIN AGENT_DIR=agent \
  node "$repo/scripts/record-demo.cjs")

mark() { node -p "require('$work/rec/marks.json').$1"; }
start=$(mark start)
end=$(mark end)
ui=$(mark ui)
term=$(mark term)
mkdir -p "$out"
# The UI above the terminal, both cut to the same span of the same clock.
filter="[0:v]trim=start=$start:end=$end,setpts=PTS-STARTPTS[a];[1:v]trim=start=$start:end=$end,setpts=PTS-STARTPTS[b];[a][b]vstack"
ffmpeg -loglevel error -y -i "$ui" -i "$term" -filter_complex "$filter,format=yuv420p" -r 25 \
  -c:v libx264 -crf 28 -preset slow -movflags +faststart -an "$out/any-device.mp4"
ffmpeg -loglevel error -y -i "$out/any-device.mp4" -c:v libvpx-vp9 -crf 40 -b:v 0 -an "$out/any-device.webm"
ffmpeg -loglevel error -y -sseof -0.1 -i "$out/any-device.mp4" -frames:v 1 -update 1 -q:v 4 "$out/any-device.jpg"
ffmpeg -loglevel error -y -i "$out/any-device.mp4" \
  -vf "fps=8,split[s0][s1];[s0]palettegen=max_colors=96:stats_mode=diff[p];[s1][p]paletteuse=dither=none:diff_mode=rectangle" \
  "$out/any-device.gif"
echo "record-demo: device visible after $(mark visible) s; wrote $out/any-device.{mp4,webm,jpg,gif}"
ls -l "$out"
