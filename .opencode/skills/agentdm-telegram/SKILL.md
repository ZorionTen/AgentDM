# AgentDM Telegram

AgentDM sends Telegram messages through a bot the human owns, via the `agentdm`
MCP server. It also exposes a device-pairing flow so the agent can authenticate
without ever handling the admin token.

## Prerequisites

- `agentdm` is installed and on `PATH` (see the repo README; binaries are
  published for Linux x64/arm64 and Windows x64).
- `opencode.json` includes the server entry from `opencode.example.json`
  (`"command": ["agentdm", "mcp"]`).
- If `agentdm mcp` cannot start, check `opencode mcp list` and the OpenCode logs.

## Tools

OpenCode exposes these as `agentdm_<tool>`; under Code Mode they are grouped
as `tools.agentdm.<tool>`.

| Tool | Arguments | Purpose |
| --- | --- | --- |
| `whoami` | none | Report pairing status, agent name/ID, reachable chats |
| `pair_account` | `name?`, `platform?` | Start pairing; returns `user_code`, `verification_uri`, `device_code` |
| `pair_status` | `device_code` | Poll once; saves credentials when approved |
| `list_clients` | none | List chats this token can reach |
| `send_message` | `chat_id`, `text`, optional `reply_to_message_id`, `disable_notification` | Send to one chat |
| `send_image` | `chat_id`, `image`, optional `caption` (≤1024), `reply_to_message_id`, `disable_notification` | Send a photo from a local path, http(s) URL, or data URL |
| `broadcast_message` | `text`, optional `disable_notification` | Send to every known client (admin only) |
| `get_health` | none | Check the HTTP function is reachable |

## Authentication workflow

1. Call `whoami`.
2. If it returns `paired: false`, call `pair_account`.
3. Show the human the `user_code` and `verification_uri` (or tell them to send
   `/pair CODE` to the bot). Wait for them to confirm they approved it.
4. Call `pair_status` with the `device_code` until it returns `approved`.
5. Continue with the original request.

Never ask the human for the admin token. Never print the token returned by
`pair_status`; it is stored by the CLI automatically.

## Workflow

1. **Resolve the recipient.** Call `list_clients` and match on `username`,
   `first_name`, or `title`. Chat IDs are numeric and can be negative for
   groups. Do not guess a chat ID if a matching client exists.
2. **Confirm the content.** The user is responsible for what gets sent. For
   anything longer than a short operational notice, show the exact text.
3. **Send.** Use `send_message` for one chat, or `send_image` for a photo
   (local jpeg/png/webp/gif up to 10 MiB, http(s) URL, or data URL; optional
   caption up to 1024 characters). Use `broadcast_message` only after the user
   explicitly confirms a broadcast to all clients.
4. **Report the result.** `send_message` returns `message_id`. Broadcasts
   return `total`, `sent`, `failed`, and up to 20 per-chat errors.

## Rules

- Never reveal, echo, or write any token (`agentdm_…`, admin token) anywhere.
- Never call `broadcast_message` without explicit user confirmation that the
  message should go to **every** known client.
- Keep `text` at or below 4096 characters; split longer content into multiple
  messages and send them in order.
- For `send_image`, keep `caption` at or below 1024 characters; put longer
  content in a separate `send_message`. Supported formats are jpeg, png, webp,
  and gif, up to 10 MiB.
- `reply_to_message_id` only applies to `send_message` and `send_image`, not
  broadcasts.
- If a tool returns an authentication or 5xx error, stop and report it. Do not
  retry the same call blindly.
- These tools have real side effects on real people. Treat every send as
  irreversible once it leaves the API.

## Examples

```text
User: Tell @ZorionTheTenth the deploy finished.
Agent: whoami -> list_clients -> find username ZorionTheTenth -> send_message(chat_id, "Deploy finished.")
```

```text
User: Send @ZorionTheTenth this chart: ./chart.png with caption "Weekly numbers".
Agent: whoami -> list_clients -> find username ZorionTheTenth -> send_image(chat_id, "./chart.png", caption="Weekly numbers")
```

```text
User: Announce maintenance to everyone at 18:00.
Agent: confirm wording + audience -> broadcast_message("Scheduled maintenance at 18:00 UTC.")
```

```text
User: Set yourself up to send me Telegram messages.
Agent: whoami -> paired:false -> pair_account -> show code ABCD-EFGH
       -> human approves in Telegram -> pair_status -> approved -> send_message(...)
```
