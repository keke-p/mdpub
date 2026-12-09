#!/bin/sh
# Downloads the bundled third-party assets (Mermaid, KaTeX, qrcode-generator) into
# web/static/vendor. Run from the repository root; commit the result.
# The files are served from /_assets/vendor/ - no CDN is used at runtime.
set -eu

MERMAID_VERSION="${MERMAID_VERSION:-12.4.1}"
KATEX_VERSION="${KATEX_VERSION:-0.19.1}"
QRCODE_VERSION="${QRCODE_VERSION:-2.0.4}"

dest="web/static/vendor"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

fetch() { # name version
  curl -fsSL "https://registry.npmjs.org/$1/-/$1-$2.tgz" -o "$tmp/$1.tgz"
  mkdir -p "$tmp/$1"
  tar -xzf "$tmp/$1.tgz" -C "$tmp/$1"
}

fetch mermaid "$MERMAID_VERSION"
rm -rf "$dest/mermaid"
mkdir -p "$dest/mermaid"
cp "$tmp/mermaid/package/dist/mermaid.min.js" "$dest/mermaid/"
cp "$tmp/mermaid/package/LICENSE" "$dest/mermaid/LICENSE"
cp "$tmp/mermaid/package/THIRD_PARTY_NOTICES" "$dest/mermaid/THIRD_PARTY_NOTICES"
echo "$MERMAID_VERSION" > "$dest/mermaid/VERSION"

fetch katex "$KATEX_VERSION"
rm -rf "$dest/katex"
mkdir -p "$dest/katex/fonts"
cp "$tmp/katex/package/dist/katex.min.js" "$tmp/katex/package/dist/katex.min.css" "$dest/katex/"
# Only woff2 is shipped; every browser that runs mermaid/katex supports it.
cp "$tmp/katex/package/dist/fonts/"*.woff2 "$dest/katex/fonts/"
# Drop the woff/ttf fallbacks from the stylesheet so no request 404s.
sed -i -E 's/,url\(fonts\/[^)]+\.(woff|ttf)\) format\("(woff|truetype)"\)//g' "$dest/katex/katex.min.css"
cp "$tmp/katex/package/LICENSE" "$dest/katex/LICENSE"
echo "$KATEX_VERSION" > "$dest/katex/VERSION"

fetch qrcode-generator "$QRCODE_VERSION"
rm -rf "$dest/qrcode-generator"
mkdir -p "$dest/qrcode-generator"
# Plain script defining the global `qrcode`; the MIT notice is in its header
# (the npm package ships no separate LICENSE file).
cp "$tmp/qrcode-generator/package/dist/qrcode.js" "$dest/qrcode-generator/"
echo "$QRCODE_VERSION" > "$dest/qrcode-generator/VERSION"

echo "vendored mermaid $MERMAID_VERSION, katex $KATEX_VERSION, qrcode-generator $QRCODE_VERSION"
