# Agent authentication (device pairing)

Agents must never hold `AGENTDM_ADMIN_TOKEN`. Instead an agent runs a
device-authorization flow once; the bot owner approves it inside Telegram.

```
agentdm login            agent                        server                 owner
     |                      |                            |                     |
     |-- POST /auth/device ->|                            |                     |
     |<-- user_code, url ----|                            |                     |
     |                      |   user sends /pair CODE ->  |-------------------->|
     |                      |                            |<-- approval --------|
     |-- POST /auth/token -->|                            |                     |
     |<-- token (once) ------|                            |                     |
```

Agent tokens are scoped: they may send to the chats that approved them and may
list only those chats. Broadcasts and `/telegram/setup` still require the admin
token.

## Tokens

| Item | Format |
|---|---|
| Agent token | `agentdm_` + base64url(32 random bytes), no padding |
| Device code | base64url(32 random bytes), no padding (secret, poll credential) |
| User code | 8 chars from `ABCDEFGHJKLMNPQRSTUVWXYZ23456789`, shown as `XXXX-XXXX` |
| Agent ID | 16 lowercase hex chars |
| Stored form | SHA-256 hex of the agent token (`token_hash`); plaintext is never stored |

* Device/user codes expire after **900 s**; poll interval **3 s**.
* Agent token is returned exactly once, then the pairing document is deleted.
* Approval is guarded by the pairing document's `updateTime`, so two `/pair`
  commands racing on the same code cannot swap which chat gets the token.
* `deploy.sh` enables a Firestore TTL policy on `pairings.expires_at`, so a
  pairing that is approved but never polled is deleted instead of keeping the
  one-time token forever.
* Agent doc: `agents/{agent_id}`.
  Fields: `agent_id`, `name`, `platform`, `token_hash`, `scopes` (array),
  `chat_ids` (array of integers), `created_at`, `last_used_at`, `revoked`.
* Pairing doc: `pairings/{sha256(device_code)}`.
  Fields: `user_code`, `status` (`pending`), `name`, `platform`,
  `created_at`, `expires_at`, `chat_id`, `agent_id`, `token`.
* Default scopes: `["send", "clients"]`. Never `broadcast`.

## Public endpoints

### `POST /auth/device`

Body (all optional):

```json
{ "name": "opencode", "platform": "linux" }
```

`name` is trimmed, max 64 chars, defaults to `agent`; `platform` max 32 chars.
Rate limit: 10 requests/hour per client IP (in memory).

```json
{
  "ok": true,
  "device_code": "…",
  "user_code": "ABCD-EFGH",
  "verification_uri": "https://t.me/MyBot?start=pair_ABCDEFGH",
  "expires_in": 900,
  "interval": 3
}
```

`verification_uri` comes from `TELEGRAM_BOT_USERNAME` when set, otherwise from a
cached `getMe` call. If neither is available it is `""` and the CLI must tell the
user to send `/pair ABCD-EFGH` to the bot.

### `POST /auth/token`

```json
{ "device_code": "…" }
```

Always HTTP 200 for known flows:

```json
{ "ok": true, "status": "pending" }
{ "ok": true, "status": "approved", "token": "agentdm_…",
  "agent": { "id": "…", "name": "opencode", "platform": "linux",
             "scopes": ["send","clients"], "chat_ids": [123],
             "created_at": "…", "last_used_at": "…" },
  "base_url": "https://…" }
{ "ok": true, "status": "denied" }
{ "ok": true, "status": "expired" }
```

Unknown/consumed device code: `400 {"ok":false,"status":"invalid","error":"unknown device_code"}`.

`base_url` is `PUBLIC_BASE_URL` when set, else the request scheme/host.

## Authenticated endpoints

`Authorization: Bearer <token>` accepts the admin token or an agent token.
401 for anything else. Admin is checked first (constant time), then the agent
token hash is looked up.

### `GET /auth/me`

Agent:

```json
{ "ok": true, "auth": "agent",
  "agent": { "id": "…", "name": "opencode", "platform": "linux",
             "scopes": ["send","clients"], "chat_ids": [123],
             "created_at": "…", "last_used_at": "…" } }
```

Admin: `{"ok":true,"auth":"admin","scopes":["*"]}`.

### `POST /auth/revoke`

Agent token: revokes itself, body ignored.
Admin token: body `{"agent_id":"…"}` required; `{"agent_id":"all"}` revokes all.

```json
{ "ok": true, "revoked": 1 }
```

Revoking clears `token_hash`, sets `revoked: true` and stamps `revoked_at`.

### `GET /agents` (admin only)

```json
{ "ok": true, "count": 1,
  "agents": [ { "id": "…", "name": "opencode", "platform": "linux",
                "scopes": ["send","clients"], "chat_ids": [123],
                "created_at": "…", "last_used_at": "…", "revoked": false } ] }
```

## Existing endpoints, now scoped

* `POST /send` — single chat: agent token requires the `send` scope and the chat
  ID to be in its `chat_ids`; otherwise
  `403 {"ok":false,"error":"agent is not paired with this chat"}`.
  `chat_id: "all"` with an agent token: `403 {"ok":false,"error":"broadcast requires the admin token"}`.
  On success an agent send updates `last_used_at` (best effort).
* `GET /clients` — agent requires the `clients` scope and sees only chats in
  `chat_ids`; admin sees all.
* `POST /telegram/setup` — admin only.

## Telegram commands

* `/pair ABCD-EFGH` or `/start pair_ABCD-EFGH` — approve a pending pairing.
  Normalize by removing non-alphanumerics and upper-casing. On success:
  `✅ Paired "opencode" (agent 1a2b3c4d). This chat can now receive its messages.`
  On failure: `Invalid or expired pairing code.` Max 5 failed attempts per chat
  per minute.
* `/agents` — list agents paired with this chat (name + ID + created date).
* `/revoke <id-prefix|name>` — revoke one of this chat's agents.
* `/help` — document the above; `/start` keeps the intro.
* Any other non-command text keeps the existing echo behaviour.

Pairing approval creates the agent with `chat_ids: [approver_chat_id]` and
`scopes: ["send","clients"]`.

## Firestore REST helpers needed

`arrayValue` (`values: [{integerValue: "123"}]`, `[{stringValue: "send"}]`),
`booleanValue`, and `:runQuery` for `token_hash ==` and `user_code ==`.
