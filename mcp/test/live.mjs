// Opt-in live test: lists clients and sends a message through the MCP server.
//
//   AGENTDM_BASE_URL=... AGENTDM_ADMIN_TOKEN=... \
//     AGENTDM_LIVE_CHAT_ID=123456789 node test/live.mjs
import { Client } from "@modelcontextprotocol/sdk/client/index.js";
import { StdioClientTransport } from "@modelcontextprotocol/sdk/client/stdio.js";

const chatId = Number(process.env.AGENTDM_LIVE_CHAT_ID);
if (!chatId) {
  console.error("set AGENTDM_LIVE_CHAT_ID to a real chat ID");
  process.exit(1);
}

const transport = new StdioClientTransport({
  command: process.execPath,
  args: ["dist/index.js"],
  env: process.env,
});

const client = new Client({ name: "agentdm-live", version: "0.0.0" });

try {
  await client.connect(transport);

  const clients = await client.callTool({
    name: "list_clients",
    arguments: {},
  });
  console.log("list_clients:", clients.content?.[0]?.text);

  const sent = await client.callTool({
    name: "send_message",
    arguments: {
      chat_id: chatId,
      text: "AgentDM MCP server is connected.",
    },
  });
  console.log("send_message:", sent.content?.[0]?.text);
} finally {
  await client.close();
}
