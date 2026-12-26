#!/usr/bin/env sh
# Signs a release, after which "saerok update" takes it. Run it on the machine
# that has the key, never in CI: the signature is what keeps someone who got
# into the GitHub account away from the servers that update themselves.
#
# It builds the same programs here first and compares them with the release, so
# it also needs the Go version of go.mod.
#   scripts/sign.sh v0.1.0
set -eu
version="${1:?usage: scripts/sign.sh <version>}"
key="${SAEROK_SIGNING_KEY:-$HOME/.config/saerok-release/signing.pem}"
cd "$(dirname "$0")/.."
test -r "$key" || { echo "no key at $key" >&2; exit 1; }
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
# A clone, not a worktree: Go only notes the commit in the program in a clone.
git clone -q --no-hardlinks . "$tmp/src"
git -C "$tmp/src" -c advice.detachedHead=false checkout -q "$version"

mkdir "$tmp/got"
gh release download "$version" -R poorants/saerok -D "$tmp/got" -p 'saerok_*' -p SHA256SUMS
(cd "$tmp/got" && sha256sum -c SHA256SUMS)
GOTOOLCHAIN="go$(sed -n 's/^go //p' "$tmp/src/go.mod")" sh "$tmp/src/scripts/dist.sh" "$version" >/dev/null
for f in "$tmp"/got/saerok_*; do
  name=$(basename "$f")
  python3 - "$f" "$tmp/src/dist/$name" <<'PY'
import sys, tarfile, zipfile
def program(path):
    if path.endswith(".zip"):
        return zipfile.ZipFile(path).read("saerok.exe")
    return tarfile.open(path).extractfile("saerok").read()
if program(sys.argv[1]) != program(sys.argv[2]):
    sys.exit(sys.argv[1] + " is not what this source builds; not signing")
PY
  echo "$name: built the same here"
done
openssl pkeyutl -sign -rawin -inkey "$key" -in "$tmp/got/SHA256SUMS" -out "$tmp/SHA256SUMS.sig"
gh release upload "$version" -R poorants/saerok "$tmp/SHA256SUMS.sig"
echo "Signed $version."
