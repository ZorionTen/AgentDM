// Minimal client for the AgentDM HTTP admin API.
export interface AgentDMOptions {
  baseURL: string;
  adminToken: string;
  timeoutMs?: number;
}

export interface SendMessageInput {
  chatId: number;
  text: string;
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

export class AgentDMError extends Error {
  readonly status?: number;
  readonly body?: string;

  constructor(message: string, status?: number, body?: string) {
    super(message);
    this.name = "AgentDMError";
    this.status = status;
    this.body = body;
  }
}

export class AgentDMClient {
  private readonly baseURL: string;
  private readonly adminToken: string;
  private readonly timeoutMs: number;

  constructor(options: AgentDMOptions) {
    this.baseURL = options.baseURL.replace(/\/+$/, "");
    this.adminToken = options.adminToken;
    this.timeoutMs = options.timeoutMs ?? 30_000;
  }

  sendMessage(input: SendMessageInput): Promise<SendMessageResponse> {
    return this.request<SendMessageResponse>("POST", "/send", {
      chat_id: input.chatId,
      text: input.text,
      ...(input.replyToMessageId
        ? { reply_to_message_id: input.replyToMessageId }
        : {}),
      ...(input.disableNotification
        ? { disable_notification: true }
        : {}),
    });
  }

  broadcast(text: string, disableNotification?: boolean): Promise<BroadcastResponse> {
    return this.request<BroadcastResponse>("POST", "/send", {
      chat_id: "all",
      text,
      ...(disableNotification ? { disable_notification: true } : {}),
    });
  }

  listClients(): Promise<ClientsResponse> {
    return this.request<ClientsResponse>("GET", "/clients");
  }

  health(): Promise<HealthResponse> {
    return this.request<HealthResponse>("GET", "/healthz");
  }

  private async request<T>(
    method: "GET" | "POST",
    path: string,
    body?: unknown,
  ): Promise<T> {
    const headers: Record<string, string> = {
      Accept: "application/json",
      Authorization: `Bearer ${this.adminToken}`,
    };
    const init: RequestInit = { method, headers };

    if (body !== undefined) {
      headers["Content-Type"] = "application/json";
      init.body = JSON.stringify(body);
    }

    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), this.timeoutMs);
    let response: Response;
    try {
      response = await fetch(this.baseURL + path, {
        ...init,
        signal: controller.signal,
      });
    } catch (error) {
      const detail = error instanceof Error ? error.message : String(error);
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
      let message = raw.slice(0, 2000) || response.statusText;
      if (
        typeof parsed === "object" &&
        parsed !== null &&
        "error" in parsed
      ) {
        message = String((parsed as { error: unknown }).error);
      }
      throw new AgentDMError(
        `AgentDM ${method} ${path} failed (HTTP ${response.status}): ${message}`,
        response.status,
        raw,
      );
    }

    return parsed as T;
  }
}
