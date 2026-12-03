# agentdm-mcp

MCP (Model Context Protocol) server for the [AgentDM](../README.md) Telegram
bot. It talks to the deployed HTTP function, so it never needs the bot token.

## Tools

| Tool | Purpose |
| --- | --- |
| `send_message` | Send to one Telegram chat |
| `broadcast_message` | Send to every chat that has messaged the bot |
| `list_clients` | List known chats and their IDs |
| `get_health` | Check the HTTP function is reachable |

## Setup

```bash
npm install     # installs dependencies and builds dist/
npm run build   # explicit build
```

Configuration:

| Variable | Required | Description |
| --- | --- | --- |
| `AGENTDM_BASE_URL` | yes | Function URL, e.g. `https://us-central1-PROJECT.cloudfunctions.net/agentdm-http` |
| `AGENTDM_ADMIN_TOKEN` | yes | Bearer token for `/send` and `/clients` |
| `AGENTDM_TIMEOUT_MS` | no | HTTP timeout, default `30000` |

From the repo root, `mcp/run.sh` loads `.env` and starts the server:

```bash
bash mcp/run.sh
```

## OpenCode

Copy `opencode.example.json` from the repo root to `opencode.json`, then check
the connection:

```bash
opencode mcp list
```

The server speaks the `2025-11-25` protocol, so the example sets
`"protocol": "legacy"` to skip the newer-spec probe.

## Smoke tests

```bash
npm test                                        # tool catalog + health
AGENTDM_LIVE_CHAT_ID=123456789 node test/live.mjs   # sends a real message
```

The live test requires `AGENTDM_BASE_URL` and `AGENTDM_ADMIN_TOKEN`.

## Publish

```bash
npm publish --access public
```

Consumers can then run `npx agentdm-mcp` with the environment variables set.
