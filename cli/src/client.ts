// HTTP client for the AgentDM API (agent token or admin token).
export interface AgentDMOptions {
  baseURL: string;
  /** Agent or admin bearer token. Omit only for unauthenticated endpoints. */
  token?: string;
  timeoutMs?: number;
}

export interface SendMessageInput {
  chatId: number;
  text: string;
  /** http(s) URL, data URL, or nothing for a text-only message. */
  image?: string;
  replyToMessageId?: number;
  disableNotification?: boolean;
}

export interface SendMessageResponse {
  ok: boolean;
  message_id: number;
}

export interface BroadcastResponse {
  ok: boolean;
  broadcast: boolean;
  total: number;
  sent: number;
  failed: number;
  errors?: string[];
}

export interface ClientInfo {
  chat_id: number;
  type?: string;
  username?: string;
  first_name?: string;
  title?: string;
  last_seen?: string;
}

export interface ClientsResponse {
  ok: boolean;
  count: number;
  clients: ClientInfo[];
}

export interface HealthResponse {
  status: string;
  time: string;
}

export interface AgentInfo {
  id: string;
  name: string;
  platform?: string;
  scopes?: string[];
  chat_ids?: number[];
  created_at?: string;
  last_used_at?: string;
  revoked?: boolean;
}

export interface DeviceStartInput {
  name?: string;
  platform?: string;
}

export interface DeviceStartResponse {
  ok: boolean;
  device_code: string;
  user_code: string;
  verification_uri: string;
  expires_in: number;
  interval: number;
}

export type DeviceStatus = "pending" | "approved" | "denied" | "expired";

export interface DevicePollResponse {
  ok: boolean;
  status: DeviceStatus;
  token?: string;
  agent?: AgentInfo;
  base_url?: string;
}

export interface MeResponse {
  ok: boolean;
  auth: "agent" | "admin";
  agent?: AgentInfo;
  scopes?: string[];
}

export interface AgentsResponse {
  ok: boolean;
  count: number;
  agents: AgentInfo[];
}

export interface RevokeResponse {
  ok: boolean;
  revoked: number;
}

export class AgentDMError extends Error {
  /** HTTP status, when the request reached the server. */
  readonly status?: number;
  /** Server-provided machine status such as `invalid`, `denied`, `expired`. */
  readonly code?: string;
  readonly body?: string;

  constructor(message: string, status?: number, body?: string, code?: string) {
    super(message);
    this.name = "AgentDMError";
    this.status = status;
    this.body = body;
    this.code = code;
  }
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null;
}

function errorDetails(
  parsed: unknown,
  raw: string,
  fallback: string,
): { message: string; code?: string } {
  if (isRecord(parsed)) {
    const message =
      typeof parsed.error === "string" && parsed.error.length > 0
        ? parsed.error
        : undefined;
    const code =
      typeof parsed.status === "string" && parsed.status.length > 0
        ? parsed.status
        : undefined;
    if (message || code) {
      return { message: message ?? code ?? fallback, code };
    }
  }
  return { message: raw.slice(0, 2000) || fallback };
}

interface RequestOptions {
  body?: unknown;
  auth?: boolean;
  timeoutMs?: number;
}

export class AgentDMClient {
  private readonly baseURL: string;
  private readonly token?: string;
  private readonly timeoutMs: number;

  constructor(options: AgentDMOptions) {
    this.baseURL = options.baseURL.replace(/\/+$/, "");
    this.token = options.token?.trim() || undefined;
    this.timeoutMs = options.timeoutMs ?? 30_000;
  }

  get url(): string {
    return this.baseURL;
  }

  sendMessage(input: SendMessageInput): Promise<SendMessageResponse> {
    const timeoutMs = input.image
      ? Math.max(this.timeoutMs, 120_000)
      : this.timeoutMs;
    return this.request<SendMessageResponse>("POST", "/send", {
      body: {
        chat_id: input.chatId,
        text: input.text,
        ...(input.image ? { image: input.image } : {}),
        ...(input.replyToMessageId
          ? { reply_to_message_id: input.replyToMessageId }
          : {}),
        ...(input.disableNotification
          ? { disable_notification: true }
          : {}),
      },
      timeoutMs,
    });
  }

  broadcast(
    text: string,
    disableNotification?: boolean,
  ): Promise<BroadcastResponse> {
    return this.request<BroadcastResponse>("POST", "/send", {
      body: {
        chat_id: "all",
        text,
        ...(disableNotification ? { disable_notification: true } : {}),
      },
    });
  }

  listClients(): Promise<ClientsResponse> {
    return this.request<ClientsResponse>("GET", "/clients");
  }

  health(): Promise<HealthResponse> {
    return this.request<HealthResponse>("GET", "/healthz", { auth: false });
  }

  deviceStart(input: DeviceStartInput = {}): Promise<DeviceStartResponse> {
    return this.request<DeviceStartResponse>("POST", "/auth/device", {
      body: {
        ...(input.name ? { name: input.name } : {}),
        ...(input.platform ? { platform: input.platform } : {}),
      },
      auth: false,
    });
  }

  devicePoll(deviceCode: string): Promise<DevicePollResponse> {
    return this.request<DevicePollResponse>("POST", "/auth/token", {
      body: { device_code: deviceCode },
      auth: false,
    });
  }

  me(): Promise<MeResponse> {
    return this.request<MeResponse>("GET", "/auth/me");
  }

  revoke(agentId?: string): Promise<RevokeResponse> {
    return this.request<RevokeResponse>("POST", "/auth/revoke", {
      body: agentId ? { agent_id: agentId } : {},
    });
  }

  listAgents(): Promise<AgentsResponse> {
    return this.request<AgentsResponse>("GET", "/agents");
  }

  private async request<T>(
    method: "GET" | "POST",
    path: string,
    options: RequestOptions = {},
  ): Promise<T> {
    const headers: Record<string, string> = { Accept: "application/json" };
    if (options.auth !== false && this.token) {
      headers.Authorization = `Bearer ${this.token}`;
    }

    const init: RequestInit = { method, headers };
    if (options.body !== undefined) {
      headers["Content-Type"] = "application/json";
      init.body = JSON.stringify(options.body);
    }

    const timeoutMs = options.timeoutMs ?? this.timeoutMs;
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), timeoutMs);
    let response: Response;
    try {
      response = await fetch(this.baseURL + path, {
        ...init,
        signal: controller.signal,
      });
    } catch (error) {
      const detail =
        error instanceof Error
          ? error.name === "AbortError"
            ? `request timed out after ${timeoutMs} ms`
            : error.message
          : String(error);
      throw new AgentDMError(
        `cannot reach AgentDM at ${this.baseURL}: ${detail}`,
      );
    } finally {
      clearTimeout(timer);
    }

    const raw = await response.text();
    let parsed: unknown;
    try {
      parsed = raw ? JSON.parse(raw) : undefined;
    } catch {
      parsed = raw;
    }

    if (!response.ok) {
      const { message, code } = errorDetails(
        parsed,
        raw,
        response.statusText,
      );
      throw new AgentDMError(
        `AgentDM ${method} ${path} failed (HTTP ${response.status}): ${message}`,
        response.status,
        raw,
        code,
      );
    }

    if (isRecord(parsed) && parsed.ok === false) {
      const { message, code } = errorDetails(parsed, raw, "request rejected");
      throw new AgentDMError(
        `AgentDM ${method} ${path} rejected: ${message}`,
        response.status,
        raw,
        code,
      );
    }

    return parsed as T;
  }
}
