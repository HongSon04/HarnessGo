#!/usr/bin/env bash
set -euo pipefail

REPO="HongSon04/HarnessGo"
INSTALL_DIR="${HARNESS2_INSTALL_DIR:-$HOME/.local/bin}"

os="$(uname -s | tr '[:upper:]' '[:lower:]')"
arch="$(uname -m)"
case "$arch" in
  x86_64|amd64) arch="amd64" ;;
  arm64|aarch64) arch="arm64" ;;
  *) echo "Unsupported architecture: $arch" >&2; exit 1 ;;
esac

case "$os" in
  linux|darwin) ;;
  *) echo "Unsupported OS: $os (use install.ps1 on Windows)" >&2; exit 1 ;;
esac

tag="$(curl -fsSL -H "User-Agent: HarnessGo-Installer" "https://api.github.com/repos/${REPO}/releases/latest" | sed -n 's/.*"tag_name":[[:space:]]*"\([^"]*\)".*/\1/p' | head -n1)"
if [[ ! "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+([-.][0-9A-Za-z.]+)?$ ]]; then
  echo "Failed to resolve valid release tag for ${REPO}: ${tag}" >&2
  exit 1
fi

pkg="harness2_${tag}_${os}_${arch}"
archive="${pkg}.tar.gz"
base_url="https://github.com/${REPO}/releases/download/${tag}"
url="${base_url}/${archive}"
checksums_url="${base_url}/checksums.txt"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

echo "Downloading ${archive}..."
curl -fsSL "$url" -o "$tmp/${archive}"
curl -fsSL "$checksums_url" -o "$tmp/checksums.txt"

expected="$(awk -v f="${archive}" '$2 == f || $2 == "*" f { print $1; exit }' "$tmp/checksums.txt")"
if [[ -z "$expected" ]]; then
  echo "Missing SHA256 entry for ${archive} in checksums.txt" >&2
  exit 1
fi

if command -v sha256sum >/dev/null 2>&1; then
  actual="$(sha256sum "$tmp/${archive}" | awk '{ print $1 }')"
elif command -v shasum >/dev/null 2>&1; then
  actual="$(shasum -a 256 "$tmp/${archive}" | awk '{ print $1 }')"
else
  echo "No SHA256 verification tool found (need sha256sum or shasum)" >&2
  exit 1
fi

if [[ "$actual" != "$expected" ]]; then
  echo "SHA256 mismatch for ${archive}: expected ${expected}, got ${actual}" >&2
  exit 1
fi

tar -xzf "$tmp/${archive}" -C "$tmp"

mkdir -p "$INSTALL_DIR"
cp "$tmp/${pkg}/harness2" "$INSTALL_DIR/harness2"
cp "$tmp/${pkg}/harness2-jb-runner" "$INSTALL_DIR/harness2-jb-runner"
chmod +x "$INSTALL_DIR/harness2" "$INSTALL_DIR/harness2-jb-runner"

echo "Installed harness2 ${tag} to ${INSTALL_DIR}"
"$INSTALL_DIR/harness2" install || true
echo "Done! Add ${INSTALL_DIR} to PATH if needed, then restart your IDE."
