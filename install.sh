#!/usr/bin/env bash
# Installs the AgentDM CLI (agentdm) from GitHub Releases.
#
#   curl -fsSL https://raw.githubusercontent.com/ZorionTen/AgentDM/main/install.sh | bash
#
# Options (environment):
#   AGENTDM_VERSION=v1.1.0     install a specific release (default: latest)
#   AGENTDM_INSTALL_DIR=...    install directory (default: ~/.local/bin)
#   AGENTDM_NO_CHECKSUM=1      skip checksum verification
set -euo pipefail

repo="ZorionTen/AgentDM"
version="${AGENTDM_VERSION:-latest}"
install_dir="${AGENTDM_INSTALL_DIR:-$HOME/.local/bin}"

os="$(uname -s | tr '[:upper:]' '[:lower:]')"
arch="$(uname -m)"
case "$arch" in
  x86_64|amd64) arch="x64" ;;
  aarch64|arm64) arch="arm64" ;;
  *)
    echo "agentdm: unsupported architecture: $arch" >&2
    exit 1
    ;;
esac

case "$os" in
  linux)
    asset="agentdm-linux-$arch"
    ;;
  darwin)
    echo "agentdm: prebuilt macOS binaries are not published yet." >&2
    echo "Install Node 18+ and run: npm install -g github:$repo#main" >&2
    exit 1
    ;;
  *)
    echo "agentdm: unsupported operating system: $os (use install.ps1 on Windows)" >&2
    exit 1
    ;;
esac

if [[ "$version" == "latest" ]]; then
  base="https://github.com/$repo/releases/latest/download"
else
  base="https://github.com/$repo/releases/download/$version"
fi

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

echo "Downloading $asset ($version)…"
curl -fsSL --retry 3 -o "$tmp/$asset" "$base/$asset"

if [[ "${AGENTDM_NO_CHECKSUM:-0}" != "1" ]]; then
  if curl -fsSL --retry 3 -o "$tmp/$asset.sha256" "$base/$asset.sha256" 2>/dev/null; then
    expected="$(awk '{print $1}' "$tmp/$asset.sha256")"
    actual="$(sha256sum "$tmp/$asset" | awk '{print $1}')"
    if [[ "$expected" != "$actual" ]]; then
      echo "agentdm: checksum mismatch for $asset" >&2
      exit 1
    fi
    echo "Checksum verified."
  else
    echo "Warning: no checksum published for $asset; skipping verification." >&2
  fi
fi

mkdir -p "$install_dir"
install -m 0755 "$tmp/$asset" "$install_dir/agentdm"
echo "Installed $install_dir/agentdm"

case ":$PATH:" in
  *":$install_dir:"*) ;;
  *)
    echo
    echo "Add $install_dir to your PATH, for example:"
    echo "  echo 'export PATH=\"$install_dir:\$PATH\"' >> ~/.bashrc"
    ;;
esac

echo
"$install_dir/agentdm" version
echo "Next: agentdm login"
