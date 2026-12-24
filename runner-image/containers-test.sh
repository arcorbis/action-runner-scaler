#!/bin/bash
# Runs inside the built image with the flags that action-runner-scaler passes to the e2e class: starts a database in a
# network of its own, reaches it by name and by a published port, then checks what the flags must keep closed.

set -euo pipefail

fail() {
    echo "FAIL: $1" >&2
    exit 1
}

image=docker.io/library/postgres:19.0-trixie
podman pull --quiet "$image" >/dev/null

podman network create probe >/dev/null
podman run --detach --name database --network probe --publish 127.0.0.1::5432 --env POSTGRES_PASSWORD=probe "$image" >/dev/null
ready=
for _ in $(seq 1 60); do
    if podman exec database pg_isready --quiet --host 127.0.0.1; then
        ready=1
        break
    fi
    sleep 1
done
[ -n "$ready" ] || { podman logs --tail 5 database >&2; fail "the database never answered"; }

answer=$(podman run --rm --network probe --env PGPASSWORD=probe "$image" \
    psql --host database --username postgres --tuples-only --no-align --command 'select 41 + 1')
[ "$answer" = 42 ] || fail "another container did not reach the database by name: $answer"

port=$(podman port database 5432/tcp)
timeout 5 bash -c "exec 3<>/dev/tcp/127.0.0.1/${port##*:}" || fail "the published port does not answer"

podman rm --force --volumes database >/dev/null
podman network rm probe >/dev/null
echo "a job starts containers and reaches them"

# A job can become the root user of its container, so each check runs as both users. A setting is written with its own value.
as_runner() { bash -c "$1"; }
as_container_root() { podman unshare bash -c "$1"; }
for user in as_runner as_container_root; do
    if $user 'echo h >/proc/sysrq-trigger' 2>/dev/null; then fail "$user writes /proc/sysrq-trigger"; fi
    for setting in kernel/core_pattern kernel/modprobe vm/swappiness; do
        value=$(cat "/proc/sys/$setting")
        if $user "echo '$value' >/proc/sys/$setting" 2>/dev/null; then fail "$user writes /proc/sys/$setting"; fi
    done
    bytes=$($user 'head -c 16 /proc/kcore 2>/dev/null | wc -c')
    [ "$bytes" -eq 0 ] || fail "$user reads /proc/kcore"
done
if podman run --rm --privileged --user 0 "$image" true 2>/dev/null; then fail "a privileged container starts"; fi
echo "the kernel of the host stays closed"
