#!/usr/bin/env bash
# Gitee Go 构建阶段直接 SSH 部署到生产，不依赖主机组 Agent
set -euo pipefail

RELEASE="${1:-dist/release.tgz}"
HOST="${DEPLOY_HOST:?missing DEPLOY_HOST}"
USER_NAME="${DEPLOY_USER:?missing DEPLOY_USER}"

if [ ! -f "$RELEASE" ]; then
  echo "ERROR: release bundle not found: $RELEASE" >&2
  exit 1
fi

if ! command -v ssh >/dev/null 2>&1; then
  echo "ERROR: ssh client not found in build environment" >&2
  exit 1
fi

HOME_DIR="${HOME:-/tmp}"
mkdir -p "$HOME_DIR/.ssh"
chmod 700 "$HOME_DIR/.ssh"
KEY="$HOME_DIR/.ssh/im_deploy_key"
umask 077

if [ -n "${IM_DEPLOY_KEY_B64:-}" ]; then
  printf '%s' "$IM_DEPLOY_KEY_B64" | tr -d '\r\n ' | base64 -d > "$KEY"
elif [ -n "${IM_DEPLOY_KEY_1:-}" ]; then
  printf '%s%s%s' "$IM_DEPLOY_KEY_1" "${IM_DEPLOY_KEY_2:-}" "${IM_DEPLOY_KEY_3:-}" | tr -d '\r\n ' | base64 -d > "$KEY"
else
  echo "ERROR: missing IM_DEPLOY_KEY_B64 or IM_DEPLOY_KEY_1~3" >&2
  exit 1
fi

chmod 600 "$KEY"
if [ ! -s "$KEY" ]; then
  echo "ERROR: decoded deploy key is empty" >&2
  exit 1
fi

echo "Deploying $(du -h "$RELEASE" | cut -f1) bundle to ${USER_NAME}@${HOST}..."
ssh -i "$KEY" \
  -o BatchMode=yes \
  -o StrictHostKeyChecking=no \
  -o UserKnownHostsFile=/dev/null \
  -o IdentitiesOnly=yes \
  -o ConnectTimeout=20 \
  -o LogLevel=ERROR \
  "${USER_NAME}@${HOST}" "sudo -n /usr/local/sbin/immutera-ci-deploy" < "$RELEASE"