// Device-authorization pairing flow (see docs/auth-flow.md).
import { spawn } from "node:child_process";
import { setTimeout as sleep } from "node:timers/promises";
import { stdout } from "node:process";
import {
  AgentDMClient,
  AgentDMError,
  type AgentInfo,
  type DeviceStatus,
} from "./client.js";
import {
  saveCredentials,
  type Credentials,
} from "./credentials.js";
import { CredentialsError } from "./errors.js";
import { readSecret } from "./prompt.js";
import { renderQR } from "./qr.js";

export interface PairingOptions {
  baseURL: string;
  name?: string;
  platform?: string;
}

export interface PairingStart {
  device_code: string;
  user_code: string;
  verification_uri: string;
  expires_in: number;
  interval: number;
}

export interface PairingPollResult {
  status: DeviceStatus;
  agent?: AgentInfo;
  base_url?: string;
  /** Only set when the pairing was approved; never printed. */
  token?: string;
}

export const DEFAULT_PAIRING_INTERVAL = 3;
export const DEFAULT_PAIRING_EXPIRY = 900;

/** Starts a device pairing without printing or opening anything. */
export async function beginPairing(
  options: PairingOptions,
): Promise<PairingStart> {
  const client = new AgentDMClient({ baseURL: options.baseURL });
  const response = await client.deviceStart({
    ...(options.name ? { name: options.name } : {}),
    ...(options.platform ? { platform: options.platform } : {}),
  });

  return {
    device_code: response.device_code,
    user_code: response.user_code,
    verification_uri: response.verification_uri ?? "",
    expires_in:
      Number.isFinite(response.expires_in) && response.expires_in > 0
        ? response.expires_in
        : DEFAULT_PAIRING_EXPIRY,
    interval:
      Number.isFinite(response.interval) && response.interval > 0
        ? response.interval
        : DEFAULT_PAIRING_INTERVAL,
  };
}

/**
 * Polls a device code exactly once. Approved pairings are saved to the
 * credential store unless `save: false` is passed.
 */
export async function pollPairing(
  deviceCode: string,
  options: { baseURL: string; save?: boolean },
): Promise<PairingPollResult> {
  const client = new AgentDMClient({ baseURL: options.baseURL });
  const response = await client.devicePoll(deviceCode);
  const result: PairingPollResult = { status: response.status };

  if (response.status !== "approved") {
    return result;
  }

  if (!response.token) {
    throw new AgentDMError(
      "AgentDM approved the pairing but returned no token; run `agentdm login` again",
    );
  }

  // Never persist a server-echoed base URL: the bearer token must keep going
  // to the endpoint the user configured, not to whatever Host the request had.
  const baseURL = options.baseURL;
  if (options.save !== false) {
    saveCredentials({
      base_url: baseURL,
      token: response.token,
      agent_id: response.agent?.id,
      agent_name: response.agent?.name,
    });
  }

  result.base_url = baseURL;
  result.token = response.token;
  if (response.agent) {
    result.agent = response.agent;
  }
  return result;
}

export interface LoginOptions extends PairingOptions {
  noOpen?: boolean;
  /** Print a scannable QR code for the verification URL (default: true). */
  qr?: boolean;
  out?: NodeJS.WritableStream;
}

/**
 * Interactive login: prints the code, opens the verification URL when
 * possible, and polls until the owner approves in Telegram.
 */
export async function login(options: LoginOptions): Promise<Credentials> {
  const out = options.out ?? stdout;
  const baseURL = options.baseURL;

  let start: PairingStart;
  try {
    start = await beginPairing({
      baseURL,
      ...(options.name ? { name: options.name } : {}),
      platform: options.platform ?? process.platform,
    });
  } catch (error) {
    if (error instanceof AgentDMError && error.status === 404) {
      return fallbackAdminLogin(baseURL, out);
    }
    throw error;
  }

  printPairingInstructions(start, out);

  if (options.qr !== false && start.verification_uri) {
    const qr = await renderQR(start.verification_uri);
    out.write(`Or scan: ${start.verification_uri}\n`);
    out.write(qr.endsWith("\n") ? qr : `${qr}\n`);
    out.write("\n");
  }

  if (start.verification_uri && !options.noOpen) {
    openURL(start.verification_uri);
  }

  const deadline = Date.now() + start.expires_in * 1000;
  const intervalMs = Math.max(start.interval, 1) * 1000;
  out.write("Waiting for approval in Telegram…\n");

  while (Date.now() < deadline) {
    await sleep(intervalMs);
    const result = await pollPairing(start.device_code, {
      baseURL,
      save: false,
    });

    switch (result.status) {
      case "approved": {
        if (!result.token) {
          throw new AgentDMError(
            "AgentDM approved the pairing but returned no token; run `agentdm login` again",
          );
        }
        const saved = saveCredentials({
          base_url: baseURL,
          token: result.token,
          agent_id: result.agent?.id,
          agent_name: result.agent?.name,
        });
        out.write(
          `Paired as ${formatAgent(result.agent)}. Credentials saved.\n`,
        );
        return saved;
      }
      case "denied":
        throw new AgentDMError(
          "Pairing was denied in Telegram; run `agentdm login` to try again",
        );
      case "expired":
        throw new AgentDMError(
          "Pairing code expired; run `agentdm login` to try again",
        );
      case "pending":
        break;
    }
  }

  throw new AgentDMError(
    "Pairing code expired before it was approved; run `agentdm login` to try again",
  );
}

async function fallbackAdminLogin(
  baseURL: string,
  out: NodeJS.WritableStream,
): Promise<Credentials> {
  out.write(
    "This AgentDM server does not support device pairing (HTTP 404).\n" +
      "Paste the admin token instead. It is stored locally with mode 0600.\n",
  );
  const token = await readSecret("Admin token: ");
  if (!token) {
    throw new CredentialsError("No admin token was provided.");
  }
  const saved = saveCredentials({ base_url: baseURL, token });
  out.write("Saved the admin token.\n");
  return saved;
}

function printPairingInstructions(
  start: PairingStart,
  out: NodeJS.WritableStream,
): void {
  const minutes = Math.round(start.expires_in / 60);
  out.write("\n");
  out.write("  ┌────────────────────────────┐\n");
  out.write(`  │  Pairing code: ${start.user_code.padEnd(12)}│\n`);
  out.write("  └────────────────────────────┘\n\n");

  if (start.verification_uri) {
    out.write(`Approve in Telegram: ${start.verification_uri}\n`);
    out.write(`Or send /pair ${start.user_code} to the bot.\n`);
  } else {
    out.write(
      `Open Telegram and send /pair ${start.user_code} to your AgentDM bot.\n`,
    );
  }
  out.write(`The code expires in ${minutes} minute${minutes === 1 ? "" : "s"}.\n\n`);
}

function openURL(url: string): void {
  const platform = process.platform;
  let command: string;
  let args: string[];

  if (platform === "darwin") {
    command = "open";
    args = [url];
  } else if (platform === "win32") {
    command = "cmd";
    args = ["/c", "start", "", url];
  } else {
    command = "xdg-open";
    args = [url];
  }

  try {
    const child = spawn(command, args, {
      detached: true,
      stdio: "ignore",
    });
    child.on("error", () => {
      // Opening a browser is best effort; the printed URL is authoritative.
    });
    child.unref();
  } catch {
    // Best effort.
  }
}

function formatAgent(agent?: AgentInfo): string {
  if (!agent) {
    return "an AgentDM agent";
  }
  const id = agent.id ? ` (agent ${agent.id})` : "";
  return `"${agent.name}"${id}`;
}
