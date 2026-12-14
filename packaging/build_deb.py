#!/usr/bin/env python3
"""Build a Debian amd64 .deb package for qcom-hw-tun without external tools."""
import io
import os
import tarfile
import time

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
REL = os.path.join(ROOT, "release")
BIN = os.path.join(REL, "qcom-hw-tun-linux-amd64")
OUT = os.path.join(REL, "qcom-hw-tun_1.0.0_amd64.deb")

if not os.path.isfile(BIN):
    raise SystemExit(f"Missing Linux binary: {BIN}")

now = int(time.time())


def make_ar_entry(name: str, data: bytes) -> bytes:
    header = (
        f"{name:<16}{now:<12}{'0':<6}{'0':<6}{'100644':<8}{len(data):<10}`\n"
    ).encode("ascii")
    return header + data + (b"\n" if len(data) % 2 else b"")


def add_bytes(tf: tarfile.TarFile, arcname: str, data: bytes, mode: int = 0o644):
    ti = tarfile.TarInfo(arcname)
    ti.size = len(data)
    ti.mode = mode
    ti.mtime = now
    ti.uid = 0
    ti.gid = 0
    ti.uname = "root"
    ti.gname = "root"
    tf.addfile(ti, io.BytesIO(data))


# 1. control.tar.gz
control = (
    "Package: qcom-hw-tun\n"
    "Version: 1.0.0\n"
    "Section: net\n"
    "Priority: optional\n"
    "Architecture: amd64\n"
    "Maintainer: Siying Chen <2080Tismqz@users.noreply.github.com>\n"
    "Description: Qcom HW-TUN Host Manager & Loop-Free SOCKS5 Relay\n"
    " Plug-and-play host companion app for Qualcomm OpenLinux modems running\n"
    " sing-box hardware transparent gateway.\n"
).encode("utf-8")

postinst = (
    "#!/bin/sh\n"
    "set -e\n"
    "if command -v systemctl >/dev/null 2>&1; then\n"
    "    systemctl daemon-reload || true\n"
    "fi\n"
).encode("utf-8")

ctrl_buf = io.BytesIO()
with tarfile.open(fileobj=ctrl_buf, mode="w:gz") as tf:
    add_bytes(tf, "./control", control, 0o644)
    add_bytes(tf, "./postinst", postinst, 0o755)
ctrl_bytes = ctrl_buf.getvalue()

# 2. data.tar.gz
service = (
    "[Unit]\n"
    "Description=Qcom HW-TUN Host Manager & Relay\n"
    "After=network-online.target\n"
    "Wants=network-online.target\n\n"
    "[Service]\n"
    "Type=simple\n"
    "ExecStart=/usr/bin/qcom-hw-tun --no-browser\n"
    "Restart=on-failure\n"
    "RestartSec=3\n\n"
    "[Install]\n"
    "WantedBy=multi-user.target\n"
).encode("utf-8")

bin_bytes = open(BIN, "rb").read()
data_buf = io.BytesIO()
with tarfile.open(fileobj=data_buf, mode="w:gz") as tf:
    add_bytes(tf, "./usr/bin/qcom-hw-tun", bin_bytes, 0o755)
    add_bytes(tf, "./etc/systemd/system/qcom-hw-tun.service", service, 0o644)
data_bytes = data_buf.getvalue()

# 3. Assemble .deb (ar archive)
os.makedirs(REL, exist_ok=True)
with open(OUT, "wb") as f:
    f.write(b"!<arch>\n")
    f.write(make_ar_entry("debian-binary", b"2.0\n"))
    f.write(make_ar_entry("control.tar.gz", ctrl_bytes))
    f.write(make_ar_entry("data.tar.gz", data_bytes))

print(f"Built {OUT} ({os.path.getsize(OUT)} bytes)")
