# agentdm CLI

Command-line client and MCP server for the [AgentDM](../README.md) Telegram
bot, compiled to standalone Windows/Linux binaries with Bun.

## Install

```bash
curl -fsSL https://raw.githubusercontent.com/ZorionTen/AgentDM/main/install.sh | bash
```

```powershell
irm https://raw.githubusercontent.com/ZorionTen/AgentDM/main/install.ps1 | iex
```

## Pair

```bash
agentdm login                    # device flow approved in Telegram
agentdm status                   # agent name, ID, reachable chats
```

`login` also prints a QR code for the verification URL, so the code can be
approved by scanning it with a phone; pass `--no-qr` to skip it.

Credentials live in `~/.config/agentdm/credentials.json`
(`%APPDATA%\agentdm\credentials.json` on Windows), mode 0600. Environment
overrides: `AGENTDM_BASE_URL`, `AGENTDM_TOKEN` (or `AGENTDM_ADMIN_TOKEN`).

## Commands

```
agentdm login [--base-url URL] [--name NAME] [--no-open] [--no-qr]
agentdm logout
agentdm status [--json]
agentdm health [--json]
agentdm clients [--json]
agentdm send --chat <id|@username|name> [--text TEXT] [--image PATH_OR_URL] [--reply-to N] [--silent] [--json]
agentdm broadcast --text TEXT [--silent] [--yes] [--json]
agentdm mcp
agentdm config [--agent opencode|claude|codex|cursor] [--json]
agentdm version
```

`send` requires `--text` or `--image`. `--image` accepts a local jpeg, png,
webp, or gif file (up to 10 MiB), an http(s) URL, or an image data URL; with
`--image`, `--text` is an optional caption of at most 1024 characters.

Exit codes: `0` success, `1` runtime/auth error, `2` usage error.

## MCP

```bash
agentdm config --agent opencode
```

Tools: `send_message`, `send_image`, `broadcast_message`, `list_clients`,
`get_health`, `whoami`, `pair_account`, `pair_status`.

`whoami` never fails when unpaired; it returns `paired: false` so the agent can
call `pair_account`, show the code to the human, and finish with `pair_status`.

## Build from source

```bash
npm ci
npm run build              # tsc -> dist/
npm test                   # MCP stdio smoke test + credential tests
bash scripts/build-release.sh
```

`scripts/build-release.sh` uses `bun build --compile` to emit
`dist/release/agentdm-linux-x64`, `agentdm-linux-arm64`, and
`agentdm-windows-x64.exe` plus SHA-256 files.
