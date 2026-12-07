#!/bin/sh
# Exercise a locally built image with a fresh Docker-managed config volume.
set -eu
image=${1:?usage: smoke-production.sh IMAGE}
volume=$(docker volume create)
container=
cleanup() {
    if [ -n "$container" ]; then docker rm -f "$container" >/dev/null; fi
    docker volume rm "$volume" >/dev/null
}
trap cleanup EXIT
trap 'exit 1' INT TERM
container=$(docker run -d --network none --mount "type=volume,source=$volume,target=/config" \
    -e UMASK=027 "$image")
wait_ready() {
    attempts=0
    until docker exec "$container" /usr/local/bin/nas-tools-go healthcheck >/dev/null 2>&1; do
        attempts=$((attempts + 1))
        if [ "$attempts" -ge 60 ] || [ "$(docker inspect -f '{{.State.Running}}' "$container")" != true ]; then
            docker logs "$container" >&2
            return 1
        fi
        sleep 1
    done
}
wait_ready
version_file="$(dirname "$0")/../VERSION"
test "$(docker exec "$container" /usr/local/bin/nas-tools-go --version)" = "v$(cat "$version_file")"
docker exec "$container" sh -ec '
    test "$(readlink /proc/1/exe)" = /usr/local/bin/nas-tools-go || grep -qx nas-tools-go /proc/1/comm
    grep -Eq "^Uid:[[:space:]]+911([[:space:]]|$)" /proc/1/status
    grep -Eq "^Gid:[[:space:]]+911([[:space:]]|$)" /proc/1/status
    grep -Eq "^Umask:[[:space:]]+0027$" /proc/1/status
    for executable in python python3 pip pip3; do
        if command -v "$executable" >/dev/null; then exit 1; fi
    done
    for executable in ffmpeg whisper-cli chromium rclone aria2c nastool-ct2-whisper; do
        command -v "$executable" >/dev/null
    done
    whisper-cli --help >/dev/null 2>&1
    helper_status=0
    nastool-ct2-whisper || helper_status=$?
    test "$helper_status" = 2
    test -z "$(find /app -name "*.py" -print -quit)"
    test -s /app/frontend/dist/index.html && test -s /app/frontend/dist/api-docs.html
    test -s /config/config.yaml.initial-password && test -s /config/user.db && test -s /config/media.db
'
snapshot=$(docker exec "$container" sha256sum /config/config.yaml /config/config.yaml.initial-password)
docker restart "$container" >/dev/null
wait_ready
test "$(docker exec "$container" sha256sum /config/config.yaml /config/config.yaml.initial-password)" = "$snapshot"
