#!/usr/bin/env bash
set -uo pipefail

CERT_DIR="${ROX_CERT_DIR:-/run/secrets/stackrox.io/certs}"
PGDATA="${PGDATA:-/var/lib/postgresql/data/pgdata}"
POLL_INTERVAL="${ROX_CERT_POLL_INTERVAL:-5s}"

# Timestamp format matches PostgreSQL.
log() { echo "$(date -u '+%Y-%m-%d %H:%M:%S.%3N UTC') cert-watcher: $*"; }

# This script runs as PID 1 of the cert-watcher container, and the image's
# STOPSIGNAL is SIGINT (see the postgres image Dockerfile). The kernel drops
# terminating signals with default disposition when they are delivered to
# PID 1, so without an explicit trap the container ignores shutdown and the
# pod only terminates via SIGKILL after its full grace period. Trap both INT
# and TERM so we exit promptly regardless of which signal was sent.
shutdown() {
    log "shutdown signal received, exiting"
    exit 0
}
trap shutdown INT TERM

# Bash defers trap handling while a foreground child is running, and the
# signal reaches only this script (PID 1), never the child. Sleeping in the
# background and waiting on it lets the trap fire immediately instead of up
# to POLL_INTERVAL later.
sleep_and_wait() {
    sleep "$1" &
    wait $!
}

if ! command -v pg_ctl &>/dev/null; then
    log "ERROR: pg_ctl not found, certificate reload will not work"
    sleep_and_wait infinity
fi

log "waiting for PostgreSQL to start..."
while ! pg_ctl status -D "$PGDATA" >/dev/null 2>&1; do sleep_and_wait 1s; done

log "watching ${CERT_DIR} for changes (interval: ${POLL_INTERVAL}, pgdata: ${PGDATA})"

# HASH starts empty so the first iteration always triggers a reload. This is
# harmless (postgres re-reads the same certs) and eliminates any race between
# postgres startup and secret volume updates.
HASH=""
while true; do
    NEW_HASH=$(cat "$CERT_DIR"/server.crt "$CERT_DIR"/server.key 2>/dev/null | md5sum | awk '{print $1}')
    if [ -n "$NEW_HASH" ] && [ "$NEW_HASH" != "$HASH" ]; then
        log "TLS certificates changed, reloading PostgreSQL"
        if ! pg_ctl reload -D "$PGDATA"; then
            log "pg_ctl reload failed, will retry"
            continue
        fi
        HASH="$NEW_HASH"
    fi
    sleep_and_wait "$POLL_INTERVAL"
done
