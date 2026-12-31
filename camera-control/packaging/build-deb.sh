#!/bin/sh
# Usage: build-deb.sh [version]
# Builds dist/camera-control_<version>_amd64.deb. Only a build given a version can update itself.
set -eu
cd "$(dirname "$0")/.."
release=${1:-}
version=${release:-0.0.0}
root=$(mktemp -d)
trap 'rm -rf "$root"' EXIT
chmod 755 "$root"

mkdir -p dist "$root/usr/bin"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w -X main.version=$release" -o "$root/usr/bin/camera-control" .
install -Dm644 packaging/camera-control.desktop "$root/usr/share/applications/camera-control.desktop"
install -Dm644 packaging/camera-control.svg "$root/usr/share/icons/hicolor/scalable/apps/camera-control.svg"
install -Dm644 packaging/camera-control.service "$root/usr/lib/systemd/user/camera-control.service"
install -Dm644 README.md "$root/usr/share/doc/camera-control/README.md"
install -d "$root/DEBIAN"
cat > "$root/DEBIAN/control" <<CONTROL
Package: camera-control
Version: $version
Architecture: amd64
Maintainer: ServerTooling <noreply@github.com>
Depends: ffmpeg, pulseaudio-utils, xdg-utils, pkexec | policykit-1
Replaces: ptz-controller
Conflicts: ptz-controller
Suggests: v4l2loopback-dkms
Section: video
Priority: optional
Description: PTZ camera control and streaming
 Steers up to four network PTZ cameras and sends the chosen one, with the
 mixer's sound, to YouTube, Zoom or OBS.
CONTROL
dpkg-deb --root-owner-group --build "$root" "dist/camera-control_${version}_amd64.deb"
