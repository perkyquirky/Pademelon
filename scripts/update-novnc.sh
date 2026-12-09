#!/bin/sh
# update-novnc.sh replaces the vendored noVNC tree with an upstream
# release, with no changes. It writes PROVENANCE again with the new tree
# hash, so that the integrity test passes. It is not a CI step, on
# purpose. A person must add new third-party code and review the diff.
# A green build must never do it silently.
#
# Usage: scripts/update-novnc.sh <tag>
# For example: scripts/update-novnc.sh v1.6.0
set -eu

tag="${1:?usage: scripts/update-novnc.sh <tag>, e.g. v1.6.0}"
root="$(cd "$(dirname "$0")/.." && pwd)"
dest="$root/internal/web/novnc"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

echo "downloading noVNC $tag"
url="https://github.com/novnc/noVNC/archive/refs/tags/$tag.tar.gz"
fetch -o - "$url" | tar -xz -C "$tmp" || wget -qO- "$url" | tar -xz -C "$tmp"

src="$tmp/noVNC-${tag#v}"
if [ ! -d "$src" ]; then
	echo "the archive did not unpack to $src"
	exit 1
fi

echo "replacing the vendored tree"
rm -rf "$dest"
mkdir -p "$dest/vendor"
cp -r "$src/core" "$dest/core"
cp -r "$src/vendor/pako" "$dest/vendor/pako"
cp "$src/LICENSE.txt" "$src/AUTHORS" "$dest/"
cp "$src/docs/LICENSE.MPL-2.0" "$src/docs/LICENSE.BSD-2-Clause" "$src/docs/LICENSE.BSD-3-Clause" "$dest/"

# The Go test calculates the same hash. Take every file except
# PROVENANCE, sorted by path in byte order (LC_ALL=C). Make one digest
# line for each file. Then hash the whole list again.
hash="$(cd "$dest" && find . -type f ! -name PROVENANCE | cut -c3- | LC_ALL=C sort |
	while read -r f; do sha256sum "$f"; done | sha256sum | cut -d' ' -f1)"

cat > "$dest/PROVENANCE" <<EOF
noVNC $tag, vendored verbatim from
https://github.com/novnc/noVNC (tag $tag source archive).
Only the core library (MPL-2.0) and the pako inflate library (MIT,
pako/LICENSE) ship; the demo app, fonts and images stay behind. Do not
edit files here — run scripts/update-novnc.sh with a release tag to
replace the whole tree.

tree-sha256: $hash
The hash covers every file here except PROVENANCE itself, sorted by
path, one digest line per file, the whole list hashed again.
novnc_test.go recomputes it, so a hand-edited file fails the build.
Vendored: $(date +%F).
EOF

echo "tree hash: $hash"
echo "running the vendor gates"
cd "$root"
go build ./...
go vet ./...
go test ./internal/web/ -run 'TestVendoredNovnc|TestConsolePage' -v

echo
echo "done. review the diff, run the full gates (go build, go vet, go test,"
echo "gofmt -l), and commit it as one vendoring change."
