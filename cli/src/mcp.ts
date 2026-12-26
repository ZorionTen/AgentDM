// MCP stdio server exposed by `agentdm mcp`.
import { McpServer } from "@modelcontextprotocol/sdk/server/mcp.js";
import { StdioServerTransport } from "@modelcontextprotocol/sdk/server/stdio.js";
import { z } from "zod";
import { AgentDMClient } from "./client.js";
import { redactSecrets, requireToken, resolveConfig } from "./credentials.js";
import { stripDotenvEnv } from "./env.js";
import { prepareImageInput } from "./image.js";
import { beginPairing, pollPairing } from "./login.js";
import { renderQR } from "./qr.js";
import { NAME, VERSION } from "./version.js";

function jsonResult(value: unknown) {
  return {
    content: [
      { type: "text" as const, text: JSON.stringify(value, null, 2) },
    ],
  };
}

function failure(error: unknown) {
  const message = error instanceof Error ? error.message : String(error);
  return {
    isError: true,
    content: [{ type: "text" as const, text: redactSecrets(message) }],
  };
}

function notPaired(baseUrl: string) {
  return jsonResult({
    paired: false,
    base_url: baseUrl,
    message:
      "not paired — call pair_account, show the user_code to the human, and ask " +
      "them to approve it in Telegram. Then call pair_status with the device_code.",
  });
}

export async function startMcpServer(): Promise<void> {
  stripDotenvEnv();

  const server = new McpServer(
    { name: NAME, version: VERSION },
    {
      instructions:
        "AgentDM sends Telegram messages through a bot the human owns. " +
        "Start with whoami. If it reports not paired, call pair_account and ask " +
        "the human to approve the returned user_code in Telegram (open " +
        "verification_uri or send /pair CODE to the bot), then poll " +
        "pair_status with the device_code until it reports approved. " +
        "Never ask the human for the admin token and never reveal tokens. " +
        "Use list_clients to discover chat IDs. Use send_message for one chat, " +
        "use send_image to send a photo (local file path, http(s) URL, or data " +
        "URL) with an optional caption, and use broadcast_message only when the " +
        "human explicitly confirms sending to every known client.",
    },
  );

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
        const config = resolveConfig();
        const client = new AgentDMClient({
          baseURL: config.baseUrl,
          token: requireToken(config),
        });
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
    "send_image",
    {
      title: "Send Telegram photo",
      description:
        "Send a photo to one Telegram chat. image may be a local file path " +
        "(jpeg, png, webp, or gif up to 10 MiB), an http(s) URL, or a data URL. " +
        "Use list_clients to discover chat IDs.",
      inputSchema: {
        chat_id: z
          .number()
          .int()
          .describe("Telegram chat ID, for example 601236342"),
        image: z
          .string()
          .min(1)
          .describe(
            "Local image file path, http(s) image URL, or data:image/...;base64,... data URL",
          ),
        caption: z
          .string()
          .max(1024)
          .optional()
          .describe("Optional photo caption (Telegram limit: 1024 characters)"),
        reply_to_message_id: z
          .number()
          .int()
          .positive()
          .optional()
          .describe("Optional message ID to reply to"),
        disable_notification: z
          .boolean()
          .optional()
          .describe("Send the photo silently"),
      },
      annotations: {
        readOnlyHint: false,
        destructiveHint: false,
        openWorldHint: true,
      },
    },
    async ({
      chat_id,
      image,
      caption,
      reply_to_message_id,
      disable_notification,
    }) => {
      try {
        const resolvedImage = prepareImageInput(image);
        const config = resolveConfig();
        const client = new AgentDMClient({
          baseURL: config.baseUrl,
          token: requireToken(config),
        });
        return jsonResult(
          await client.sendMessage({
            chatId: chat_id,
            text: caption ?? "",
            image: resolvedImage,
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
        "Send one message to every chat that has messaged the bot. Requires the " +
        "admin token. Confirm the text and the audience with the human before calling.",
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
        const config = resolveConfig();
        const client = new AgentDMClient({
          baseURL: config.baseUrl,
          token: requireToken(config),
        });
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
        "List the chats this token can reach, including chat ID, username, name, " +
        "type, and when the chat was last seen.",
      inputSchema: {},
      annotations: { readOnlyHint: true, openWorldHint: false },
    },
    async () => {
      try {
        const config = resolveConfig();
        const client = new AgentDMClient({
          baseURL: config.baseUrl,
          token: requireToken(config),
        });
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
        const config = resolveConfig();
        const client = new AgentDMClient({ baseURL: config.baseUrl });
        return jsonResult(await client.health());
      } catch (error) {
        return failure(error);
      }
    },
  );

  server.registerTool(
    "whoami",
    {
      title: "Show AgentDM identity",
      description:
        "Report whether this machine is paired, plus the agent name, agent ID, and " +
        "reachable chat IDs. Returns \"not paired\" instead of failing.",
      inputSchema: {},
      annotations: { readOnlyHint: true, openWorldHint: false },
    },
    async () => {
      try {
        const config = resolveConfig();
        if (!config.token) {
          return notPaired(config.baseUrl);
        }
        const client = new AgentDMClient({
          baseURL: config.baseUrl,
          token: config.token,
        });
        const me = await client.me();
        if (me.auth === "admin") {
          return jsonResult({
            paired: true,
            auth: "admin",
            base_url: config.baseUrl,
            scopes: me.scopes ?? ["*"],
          });
        }
        return jsonResult({
          paired: true,
          auth: "agent",
          base_url: config.baseUrl,
          agent: me.agent,
          chats: me.agent?.chat_ids ?? [],
        });
      } catch (error) {
        return failure(error);
      }
    },
  );

  server.registerTool(
    "pair_account",
    {
      title: "Pair this machine",
      description:
        "Start a Telegram device pairing. Show the user_code to the human and ask " +
        "them to approve it in Telegram, then poll pair_status with device_code. " +
        "The returned qr field holds a scannable QR code for verification_uri that " +
        "can be shown to the human.",
      inputSchema: {
        name: z
          .string()
          .max(64)
          .optional()
          .describe("Agent name shown to the human, for example opencode"),
        platform: z
          .string()
          .max(32)
          .optional()
          .describe("Platform label, for example linux or darwin"),
      },
      annotations: {
        readOnlyHint: false,
        destructiveHint: false,
        openWorldHint: true,
      },
    },
    async ({ name, platform }) => {
      try {
        const config = resolveConfig();
        const start = await beginPairing({
          baseURL: config.baseUrl,
          ...(name ? { name } : {}),
          platform: platform ?? process.platform,
        });
        return jsonResult({
          ...start,
          base_url: config.baseUrl,
          qr: start.verification_uri
            ? await renderQR(start.verification_uri)
            : "",
          instructions: start.verification_uri
            ? `Ask the human to open ${start.verification_uri} or scan the qr code, or send /pair ${start.user_code} to the Telegram bot.`
            : `Ask the human to send /pair ${start.user_code} to the Telegram bot.`,
        });
      } catch (error) {
        return failure(error);
      }
    },
  );

  server.registerTool(
    "pair_status",
    {
      title: "Check pairing status",
      description:
        "Poll a pending pairing once. On approval the credentials are saved and the " +
        "agent name, ID, and chat IDs are returned.",
      inputSchema: {
        device_code: z
          .string()
          .min(1)
          .describe("device_code returned by pair_account"),
      },
      annotations: {
        readOnlyHint: false,
        destructiveHint: false,
        openWorldHint: true,
      },
    },
    async ({ device_code }) => {
      try {
        const config = resolveConfig();
        const result = await pollPairing(device_code, {
          baseURL: config.baseUrl,
        });
        if (result.status !== "approved") {
          return jsonResult({ paired: false, status: result.status });
        }
        return jsonResult({
          paired: true,
          status: result.status,
          base_url: result.base_url ?? config.baseUrl,
          agent: result.agent,
          chats: result.agent?.chat_ids ?? [],
        });
      } catch (error) {
        return failure(error);
      }
    },
  );

  const transport = new StdioServerTransport();
  await server.connect(transport);
}
