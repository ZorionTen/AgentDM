---
name: AgentDM Telegram
description: Send Telegram messages through the AgentDM bot, broadcast to all known clients, list chats that have messaged the bot, and check AgentDM health. Use when asked to message someone on Telegram, post an announcement, inspect bot clients, or verify the bot is up.
---

# AgentDM Telegram

AgentDM exposes its admin API as the `agentdm` MCP server. It sends messages
through the Telegram bot and reads the list of chats that have contacted it.

## Prerequisites

- The server is built: `cd mcp && npm install` (builds `dist/`).
- `.env` contains `PUBLIC_BASE_URL` (or `AGENTDM_BASE_URL`) and
  `AGENTDM_ADMIN_TOKEN`.
- `opencode.json` includes the server entry from `opencode.example.json`.

When something is misconfigured the server exits at startup; check
`opencode mcp list` and the OpenCode logs.

## Tools

OpenCode exposes these as `agentdm_<tool>`; under Code Mode they are grouped
as `tools.agentdm.<tool>`.

| Tool | Arguments | Purpose |
| --- | --- | --- |
| `send_message` | `chat_id`, `text`, optional `reply_to_message_id`, `disable_notification` | Send to one chat |
| `broadcast_message` | `text`, optional `disable_notification` | Send to every known client |
| `list_clients` | none | List known chats and their IDs |
| `get_health` | none | Check the HTTP function is reachable |

## Workflow

1. **Resolve the recipient.** Call `list_clients` and match on `username`,
   `first_name`, or `title`. Chat IDs are numeric and can be negative for
   groups. Do not guess a chat ID if a matching client exists.
2. **Confirm the content.** The user is responsible for what gets sent. For
   anything longer than a short operational notice, show the exact text.
3. **Send.** Use `send_message` for one chat. Use `broadcast_message` only
   after the user explicitly confirms a broadcast to all clients.
4. **Report the result.** `send_message` returns `message_id`. Broadcasts
   return `total`, `sent`, `failed`, and up to 20 per-chat errors.

## Rules

- Never reveal, echo, or write `AGENTDM_ADMIN_TOKEN` anywhere.
- Never call `broadcast_message` without explicit user confirmation that the
  message should go to **every** known client.
- Keep `text` at or below 4096 characters; split longer content into multiple
  messages and send them in order.
- `reply_to_message_id` only applies to `send_message`, not broadcasts.
- If a tool returns an authentication or 5xx error, stop and report it. Do not
  retry the same call blindly.
- These tools have real side effects on real people. Treat every send as
  irreversible once it leaves the API.

## Examples

```text
User: Tell @ZorionTheTenth the deploy finished.
Agent: list_clients -> find username ZorionTheTenth -> send_message(chat_id, "Deploy finished.")
```

```text
User: Announce maintenance to everyone at 18:00.
Agent: confirm wording + audience -> broadcast_message("Scheduled maintenance at 18:00 UTC.")
```
