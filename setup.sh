#!/bin/bash
set -e
cd "$(dirname "$0")"
go build -o missionctl .
# Local builds: sign with a stable identity when one exists, so macOS privacy grants (Full Disk
# Access for the background sync's Mail index read) survive rebuilds; ad-hoc signatures don't.
if [ "$(uname)" = "Darwin" ] && security find-identity -p codesigning 2>/dev/null | grep -q '"missionctl local signing"'; then
  codesign -f -s "missionctl local signing" --identifier sh.missionctl.missionctl missionctl 2>/dev/null && echo "✓ signed (missionctl local signing)"
fi
mkdir -p ~/.local/bin
mv missionctl ~/.local/bin/missionctl
echo "✓ missionctl installed to ~/.local/bin/missionctl"

# man pages (best effort): man missionctl
mkdir -p "$HOME/.local/share/man/man1" && "${INSTALL_DIR:-$HOME/.local/bin}/missionctl" man "$HOME/.local/share/man/man1" >/dev/null 2>&1 || true
