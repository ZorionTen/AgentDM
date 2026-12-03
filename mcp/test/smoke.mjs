// Smoke test: starts the MCP server over stdio, lists tools, and optionally
// checks the live AgentDM API when AGENTDM_BASE_URL/AGENTDM_ADMIN_TOKEN are set.
import { Client } from "@modelcontextprotocol/sdk/client/index.js";
import { StdioClientTransport } from "@modelcontextprotocol/sdk/client/stdio.js";

const env = Object.fromEntries(
  Object.entries({
    ...process.env,
    AGENTDM_BASE_URL: process.env.AGENTDM_BASE_URL ?? "http://127.0.0.1:9",
    AGENTDM_ADMIN_TOKEN: process.env.AGENTDM_ADMIN_TOKEN ?? "smoke-test-token",
  }).filter(([, value]) => value !== undefined),
);

const transport = new StdioClientTransport({
  command: process.execPath,
  args: ["dist/index.js"],
  env,
});

const client = new Client({ name: "agentdm-smoke", version: "0.0.0" });

try {
  await client.connect(transport);

  const { tools } = await client.listTools();
  const names = tools.map((tool) => tool.name).sort();
  console.log(`tools (${names.length}): ${names.join(", ")}`);

  const expected = [
    "broadcast_message",
    "get_health",
    "list_clients",
    "send_message",
  ];
  for (const name of expected) {
    if (!names.includes(name)) {
      throw new Error(`missing tool: ${name}`);
    }
  }

  if (process.env.AGENTDM_BASE_URL && process.env.AGENTDM_ADMIN_TOKEN) {
    const health = await client.callTool({
      name: "get_health",
      arguments: {},
    });
    const text = health.content?.[0];
    console.log("health:", text && text.type === "text" ? text.text : health);
  }
} finally {
  await client.close();
}
