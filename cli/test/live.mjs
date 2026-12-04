// Optional live test: sends a real Telegram message through the MCP server,
// using the credentials already stored by `agentdm login`.
//
//   AGENTDM_LIVE_CHAT_ID=123456789 npm run test:live
import { Client } from "@modelcontextprotocol/sdk/client/index.js";
import { StdioClientTransport } from "@modelcontextprotocol/sdk/client/stdio.js";

const chatID = Number(process.env.AGENTDM_LIVE_CHAT_ID);
if (!Number.isInteger(chatID) || chatID === 0) {
  console.error("set AGENTDM_LIVE_CHAT_ID to a chat the paired agent can reach");
  process.exit(2);
}

const transport = new StdioClientTransport({
  command: process.execPath,
  args: ["dist/index.js", "mcp"],
  env: { ...process.env },
});

const client = new Client({ name: "agentdm-live", version: "0.0.0" });
try {
  await client.connect(transport);
  const who = await client.callTool({ name: "whoami", arguments: {} });
  console.log("whoami:", who.content?.[0]?.text ?? who);

  const sent = await client.callTool({
    name: "send_message",
    arguments: { chat_id: chatID, text: "AgentDM live test ✅" },
  });
  console.log("send:", sent.content?.[0]?.text ?? sent);
} finally {
  await client.close();
}
