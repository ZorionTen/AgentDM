// Smoke test: starts `dist/index.js mcp` over stdio with fake credentials,
// checks the tool catalog, and verifies whoami fails without killing the server.
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { Client } from "@modelcontextprotocol/sdk/client/index.js";
import { StdioClientTransport } from "@modelcontextprotocol/sdk/client/stdio.js";

const configHome = mkdtempSync(join(tmpdir(), "agentdm-smoke-"));

const env = Object.fromEntries(
  Object.entries({
    ...process.env,
    AGENTDM_BASE_URL: "http://127.0.0.1:9",
    AGENTDM_TOKEN: "x",
    XDG_CONFIG_HOME: configHome,
  }).filter(([, value]) => value !== undefined),
);

const transport = new StdioClientTransport({
  command: process.execPath,
  args: ["dist/index.js", "mcp"],
  env,
});

const client = new Client({ name: "agentdm-smoke", version: "0.0.0" });

try {
  await client.connect(transport);

  const expected = [
    "broadcast_message",
    "get_health",
    "list_clients",
    "pair_account",
    "pair_status",
    "send_image",
    "send_message",
    "whoami",
  ];

  const { tools } = await client.listTools();
  const names = tools.map((tool) => tool.name).sort();
  console.log(`tools (${names.length}): ${names.join(", ")}`);

  if (names.length !== expected.length) {
    throw new Error(`expected ${expected.length} tools, got ${names.length}`);
  }
  for (const name of expected) {
    if (!names.includes(name)) {
      throw new Error(`missing tool: ${name}`);
    }
  }

  const broadcast = tools.find((tool) => tool.name === "broadcast_message");
  if (
    broadcast?.annotations?.destructiveHint !== true ||
    broadcast.annotations.openWorldHint !== true
  ) {
    throw new Error("broadcast_message must be destructive and open-world");
  }

  const clients = tools.find((tool) => tool.name === "list_clients");
  if (clients?.annotations?.readOnlyHint !== true) {
    throw new Error("list_clients must be read-only");
  }

  const sendImage = tools.find((tool) => tool.name === "send_image");
  if (
    sendImage?.annotations?.destructiveHint !== false ||
    sendImage.annotations.openWorldHint !== true
  ) {
    throw new Error("send_image must be non-destructive and open-world");
  }

  const whoami = await client.callTool({ name: "whoami", arguments: {} });
  const first = whoami.content?.[0];
  const text = first && first.type === "text" ? first.text : "";
  console.log(`whoami isError=${String(whoami.isError)}: ${text.slice(0, 120)}`);

  if (whoami.isError !== true) {
    throw new Error("whoami should fail when the API is unreachable");
  }
  if (!text.includes("127.0.0.1:9")) {
    throw new Error("whoami error should mention the unreachable base URL");
  }

  // The server must still answer after a failed tool call.
  const after = await client.listTools();
  if (after.tools.length !== expected.length) {
    throw new Error("server stopped working after a failed tool call");
  }
  console.log("server still healthy after failed whoami");
} finally {
  await client.close();
  rmSync(configHome, { recursive: true, force: true });
}
