#!/bin/sh
# Assemble a single executable from the Go service and the production web build.
set -eu
output=${1:?usage: build-standalone.sh OUTPUT}
case "$output" in /*) ;; *) output="$PWD/$output";; esac
root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$root"
for page in index.html api-docs.html; do
    test -s "frontend/dist/$page" || { echo "Build the React frontend first" >&2; exit 1; }
done
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
trap 'exit 1' INT TERM
cp backend/go.mod backend/go.sum "$stage/"
cp -R backend/cmd backend/internal "$stage/"
assets="$stage/cmd/server/releaseassets"
mkdir "$assets"
cp -R frontend/dist "$assets/frontend"
cp web/backend/user.sites.bin config/default-category.yaml "$assets/"
cp -R scripts/sqls "$assets/"
mkdir -p "$(dirname -- "$output")"
cd "$stage"
flags="-s -w -X main.releaseVersion=v$(cat "$root/VERSION")"
if [ "$(go env GOOS)" = windows ]; then
    arch=$(go env GOARCH)
    GOOS="$(go env GOHOSTOS)" GOARCH="$(go env GOHOSTARCH)" go tool rsrc \
        -arch "$arch" -ico "$root/package/nas-tools.ico" -o "cmd/server/icon_windows_$arch.syso"
    flags="$flags -H=windowsgui"
fi
CGO_ENABLED=0 go build -tags portable -trimpath -ldflags="$flags" -o "$output" ./cmd/server
