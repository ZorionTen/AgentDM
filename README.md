# AgentDM — Telegram bot on Cloud Run functions

Go **1.27** Cloud Run functions (2nd gen) that operate a Telegram bot, plus a
standalone `agentdm` CLI/MCP server so agents can send messages without ever
holding the bot token.

[github.com/ZorionTen/AgentDM](https://github.com/ZorionTen/AgentDM)

```
functions/http/     HTTP endpoints: webhook, auth/pairing, send, clients, health
functions/http/cmd/agentdm-server/  standalone HTTP server binary (ZLambda/containers)
functions/pubsub/   Outbound queue: messages on agentdm-events are sent to Telegram
cli/                agentdm CLI + MCP server, compiled to standalone binaries
.opencode/skills/   Agent skill that documents the MCP tools
docs/auth-flow.md   API contract for agent device pairing
deploy.sh           Deploys both functions
```

Known chats are stored in the Firestore Native database **`agentdm`**
(automatically created in `us-central1`; the project's existing `(default)`
database is Datastore mode and is left untouched).

## Install the CLI (no build step)

Linux x64 / arm64:

```bash
curl -fsSL https://raw.githubusercontent.com/ZorionTen/AgentDM/main/install.sh | bash
```

Windows x64 (PowerShell):

```powershell
irm https://raw.githubusercontent.com/ZorionTen/AgentDM/main/install.ps1 | iex
```

Both scripts download the matching standalone binary from the latest GitHub
release, verify its SHA-256, install it as `agentdm`, and add it to `PATH`.
Pinned versions: `AGENTDM_VERSION=v1.1.0` (bash) or `$env:AGENTDM_VERSION`.

## Agent authentication

Agents pair once through Telegram; there is no admin token to copy around.

```bash
agentdm login
```

```
  ┌────────────────────────────┐
  │  Pairing code: ABCD-EFGH   │
  └────────────────────────────┘

Approve in Telegram: https://t.me/YourBot?start=pair_ABCDEFGH
Or scan: https://t.me/YourBot?start=pair_ABCDEFGH
<QR code>
```

`login` prints a QR code for the verification URL so it can be scanned with a
phone; pass `--no-qr` to print only the link and code.

Approve the code in Telegram (`/pair ABCD-EFGH`) and the CLI stores a scoped
agent token in `~/.config/agentdm/credentials.json`
(`%APPDATA%\agentdm\credentials.json` on Windows, mode 0600). Agent tokens can
only message chats that approved them; broadcasts still require the admin token.

| Command | Purpose |
|---|---|
| `agentdm login [--base-url URL] [--name NAME] [--no-qr]` | Pair this machine via Telegram (prints a scannable QR code) |
| `agentdm status` | Show the paired agent and reachable chats |
| `agentdm clients` | List chats this token can reach |
| `agentdm send --chat <id\|@user\|name> [--text "…"] [--image PATH_OR_URL]` | Send a text message or photo to one chat |
| `agentdm broadcast --text "…" --yes` | Broadcast (admin token only) |
| `agentdm mcp` | Run the MCP server over stdio |
| `agentdm config [--agent opencode\|claude\|codex\|cursor]` | Print MCP registration |
| `agentdm logout` | Delete local credentials |

Inside an MCP host, the `whoami` tool reports whether the machine is paired. If
not, the agent calls `pair_account`, shows the human the code, then calls
`pair_status` — the same device flow, driven entirely by the agent.

Full endpoint contract: [docs/auth-flow.md](docs/auth-flow.md).

## MCP server

`agentdm mcp` speaks MCP over stdio and reads the stored credentials
automatically. Environment overrides: `AGENTDM_BASE_URL`, `AGENTDM_TOKEN`
(`AGENTDM_ADMIN_TOKEN` is accepted as an alias).

Tools: `send_message`, `send_image`, `broadcast_message`, `list_clients`,
`get_health`, `whoami`, `pair_account`, `pair_status`.

Register it with one command:

```bash
agentdm config --agent opencode   # or claude, codex, cursor
```

For OpenCode the printed config is equivalent to
[`opencode.example.json`](opencode.example.json); copy that file to
`opencode.json`, then run `opencode mcp list`.

`.opencode/skills/agentdm-telegram/SKILL.md` teaches agents when to use each
tool and requires explicit confirmation before a broadcast. OpenCode discovers
it automatically in this repo. To install it globally:

```bash
mkdir -p ~/.config/opencode/skills
cp -r .opencode/skills/agentdm-telegram ~/.config/opencode/skills/
```

## Endpoints

| Method | Path | Auth | Purpose |
|---|---|---|---|
| GET | `/healthz` | none | Liveness check |
| POST | `/telegram/webhook` | `X-Telegram-Bot-Api-Secret-Token` | Receives Telegram updates |
| POST | `/auth/device` | none (rate limited) | Starts a device pairing |
| POST | `/auth/token` | device code | Exchanges an approval for a token |
| GET | `/auth/me` | bearer | Identity of the presented token |
| POST | `/auth/revoke` | bearer | Revoke an agent (self or admin) |
| GET | `/agents` | admin | List paired agents |
| POST | `/telegram/setup` | admin | Registers the webhook with Telegram |
| GET | `/clients` | bearer | Lists reachable chats (agent-scoped) |
| POST | `/send` | bearer | Sends to one chat or broadcasts (admin) |

### `POST /send`

Send to one chat (`chat_id` accepts a number or a numeric string):

```bash
curl -sS -X POST "$BASE/send" \
  -H "Authorization: Bearer $AGENTDM_ADMIN_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"chat_id": 123456789, "text": "Hello from AgentDM"}'
```

Broadcast to every known client — `chat_id` is `"all"` and requires the admin
token:

```bash
curl -sS -X POST "$BASE/send" \
  -H "Authorization: Bearer $AGENTDM_ADMIN_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"chat_id": "all", "text": "Announcement for everyone"}'
```

Other `/send` fields: `reply_to_message_id` (single chat only),
`disable_notification`, and `image`.

#### Sending photos (`image`)

Pass `"image":"https://..."` to send a remote photo, or
`"image":"data:image/png;base64,..."` to inline image bytes. Supported MIME
types are `image/jpeg`, `image/png`, `image/webp`, and `image/gif`; the decoded
image may be at most 10 MiB:

```bash
curl -sS -X POST "$BASE/send" \
  -H "Authorization: Bearer $AGENTDM_ADMIN_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"chat_id": 123456789, "image": "https://example.com/chart.png", "text": "Latest chart"}'
```

```bash
curl -sS -X POST "$BASE/send" \
  -H "Authorization: Bearer $AGENTDM_ADMIN_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"chat_id": 123456789, "image": "data:image/png;base64,...", "text": "Latest chart"}'
```

The CLI reads a local file, checks its format and size, and encodes it for you:

```bash
agentdm send --chat 123456789 --image ./chart.png --text "Latest chart"
```

When `image` is present, `text` is an optional caption of at most 1024
characters. Without `image`, `text` is required and may be up to 4096
characters. Broadcasts with `chat_id: "all"` accept `image` too (admin only).

## Telegram commands

| Command | Purpose |
|---|---|
| `/pair CODE` | Approve a waiting agent pairing |
| `/agents` | List agents paired with this chat |
| `/revoke <id\|name>` | Revoke one of this chat's agents |
| `/help` | Show commands |

`/start pair_CODE` (the deep link from `agentdm login`) works too.

## Configuration

Copy `.env.example` to `.env` (gitignored) and fill it in:

| Variable | Required | Description |
|---|---|---|
| `TELEGRAM_BOT_TOKEN` | yes | Token from @BotFather |
| `TELEGRAM_WEBHOOK_SECRET` | yes | Secret Telegram sends in the webhook header |
| `AGENTDM_ADMIN_TOKEN` | yes | Bearer token for admin endpoints and broadcasts |
| `TELEGRAM_BOT_USERNAME` | no | Bot username used in pairing deep links (defaults to `getMe`) |
| `PUBLIC_BASE_URL` | no | Public base URL used for webhook registration and `base_url` |
| `FIRESTORE_DATABASE` | no | Database ID (default `agentdm`) |
| `PROJECT_ID` | deploy | Target project |

Generate the two secrets with `openssl rand -hex 32`. The webhook secret may
contain only `A-Z a-z 0-9 _ -`.

> Secrets are currently passed as environment variables. For production,
> move them to Secret Manager and deploy with `--set-secrets`.

## Deploy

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

Then pair a machine with `agentdm login`.

## Outbound queue

Messages published to `agentdm-events` are delivered by the Pub/Sub function:

```bash
gcloud pubsub topics publish agentdm-events \
  --message='{"chat_id":123456789,"text":"Queued hello"}'
```

Payload: `chat_id` (number), `text` (≤4096 chars), optional
`reply_to_message_id` and `disable_notification`.

## Standalone server (ZLambda / containers)

Release asset `agentdm-server-linux-amd64.tar.gz` contains `agentdm-server`, a
static binary that serves the same routes on `127.0.0.1:$PORT` (override with
`HOST`). Build it with:

```bash
cd functions/http
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o agentdm-server ./cmd/agentdm-server
```

For a ZLambda service on route `/agentdm`, set `PUBLIC_BASE_URL` to the full
route URL and point Firestore at ZLambda's loopback emulator facade (no
Firebase credentials in the service):

```env
FIRESTORE_EMULATOR_HOST=127.0.0.1:9000
GOOGLE_CLOUD_PROJECT=zlambda
FIRESTORE_DATABASE=(default)
PUBLIC_BASE_URL=https://<zlambda-host>/agentdm
```

Then register the webhook with `POST /agentdm/telegram/setup` (admin bearer
token). `agentdm login --base-url https://<zlambda-host>/agentdm` pairs agents.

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

Collection `agents`, document ID = agent ID: `name`, `platform`,
`token_hash` (SHA-256, plaintext never stored), `scopes`, `chat_ids`,
`created_at`, `last_used_at`, `revoked`. Collection `pairings`, document ID =
SHA-256 of the device code, deleted when claimed. See
[docs/auth-flow.md](docs/auth-flow.md).

## Development

```bash
# Go functions (local toolchain)
export PATH="$HOME/.local/go1.22.12/bin:$PATH"
(cd functions/http && go build ./... && go vet ./... && go test ./...)
(cd functions/pubsub && go build ./... && go vet ./...)

# CLI: build, test, and produce standalone binaries
cd cli && npm ci && npm run build && npm test
bash scripts/build-release.sh      # dist/release/agentdm-{linux-x64,linux-arm64,windows-x64.exe}
```

Binaries are built with `bun build --compile`, so end users need neither Node
nor a compiler. Tagging `v*` publishes them through
[`.github/workflows/release.yml`](.github/workflows/release.yml).

## Writing the bot logic

- `functions/http/main.go` → `agentReply` decides responses to plain messages
  (`/pair`, `/agents`, `/revoke`, `/help` are handled in `handleUpdate`).
- `functions/http/auth.go` → device pairing, token auth, scoping.
- `functions/http/store.go` → client persistence (Firestore REST).
- `functions/pubsub/main.go` → outbound delivery.
