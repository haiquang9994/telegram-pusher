#!/usr/bin/env bash
# Builds the telegram-pusher Docker image locally and ships it to a remote
# server via docker save/scp/docker load — no image registry needed. See
# README.md in this folder for prerequisites and the full walkthrough.
set -euo pipefail

: "${DEPLOY_HOST:?Set DEPLOY_HOST, e.g. DEPLOY_HOST=user@your-server}"
: "${DEPLOY_PATH:?Set DEPLOY_PATH, the telegram-pusher-go checkout path on the server, e.g. /home/user/telegram-pusher-go}"

PLATFORM="${DOCKER_PLATFORM:-}"
REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

echo "==> Building telegram-pusher:latest from $REPO_ROOT"
if [ -n "$PLATFORM" ]; then
  docker build --platform "$PLATFORM" -t telegram-pusher:latest "$REPO_ROOT"
else
  docker build -t telegram-pusher:latest "$REPO_ROOT"
fi

LOCAL_TAR="$(mktemp --suffix=.tar.gz)"
trap 'rm -f "$LOCAL_TAR"' EXIT

echo "==> Saving image to $LOCAL_TAR"
docker save telegram-pusher:latest | gzip > "$LOCAL_TAR"

echo "==> Pruning dangling images left over from previous builds (local)"
docker image prune -f >/dev/null

echo "==> Uploading to $DEPLOY_HOST"
REMOTE_TAR="$(ssh "$DEPLOY_HOST" mktemp --suffix=.tar.gz)"
scp "$LOCAL_TAR" "$DEPLOY_HOST:$REMOTE_TAR"

echo "==> Loading image and restarting the service on $DEPLOY_HOST"
ssh "$DEPLOY_HOST" "
  set -e
  docker load -i '$REMOTE_TAR'
  rm -f '$REMOTE_TAR'
  cd '$DEPLOY_PATH'
  docker compose up -d
  docker image prune -f >/dev/null
"

echo "==> Done"
