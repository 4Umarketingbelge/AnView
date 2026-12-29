#!/bin/sh
set -e; cd "$(dirname "$0")"; sh webui/build.sh; sh android/build.sh
command -v x86_64-w64-mingw32-gcc >/dev/null || { mkdir -p /tmp/ccw; ln -sf "$(command -v gcc)" /tmp/ccw/x86_64-w64-mingw32-gcc; PATH=/tmp/ccw:$PATH; }
(cd res && x86_64-w64-mingw32-windres -c 65001 app.rc -O coff -o ../rsrc_windows_amd64.syso)
GOTOOLCHAIN=local GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -H windowsgui" -o dist/AnView.exe .
cp web/anview.apk dist/AnView.apk; ls -la dist
