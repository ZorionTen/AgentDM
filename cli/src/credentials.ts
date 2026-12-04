// Credential storage for the AgentDM CLI and MCP server.
//
// Path:
//   Windows       %APPDATA%\agentdm\credentials.json
//   everything    ${XDG_CONFIG_HOME:-~/.config}/agentdm/credentials.json
//
// Environment overrides:
//   AGENTDM_BASE_URL    base URL for every command
//   AGENTDM_TOKEN       bearer token (agent or admin)
//   AGENTDM_ADMIN_TOKEN accepted as an alias for AGENTDM_TOKEN
//
// The token is never printed, logged, or included in errors.
import {
  chmodSync,
  mkdirSync,
  readFileSync,
  renameSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { homedir } from "node:os";
import { dirname, join, win32 } from "node:path";
import { CredentialsError } from "./errors.js";

export const DEFAULT_BASE_URL =
  "https://us-central1-southern-lane-381615.cloudfunctions.net/agentdm-http";

export interface Credentials {
  base_url: string;
  token: string;
  agent_id?: string;
  agent_name?: string;
  saved_at: string;
}

export interface CredentialEnv {
  [key: string]: string | undefined;
}

export interface PathOptions {
  platform?: NodeJS.Platform;
  env?: CredentialEnv;
  home?: string;
}

export type ConfigSource = "flag" | "env" | "file" | "default";
export type TokenSource = "env" | "file" | "none";

export interface ResolvedConfig {
  baseUrl: string;
  baseUrlSource: ConfigSource;
  token?: string;
  tokenSource: TokenSource;
  credentials?: Credentials;
}

/** Pure path calculation so it is testable on any platform. */
export function credentialsPath(options: PathOptions = {}): string {
  const platform = options.platform ?? process.platform;
  const env = options.env ?? process.env;
  const home = options.home ?? homedir();

  if (platform === "win32") {
    const appData = env.APPDATA?.trim() || win32.join(home, "AppData", "Roaming");
    return win32.join(appData, "agentdm", "credentials.json");
  }

  const configHome = env.XDG_CONFIG_HOME?.trim() || join(home, ".config");
  return join(configHome, "agentdm", "credentials.json");
}

export function loadCredentials(
  filePath: string = credentialsPath(),
): Credentials | undefined {
  let raw: string;
  try {
    raw = readFileSync(filePath, "utf8");
  } catch (error) {
    if (isErrno(error, "ENOENT")) {
      return undefined;
    }
    throw new CredentialsError(
      `cannot read credentials at ${filePath}: ${errorMessage(error)}`,
    );
  }

  let parsed: unknown;
  try {
    parsed = JSON.parse(raw);
  } catch {
    throw new CredentialsError(
      `credentials file at ${filePath} is not valid JSON; run \`agentdm login\` again`,
    );
  }

  if (typeof parsed !== "object" || parsed === null) {
    throw new CredentialsError(
      `credentials file at ${filePath} is malformed; run \`agentdm login\` again`,
    );
  }

  const record = parsed as Record<string, unknown>;
  if (
    typeof record.base_url !== "string" ||
    typeof record.token !== "string" ||
    record.token.length === 0
  ) {
    throw new CredentialsError(
      `credentials file at ${filePath} is missing base_url or token; run \`agentdm login\` again`,
    );
  }

  return {
    base_url: record.base_url,
    token: record.token,
    agent_id: typeof record.agent_id === "string" ? record.agent_id : undefined,
    agent_name:
      typeof record.agent_name === "string" ? record.agent_name : undefined,
    saved_at:
      typeof record.saved_at === "string"
        ? record.saved_at
        : new Date(0).toISOString(),
  };
}

export interface SaveCredentialsInput {
  base_url: string;
  token: string;
  agent_id?: string;
  agent_name?: string;
}

/** Writes atomically with 0600 on the file and 0700 on its directory. */
export function saveCredentials(
  input: SaveCredentialsInput,
  filePath: string = credentialsPath(),
): Credentials {
  const credentials: Credentials = {
    base_url: input.base_url.replace(/\/+$/, ""),
    token: input.token,
    agent_id: input.agent_id ?? "",
    agent_name: input.agent_name ?? "",
    saved_at: new Date().toISOString(),
  };

  const directory = dirname(filePath);
  mkdirSync(directory, { recursive: true, mode: 0o700 });
  try {
    chmodSync(directory, 0o700);
  } catch {
    // Windows and some filesystems do not support POSIX modes.
  }

  const tempPath = join(
    directory,
    `.credentials.${process.pid}.${Date.now()}.tmp`,
  );
  try {
    writeFileSync(tempPath, `${JSON.stringify(credentials, null, 2)}\n`, {
      mode: 0o600,
    });
    renameSync(tempPath, filePath);
  } catch (error) {
    try {
      rmSync(tempPath, { force: true });
    } catch {
      // Best effort cleanup.
    }
    throw new CredentialsError(
      `cannot save credentials at ${filePath}: ${errorMessage(error)}`,
    );
  }

  try {
    chmodSync(filePath, 0o600);
  } catch {
    // Windows and some filesystems do not support POSIX modes.
  }

  return credentials;
}

export function deleteCredentials(
  filePath: string = credentialsPath(),
): boolean {
  try {
    rmSync(filePath);
    return true;
  } catch (error) {
    if (isErrno(error, "ENOENT")) {
      return false;
    }
    throw new CredentialsError(
      `cannot remove credentials at ${filePath}: ${errorMessage(error)}`,
    );
  }
}

function envToken(env: CredentialEnv): string | undefined {
  return (
    env.AGENTDM_TOKEN?.trim() ||
    env.AGENTDM_ADMIN_TOKEN?.trim() ||
    undefined
  );
}

/** Merges CLI flag, environment, file, and built-in defaults. */
export function resolveConfig(
  overrideBaseURL?: string,
  env: CredentialEnv = process.env,
): ResolvedConfig {
  const credentials = loadCredentials();

  const flagBaseURL = overrideBaseURL?.trim();
  const envBaseURL = env.AGENTDM_BASE_URL?.trim();
  const baseUrl = flagBaseURL || envBaseURL || credentials?.base_url || DEFAULT_BASE_URL;
  const baseUrlSource: ConfigSource = flagBaseURL
    ? "flag"
    : envBaseURL
      ? "env"
      : credentials?.base_url
        ? "file"
        : "default";

  const token = envToken(env) ?? credentials?.token;
  const tokenSource: TokenSource = envToken(env)
    ? "env"
    : credentials?.token
      ? "file"
      : "none";

  return {
    baseUrl,
    baseUrlSource,
    token,
    tokenSource,
    ...(credentials ? { credentials } : {}),
  };
}

export function requireToken(config: ResolvedConfig): string {
  if (!config.token) {
    throw new CredentialsError(
      "Not paired with an AgentDM bot. Run `agentdm login` first, or set AGENTDM_TOKEN.",
    );
  }
  return config.token;
}

function isErrno(error: unknown, code: string): boolean {
  return (
    typeof error === "object" &&
    error !== null &&
    "code" in error &&
    (error as { code?: unknown }).code === code
  );
}

function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

/**
 * Removes known secrets and anything shaped like an AgentDM token from a
 * string before it is printed.
 */
export function redactSecrets(text: string, secrets: string[] = []): string {
  let result = text;
  for (const secret of secrets) {
    if (secret.length >= 4) {
      result = result.split(secret).join("[redacted]");
    }
  }
  return result.replace(/agentdm_[A-Za-z0-9_-]{8,}/g, "agentdm_[redacted]");
}

/** Human-readable token location; never the token itself. */
export function tokenLabel(config: ResolvedConfig): string {
  switch (config.tokenSource) {
    case "env":
      return "from AGENTDM_TOKEN / AGENTDM_ADMIN_TOKEN";
    case "file":
      return "saved credentials";
    default:
      return "missing";
  }
}
