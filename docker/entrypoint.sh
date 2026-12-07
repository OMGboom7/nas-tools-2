#!/bin/sh
set -eu

fail() { echo "nas-tools: $*" >&2; exit 1; }

current_uid=$(id -u)
current_gid=$(id -g)
if [ "$current_uid" = 0 ]; then
    uid=${PUID:-911}
    gid=${PGID:-911}
else
    uid=${PUID:-$current_uid}
    gid=${PGID:-$current_gid}
fi
case "$uid" in ''|*[!0-9]*) fail "PUID must be a numeric user ID";; esac
case "$gid" in ''|*[!0-9]*) fail "PGID must be a numeric group ID";; esac
while [ "${uid#0}" != "$uid" ] && [ "$uid" != 0 ]; do uid=${uid#0}; done
while [ "${gid#0}" != "$gid" ] && [ "$gid" != 0 ]; do gid=${gid#0}; done
mask=${UMASK:-022}
case "$mask" in [0-7][0-7][0-7]|0[0-7][0-7][0-7]) umask "$mask";; *) fail "UMASK must be an octal file mode";; esac

if [ "$uid:$gid" != "$current_uid:$current_gid" ]; then
    [ "$current_uid" = 0 ] || fail "PUID/PGID must match the container --user setting"
    # Re-enter as the media owner so home setup and all application writes use that identity.
    export PUID="$uid" PGID="$gid"
    if command -v su-exec >/dev/null 2>&1; then
        exec su-exec "$uid:$gid" "$0" "$@"
    fi
    exec setpriv --reuid="$uid" --regid="$gid" --clear-groups "$0" "$@"
fi

if [ ! -w "${HOME:-/app}" ]; then
    HOME=$(mktemp -d)
    export HOME
fi
export NASTOOL_DISABLE_LEGACY=true
exec /usr/local/bin/nas-tools-go "$@"
