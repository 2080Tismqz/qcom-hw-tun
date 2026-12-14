#!/usr/bin/env bash
# One-click ADB installer for Qcom HW-TUN on Qualcomm OpenLinux (LE) modems
# Usage: ./install-modem.sh /path/to/sing-box-linux-armv7
set -euo pipefail

SINGBOX_BIN="${1:-}"
SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"

if [[ -z "$SINGBOX_BIN" || ! -f "$SINGBOX_BIN" ]]; then
    echo "Usage: $0 /path/to/sing-box-binary (e.g., sing-box linux-armv7 or linux-arm64)"
    exit 1
fi

echo "[1/5] Checking ADB device..."
adb get-state >/dev/null

echo "[2/5] Preparing /data/hw_tun on modem..."
adb shell "mkdir -p /data/hw_tun/www/cgi-bin"

echo "[3/5] Pushing sing-box binary and appliance files..."
adb push "$SINGBOX_BIN" /data/hw_tun/sing-box
adb push "$SCRIPT_DIR/start.sh" /data/hw_tun/start.sh
adb push "$SCRIPT_DIR/config.json" /data/hw_tun/config.json
adb push "$SCRIPT_DIR/settings.env" /data/hw_tun/settings.env
adb push "$SCRIPT_DIR/www/index.html" /data/hw_tun/www/index.html
adb push "$SCRIPT_DIR/www/cgi-bin/api.sh" /data/hw_tun/www/cgi-bin/api.sh
adb shell "chmod +x /data/hw_tun/sing-box /data/hw_tun/start.sh /data/hw_tun/www/cgi-bin/api.sh"

echo "[4/5] Installing systemd service & SELinux permissive..."
adb push "$SCRIPT_DIR/hw-tun.service" /tmp/hw-tun.service
adb shell "mount -o remount,rw / 2>/dev/null || true
setenforce 0 2>/dev/null || true
if [ -f /etc/selinux/config ]; then
    sed -i 's/^SELINUX=enforcing/SELINUX=permissive/' /etc/selinux/config
fi
cp /tmp/hw-tun.service /etc/systemd/system/hw-tun.service
rm -f /tmp/hw-tun.service
systemctl daemon-reload 2>/dev/null || true
systemctl enable hw-tun.service 2>/dev/null || true"

echo "[5/5] Starting Qcom HW-TUN appliance..."
adb shell "/data/hw_tun/start.sh boot"
echo "[OK] Installed! Modem Web UI: http://192.168.225.1:8080"
