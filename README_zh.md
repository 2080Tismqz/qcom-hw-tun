# Qcom HW-TUN

[English](README.md) | [简体中文](README_zh.md)

将任意 **高通 OpenLinux（LE）4G/5G USB 模组**（SDX55 / SDX62 / SDX65 / MDM9x07 等——哪怕射频损坏、无 SIM 卡或拆机裸板）改造成基于 [`sing-box`](https://github.com/SagerNet/sing-box) 的 **即插即用 USB 硬件透明网关 / 代理盒子**。

---

## 核心特性

- **内核态 TCP `REDIRECT`（`:7891`）零 TUN 拷贝 + `tun0` 兜底**  
  所有 TCP 透明流量绕过用户态 TUN 拆包与二次拷贝，大幅释放单核 Cortex-A7 算力（USB 3.0 RNDIS 实测直通转发速率可达 ~660 Mbps）。
- **零外部依赖跨平台宿主机管理端（`host/`）**  
  纯 Go 标准库实现（`CGO_ENABLED=0`）：
  - **Windows**：静默 Win32 系统托盘（无黑窗）、全局接管路由（`0.0.0.0/1 + 128.0.0.0/1`）自动弹出 UAC 提权、底层 `IP_UNICAST_IF` 强绑物理网卡出站防环路。
  - **Linux / Debian**：提供 `.deb` 安装包，内置 `systemd` 服务、`SO_BINDTODEVICE` 防环路与 `qcom-hw-tun` 命令行工具。
- **清爽浅色 Web 控制台（`http://127.0.0.1:18080`）**
  - 顶部及托盘右键均提供 **「▶ 启动代理并接管 / ■ 停止代理并恢复直连」** 一键主开关，停止或退出程序自动清理系统路由、秒级恢复直连上网。
  - 支持快速导入节点链接与订阅（`vless://`、`vmess://`、`trojan://`、`ss://`、`hysteria2://`、`socks://`、`http://`、Base64 及 HTTP 订阅地址）。
  - 基于 Clash API（`:9090`）实现节点毫秒级无重启切换与单节点 / 一键批量测速。
  - 支持自由指定宿主机物理出站网卡，并可选串联本机已有代理（如 `127.0.0.1:2080`）。
- **专为拆机裸板模组设计的稳定性增强**
  - **宿主机自动校时**：启动、冷插拔重连与每 5 分钟自动将宿主机 UTC 时间同步给模组，彻底解决无 RTC 电池模组时钟停在出厂年份导致的 TLS / VLESS-REALITY 握手超时。
  - **全端口 53 透明 DNS 劫持 + `ipv4_only` + SNI 嗅探**：杜绝局域网 DNS 超时、DNS 污染与 IPv6 泄漏。
  - **默认 `DHCP_GW=0` 不抢默认网关**：USB 网卡常驻启用也不会影响平时正常上网，随时启停无需禁用网卡。

---

## 架构总览

```text
+-----------------------------------------------------------------------+
| 宿主机 (Windows / Linux)                                               |
|  浏览器 / 应用 ---> 分流接管路由 (0.0.0.0/1 + 128.0.0.0/1)              |
|                          |                                            |
|                          v  USB 3.0 RNDIS / ECM (192.168.225.x)       |
|  +-----------------------------------------------------------------+  |
|  | 高通 OpenLinux 模组 (192.168.225.1)                              |  |
|  |  bridge0/rndis0 -> iptables PREROUTING                          |  |
|  |    |-- UDP/TCP :53  -> REDIRECT :53   (sing-box 远程代理 DNS)    |  |
|  |    |-- TCP          -> REDIRECT :7891 (sing-box 零 TUN 转发)     |  |
|  |    +-- UDP / ICMP   -> tun0           (sing-box 兜底转发)        |  |
|  |  sing-box -> PROXY 节点选择器 (VLESS / VMess / Trojan / SS / ...) |  |
|  |           -> detour: host-relay (192.168.225.x:10880)           |  |
|  +-----------------------------------------------------------------+  |
|                          |                                            |
|                          v  宿主机内置 SOCKS5 中继 (:10880)            |
|  IP_UNICAST_IF (Windows) / SO_BINDTODEVICE (Linux) -> 物理网卡出站     |
+-----------------------------------------------------------------------+
```

---

## 目录结构

```text
qcom-hw-tun/
├── host/                 # Go 宿主机管理端（Web UI、托盘、CLI、防环路中继）
├── modem/                # 模组端脚本、systemd 服务、Web CGI 与一键 ADB 部署脚本
│   ├── start.sh          # 网卡配置、iptables REDIRECT/DNS 劫持、CPU/TCP 调优与内核启动
│   ├── config.json       # 默认 sing-box 配置
│   ├── settings.env      # 运行参数（GADGET_IP、DHCP_GW、AUTOSTART）
│   ├── hw-tun.service    # OpenLinux LE systemd 开机自启服务
│   ├── install-modem.sh  # 一键 ADB 部署脚本
│   └── www/              # 轻量级 BusyBox httpd 原生 Web 控制台与 CGI 接口
├── packaging/            # Windows 与 Debian (.deb) 打包脚本
├── LICENSE               # MIT 开源协议
├── README.md             # 英文说明文档
└── README_zh.md          # 中文说明文档
```

---

## 快速开始

### 1. 通过 ADB 部署到高通模组

前置条件：
- 高通 OpenLinux 模组已开启 **ADB** 与 **RNDIS / ECM** USB 接口。
- 前往 [`sing-box` Releases](https://github.com/SagerNet/sing-box/releases) 下载对应架构的二进制文件（SDX55 / Cortex-A7 选 `linux-armv7`，ARMv8 模组选 `linux-arm64`）。

```bash
chmod +x modem/install-modem.sh
./modem/install-modem.sh /path/to/sing-box
```

脚本会自动将 `modem/*` 和 `sing-box` 推送至模组 `/data/hw_tun/`，设置 SELinux 为 Permissive，安装并启用 `hw-tun.service`（模组原生页：`http://192.168.225.1:8080`）。

### 2. 启动宿主机管理端

- **Windows**：前往 [Releases](../../releases) 下载 `qcom-hw-tun.exe` 双击运行，程序自动静默驻留系统托盘并打开 `http://127.0.0.1:18080`。
  - 命令行工具：`qcom-hw-tun-cli.exe status | test | restart | logs | routes`
- **Debian / Ubuntu**：
  ```bash
  sudo dpkg -i qcom-hw-tun_1.0.0_amd64.deb
  sudo systemctl enable --now qcom-hw-tun
  qcom-hw-tun status
  ```

### 3. 导入节点并一键启用

1. 浏览器打开 `http://127.0.0.1:18080`。
2. 在 **网卡与桥接设置** 中选择你的物理上网网卡（如以太网或 WLAN），保存出站设置以彻底防环路。
3. 在 **节点切换 & 导入** 中粘贴节点分享链接或订阅地址，点击 **导入并同步到模组**。
4. 点击页面顶部绿色的 **▶ 启动代理并接管**（Windows 弹出 UAC 点“是”即可）；需要恢复普通直连时点击红色的 **■ 停止代理并恢复直连** 即可秒级还原。

---

## 从源码编译

需要 Go 1.23+（打包 `.deb` 需要 Python 3）：

```powershell
# Windows PowerShell（一键编译 Windows 托盘版、CLI 版、Linux amd64 与 .deb）
powershell -ExecutionPolicy Bypass -File .\packaging\build.ps1
```

或手动编译：

```bash
cd host
CGO_ENABLED=0 go build -ldflags="-s -w" -o qcom-hw-tun .
```

---

## 实测数据（Fibocom FG150-AE / 高通 SDX55）

测试环境：无 SIM 卡拆机 **Fibocom FG150-AE**（高通 SDX55，单核 ARMv7 Cortex-A7 @ 1.555 GHz，253 MB 内存，Linux 4.14.117，USB 3.0 `super-speed` RNDIS 模式）：

| 测试项目 | 实测结果 | 说明 |
| --- | --- | --- |
| **50 MB 全链路回环转发（调优前）** | `4.19 MB/s`（`33.5 Mbps`） | 宿主机 → USB RNDIS → 模组 `sing-box` → 宿主机中继 `:10880` |
| **50 MB 全链路回环转发（调优后）** | **`79.0 MB/s`（`662.6 Mbps`）** | **提升约 18.8×**（锁定 `performance` 频率、1 MB TCP 缓冲、保留 Windows 自动调窗、内核态 `REDIRECT :7891`） |
| **VLESS + REALITY 节点延迟** | **`276 ms`** | 自动同步宿主机时钟 + `IP_UNICAST_IF` 物理网卡单跳直出 |
| **浏览器零配置透明代理验证** | **通过（`HTTP 200`）** | 无头 Edge（`--no-proxy-server`）透明打开 `google.com`（258 KB DOM）与 `youtube.com` 首页完整渲染 |
| **模组运行资源占用与温度** | `sing-box` 约 18 MB RSS，26–27 °C | 剩余内存约 56 / 253 MB |

---

## 单核 Cortex-A7（SDX55）性能建议

- **加密套件优先选择 ChaCha20-Poly1305 而非 AES-GCM**：ARMv7 Cortex-A7 不具备 ARMv8 AES 硬件指令集，Go 软算 AES 较慢，带 NEON 优化的 ChaCha20 性能明显更高。
- **TCP 透明流量默认走内核 `REDIRECT :7891`**：避免将 TCP 流量强行灌入 `tun0`，可显著降低单核内存拷贝与上下文切换开销。

---

## 开源协议

本项目基于 [MIT License](LICENSE) 开源发布。
