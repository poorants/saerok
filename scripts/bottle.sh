#!/usr/bin/env sh
# Builds the Homebrew bottle for this computer into bottles/. With a bottle,
# brew only unpacks; without one it asks a Mac for the Command Line Tools.
#   scripts/bottle.sh v0.1.0 [download address]
# Needs dist/SHA256SUMS, and the downloads at that address.
set -eu
version="${1:?usage: scripts/bottle.sh <version> [download address]}"
cd "$(dirname "$0")/.."
brew tap-new --no-git poorants/tap >/dev/null
sh scripts/formula.sh "$@" > "$(brew --repository poorants/tap)/Formula/saerok.rb"
brew style poorants/tap/saerok
brew install --build-bottle poorants/tap/saerok
brew test poorants/tap/saerok
mkdir -p bottles
cd bottles
brew bottle --json --no-rebuild poorants/tap/saerok
# brew saves name--version but downloads name-version.
for f in saerok--*; do mv "$f" "saerok-${f#saerok--}"; done
ls -l
