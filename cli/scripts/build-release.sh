#!/usr/bin/env bash
# Builds standalone AgentDM binaries for Linux and Windows into dist/release/.
# Works from the repo root or from cli/.
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cli_dir="$(cd "$script_dir/.." && pwd)"
cd "$cli_dir"

if ! command -v bun >/dev/null 2>&1; then
  echo "build-release: bun is required (https://bun.sh)" >&2
  exit 1
fi

out_dir="dist/release"
mkdir -p "$out_dir"

echo "Building Linux x64 binary..."
bun build src/index.ts --compile --target=bun-linux-x64 \
  --outfile "$out_dir/agentdm-linux-x64"

echo "Building Linux arm64 binary..."
bun build src/index.ts --compile --target=bun-linux-arm64 \
  --outfile "$out_dir/agentdm-linux-arm64"

echo "Building Windows x64 binary..."
bun build src/index.ts --compile --target=bun-windows-x64 \
  --outfile "$out_dir/agentdm-windows-x64.exe"

files=(
  "agentdm-linux-x64"
  "agentdm-linux-arm64"
  "agentdm-windows-x64.exe"
)

(
  cd "$out_dir"
  for file in "${files[@]}"; do
    sha256sum "$file" > "$file.sha256"
  done
  sha256sum "${files[@]}" > sha256sums.txt
)

echo
echo "Release binaries in $cli_dir/$out_dir:"
ls -lh "$out_dir"/agentdm-* "$out_dir"/sha256sums.txt
