#!/usr/bin/env sh
# Prints the Homebrew formula for the downloads in dist/, with the bottles that
# scripts/bottle.sh left in bottles/, if any. Both are at the same address.
#   scripts/formula.sh v0.1.0 [download address] > Formula/saerok.rb
set -eu
version="${1:?usage: scripts/formula.sh <version> [download address]}"
from="${2:-https://github.com/poorants/saerok/releases/download/$version}"
sums="$(dirname "$0")/../dist/SHA256SUMS"
sum() {
  s=$(awk -v f="saerok_${version}_$1.tar.gz" '$2 == f { print $1 }' "$sums")
  [ -n "$s" ] || { echo "no download for $1 in $sums" >&2; exit 1; }
  echo "$s"
}
bottles() {
  cat "$(dirname "$0")"/../bottles/*.json 2>/dev/null | python3 -c '
import json, sys
text, tags = sys.stdin.read().strip(), {}
while text:
    one, end = json.JSONDecoder().raw_decode(text)
    text = text[end:].strip()
    for f in one.values():
        for tag, t in f["bottle"]["tags"].items():
            tags[tag] = (f["bottle"]["cellar"], t["sha256"])
if tags:
    print("  bottle do\n    root_url \"" + sys.argv[1] + "\"")
    cellar = lambda c: ":" + c if c.startswith("any") else "\"" + c + "\""
    width = max(map(len, tags)) + 1
    # Homebrew wants macOS first.
    for tag in sorted(tags, key=lambda t: ("linux" in t, t)):
        print("    sha256 cellar: " + cellar(tags[tag][0]) + ", " + (tag + ":").ljust(width) + " \"" + tags[tag][1] + "\"")
    print("  end\n")' "$from"
}
bottles=$(bottles)
[ -z "$bottles" ] || bottles="
$bottles
"
mac=$(sum darwin_arm64) arm=$(sum linux_arm64) amd=$(sum linux_amd64)
cat <<RUBY
class Saerok < Formula
  desc "Local knowledge base for coding agents"
  homepage "https://github.com/poorants/saerok"
  version "${version#v}"
  license "MIT"
$bottles
  on_macos do
    depends_on arch: :arm64
    on_arm do
      url "$from/saerok_${version}_darwin_arm64.tar.gz"
      sha256 "$mac"
    end
  end

  on_linux do
    on_arm do
      url "$from/saerok_${version}_linux_arm64.tar.gz"
      sha256 "$arm"
    end
    on_intel do
      url "$from/saerok_${version}_linux_amd64.tar.gz"
      sha256 "$amd"
    end
  end

  def install
    bin.install "saerok"
  end

  service do
    run [opt_bin/"saerok", "serve"]
    keep_alive true
    log_path var/"log/saerok.log"
    error_log_path var/"log/saerok.log"
  end

  def caveats
    <<~EOS
      To connect Claude Code:
        claude mcp add --scope user saerok -- "#{opt_bin}/saerok" mcp

      To share it with your other devices over Tailscale:
        brew services start saerok
    EOS
  end

  test do
    ENV["SAEROK_DB"] = testpath/"test.db"
    (testpath/"notes/acme/web/resources").mkpath
    (testpath/"notes/acme/web/resources/limits.md").write "# Limits\n\nThe payment API allows ten calls a second.\n"
    system bin/"saerok", "import", testpath/"notes"
    assert_match "ten calls", shell_output("#{bin}/saerok search payment API")
  end
end
RUBY
