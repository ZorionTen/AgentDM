// Resolves `--chat` values (numeric ID, @username, or display name) against
// the chats the current token can see.
import type { ClientInfo } from "./client.js";
import { UsageError } from "./errors.js";

export interface ChatTarget {
  chatId: number;
  label: string;
  client?: ClientInfo;
}

interface Candidate {
  client: ClientInfo;
  score: number;
}

export function resolveChatTarget(
  clients: ClientInfo[],
  query: string,
): ChatTarget {
  const trimmed = query.trim();
  if (!trimmed) {
    throw new UsageError("--chat is empty");
  }

  if (/^-?\d+$/.test(trimmed)) {
    const chatId = Number(trimmed);
    if (!Number.isSafeInteger(chatId)) {
      throw new UsageError(`--chat "${trimmed}" is not a valid chat ID`);
    }
    const client = clients.find((item) => item.chat_id === chatId);
    return {
      chatId,
      label: client ? formatChatLabel(client) : `chat ${chatId}`,
      ...(client ? { client } : {}),
    };
  }

  const needle = trimmed.replace(/^@/, "").toLowerCase();
  const candidates: Candidate[] = [];

  for (const client of clients) {
    const username = client.username?.toLowerCase();
    const firstName = client.first_name?.toLowerCase();
    const title = client.title?.toLowerCase();

    let score = 0;
    if (username === needle) {
      score = 4;
    } else if (title === needle || firstName === needle) {
      score = 3;
    } else if (
      username?.includes(needle) ||
      firstName?.includes(needle) ||
      title?.includes(needle)
    ) {
      score = 1;
    }

    if (score > 0) {
      candidates.push({ client, score });
    }
  }

  if (candidates.length === 0) {
    const known = clients
      .slice(0, 5)
      .map((client) => `  ${formatChatLabel(client)} (chat ${client.chat_id})`)
      .join("\n");
    throw new UsageError(
      `No chat matches "${trimmed}".` +
        (known
          ? `\nKnown chats:\n${known}`
          : "\nNo chats are visible to this token; run `agentdm clients`."),
    );
  }

  const best = Math.max(...candidates.map((item) => item.score));
  const matches = candidates
    .filter((item) => item.score === best)
    .map((item) => item.client);

  if (matches.length > 1) {
    const list = matches
      .map((client) => `  ${formatChatLabel(client)} (chat ${client.chat_id})`)
      .join("\n");
    throw new UsageError(
      `"${trimmed}" is ambiguous; it matches ${matches.length} chats:\n${list}\n` +
        "Use the numeric chat ID or an exact @username.",
    );
  }

  const match = matches[0];
  if (!match) {
    throw new UsageError(`No chat matches "${trimmed}".`);
  }

  return {
    chatId: match.chat_id,
    label: formatChatLabel(match),
    client: match,
  };
}

export function formatChatLabel(client: ClientInfo): string {
  if (client.username) {
    return `@${client.username}`;
  }
  if (client.title) {
    return client.title;
  }
  if (client.first_name) {
    return client.first_name;
  }
  return `chat ${client.chat_id}`;
}
