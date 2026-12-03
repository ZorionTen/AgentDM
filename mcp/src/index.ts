#!/usr/bin/env node
import { McpServer } from "@modelcontextprotocol/sdk/server/mcp.js";
import { StdioServerTransport } from "@modelcontextprotocol/sdk/server/stdio.js";
import { z } from "zod";
import { AgentDMClient } from "./agentdm.js";

const baseURL = process.env.AGENTDM_BASE_URL?.trim();
const adminToken = process.env.AGENTDM_ADMIN_TOKEN?.trim();

if (!baseURL || !adminToken) {
  console.error(
    "agentdm-mcp: AGENTDM_BASE_URL and AGENTDM_ADMIN_TOKEN must be set. " +
      "Example: AGENTDM_BASE_URL=https://us-central1-PROJECT.cloudfunctions.net/agentdm-http",
  );
  process.exit(1);
}

const parsedTimeout = Number(process.env.AGENTDM_TIMEOUT_MS);
const client = new AgentDMClient({
  baseURL,
  adminToken,
  timeoutMs:
    Number.isFinite(parsedTimeout) && parsedTimeout > 0
      ? parsedTimeout
      : undefined,
});

const server = new McpServer(
  { name: "agentdm", version: "1.0.0" },
  {
    instructions:
      "AgentDM manages a Telegram bot. Use list_clients to discover numeric chat IDs. " +
      "Use send_message for a single chat and broadcast_message only when the user " +
      "explicitly asks to message every known client. Never reveal the admin token.",
  },
);

function jsonResult(value: unknown) {
  return {
    content: [
      { type: "text" as const, text: JSON.stringify(value, null, 2) },
    ],
  };
}

function failure(error: unknown) {
  return {
    isError: true,
    content: [
      {
        type: "text" as const,
        text: error instanceof Error ? error.message : String(error),
      },
    ],
  };
}

server.registerTool(
  "send_message",
  {
    title: "Send Telegram message",
    description:
      "Send a text message to one Telegram chat. Use list_clients to discover chat IDs.",
    inputSchema: {
      chat_id: z
        .number()
        .int()
        .describe("Telegram chat ID, for example 601236342"),
      text: z
        .string()
        .min(1)
        .max(4096)
        .describe("Message text (Telegram limit: 4096 characters)"),
      reply_to_message_id: z
        .number()
        .int()
        .positive()
        .optional()
        .describe("Optional message ID to reply to"),
      disable_notification: z
        .boolean()
        .optional()
        .describe("Send the message silently"),
    },
    annotations: {
      readOnlyHint: false,
      destructiveHint: false,
      openWorldHint: true,
    },
  },
  async ({ chat_id, text, reply_to_message_id, disable_notification }) => {
    try {
      return jsonResult(
        await client.sendMessage({
          chatId: chat_id,
          text,
          replyToMessageId: reply_to_message_id,
          disableNotification: disable_notification,
        }),
      );
    } catch (error) {
      return failure(error);
    }
  },
);

server.registerTool(
  "broadcast_message",
  {
    title: "Broadcast Telegram message",
    description:
      "Send one message to every chat that has messaged the bot. Confirm the text " +
      "and the audience with the user before calling this tool.",
    inputSchema: {
      text: z
        .string()
        .min(1)
        .max(4096)
        .describe("Message text (Telegram limit: 4096 characters)"),
      disable_notification: z
        .boolean()
        .optional()
        .describe("Send the broadcast silently"),
    },
    annotations: {
      readOnlyHint: false,
      destructiveHint: true,
      openWorldHint: true,
    },
  },
  async ({ text, disable_notification }) => {
    try {
      return jsonResult(await client.broadcast(text, disable_notification));
    } catch (error) {
      return failure(error);
    }
  },
);

server.registerTool(
  "list_clients",
  {
    title: "List Telegram clients",
    description:
      "List the chats that have messaged the bot, including chat ID, username, name, " +
      "type, and when the chat was last seen.",
    inputSchema: {},
    annotations: { readOnlyHint: true, openWorldHint: false },
  },
  async () => {
    try {
      return jsonResult(await client.listClients());
    } catch (error) {
      return failure(error);
    }
  },
);

server.registerTool(
  "get_health",
  {
    title: "Check AgentDM health",
    description: "Check that the AgentDM HTTP function is reachable.",
    inputSchema: {},
    annotations: { readOnlyHint: true, openWorldHint: false },
  },
  async () => {
    try {
      return jsonResult(await client.health());
    } catch (error) {
      return failure(error);
    }
  },
);

const transport = new StdioServerTransport();
await server.connect(transport);
