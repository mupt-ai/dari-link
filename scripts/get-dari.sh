#!/usr/bin/env bash
# Downloads and verifies the dari CLI of the same release, for the desktop apps
# to bundle. mupt-ai/dari publishes a tag's release first, so this waits for it.
#
#   scripts/get-dari.sh VERSION <macOS|windows> DIR
#
# Output: DIR/amd64/dari[.exe] and DIR/arm64/dari[.exe].
set -euo pipefail
version="${1#v}"
os="$2"
dir="$3"
base="https://github.com/mupt-ai/dari/releases/download/v$version"
sums="dari_${version}_checksums.txt"
mkdir -p "$dir"

# GoReleaser uploads into a draft, so the release appears whole.
for attempt in $(seq 1 120); do
  if curl -fsSL "$base/$sums" -o "$dir/$sums"; then break; fi
  if [[ "$attempt" == 120 ]]; then
    echo "mupt-ai/dari has no v$version release" >&2
    exit 1
  fi
  sleep 30
done
for pair in amd64:x86_64 arm64:arm64; do
  archive="dari_${version}_${os}_${pair#*:}.tar.gz"
  curl -fsSL --retry 3 "$base/$archive" -o "$dir/$archive"
  line="$(awk -v file="$archive" '$NF == file' "$dir/$sums")"
  [[ -n "$line" ]] || { echo "$sums does not list $archive" >&2; exit 1; }
  (cd "$dir" && echo "$line" | shasum -a 256 -c -)
  mkdir -p "$dir/${pair%%:*}"
  tar -xzf "$dir/$archive" -C "$dir/${pair%%:*}"
done
