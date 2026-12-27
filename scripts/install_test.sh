#!/usr/bin/env sh
# Installs the downloads in dist/ with install.sh, on macOS and Linux: a new
# install, one that is already there, and one with a wrong checksum.
#   scripts/install_test.sh <version>
set -eu
version="${1:?usage: scripts/install_test.sh <version>}"
cd "$(dirname "$0")/.."
tmp=$(mktemp -d)
web=
trap '[ -z "$web" ] || kill "$web"; rm -rf "$tmp"' EXIT
cp -R dist "$tmp/dist"
# Port 0 takes any free one, so nothing else on this computer is in the way.
python3 -u -m http.server 0 --bind 127.0.0.1 --directory "$tmp/dist" >"$tmp/log" 2>/dev/null &
web=$!
port=
for _ in 1 2 3 4 5 6 7 8 9 10; do
  port=$(sed -n 's/.* port \([0-9]*\) .*/\1/p' "$tmp/log")
  [ -z "$port" ] || break
  sleep 1
done
test -n "$port" || { echo "the web server did not start" >&2; exit 1; }
export SAEROK_VERSION="$version" SAEROK_DOWNLOAD_URL="http://127.0.0.1:$port" SAEROK_INSTALL_DIR="$tmp/in stall"
bin="$SAEROK_INSTALL_DIR/saerok"
sh install.sh
"$bin" version | grep -x "saerok $version"
sh install.sh | grep "already installed"
rm "$bin"
sed 's/^./x/' "$tmp/dist/SHA256SUMS" > "$tmp/sums" && mv "$tmp/sums" "$tmp/dist/SHA256SUMS"
if sh install.sh; then echo "a wrong checksum was accepted" >&2; exit 1; fi
test ! -e "$bin"
