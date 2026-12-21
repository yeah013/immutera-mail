#!/usr/bin/env bash
# Immutera Mail CI 自动部署脚本（由 Gitee Go 通过受限 SSH 强制命令调用）
# 输入：stdin 为发布包 release.tgz，内含 immutera-mail-gateway、web.tgz、VERSION
set -euo pipefail
umask 077

VERSION=""
BACKUP=""
LOG=/var/log/immutera-ci-deploy.log
TMP="$(mktemp -d /tmp/immutera-ci.XXXXXX)"
trap 'rm -rf "$TMP"' EXIT

log() {
  local msg="[$(date '+%F %T')] $*"
  echo "$msg"
  echo "$msg" >> "$LOG" 2>/dev/null || true
}

# 1. 接收并校验发布包
MAX_BYTES=$((200 * 1024 * 1024))
head -c $((MAX_BYTES + 1)) > "$TMP/release.tgz"
BYTES=$(stat -c%s "$TMP/release.tgz")
if [ "$BYTES" -eq 0 ] || [ "$BYTES" -gt "$MAX_BYTES" ]; then
  log "ERROR: invalid release bundle size=$BYTES"
  exit 1
fi
mkdir -p "$TMP/out"
tar -xzf "$TMP/release.tgz" -C "$TMP/out"
if [ -f "$TMP/out/release/VERSION" ]; then
  OUT="$TMP/out/release"
else
  OUT="$TMP/out"
fi
test -x "$OUT/immutera-mail-gateway"
test -f "$OUT/web.tgz"
test -f "$OUT/VERSION"
VERSION="$(tr -d '[:space:]' < "$OUT/VERSION")"
if ! [[ "$VERSION" =~ ^[0-9A-Za-z._-]+$ ]]; then
  log "ERROR: invalid version '$VERSION'"
  exit 1
fi
if ! tar -tzf "$OUT/web.tgz" >/dev/null 2>&1; then
  log "ERROR: invalid web.tgz"
  exit 1
fi

BIN=/opt/immutera-mail/bin/immutera-mail-gateway
WEBDIR=/opt/immutera-mail/web
ENVFILE=/etc/immutera-mail/gateway.env
SVC=immutera-mail-gateway
log "=== deploy start version=$VERSION bytes=$BYTES ==="

# 2. 备份当前版本
BACKUP="/opt/immutera-mail/backups/ci-$(date +%Y%m%d-%H%M%S)-pre-$VERSION"
install -d -m 0700 "$BACKUP"
cp -a "$BIN" "$BACKUP/immutera-mail-gateway"
cp -a "$WEBDIR" "$BACKUP/web"
cp -a "$ENVFILE" "$BACKUP/gateway.env"
chmod 0600 "$BACKUP/gateway.env"
ls -1dt /opt/immutera-mail/backups/ci-* 2>/dev/null | tail -n +9 | xargs -r rm -rf || true

rollback() {
  log "ERROR: deploy failed, rolling back to previous version"
  systemctl stop "$SVC" >/dev/null 2>&1 || true
  install -m 0755 -o immutera -g immutera "$BACKUP/immutera-mail-gateway" "$BIN"
  rm -rf "$WEBDIR"
  cp -a "$BACKUP/web" "$WEBDIR"
  chown -R immutera:immutera "$WEBDIR"
  cp -a "$BACKUP/gateway.env" "$ENVFILE"
  chown root:immutera "$ENVFILE"
  chmod 0640 "$ENVFILE"
  systemctl start "$SVC" >/dev/null 2>&1 || true
  log "=== rollback finished ==="
}

# 3. 安装二进制与前端
systemctl stop "$SVC" || true
if ! install -m 0755 -o immutera -g immutera "$OUT/immutera-mail-gateway" "$BIN"; then
  rollback; exit 1
fi
rm -rf /opt/immutera-mail/web.new
install -d -m 0755 -o immutera -g immutera /opt/immutera-mail/web.new
if ! tar -xzf "$OUT/web.tgz" -C /opt/immutera-mail/web.new; then
  rollback; exit 1
fi
chown -R immutera:immutera /opt/immutera-mail/web.new
rm -rf /opt/immutera-mail/web.prev
mv "$WEBDIR" /opt/immutera-mail/web.prev
mv /opt/immutera-mail/web.new "$WEBDIR"

# 4. 更新版本环境变量（保留原有权限）
if grep -q '^IM_VERSION=' "$ENVFILE"; then
  sed -i "s/^IM_VERSION=.*/IM_VERSION=$VERSION/" "$ENVFILE"
else
  echo "IM_VERSION=$VERSION" >> "$ENVFILE"
fi
chown root:immutera "$ENVFILE"
chmod 0640 "$ENVFILE"

# 5. 启动并健康检查（必须匹配目标版本）
systemctl start "$SVC" || { rollback; exit 1; }
OK=0
for _ in 1 2 3 4 5 6 7 8 9 10; do
  if systemctl is-active --quiet "$SVC"; then
    BODY="$(curl -fsS --max-time 2 http://127.0.0.1:18444/healthz 2>/dev/null || true)"
    if echo "$BODY" | grep -q "\"version\":\"$VERSION\""; then
      OK=1
      break
    fi
  fi
  sleep 1
done
if [ "$OK" -ne 1 ]; then
  rollback
  exit 1
fi
log "=== deploy success version=$VERSION backup=$(basename "$BACKUP") ==="
echo "DEPLOY_OK version=$VERSION"
