// MCP registration snippets for the `agentdm` binary.
export type AgentName = "opencode" | "claude" | "codex" | "cursor";

export const AGENT_NAMES: AgentName[] = [
  "opencode",
  "claude",
  "codex",
  "cursor",
];

export interface ConfigSnippet {
  agent: AgentName;
  description: string;
  file?: string;
  command?: string;
  config?: unknown;
  toml?: string;
}

export function isAgentName(value: string): value is AgentName {
  return (AGENT_NAMES as string[]).includes(value);
}

export function configSnippet(agent: AgentName): ConfigSnippet {
  switch (agent) {
    case "opencode":
      return {
        agent,
        description: "Add to opencode.json (project or ~/.config/opencode):",
        file: "opencode.json",
        config: {
          mcp: {
            servers: {
              agentdm: {
                type: "local",
                command: ["agentdm", "mcp"],
                protocol: "legacy",
              },
            },
          },
        },
      };
    case "claude":
      return {
        agent,
        description: "Register with the Claude Code CLI:",
        command: "claude mcp add agentdm -- agentdm mcp",
        file: ".mcp.json",
        config: {
          mcpServers: {
            agentdm: {
              command: "agentdm",
              args: ["mcp"],
            },
          },
        },
      };
    case "codex":
      return {
        agent,
        description: "Add to ~/.codex/config.toml:",
        file: "~/.codex/config.toml",
        toml: '[mcp_servers.agentdm]\ncommand = "agentdm"\nargs = ["mcp"]\n',
      };
    case "cursor":
      return {
        agent,
        description: "Add to .cursor/mcp.json:",
        file: ".cursor/mcp.json",
        config: {
          mcpServers: {
            agentdm: {
              command: "agentdm",
              args: ["mcp"],
            },
          },
        },
      };
  }
}

export function allConfigSnippets(): ConfigSnippet[] {
  return AGENT_NAMES.map(configSnippet);
}

export function formatConfigSnippet(snippet: ConfigSnippet): string {
  const lines: string[] = [`${snippet.agent} — ${snippet.description}`];
  if (snippet.command) {
    lines.push("", `  ${snippet.command}`);
  }
  if (snippet.config) {
    if (snippet.command) {
      lines.push("", `Or add to ${snippet.file}:`);
    }
    lines.push("", indent(JSON.stringify(snippet.config, null, 2)));
  }
  if (snippet.toml) {
    lines.push("", indent(snippet.toml.trimEnd()));
  }
  return lines.join("\n");
}

function indent(text: string): string {
  return text
    .split("\n")
    .map((line) => (line ? `  ${line}` : line))
    .join("\n");
}
