#!/bin/sh
# Builds minyan.app in apps/desktop/bin, on a Mac. It is signed for this machine only: to hand it out
# without a warning it needs a certificate from Apple.
set -e
cd "$(dirname "$0")/.."
app=bin/minyan.app/Contents
rm -rf bin/minyan.app
mkdir -p $app/MacOS $app/Resources
MACOSX_DEPLOYMENT_TARGET=12.0 go build -tags production -trimpath -ldflags "-s -w" -o $app/MacOS/minyan .
cp build/Info.plist $app/
cp build/icon.icns $app/Resources/
codesign --force --sign - bin/minyan.app
