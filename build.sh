#!/bin/sh
# Builds the USB stick contents into dist/RobotHead-USB (and a zip of it).
# Needs: Go. The firmware .hex files in app/fw are prebuilt; to rebuild them:
#   arduino-cli compile -b arduino:avr:uno  --output-dir out/uno  firmware/RobotHead
#   arduino-cli compile -b arduino:avr:mega --output-dir out/mega firmware/RobotHead
# then copy the two .hex files to app/fw/uno.hex and app/fw/mega.hex.
set -e
cd "$(dirname "$0")"
OUT=dist/RobotHead-USB
rm -rf dist && mkdir -p "$OUT"
(cd app && GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-H windowsgui -s -w" -o "../$OUT/Robot Head.exe" .)
cp docs/Instructions.pdf "$OUT/Instructions.pdf"
(cd dist && zip -qr RobotHead-USB.zip RobotHead-USB)
ls -la "$OUT" dist/RobotHead-USB.zip
