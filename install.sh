#!/usr/bin/env bash
set -euo pipefail

# Installs dlink, and the dari CLI whose plans it serves when that is missing.
# --pair CODE then pairs this computer with Dari Link, with the Dari service
# --url names (default: production):
#   curl -fsSL https://dari.dev/link/install.sh | bash -s -- --pair K7Q-4XP
repo="mupt-ai/dari-link"
version="${DLINK_VERSION:-}"
install_dir="${DLINK_INSTALL_DIR:-${INSTALL_DIR:-}}"
pair=()

while [[ $# -gt 0 ]]; do
  case "$1" in
    --pair|--url)
      if [[ $# -lt 2 || -z "$2" ]]; then
        echo "$1 needs a value" >&2
        exit 1
      fi
      if [[ "$1" == --pair ]]; then pair=("$2" ${pair[@]+"${pair[@]}"}); else pair+=(--url "$2"); fi
      shift 2
      ;;
    *)
      echo "unknown option: $1" >&2
      exit 1
      ;;
  esac
done
if [[ "${pair[0]:-}" == --url ]]; then
  echo "--url applies only with --pair" >&2
  exit 1
fi

need() {
  if ! command -v "$1" >/dev/null 2>&1; then
    echo "dlink installer requires '$1'" >&2
    exit 1
  fi
}

need curl
need install
need tar
need mktemp

os="$(uname -s | tr '[:upper:]' '[:lower:]')"
case "$os" in
  darwin) archive_os="macOS" ;;
  linux) archive_os="linux" ;;
  *)
    echo "unsupported OS for dlink: $os" >&2
    exit 1
    ;;
esac

case "$(uname -m)" in
  x86_64|amd64) arch="x86_64" ;;
  aarch64|arm64) arch="arm64" ;;
  *)
    echo "unsupported architecture for dlink: $(uname -m)" >&2
    exit 1
    ;;
esac

if [[ -z "$version" ]]; then
  latest_url="$(curl -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/${repo}/releases/latest")"
  version="${latest_url##*/}"
fi
if [[ "$version" != v* ]]; then
  version="v${version}"
fi
if [[ ! "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+([-+][A-Za-z0-9._+-]+)?$ ]]; then
  echo "could not resolve the dlink release version: $version" >&2
  exit 1
fi
archive_version="${version#v}"
archive="dlink_${archive_version}_${archive_os}_${arch}.tar.gz"
checksums="dlink_${archive_version}_checksums.txt"
base_url="https://github.com/${repo}/releases/download/${version}"

tmpdir="$(mktemp -d)"
trap 'rm -rf "$tmpdir"' EXIT

curl -fsSL "${base_url}/${archive}" -o "${tmpdir}/${archive}"
curl -fsSL "${base_url}/${checksums}" -o "${tmpdir}/${checksums}"

expected="$(awk -v file="$archive" '$NF == file || $NF == "*" file { print $1; exit }' "${tmpdir}/${checksums}")"
if [[ -z "$expected" ]]; then
  echo "checksum file does not contain ${archive}" >&2
  exit 1
fi
if command -v sha256sum >/dev/null 2>&1; then
  actual="$(sha256sum "${tmpdir}/${archive}" | awk '{print $1}')"
elif command -v shasum >/dev/null 2>&1; then
  actual="$(shasum -a 256 "${tmpdir}/${archive}" | awk '{print $1}')"
else
  echo "dlink installer requires 'sha256sum' or 'shasum' to verify downloads" >&2
  exit 1
fi
actual_lower="$(printf '%s' "$actual" | tr '[:upper:]' '[:lower:]')"
expected_lower="$(printf '%s' "$expected" | tr '[:upper:]' '[:lower:]')"
if [[ "$actual_lower" != "$expected_lower" ]]; then
  echo "checksum mismatch for ${archive}" >&2
  exit 1
fi

tar -xzf "${tmpdir}/${archive}" -C "$tmpdir"
if [[ ! -f "${tmpdir}/dlink" ]]; then
  echo "release archive does not contain a dlink binary" >&2
  exit 1
fi

if [[ -z "$install_dir" ]]; then
  if [[ "$(id -u)" == "0" || -w "/usr/local/bin" ]]; then
    install_dir="/usr/local/bin"
  else
    install_dir="${HOME:-$PWD}/.local/bin"
  fi
fi

mkdir -p "$install_dir"
install -m 0755 "${tmpdir}/dlink" "${install_dir}/dlink"
echo "dlink ${version} installed at ${install_dir}/dlink"
if [[ -n "${GITHUB_PATH:-}" ]]; then
  echo "$install_dir" >> "$GITHUB_PATH"
fi

if ! command -v dari >/dev/null 2>&1 && [[ ! -x "${install_dir}/dari" ]]; then
  curl -fsSL https://dari.dev/install.sh | DARI_INSTALL_DIR="$install_dir" bash
fi
if ! command -v dlink >/dev/null 2>&1; then
  echo "Add ${install_dir} to your PATH to run 'dlink' from anywhere."
fi
if [[ ${#pair[@]} -gt 0 ]]; then
  "${install_dir}/dlink" pair "${pair[@]}"
else
  # One already serving moves to this version.
  "${install_dir}/dlink" restart
fi
