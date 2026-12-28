#!/usr/bin/env bash
# Builds Dari for Windows from any machine and zips it with the dari and dlink
# CLIs.
#
#   windows/build.sh [VERSION]
#
# Output: windows/dist/Dari-<VERSION>-windows-<amd64|arm64>.zip, and the same
# zips as windows/dist/Dari-windows-<amd64|arm64>.zip, each holding
# Dari.exe (the tray app) and, in bin, dari.exe and dlink.exe (the CLIs it runs).
# Dari.exe and dari.exe cannot share a folder: Windows and macOS file names are
# case-insensitive.
# DARI_BINARIES: a folder with a released amd64/dari.exe and arm64/dari.exe to
# bundle; built from the monorepo checkout this is in when unset.
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
root="$(cd "$here/.." && pwd)"
version="${1:-0.0.0-dev}"
version="${version#v}"
dist="$here/dist"

rm -rf "$dist"
mkdir -p "$dist"

# Dari.exe's icon, and the name Windows and browsers show for it ("Open Dari?"
# rather than "Open Dari.exe?"): resources the Go build links in from the
# .syso files this writes next to the sources.
numbers="${version%%-*}"
(cd "$here" && go run github.com/tc-hib/go-winres@v0.3.3 make --in winres/winres.json \
  --arch amd64,arm64 --product-version "$numbers" --file-version "$numbers")
trap 'rm -f "$here"/rsrc_windows_*.syso' EXIT

for arch in amd64 arm64; do
  stage="$dist/$arch"
  mkdir -p "$stage/bin"
  # -H=windowsgui: no console window behind the tray app.
  (cd "$root" && CGO_ENABLED=0 GOOS=windows GOARCH="$arch" go build -trimpath \
    -ldflags "-s -w -H=windowsgui -X main.version=$version" -o "$stage/Dari.exe" ./windows)
  (cd "$root" && CGO_ENABLED=0 GOOS=windows GOARCH="$arch" go build -trimpath \
    -ldflags "-s -w -X main.version=$version" -o "$stage/bin/dlink.exe" ./cmd/dlink)
  if [[ -n "${DARI_BINARIES:-}" ]]; then
    cp "$DARI_BINARIES/$arch/dari.exe" "$stage/bin/dari.exe"
  else
    (cd "$root/../dari" && CGO_ENABLED=0 GOOS=windows GOARCH="$arch" go build -trimpath \
      -ldflags "-s -w -X main.version=$version" -o "$stage/bin/dari.exe" ./cmd/dari)
  fi
  if [[ "${WINDOWS_SIGNING:-}" == true ]]; then
    # A released dari.exe is signed already.
    "$root/scripts/sign-windows.sh" "$stage/Dari.exe" "$stage/bin/dlink.exe"
  fi
  (cd "$stage" && zip -q -r "$dist/Dari-$version-windows-$arch.zip" Dari.exe bin)
  cp "$dist/Dari-$version-windows-$arch.zip" "$dist/Dari-windows-$arch.zip"
  rm -rf "$stage"
done
ls -l "$dist"
