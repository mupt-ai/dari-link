#!/usr/bin/env bash
# Signs the feed Dari for Windows updates itself from (internal/update).
#
#   scripts/sign-update.sh VERSION SUMS_FILE OUTPUT
#
# SUMS_FILE holds the SHA-256 of this workflow's own Windows zips, never of files
# read back from a mutable public release. SIGN_UPDATE names Sparkle's
# sign_update, whose key format the release key is in.
set -euo pipefail
version="${1#v}"
sums="$2"
output="$3"
: "${SIGN_UPDATE:?Set the path of the Sparkle signing tool}"
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || exit 0
if [[ -z "${SPARKLE_PRIVATE_KEY:-}" ]]; then
  echo "No release signing key. Skipping the Windows update feed."
  exit 0
fi
manifest="$(mktemp)"
trap 'rm -f "$manifest"' EXIT
{
  echo "Dari Link update v1 $version"
  cat "$sums"
} > "$manifest"
signature="$(printf '%s' "$SPARKLE_PRIVATE_KEY" | "$SIGN_UPDATE" --ed-key-file - -p "$manifest")"
[[ -n "$signature" ]]
{ echo "$signature"; cat "$manifest"; } > "$output"
