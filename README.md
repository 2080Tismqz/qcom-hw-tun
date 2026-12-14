# Qcom HW-TUN

Turn any **Qualcomm OpenLinux (LE) 4G/5G USB Modem** (SDX55 / SDX62 / SDX65 / MDM9x07, etc. — even RF-dead or bare SoM boards without a SIM card) into a **plug-and-play USB Hardware Proxy & Transparent Gateway** powered by [`sing-box`](https://github.com/SagerNet/sing-box).

将任意 **高通 OpenLinux（LE）4G/5G USB 模组**（SDX55 / SDX62 / SDX65 等，哪怕射频损坏、无 SIM 卡或闲鱼拆机裸板）改造成 **即插即用的 USB 硬件透明网关 / `sing-box` 代理盒子**。

---

## Features / 核心特性

- **Zero-Copy Kernel TCP `REDIRECT` (`:7891`) + `tun0` Fallback**  
  Bypasses user-space TUN framing & double-copy overhead for TCP traffic on single-core Cortex-A7 modems (~660 Mbps raw forwarding throughput over USB 3.0 RNDIS).
- **Zero-Dependency Cross-Platform Host Companion (`host/`)**  
  Written in pure Go standard library (`CGO_ENABLED=0`):
  - **Windows**: Silent Win32 system tray (`-H=windowsgui`), automatic UAC elevation for split-default route takeover (`0.0.0.0/1 + 128.0.0.0/1`), and `IP_UNICAST_IF` loop-free physical NIC outbound binding.
  - **Linux / Debian**: Packaged `.deb` with `systemd` service, `SO_BINDTODEVICE` loop-free binding, and `qcom-hw-tun` CLI.
- **Clean Light-Mode Web Console (`http://127.0.0.1:18080`)**
  - One-click **Start & Takeover / Stop & Restore Direct** master switch (also in system tray right-click menu; auto-restores routes on exit).
  - Quick node & subscription import (`vless://`, `vmess://`, `trojan://`, `ss://`, `hysteria2://`, `socks://`, `http://`, Base64, HTTP subscription URLs).
  - Instant hot-switching via Clash API (`:9090`) and per-node / batch latency testing.
  - Physical NIC selector + optional upstream SOCKS5 chaining (e.g. `127.0.0.1:2080`).
- **Built-In Reliability for Bare Modems**
  - **Auto Host-to-Modem Clock Sync**: Syncs host UTC time to the modem on startup, reconnect, and every 5 minutes (fixes TLS / VLESS-REALITY handshake failures on RTC-less modems).
  - **Transparent Port-53 DNS Hijack + `ipv4_only` + SNI Sniff**: Prevents LAN DNS timeouts, DNS poisoning, and IPv6 leaks.
  - **Non-Intrusive `DHCP_GW=0` Default**: Keeping the USB NIC enabled never interferes with normal internet when proxy takeover is OFF.

---

## Architecture / 架构总览

```text
+-----------------------------------------------------------------------+
| Host PC (Windows / Linux)                                             |
|  Browser / Apps ---> Split Route (0.0.0.0/1 + 128.0.0.0/1)            |
|                          |                                            |
|                          v  USB 3.0 RNDIS / ECM (192.168.225.x)       |
|  +-----------------------------------------------------------------+  |
|  | Qualcomm OpenLinux Modem (192.168.225.1)                        |  |
|  |  bridge0/rndis0 -> iptables PREROUTING                          |  |
|  |    |-- UDP/TCP :53  -> REDIRECT :53   (sing-box remote DNS)     |  |
|  |    |-- TCP          -> REDIRECT :7891 (sing-box zero-TUN TCP)   |  |
|  |    +-- UDP / ICMP   -> tun0           (sing-box fallback)       |  |
|  |  sing-box -> PROXY Selector (VLESS / VMess / Trojan / SS / ...) |  |
|  |           -> detour: host-relay (192.168.225.x:10880)           |  |
|  +-----------------------------------------------------------------+  |
|                          |                                            |
|                          v  Built-in Host SOCKS5 Relay (:10880)       |
|  IP_UNICAST_IF (Windows) / SO_BINDTODEVICE (Linux) -> Physical NIC    |
+-----------------------------------------------------------------------+
```

---

## Directory Structure / 目录结构

```text
qcom-hw-tun/
├── host/                 # Go host companion app (Web UI, Tray, CLI, Loop-free Relay)
├── modem/                # Modem-side appliance scripts, systemd unit, Web CGI & ADB installer
│   ├── start.sh          # Network, iptables REDIRECT/DNS hijack, CPU/TCP tuning & sing-box launcher
│   ├── config.json       # Default sing-box configuration
│   ├── settings.env      # Runtime settings (GADGET_IP, DHCP_GW, AUTOSTART)
│   ├── hw-tun.service    # systemd persistence unit for OpenLinux LE
│   ├── install-modem.sh  # One-click ADB deployment script
│   └── www/              # Lightweight BusyBox httpd Web UI + CGI API
├── packaging/            # Windows & Debian (.deb) build scripts
├── LICENSE               # MIT License
└── README.md
```

---

## Quick Start / 快速开始

### 1. Deploy to Qualcomm Modem (via ADB) / 部署到高通模组

Prerequisites:
- Qualcomm OpenLinux modem with **ADB** and **RNDIS/ECM** USB interfaces enabled.
- Download a matching [`sing-box`](https://github.com/SagerNet/sing-box/releases) binary (`linux-armv7` for SDX55/Cortex-A7 or `linux-arm64` for ARMv8 modems).

```bash
chmod +x modem/install-modem.sh
./modem/install-modem.sh /path/to/sing-box
```

This pushes `modem/*` and `sing-box` to `/data/hw_tun/`, configures SELinux permissive mode, installs `/etc/systemd/system/hw-tun.service`, and starts the appliance (`http://192.168.225.1:8080`).

### 2. Run Host Companion App / 启动宿主机管理端

- **Windows**: Download `qcom-hw-tun.exe` from [Releases](../../releases) and double-click it (runs silently in the system tray and opens `http://127.0.0.1:18080`).
  - CLI usage: `qcom-hw-tun-cli.exe status | test | restart | logs | routes`
- **Debian / Ubuntu**:
  ```bash
  sudo dpkg -i qcom-hw-tun_1.0.0_amd64.deb
  sudo systemctl enable --now qcom-hw-tun
  qcom-hw-tun status
  ```

### 3. Import Nodes & Start / 导入节点并一键启用

1. Open `http://127.0.0.1:18080`.
2. In **网卡与桥接设置 (NIC & Bridge)**, select your physical internet NIC (e.g. Ethernet or Wi-Fi) so the built-in relay bypasses the takeover route without looping.
3. In **节点切换 & 导入 (Nodes & Import)**, paste share links or a subscription URL and click **导入并同步到模组**.
4. Click the green **▶ 启动代理并接管** button at the top (approve the UAC prompt on Windows). Click **■ 停止代理并恢复直连** anytime to restore normal direct networking immediately.

---

## Building from Source / 从源码编译

Requires Go 1.23+ (and Python 3 for `.deb` packaging):

```powershell
# Windows PowerShell (builds Windows Tray .exe, CLI .exe, Linux amd64 binary, and .deb)
.\packaging\build.ps1
```

Or build manually:

```bash
cd host
CGO_ENABLED=0 go build -ldflags="-s -w" -o qcom-hw-tun .
```

---

## Performance Tips for Single-Core Cortex-A7 (SDX55) / 单核 A7 性能建议

- **Prefer ChaCha20-Poly1305 over AES-GCM**: ARMv7 Cortex-A7 lacks ARMv8 AES crypto instructions; ChaCha20 with NEON is significantly faster in Go.
- **TCP traffic automatically uses kernel `REDIRECT :7891`**: Avoid forcing TCP through `tun0` to eliminate user-space packet reassembly overhead.

---

## License

Released under the [MIT License](LICENSE).
