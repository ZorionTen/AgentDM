#!/usr/bin/env node
// AgentDM CLI entry point.
import { AgentDMClient, AgentDMError } from "./client.js";
import {
  credentialsPath,
  deleteCredentials,
  redactSecrets,
  requireToken,
  resolveConfig,
  tokenLabel,
  type ResolvedConfig,
} from "./credentials.js";
import {
  AGENT_NAMES,
  allConfigSnippets,
  configSnippet,
  formatConfigSnippet,
  isAgentName,
} from "./config.js";
import { stripDotenvEnv } from "./env.js";
import { UsageError } from "./errors.js";
import { prepareImageInput } from "./image.js";
import { login } from "./login.js";
import { startMcpServer } from "./mcp.js";
import { askYesNo, isInteractive } from "./prompt.js";
import { resolveChatTarget } from "./resolve.js";
import { NAME, VERSION } from "./version.js";

const BOOLEAN_FLAGS = new Set([
  "no-open",
  "no-qr",
  "json",
  "silent",
  "yes",
  "help",
  "version",
]);

const VALUE_FLAGS = new Set([
  "base-url",
  "name",
  "chat",
  "text",
  "image",
  "reply-to",
  "agent",
]);

interface Flags {
  values: Map<string, string>;
  booleans: Set<string>;
  positionals: string[];
}

function parseFlags(argv: string[]): Flags {
  const values = new Map<string, string>();
  const booleans = new Set<string>();
  const positionals: string[] = [];
  let onlyPositionals = false;

  for (let index = 0; index < argv.length; index += 1) {
    const arg = argv[index];
    if (arg === undefined) {
      continue;
    }

    if (onlyPositionals) {
      positionals.push(arg);
      continue;
    }

    if (arg === "--") {
      onlyPositionals = true;
      continue;
    }

    if (arg === "-h") {
      booleans.add("help");
      continue;
    }

    if (!arg.startsWith("--")) {
      positionals.push(arg);
      continue;
    }

    const equals = arg.indexOf("=");
    const name = (equals === -1 ? arg.slice(2) : arg.slice(2, equals)).trim();
    const inlineValue = equals === -1 ? undefined : arg.slice(equals + 1);

    if (BOOLEAN_FLAGS.has(name)) {
      if (inlineValue !== undefined) {
        throw new UsageError(`--${name} does not take a value`);
      }
      booleans.add(name);
      continue;
    }

    if (!VALUE_FLAGS.has(name)) {
      throw new UsageError(`Unknown option --${name}`);
    }

    const value = inlineValue ?? argv[index + 1];
    if (value === undefined) {
      throw new UsageError(`--${name} requires a value`);
    }
    if (inlineValue === undefined) {
      index += 1;
    }
    values.set(name, value);
  }

  return { values, booleans, positionals };
}

function printJSON(value: unknown): void {
  process.stdout.write(`${JSON.stringify(value, null, 2)}\n`);
}

function getPath(): string {
  return credentialsPath();
}

function clientFor(config: ResolvedConfig): AgentDMClient {
  return new AgentDMClient({
    baseURL: config.baseUrl,
    token: requireToken(config),
  });
}

function printClients(
  clients: Array<{
    chat_id: number;
    username?: string;
    first_name?: string;
    title?: string;
    type?: string;
    last_seen?: string;
  }>,
): void {
  const rows = clients.map((client) => [
    String(client.chat_id),
    client.username ? `@${client.username}` : "",
    client.title ?? client.first_name ?? "",
    client.type ?? "",
    client.last_seen ?? "",
  ]);

  const headers = ["CHAT ID", "USERNAME", "NAME", "TYPE", "LAST SEEN"];
  const widths = headers.map((header, column) =>
    Math.max(
      header.length,
      ...rows.map((row) => (row[column] ?? "").length),
    ),
  );

  const formatRow = (row: string[]): string =>
    row
      .map((cell, column) => cell.padEnd(widths[column] ?? cell.length))
      .join("  ")
      .trimEnd();

  process.stdout.write(`${formatRow(headers)}\n`);
  for (const row of rows) {
    process.stdout.write(`${formatRow(row)}\n`);
  }
}

async function commandLogin(flags: Flags): Promise<number> {
  const config = resolveConfig(flags.values.get("base-url"));
  const name = flags.values.get("name");

  const credentials = await login({
    baseURL: config.baseUrl,
    platform: process.platform,
    noOpen: flags.booleans.has("no-open"),
    qr: !flags.booleans.has("no-qr"),
    ...(name ? { name } : {}),
  });

  process.stdout.write(
    `Credentials saved to ${getPath()} (mode 0600).\n` +
      (credentials.agent_name
        ? `Agent: ${credentials.agent_name}${
            credentials.agent_id ? ` (${credentials.agent_id})` : ""
          }\n`
        : ""),
  );
  return 0;
}

async function commandLogout(flags: Flags): Promise<number> {
  const config = resolveConfig();
  let revokeFailed = false;

  if (config.token) {
    try {
      await clientFor(config).revoke();
      process.stdout.write("Revoked the token on the AgentDM server.\n");
    } catch (error) {
      if (error instanceof AgentDMError && error.status === 401) {
        process.stdout.write("Token was already invalid on the AgentDM server.\n");
      } else {
        revokeFailed = true;
        const message = error instanceof Error ? error.message : String(error);
        process.stderr.write(
          `Warning: could not revoke the token: ${redactSecrets(message, [
            config.token,
          ])}\n`,
        );
      }
    }
  }

  const removed = deleteCredentials();
  process.stdout.write(
    removed
      ? `Removed ${getPath()}.\n`
      : "No saved credentials to remove.\n",
  );
  if (config.tokenSource === "env") {
    process.stdout.write(
      "AGENTDM_TOKEN / AGENTDM_ADMIN_TOKEN is still set in the environment; unset it to finish logging out.\n",
    );
  }
  return revokeFailed ? 1 : 0;
}

async function commandStatus(flags: Flags): Promise<number> {
  const json = flags.booleans.has("json");
  const config = resolveConfig();

  if (!config.token) {
    if (json) {
      printJSON({
        base_url: config.baseUrl,
        paired: false,
        token_source: "none",
      });
    } else {
      process.stderr.write("Not paired. Run `agentdm login` first.\n");
    }
    return 1;
  }

  const me = await clientFor(config).me();

  if (json) {
    if (me.auth === "admin") {
      printJSON({
        base_url: config.baseUrl,
        paired: true,
        auth: "admin",
        scopes: me.scopes ?? ["*"],
        token_source: config.tokenSource,
      });
    } else {
      printJSON({
        base_url: config.baseUrl,
        paired: true,
        auth: "agent",
        agent: me.agent,
        chats: me.agent?.chat_ids ?? [],
        token_source: config.tokenSource,
      });
    }
    return 0;
  }

  process.stdout.write(`Base URL: ${config.baseUrl}\n`);
  process.stdout.write(`Token: ${tokenLabel(config)}\n`);
  if (me.auth === "admin") {
    process.stdout.write("Authenticated as admin.\n");
    return 0;
  }

  const agent = me.agent;
  process.stdout.write(`Paired as "${agent?.name ?? "agent"}"`);
  process.stdout.write(agent?.id ? ` (${agent.id})\n` : "\n");
  if (agent?.platform) {
    process.stdout.write(`Platform: ${agent.platform}\n`);
  }
  const chats = agent?.chat_ids ?? [];
  process.stdout.write(
    chats.length > 0 ? `Chats: ${chats.join(", ")}\n` : "Chats: none\n",
  );
  return 0;
}

async function commandHealth(flags: Flags): Promise<number> {
  const config = resolveConfig();
  const client = new AgentDMClient({
    baseURL: config.baseUrl,
    ...(config.token ? { token: config.token } : {}),
  });
  const health = await client.health();

  if (flags.booleans.has("json")) {
    printJSON(health);
  } else {
    process.stdout.write(
      `AgentDM is up at ${config.baseUrl} (${health.status}, ${health.time}).\n`,
    );
  }
  return 0;
}

async function commandClients(flags: Flags): Promise<number> {
  const config = resolveConfig();
  const response = await clientFor(config).listClients();

  if (flags.booleans.has("json")) {
    printJSON(response);
    return 0;
  }

  if (response.clients.length === 0) {
    process.stdout.write("No chats are visible to this token.\n");
    return 0;
  }

  printClients(response.clients);
  process.stdout.write(
    `\n${response.clients.length} chat${response.clients.length === 1 ? "" : "s"}.\n`,
  );
  return 0;
}

async function commandSend(flags: Flags): Promise<number> {
  const chatQuery = flags.values.get("chat");
  const text = flags.values.get("text");
  const imageInput = flags.values.get("image");
  if (!chatQuery) {
    throw new UsageError("send requires --chat <id|@username|name>");
  }

  let image: string | undefined;
  let messageText: string;
  if (imageInput !== undefined) {
    if (text !== undefined && [...text].length > 1024) {
      throw new UsageError("--text caption must be 1024 characters or fewer");
    }
    image = prepareImageInput(imageInput);
    messageText = text ?? "";
  } else {
    if (!text) {
      throw new UsageError("send requires --text TEXT or --image PATH_OR_URL");
    }
    if ([...text].length > 4096) {
      throw new UsageError("--text must be 4096 characters or fewer");
    }
    messageText = text;
  }

  let replyTo: number | undefined;
  const replyToRaw = flags.values.get("reply-to");
  if (replyToRaw !== undefined) {
    if (!/^\d+$/.test(replyToRaw) || Number(replyToRaw) <= 0) {
      throw new UsageError("--reply-to must be a positive message ID");
    }
    replyTo = Number(replyToRaw);
  }

  const config = resolveConfig();
  const client = clientFor(config);

  const numeric = /^-?\d+$/.test(chatQuery.trim());
  const clients = numeric ? [] : (await client.listClients()).clients;
  const target = resolveChatTarget(clients, chatQuery);

  const response = await client.sendMessage({
    chatId: target.chatId,
    text: messageText,
    ...(image !== undefined ? { image } : {}),
    ...(replyTo ? { replyToMessageId: replyTo } : {}),
    disableNotification: flags.booleans.has("silent"),
  });

  if (flags.booleans.has("json")) {
    printJSON({
      ...response,
      chat_id: target.chatId,
      chat: target.label,
    });
  } else {
    process.stdout.write(
      `Sent ${image !== undefined ? "photo message" : "message"} ${response.message_id} to ${target.label} (chat ${target.chatId}).\n`,
    );
  }
  return 0;
}

async function commandBroadcast(flags: Flags): Promise<number> {
  const text = flags.values.get("text");
  if (!text) {
    throw new UsageError("broadcast requires --text TEXT");
  }
  if (text.length > 4096) {
    throw new UsageError("--text must be 4096 characters or fewer");
  }

  if (!flags.booleans.has("yes")) {
    if (!isInteractive()) {
      throw new UsageError(
        "broadcast sends to every known chat; pass --yes to confirm in a non-interactive shell",
      );
    }
    const confirmed = await askYesNo(
      "Broadcast this message to every known chat?",
    );
    if (!confirmed) {
      process.stdout.write("Broadcast cancelled.\n");
      return 0;
    }
  }

  process.stdout.write(
    "Note: broadcasts send to every known chat and require the admin token.\n",
  );

  const config = resolveConfig();
  const response = await clientFor(config).broadcast(
    text,
    flags.booleans.has("silent"),
  );

  if (flags.booleans.has("json")) {
    printJSON(response);
  } else {
    process.stdout.write(
      `Broadcast finished: ${response.sent} sent, ${response.failed} failed, ${response.total} total.\n`,
    );
    if (response.errors && response.errors.length > 0) {
      for (const message of response.errors) {
        process.stderr.write(`  ${message}\n`);
      }
    }
  }
  return 0;
}

async function commandConfig(flags: Flags): Promise<number> {
  const requested = flags.values.get("agent");

  if (requested !== undefined && !isAgentName(requested)) {
    throw new UsageError(
      `--agent must be one of: ${AGENT_NAMES.join(", ")}`,
    );
  }

  const snippets = requested
    ? [configSnippet(requested)]
    : allConfigSnippets();

  if (flags.booleans.has("json")) {
    printJSON(requested ? snippets[0] : snippets);
    return 0;
  }

  process.stdout.write(
    "Register AgentDM as an MCP server. The binary must be on PATH as `agentdm`.\n\n",
  );
  process.stdout.write(
    snippets.map(formatConfigSnippet).join("\n\n") + "\n",
  );
  return 0;
}

function commandHelp(): number {
  process.stdout.write(`agentdm ${VERSION} — AgentDM Telegram client and MCP server

Usage:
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
  agentdm help

Environment:
  AGENTDM_BASE_URL      API base URL
  AGENTDM_TOKEN         agent token (AGENTDM_ADMIN_TOKEN is also accepted)

Exit codes: 0 success, 1 runtime/auth error, 2 usage error.
`);
  return 0;
}

async function dispatch(argv: string[]): Promise<number> {
  const flags = parseFlags(argv);

  if (flags.booleans.has("help")) {
    return commandHelp();
  }
  if (flags.booleans.has("version")) {
    process.stdout.write(`${NAME} ${VERSION}\n`);
    return 0;
  }

  const command = flags.positionals[0] ?? "help";
  if (flags.positionals.length > 1) {
    throw new UsageError(
      `Unexpected argument "${flags.positionals[1]}"; commands take options only`,
    );
  }

  switch (command) {
    case "login":
      return commandLogin(flags);
    case "logout":
      return commandLogout(flags);
    case "status":
      return commandStatus(flags);
    case "health":
      return commandHealth(flags);
    case "clients":
      return commandClients(flags);
    case "send":
      return commandSend(flags);
    case "broadcast":
      return commandBroadcast(flags);
    case "mcp":
      await startMcpServer();
      return 0;
    case "config":
      return commandConfig(flags);
    case "version":
      process.stdout.write(`${NAME} ${VERSION}\n`);
      return 0;
    case "help":
      return commandHelp();
    default:
      throw new UsageError(`Unknown command "${command}"`);
  }
}

async function run(argv: string[]): Promise<number> {
  stripDotenvEnv();
  try {
    return await dispatch(argv);
  } catch (error) {
    let secrets: string[] = [];
    try {
      const token = resolveConfig().token;
      if (token) {
        secrets = [token];
      }
    } catch {
      // Never let diagnostics masking mask the real error.
    }

    const message = error instanceof Error ? error.message : String(error);
    process.stderr.write(`agentdm: ${redactSecrets(message, secrets)}\n`);
    if (error instanceof UsageError) {
      process.stderr.write("Run `agentdm help` for usage.\n");
      return 2;
    }
    return 1;
  }
}

// Piping into `head` (or any closed reader) is normal usage; treat EPIPE as a
// clean exit instead of dumping an unhandled stream error and a stack trace.
for (const stream of [process.stdout, process.stderr]) {
  stream.on("error", (error: NodeJS.ErrnoException) => {
    if (error.code === "EPIPE") {
      process.exit(0);
    }
    throw error;
  });
}

run(process.argv.slice(2)).then((code) => {
  process.exitCode = code;
});
