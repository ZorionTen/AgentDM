# AgentDM — Telegram bot on Cloud Run functions

Go **1.27** Cloud Run functions (2nd gen) that operate a Telegram bot, plus an
MCP server so agents can send messages through it.

[github.com/ZorionTen/AgentDM](https://github.com/ZorionTen/AgentDM)

```
functions/http/     HTTP endpoints: webhook, manual send, client list, health
functions/pubsub/   Outbound queue: messages on agentdm-events are sent to Telegram
mcp/                MCP server (TypeScript, stdio) for agents
.opencode/skills/   Agent skill that documents the MCP tools
opencode.example.json
deploy.sh           Deploys both functions
```

Known chats are stored in the Firestore Native database **`agentdm`**
(automatically created in `us-central1`; the project's existing `(default)`
database is Datastore mode and is left untouched).

## Endpoints

| Method | Path | Auth | Purpose |
|---|---|---|---|
| GET | `/healthz` | none | Liveness check |
| POST | `/telegram/webhook` | `X-Telegram-Bot-Api-Secret-Token` | Receives Telegram updates |
| POST | `/telegram/setup` | Bearer admin token | Registers the webhook with Telegram |
| GET | `/clients` | Bearer admin token | Lists chats that have messaged the bot |
| POST | `/send` | Bearer admin token | Sends a message to one chat or broadcasts |

### `POST /send`

Send to one chat (`chat_id` accepts a number or a numeric string):

```bash
curl -sS -X POST "$BASE/send" \
  -H "Authorization: Bearer $AGENTDM_ADMIN_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"chat_id": 123456789, "text": "Hello from AgentDM"}'
```

Broadcast to every known client — `chat_id` is `"all"`:

```bash
curl -sS -X POST "$BASE/send" \
  -H "Authorization: Bearer $AGENTDM_ADMIN_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"chat_id": "all", "text": "Announcement for everyone"}'
```

The broadcast response reports totals and per-chat failures:

```json
{"ok":true,"broadcast":true,"total":3,"sent":3,"failed":0}
```

Other `/send` fields: `reply_to_message_id` (single chat only),
`disable_notification`.

### `POST /telegram/setup`

Registers `https://<host>/telegram/webhook` with Telegram, including the
secret token. Run once after deploying (or whenever the URL changes):

```bash
curl -sS -X POST "$BASE/telegram/setup" \
  -H "Authorization: Bearer $AGENTDM_ADMIN_TOKEN"
```

`PUBLIC_BASE_URL` overrides the host used in the webhook URL.

## Configuration

Copy `.env.example` to `.env` (gitignored) and fill it in:

| Variable | Required | Description |
|---|---|---|
| `TELEGRAM_BOT_TOKEN` | yes | Token from @BotFather |
| `TELEGRAM_WEBHOOK_SECRET` | yes | Secret Telegram sends in the webhook header |
| `AGENTDM_ADMIN_TOKEN` | yes | Bearer token for `/send`, `/clients`, `/telegram/setup` |
| `PUBLIC_BASE_URL` | no | Public base URL used when registering the webhook |
| `FIRESTORE_DATABASE` | no | Database ID (default `agentdm`) |
| `PROJECT_ID` | deploy | Target project |

Generate the two secrets with `openssl rand -hex 32`. The webhook secret may
contain only `A-Z a-z 0-9 _ -`.

> Secrets are currently passed as environment variables. For production,
> move them to Secret Manager and deploy with `--set-secrets`.

## Setup

```bash
cp .env.example .env       # then edit .env
PROJECT_ID=southern-lane-381615 ./deploy.sh
```

The deploy script enables nothing; the project must already have these APIs:

```bash
gcloud services enable \
  cloudfunctions.googleapis.com run.googleapis.com cloudbuild.googleapis.com \
  artifactregistry.googleapis.com eventarc.googleapis.com pubsub.googleapis.com \
  firestore.googleapis.com
```

After the first deploy, register the webhook:

```bash
BASE=https://us-central1-southern-lane-381615.cloudfunctions.net/agentdm-http
curl -sS -X POST "$BASE/telegram/setup" \
  -H "Authorization: Bearer $AGENTDM_ADMIN_TOKEN"
```

Then message the bot on Telegram. `/start` and `/help` return canned replies;
other text is echoed until the agent logic is implemented in `agentReply`.

## MCP server

`mcp/` wraps the admin API as an MCP server over stdio, so agents can send
messages without holding the bot token.

```bash
cd mcp && npm install   # installs dependencies and builds dist/
```

Tools: `send_message`, `broadcast_message`, `list_clients`, `get_health`.

Enable it in OpenCode:

```bash
cp opencode.example.json opencode.json
opencode mcp list
```

`mcp/run.sh` loads `.env`, so `PUBLIC_BASE_URL` and `AGENTDM_ADMIN_TOKEN` are
picked up automatically. See [mcp/README.md](mcp/README.md).

## Agent skill

`.opencode/skills/agentdm-telegram/SKILL.md` teaches agents when to use each
tool and requires explicit confirmation before a broadcast. OpenCode discovers
it automatically in this repo. To install it globally:

```bash
mkdir -p ~/.config/opencode/skills
cp -r .opencode/skills/agentdm-telegram ~/.config/opencode/skills/
```

## Outbound queue

Messages published to `agentdm-events` are delivered by the Pub/Sub function:

```bash
gcloud pubsub topics publish agentdm-events \
  --message='{"chat_id":123456789,"text":"Queued hello"}'
```

Payload: `chat_id` (number), `text` (≤4096 chars), optional
`reply_to_message_id` and `disable_notification`.

## Data model

Firestore collection `clients`, document ID = chat ID:

```json
{
  "chat_id": 123456789,
  "type": "private",
  "username": "alice",
  "first_name": "Alice",
  "title": "",
  "last_seen": "2026-12-03T17:40:00Z"
}
```

## Local build

```bash
export PATH="$HOME/.local/go1.22.12/bin:$PATH"   # local toolchain
cd functions/http && go build ./... && go vet ./...
cd ../pubsub && go build ./... && go vet ./...
```

The modules declare `go 1.22` (language level) so they build with the local
toolchain; the deployed runtime is `go127`.

For local Firestore testing, point `FIRESTORE_EMULATOR_HOST` at the emulator
and set `FIRESTORE_DATABASE=(default)`.

## Writing the bot logic

- `functions/http/main.go` → `agentReply` decides responses to inbound messages.
- `functions/http/store.go` → client list persistence (Firestore REST).
- `functions/pubsub/main.go` → outbound delivery.
