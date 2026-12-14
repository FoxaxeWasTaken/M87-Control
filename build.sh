#!/usr/bin/env bash
# Builds M87Control.exe and the M87-Control-Setup.exe installer.
# Works on Linux (cross-compilation) or Windows (Git Bash / MSYS2).
# Requires: Go 1.24+, windres (binutils-mingw-w64), makensis (NSIS).
set -euo pipefail
cd "$(dirname "$0")"

echo "› Tests"
go test ./...

echo "› Resources (icon, manifest, version info)"
WINDRES=$(command -v x86_64-w64-mingw32-windres || command -v windres)
(cd res && "$WINDRES" --preprocessor=cat -O coff -i app.rc -o ../rsrc_windows_amd64.syso)

echo "› M87Control.exe"
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-H windowsgui -s -w" -o M87Control.exe .

echo "› Installer"
makensis -V2 installer.nsi

echo "✓ M87Control.exe and M87-Control-Setup.exe are ready"
