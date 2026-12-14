# Qcom HW-TUN

[English](README.md) | [简体中文](README_zh.md)

Turn any **Qualcomm OpenLinux (LE) 4G/5G USB Modem** (SDX55 / SDX62 / SDX65 / MDM9x07, etc. — even RF-dead or bare SoM boards without a SIM card) into a **plug-and-play USB Hardware Proxy & Transparent Gateway** powered by [`sing-box`](https://github.com/SagerNet/sing-box).

---

## Features

- **Zero-Copy Kernel TCP `REDIRECT` (`:7891`) + `tun0` Fallback**  
  Bypasses user-space TUN framing and double-copy overhead for TCP traffic on single-core Cortex-A7 modems (~660 Mbps raw forwarding throughput over USB 3.0 RNDIS).
- **Zero-Dependency Cross-Platform Host Companion (`host/`)**  
  Built purely with the Go standard library (`CGO_ENABLED=0`):
  - **Windows**: Silent Win32 system tray (`-H=windowsgui`), automatic UAC elevation for split-default route takeover (`0.0.0.0/1 + 128.0.0.0/1`), and `IP_UNICAST_IF` loop-free physical NIC outbound binding.
  - **Linux / Debian**: Packaged `.deb` with `systemd` service, `SO_BINDTODEVICE` loop-free binding, and `qcom-hw-tun` CLI.
- **Clean Light-Mode Web Console (`http://127.0.0.1:18080`)**
  - One-click **Start & Takeover / Stop & Restore Direct** master switch (also available in the system tray menu; automatically restores routes on exit).
  - Quick node and subscription import (`vless://`, `vmess://`, `trojan://`, `ss://`, `hysteria2://`, `socks://`, `http://`, Base64, and HTTP subscription URLs).
  - Instant node switching via Clash API (`:9090`) and per-node / batch latency testing.
  - Physical NIC selector and optional upstream SOCKS5 chaining (e.g., `127.0.0.1:2080`).
- **Built-In Reliability for Bare Modems**
  - **Auto Host-to-Modem Clock Sync**: Syncs host UTC time to the modem on startup, reconnect, and every 5 minutes (prevents TLS / VLESS-REALITY handshake failures on RTC-less modems).
  - **Transparent Port-53 DNS Hijack + `ipv4_only` + SNI Sniff**: Eliminates LAN DNS timeouts, DNS poisoning, and IPv6 leaks.
  - **Non-Intrusive `DHCP_GW=0` Default**: Keeping the USB NIC enabled never interferes with normal networking when proxy takeover is off.

---

## Architecture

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

## Directory Structure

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
├── README.md             # English documentation
└── README_zh.md          # Chinese documentation
```

---

## Quick Start

### 1. Deploy to a Qualcomm Modem (via ADB)

Prerequisites:
- A Qualcomm OpenLinux modem with **ADB** and **RNDIS/ECM** USB interfaces enabled.
- A matching [`sing-box`](https://github.com/SagerNet/sing-box/releases) binary (`linux-armv7` for SDX55/Cortex-A7 or `linux-arm64` for ARMv8 modems).

```bash
chmod +x modem/install-modem.sh
./modem/install-modem.sh /path/to/sing-box
```

This pushes `modem/*` and `sing-box` to `/data/hw_tun/`, configures SELinux permissive mode, installs `/etc/systemd/system/hw-tun.service`, and starts the appliance (`http://192.168.225.1:8080`).

### 2. Run the Host Companion App

- **Windows**: Download `qcom-hw-tun.exe` from [Releases](../../releases) and double-click it. It runs silently in the system tray and opens `http://127.0.0.1:18080`.
  - CLI usage: `qcom-hw-tun-cli.exe status | test | restart | logs | routes`
- **Debian / Ubuntu**:
  ```bash
  sudo dpkg -i qcom-hw-tun_1.0.0_amd64.deb
  sudo systemctl enable --now qcom-hw-tun
  qcom-hw-tun status
  ```

### 3. Import Nodes & Enable Transparent Proxy

1. Open `http://127.0.0.1:18080`.
2. In **NIC & Bridge Settings**, select your physical internet NIC (e.g., Ethernet or Wi-Fi) so the built-in relay bypasses the takeover route without looping.
3. In **Nodes & Import**, paste share links or a subscription URL and click **Import & Sync**.
4. Click the green **Start Proxy & Takeover** button at the top (approve the UAC prompt on Windows). Click **Stop Proxy & Restore Direct** anytime to restore normal direct networking immediately.

---

## Building from Source

Requires Go 1.23+ (and Python 3 for `.deb` packaging):

```powershell
# Windows PowerShell (builds Windows Tray .exe, CLI .exe, Linux amd64 binary, and .deb)
powershell -ExecutionPolicy Bypass -File .\packaging\build.ps1
```

Or build manually:

```bash
cd host
CGO_ENABLED=0 go build -ldflags="-s -w" -o qcom-hw-tun .
```

---

## Benchmarks (Fibocom FG150-AE / Qualcomm SDX55)

Measured on a bare **Fibocom FG150-AE** (Qualcomm SDX55, single-core ARMv7 Cortex-A7 @ 1.555 GHz, 253 MB RAM, Linux 4.14.117, USB 3.0 `super-speed` RNDIS, no SIM card):

| Test Item | Result | Notes |
| --- | --- | --- |
| **50 MB Full-Chain Loopback (Before Tuning)** | `4.19 MB/s` (`33.5 Mbps`) | Host → USB RNDIS → Modem `sing-box` → Host Relay `:10880` |
| **50 MB Full-Chain Loopback (After Tuning)** | **`79.0 MB/s` (`662.6 Mbps`)** | **~18.8× faster** (`performance` governor, 1 MB TCP buffers, Windows auto-tuning preserved, kernel `REDIRECT :7891`) |
| **VLESS + REALITY Node Latency** | **`276 ms`** | Direct physical NIC via `IP_UNICAST_IF` + auto UTC clock sync |
| **Zero-Config Browser Transparent Access** | **Pass (`HTTP 200`)** | Verified with headless Microsoft Edge (`--no-proxy-server`) loading `google.com` (258 KB DOM) and `youtube.com` |
| **Modem Runtime Footprint** | ~18 MB RSS (`sing-box`), ~26–27 °C | ~56 MB free / 253 MB total RAM |

---

## Performance Tips for Single-Core Cortex-A7 (SDX55)

- **Prefer ChaCha20-Poly1305 over AES-GCM**: ARMv7 Cortex-A7 lacks ARMv8 AES crypto instructions; ChaCha20 with NEON is significantly faster in Go.
- **TCP traffic automatically uses kernel `REDIRECT :7891`**: Avoid forcing TCP through `tun0` to eliminate user-space packet reassembly overhead.

---

## License

Released under the [MIT License](LICENSE).
