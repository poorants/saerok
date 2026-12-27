#!/usr/bin/env sh
# Builds every download into dist/. The file names must match install.sh and
# install.ps1; the installer job in CI checks that they do.
#   scripts/dist.sh v0.1.0
set -eu
version="${1:?usage: scripts/dist.sh <version>}"
cd "$(dirname "$0")/.."
rm -rf dist && mkdir dist
cp LICENSE dist/
sh scripts/notices.sh > dist/THIRD_PARTY_NOTICES.txt
for p in linux/amd64 linux/arm64 darwin/arm64 windows/amd64 windows/arm64; do
  os=${p%/*} arch=${p#*/} exe=saerok
  [ "$os" = windows ] && exe=saerok.exe
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags "-s -w -X main.version=$version" -o "dist/$exe" ./cmd/saerok
  name="saerok_${version}_${os}_${arch}"
  if [ "$os" = windows ]; then
    (cd dist && python3 -m zipfile -c "$name.zip" "$exe" LICENSE THIRD_PARTY_NOTICES.txt)
  else
    tar -czf "dist/$name.tar.gz" -C dist "$exe" LICENSE THIRD_PARTY_NOTICES.txt
  fi
  rm "dist/$exe"
done
rm dist/LICENSE dist/THIRD_PARTY_NOTICES.txt
command -v sha256sum >/dev/null || sha256sum() { shasum -a 256 "$@"; } # older macOS
cd dist && sha256sum ./* | sed 's|\./||' > SHA256SUMS && cat SHA256SUMS
