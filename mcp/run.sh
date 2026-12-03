#!/usr/bin/env bash
# Starts the AgentDM MCP server over stdio, loading configuration from .env.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

if [[ -f "$root/.env" ]]; then
  set -a
  # shellcheck disable=SC1091
  source "$root/.env"
  set +a
fi

# PUBLIC_BASE_URL is the same endpoint the deploy script registers with Telegram.
export AGENTDM_BASE_URL="${AGENTDM_BASE_URL:-${PUBLIC_BASE_URL:-}}"

if [[ -z "${AGENTDM_BASE_URL:-}" || -z "${AGENTDM_ADMIN_TOKEN:-}" ]]; then
  echo "agentdm-mcp: set AGENTDM_BASE_URL (or PUBLIC_BASE_URL) and AGENTDM_ADMIN_TOKEN in $root/.env" >&2
  exit 1
fi

exec node "$root/mcp/dist/index.js"
