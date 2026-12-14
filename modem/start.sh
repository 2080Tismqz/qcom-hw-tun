#!/bin/sh
# Qcom HW-TUN Plug-and-Play Hardware TUN + sing-box Appliance
BASE=/data/hw_tun
LOG=/tmp/sing-box.log
PIDFILE=/tmp/sing-box.pid
HTTPD_PID=/tmp/hw_tun_httpd.pid
DNSMASQ_PID=/tmp/hw_tun_dnsmasq.pid

[ -f "$BASE/settings.env" ] && . "$BASE/settings.env"
GADGET_IP=${GADGET_IP:-192.168.225.1}
DHCP_GW=${DHCP_GW:-0}
AUTOSTART=${AUTOSTART:-1}

find_usb_net() {
    for dev in rndis0 usb0 ecm0; do
        if [ -d "/sys/class/net/$dev" ]; then
            echo "$dev"
            return 0
        fi
    done
    return 1
}

cleanup_bloat() {
    # Stop unused cellular/audio daemons to keep RAM lean; keep adbd & usb intact
    for p in mbimd csd_server ipacmdiag ; do
        killall "$p" 2>/dev/null || true
    done
}

setup_net() {
    # Wait up to 30s for bridge0 (preferred, created by QCMAP) or rndis0
    NETDEV=""
    i=0
    while [ $i -lt 30 ]; do
        if [ -d /sys/class/net/bridge0 ]; then
            NETDEV="bridge0"
            break
        fi
        sleep 1
        i=$((i + 1))
    done
    if [ -z "$NETDEV" ]; then
        NETDEV=$(find_usb_net) || return 1
    fi
    ip addr show dev "$NETDEV" | grep -q "${GADGET_IP}/24" || ip addr add "${GADGET_IP}/24" dev "$NETDEV" 2>/dev/null || true
    ip link set "$NETDEV" up

    echo 1 > /proc/sys/net/ipv4/ip_forward
    echo 0 > /proc/sys/net/ipv4/conf/all/rp_filter 2>/dev/null || true
    echo 0 > /proc/sys/net/ipv4/conf/"$NETDEV"/rp_filter 2>/dev/null || true
    # Balanced performance tuning for single-core Cortex-A7 (253MB RAM) + USB 3.0 RNDIS
    echo performance > /sys/devices/system/cpu/cpu0/cpufreq/scaling_governor 2>/dev/null || true
    echo 1048576 > /proc/sys/net/core/rmem_max 2>/dev/null || true
    echo 1048576 > /proc/sys/net/core/wmem_max 2>/dev/null || true
    echo 2048 > /proc/sys/net/core/netdev_max_backlog 2>/dev/null || true
    echo "4096 131072 1048576" > /proc/sys/net/ipv4/tcp_rmem 2>/dev/null || true
    echo "4096 131072 1048576" > /proc/sys/net/ipv4/tcp_wmem 2>/dev/null || true
    echo 0 > /proc/sys/net/ipv4/tcp_slow_start_after_idle 2>/dev/null || true
    ip link set dev "$NETDEV" txqueuelen 1000 2>/dev/null || true
    ip link set dev rndis0 txqueuelen 1000 2>/dev/null || true

    # Setup dnsmasq on bridge0/USB Ethernet
    [ -f "$DNSMASQ_PID" ] && kill "$(cat "$DNSMASQ_PID")" 2>/dev/null || true
    killall dnsmasq 2>/dev/null || true
    cat > /tmp/hw_tun_dnsmasq.conf <<EOF
port=0
interface=$NETDEV
bind-dynamic
dhcp-range=192.168.225.100,192.168.225.200,255.255.255.0,12h
dhcp-leasefile=/tmp/hw_tun_dnsmasq.leases
EOF
    if [ "$DHCP_GW" = "1" ]; then
        echo "dhcp-option=3,$GADGET_IP" >> /tmp/hw_tun_dnsmasq.conf
        echo "dhcp-option=6,$GADGET_IP" >> /tmp/hw_tun_dnsmasq.conf
    else
        echo "dhcp-option=3" >> /tmp/hw_tun_dnsmasq.conf
        echo "dhcp-option=6" >> /tmp/hw_tun_dnsmasq.conf
    fi
    setsid /usr/bin/dnsmasq -u root -C /tmp/hw_tun_dnsmasq.conf --pid-file="$DNSMASQ_PID" </dev/null >/dev/null 2>&1 &

    # Insert ACCEPT at top of FORWARD chain (beats QCMAP default DROP)
    iptables -D FORWARD -i "$NETDEV" -j ACCEPT 2>/dev/null || true
    iptables -D FORWARD -o "$NETDEV" -j ACCEPT 2>/dev/null || true
    iptables -I FORWARD 1 -i "$NETDEV" -j ACCEPT 2>/dev/null || true
    iptables -I FORWARD 1 -o "$NETDEV" -j ACCEPT 2>/dev/null || true
    iptables -t nat -C POSTROUTING -o tun0 -j MASQUERADE 2>/dev/null || \
        iptables -t nat -A POSTROUTING -o tun0 -j MASQUERADE 2>/dev/null || true
    iptables -t nat -C POSTROUTING -o "$NETDEV" -j MASQUERADE 2>/dev/null || \
        iptables -t nat -A POSTROUTING -o "$NETDEV" -j MASQUERADE 2>/dev/null || true
    return 0
}

start_httpd() {
    [ -f "$HTTPD_PID" ] && kill "$(cat "$HTTPD_PID")" 2>/dev/null || true
    killall httpd 2>/dev/null || true
    /usr/sbin/httpd -p 8080 -h "$BASE/www" </dev/null >/dev/null 2>&1
    pidof httpd > "$HTTPD_PID" 2>/dev/null || true
}

start_singbox() {
    stop_singbox
    [ -x "$BASE/sing-box" ] || return 1
    [ -f "$BASE/config.json" ] || return 1
    : > "$LOG"
    GOGC=100 GOMEMLIMIT=80MiB setsid "$BASE/sing-box" run -c "$BASE/config.json" </dev/null >> "$LOG" 2>&1 &
    echo $! > "$PIDFILE"
    sleep 1
    # Re-apply NAT & local bypass ip rules after tun0 appears (so DHCP & 192.168.225.0/24 never enter tun0)
    ip rule del pref 100 2>/dev/null || true
    ip rule del pref 101 2>/dev/null || true
    ip rule add pref 100 to 192.168.225.0/24 lookup main 2>/dev/null || true
    ip rule add pref 101 to 255.255.255.255/32 lookup main 2>/dev/null || true
    iptables -t nat -C POSTROUTING -o tun0 -j MASQUERADE 2>/dev/null || \
        iptables -t nat -A POSTROUTING -o tun0 -j MASQUERADE 2>/dev/null || true
    # Transparently hijack ALL port 53 DNS (UDP/TCP) from bridge0 to sing-box :53 (prevents LAN DNS timeout/poisoning)
    iptables -t nat -D PREROUTING -i bridge0 -p udp --dport 53 -j REDIRECT --to-ports 53 2>/dev/null || true
    iptables -t nat -D PREROUTING -i bridge0 -p tcp --dport 53 -j REDIRECT --to-ports 53 2>/dev/null || true
    iptables -t nat -I PREROUTING 1 -i bridge0 -p udp --dport 53 -j REDIRECT --to-ports 53 2>/dev/null || true
    iptables -t nat -I PREROUTING 1 -i bridge0 -p tcp --dport 53 -j REDIRECT --to-ports 53 2>/dev/null || true
    # Kernel-level TCP REDIRECT for transparent gateway traffic (bypasses tun0 copy overhead on 1-core A7)
    iptables -t nat -N HW_TUN_REDIR 2>/dev/null || true
    iptables -t nat -F HW_TUN_REDIR 2>/dev/null || true
    iptables -t nat -A HW_TUN_REDIR -d 0.0.0.0/8 -j RETURN
    iptables -t nat -A HW_TUN_REDIR -d 10.0.0.0/8 -j RETURN
    iptables -t nat -A HW_TUN_REDIR -d 127.0.0.0/8 -j RETURN
    iptables -t nat -A HW_TUN_REDIR -d 169.254.0.0/16 -j RETURN
    iptables -t nat -A HW_TUN_REDIR -d 172.16.0.0/12 -j RETURN
    iptables -t nat -A HW_TUN_REDIR -d 192.168.0.0/16 -j RETURN
    iptables -t nat -A HW_TUN_REDIR -d 224.0.0.0/4 -j RETURN
    iptables -t nat -A HW_TUN_REDIR -d 240.0.0.0/4 -j RETURN
    iptables -t nat -A HW_TUN_REDIR -p tcp -j REDIRECT --to-ports 7891
    iptables -t nat -D PREROUTING -i bridge0 -p tcp -j HW_TUN_REDIR 2>/dev/null || true
    iptables -t nat -A PREROUTING -i bridge0 -p tcp -j HW_TUN_REDIR 2>/dev/null || true
}

stop_singbox() {
    iptables -t nat -D PREROUTING -i bridge0 -p udp --dport 53 -j REDIRECT --to-ports 53 2>/dev/null || true
    iptables -t nat -D PREROUTING -i bridge0 -p tcp --dport 53 -j REDIRECT --to-ports 53 2>/dev/null || true
    iptables -t nat -D PREROUTING -i bridge0 -p tcp -j HW_TUN_REDIR 2>/dev/null || true
    iptables -t nat -F HW_TUN_REDIR 2>/dev/null || true
    if [ -f "$PIDFILE" ]; then
        kill "$(cat "$PIDFILE")" 2>/dev/null || true
        rm -f "$PIDFILE"
    fi
    killall sing-box 2>/dev/null || true
    sleep 1
    killall -9 sing-box 2>/dev/null || true
}

case "${1:-boot}" in
    boot)
        cleanup_bloat
        setup_net
        start_httpd
        [ "$AUTOSTART" = "1" ] && start_singbox
        ;;
    net)
        setup_net
        ;;
    start)
        start_singbox
        ;;
    stop)
        stop_singbox
        ;;
    restart)
        start_singbox
        ;;
    httpd)
        start_httpd
        ;;
esac
