#!/bin/sh
# Runs inside the built image with the flags that action-runner-scaler passes to the image class: builds an image whose
# files belong to several users, then writes it the way a push does.

set -eu

work=$(mktemp -d)
cat >"$work/Containerfile" <<'FILE'
FROM docker.io/library/debian:trixie-slim AS build
RUN echo built >/built && chown 65534:65534 /built
FROM docker.io/library/debian:trixie-slim
RUN useradd --system --uid 10001 --create-home app
COPY --from=build --chown=10001 /built /home/app/built
USER 10001
FILE

podman build --tag probe "$work"
[ "$(podman image inspect --format '{{.Config.User}}' probe)" = 10001 ] || { echo "FAIL: the image has another user" >&2; exit 1; }
podman push --format v2s2 --digestfile "$work/digest" probe "dir:$work/pushed"
grep -Eq '^sha256:[0-9a-f]{64}$' "$work/digest" || { echo "FAIL: the push gave no digest" >&2; exit 1; }
echo "an image is built and written"
