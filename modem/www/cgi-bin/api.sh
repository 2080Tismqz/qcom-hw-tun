#!/bin/sh
BASE=/data/hw_tun
LOG=/tmp/sing-box.log
CONF="$BASE/config.json"
ENVF="$BASE/settings.env"

[ -f "$ENVF" ] && . "$ENVF"
GADGET_IP=${GADGET_IP:-192.168.225.1}
DHCP_GW=${DHCP_GW:-0}
UPSTREAM_TYPE=${UPSTREAM_TYPE:-socks}
UPSTREAM_HOST=${UPSTREAM_HOST:-192.168.225.100}
UPSTREAM_PORT=${UPSTREAM_PORT:-2080}

# Parse query param "action"
ACTION=$(echo "$QUERY_STRING" | sed -n 's/.*action=\([^&]*\).*/\1/p')

json_escape() {
    sed 's/\\/\\\\/g; s/"/\\"/g; s/\r//g' | awk '{printf "%s\\n", $0}'
}

send_json() {
    printf "Content-Type: application/json; charset=utf-8\r\n"
    printf "Cache-Control: no-store\r\n\r\n"
    printf "%s\n" "$1"
}

case "$ACTION" in
status)
    SB_PID=$(pidof sing-box 2>/dev/null | awk '{print $1}')
    SB_RUNNING="false"
    [ -n "$SB_PID" ] && SB_RUNNING="true"
    SB_VER=$("$BASE/sing-box" version 2>/dev/null | head -n 1 | sed 's/"/\\"/g')
    TUN_IP=$(ip -4 addr show dev tun0 2>/dev/null | awk '/inet /{print $2}' | head -n 1)
    NETDEV=""
    for d in bridge0 rndis0 usb0 ecm0; do
        if ip -4 addr show dev "$d" 2>/dev/null | grep -q "inet "; then
            NETDEV="$d"; break
        fi
    done
    [ -z "$NETDEV" ] && NETDEV="bridge0"
    USB_IP=$(ip -4 addr show dev "$NETDEV" 2>/dev/null | awk '/inet /{print $2}' | head -n 1)
    PEER_IP=$(ip neigh show dev "$NETDEV" 2>/dev/null | awk '$1 ~ /^192\.168\.225\./ {print $1; exit}')
    [ -z "$PEER_IP" ] && PEER_IP=$(awk '{print $3; exit}' /tmp/hw_tun_dnsmasq.leases 2>/dev/null)
    MEM_FREE=$(awk '/MemAvailable|MemFree/{print int($2/1024); exit}' /proc/meminfo)
    MEM_TOT=$(awk '/MemTotal/{print int($2/1024); exit}' /proc/meminfo)
    UPTIME=$(awk '{print int($1)}' /proc/uptime)
    TEMP=$(cat /sys/class/thermal/thermal_zone*/temp 2>/dev/null | awk '$1>10000 && $1<120000 {printf "%.1f", $1/1000; exit}')
    TUN_RX=$(cat /sys/class/net/tun0/statistics/rx_bytes 2>/dev/null || echo 0)
    TUN_TX=$(cat /sys/class/net/tun0/statistics/tx_bytes 2>/dev/null || echo 0)
    send_json "{\"running\":$SB_RUNNING,\"pid\":\"$SB_PID\",\"version\":\"$SB_VER\",\"tun_ip\":\"$TUN_IP\",\"usb_dev\":\"$NETDEV\",\"usb_ip\":\"$USB_IP\",\"peer_ip\":\"$PEER_IP\",\"mem_free_mb\":${MEM_FREE:-0},\"mem_total_mb\":${MEM_TOT:-0},\"uptime_s\":${UPTIME:-0},\"temp_c\":\"${TEMP:-N/A}\",\"tun_rx\":${TUN_RX:-0},\"tun_tx\":${TUN_TX:-0},\"dhcp_gw\":\"$DHCP_GW\",\"upstream_type\":\"$UPSTREAM_TYPE\",\"upstream_host\":\"$UPSTREAM_HOST\",\"upstream_port\":\"$UPSTREAM_PORT\"}"
    ;;

start)
    "$BASE/start.sh" start >/dev/null 2>&1
    send_json '{"ok":true,"msg":"sing-box started"}'
    ;;

stop)
    "$BASE/start.sh" stop >/dev/null 2>&1
    send_json '{"ok":true,"msg":"sing-box stopped"}'
    ;;

restart)
    "$BASE/start.sh" restart >/dev/null 2>&1
    send_json '{"ok":true,"msg":"sing-box restarted"}'
    ;;

get_config)
    printf "Content-Type: application/json; charset=utf-8\r\nCache-Control: no-store\r\n\r\n"
    if [ -f "$CONF" ]; then
        cat "$CONF"
    else
        echo "{}"
    fi
    ;;

save_config)
    TMP=/tmp/sb_new_config.json
    cat > "$TMP"
    CHK=$("$BASE/sing-box" check -c "$TMP" 2>&1)
    if [ $? -ne 0 ]; then
        rm -f "$TMP"
        ESC=$(printf "%s" "$CHK" | json_escape)
        send_json "{\"ok\":false,\"error\":\"$ESC\"}"
    else
        mv "$TMP" "$CONF"
        "$BASE/start.sh" restart >/dev/null 2>&1
        send_json '{"ok":true,"msg":"Config validated, saved, and sing-box restarted"}'
    fi
    ;;

apply_bridge)
    BODY=$(cat)
    UTYPE=$(echo "$BODY" | sed -n 's/.*"type"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p')
    UHOST=$(echo "$BODY" | sed -n 's/.*"host"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p')
    UPORT=$(echo "$BODY" | sed -n 's/.*"port"[[:space:]]*:[[:space:]]*\([0-9]*\).*/\1/p')
    DGW=$(echo "$BODY" | sed -n 's/.*"dhcp_gw"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p')
    [ -z "$UTYPE" ] && UTYPE="socks"
    [ -z "$UHOST" ] && UHOST="192.168.225.100"
    [ -z "$UPORT" ] && UPORT="2080"
    [ -z "$DGW" ] && DGW="$DHCP_GW"

    cat > "$ENVF" <<EOF
GADGET_IP=$GADGET_IP
DHCP_GW=$DGW
AUTOSTART=1
UPSTREAM_TYPE=$UTYPE
UPSTREAM_HOST=$UHOST
UPSTREAM_PORT=$UPORT
EOF

    if [ "$UTYPE" = "direct" ]; then
        OUTBOUND='{"type":"direct","tag":"proxy"}'
    else
        OUTBOUND="{\"type\":\"$UTYPE\",\"tag\":\"proxy\",\"server\":\"$UHOST\",\"server_port\":$UPORT}"
    fi

    cat > "$CONF" <<EOF
{
  "log": { "level": "info", "timestamp": true },
  "dns": {
    "servers": [
      { "tag": "remote", "address": "tcp://8.8.8.8", "detour": "proxy" }
    ],
    "final": "remote"
  },
  "inbounds": [
    {
      "type": "tun",
      "tag": "tun-in",
      "interface_name": "tun0",
      "address": ["172.19.0.1/30"],
      "mtu": 1400,
      "auto_route": true,
      "strict_route": false,
      "route_exclude_address": ["192.168.225.0/24", "255.255.255.255/32"],
      "stack": "system"
    },
    {
      "type": "redirect",
      "tag": "redirect-in",
      "listen": "0.0.0.0",
      "listen_port": 7891
    },
    {
      "type": "direct",
      "tag": "dns-in",
      "listen": "0.0.0.0",
      "listen_port": 53
    },
    {
      "type": "mixed",
      "tag": "mixed-in",
      "listen": "0.0.0.0",
      "listen_port": 7890
    }
  ],
  "outbounds": [
    $OUTBOUND,
    { "type": "direct", "tag": "direct" },
    { "type": "dns", "tag": "dns-out" }
  ],
  "route": {
    "default_interface": "bridge0",
    "final": "proxy",
    "rules": [
      { "inbound": "dns-in", "outbound": "dns-out" },
      { "protocol": "dns", "outbound": "dns-out" },
      { "ip_cidr": ["192.168.225.0/24", "127.0.0.0/8"], "outbound": "direct" }
    ]
  },
  "experimental": {
    "clash_api": {
      "external_controller": "0.0.0.0:9090"
    }
  }
}
EOF
    CHK=$("$BASE/sing-box" check -c "$CONF" 2>&1)
    if [ $? -ne 0 ]; then
        ESC=$(printf "%s" "$CHK" | json_escape)
        send_json "{\"ok\":false,\"error\":\"$ESC\"}"
    else
        "$BASE/start.sh" net >/dev/null 2>&1
        "$BASE/start.sh" restart >/dev/null 2>&1
        send_json '{"ok":true,"msg":"Bridge config & network applied"}'
    fi
    ;;

set_time)
    TS=$(printf "%s" "$QUERY_STRING" | sed -n 's/.*ts=\([0-9][0-9]*\).*/\1/p')
    if [ -n "$TS" ] && [ "$TS" -gt 1700000000 ] 2>/dev/null; then
        date -u -s "@$TS" >/dev/null 2>&1
        NOW=$(date -u '+%Y-%m-%d %H:%M:%S UTC')
        send_json "{\"ok\":true,\"time\":\"$NOW\"}"
    else
        send_json '{"ok":false,"error":"invalid timestamp"}'
    fi
    ;;

logs)
    printf "Content-Type: text/plain; charset=utf-8\r\nCache-Control: no-store\r\n\r\n"
    tail -n 120 "$LOG" 2>/dev/null || echo "(no logs yet)"
    ;;

routes)
    printf "Content-Type: text/plain; charset=utf-8\r\nCache-Control: no-store\r\n\r\n"
    echo "=== IP ADDR ==="
    ip -4 addr show
    echo "=== IP ROUTE ==="
    ip route show
    echo "=== IPTABLES NAT ==="
    iptables -t nat -S POSTROUTING 2>/dev/null
    ;;

*)
    send_json '{"ok":false,"error":"unknown action"}'
    ;;
esac
