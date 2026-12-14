$ErrorActionPreference = "Stop"
$Root = Split-Path -Parent $PSScriptRoot
$Rel = Join-Path $Root "release"
New-Item -ItemType Directory -Force -Path $Rel | Out-Null

$Go = (Get-Command go -ErrorAction SilentlyContinue).Source
if (-not $Go) {
    throw "Go toolchain (go 1.23+) not found in PATH"
}

Push-Location (Join-Path $Root "host")
try {
    $env:CGO_ENABLED = "0"
    $env:GOOS = "windows"; $env:GOARCH = "amd64"
    & $Go build -ldflags="-s -w -H=windowsgui" -o (Join-Path $Rel "qcom-hw-tun.exe") .
    & $Go build -ldflags="-s -w" -o (Join-Path $Rel "qcom-hw-tun-cli.exe") .

    $env:GOOS = "linux"; $env:GOARCH = "amd64"
    & $Go build -ldflags="-s -w" -o (Join-Path $Rel "qcom-hw-tun-linux-amd64") .
} finally {
    Pop-Location
}

python (Join-Path $PSScriptRoot "build_deb.py")
Get-ChildItem $Rel | Format-Table Name, Length -AutoSize
