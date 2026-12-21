#!/usr/bin/env sh
# Gitee Go 构建阶段直接 SSH 部署到生产，不依赖主机组 Agent
set -eu

RELEASE="${1:-dist/release.tgz}"
HOST="${DEPLOY_HOST:-118.193.33.166}"
USER_NAME="${DEPLOY_USER:-ubuntu}"

if [ ! -f "$RELEASE" ]; then
  echo "ERROR: release bundle not found: $RELEASE" >&2
  exit 1
fi

install_ssh() {
  if command -v apt-get >/dev/null 2>&1; then
    apt-get update -qq && apt-get install -y -qq openssh-client >/dev/null
  elif command -v apk >/dev/null 2>&1; then
    apk add --no-cache openssh-client >/dev/null
  elif command -v dnf >/dev/null 2>&1; then
    dnf install -y -q openssh-clients >/dev/null
  elif command -v yum >/dev/null 2>&1; then
    yum install -y -q openssh-clients >/dev/null
  else
    echo "ERROR: no supported package manager to install ssh" >&2
    return 1
  fi
}

if ! command -v ssh >/dev/null 2>&1; then
  echo "[ci] ssh client not found, installing..." >&2
  if [ "$(id -u)" -eq 0 ]; then
    install_ssh
  elif command -v sudo >/dev/null 2>&1; then
    if command -v apt-get >/dev/null 2>&1; then
      sudo -n apt-get update -qq && sudo -n apt-get install -y -qq openssh-client >/dev/null
    elif command -v apk >/dev/null 2>&1; then
      sudo -n apk add --no-cache openssh-client >/dev/null
    elif command -v dnf >/dev/null 2>&1; then
      sudo -n dnf install -y -q openssh-clients >/dev/null
    elif command -v yum >/dev/null 2>&1; then
      sudo -n yum install -y -q openssh-clients >/dev/null
    fi
  fi
fi
command -v ssh >/dev/null 2>&1 || { echo "ERROR: ssh client unavailable" >&2; exit 1; }

HOME_DIR="${HOME:-/tmp}"
mkdir -p "$HOME_DIR/.ssh"
chmod 700 "$HOME_DIR/.ssh"
KEY="$HOME_DIR/.ssh/im_deploy_key"
umask 077

clean_seg() {
  v=$(printf '%s' "$1" | tr -d ' \t\r\n')
  case "$v" in
    IM_DEPLOY_KEY_*=*) v=${v#*=} ;;
  esac
  printf '%s' "$v" | sed 's/^=*//'
}

echo "[ci] preparing deploy key..."
K1=$(clean_seg "${IM_DEPLOY_KEY_1:-}")
K2=$(clean_seg "${IM_DEPLOY_KEY_2:-}")
K3=$(clean_seg "${IM_DEPLOY_KEY_3:-}")
KB=$(clean_seg "${IM_DEPLOY_KEY_B64:-}")
echo "[ci] key lens: 1=${#K1} 2=${#K2} 3=${#K3} b64=${#KB}"
if [ -n "$KB" ]; then
  printf '%s' "$KB" | base64 -d > "$KEY"
elif [ -n "$K1" ]; then
  printf '%s%s%s' "$K1" "$K2" "$K3" | base64 -d > "$KEY"
else
  echo "ERROR: missing IM_DEPLOY_KEY_B64 or IM_DEPLOY_KEY_1~3" >&2
  exit 1
fi

chmod 600 "$KEY"
if [ ! -s "$KEY" ]; then
  echo "ERROR: decoded deploy key is empty" >&2
  exit 1
fi
if ! grep -q 'PRIVATE KEY' "$KEY"; then
  echo "ERROR: decoded deploy key looks invalid (check IM_DEPLOY_KEY_* variables)" >&2
  exit 1
fi

echo "[ci] deploying $(du -h "$RELEASE" | cut -f1) bundle to ${USER_NAME}@${HOST}..."
ssh -i "$KEY" \
  -o BatchMode=yes \
  -o StrictHostKeyChecking=accept-new \
  -o UserKnownHostsFile=/dev/null \
  -o IdentitiesOnly=yes \
  -o ConnectTimeout=20 \
  -o LogLevel=ERROR \
  "${USER_NAME}@${HOST}" "sudo -n /usr/local/sbin/immutera-ci-deploy" < "$RELEASE"