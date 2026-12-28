import type { ExtensionHostCore } from "./host-core.js";
import type {
  ExecuteCommandParams,
  ExecuteShortcutParams,
  ExecuteToolParams,
  ExtensionContexts,
  HandleEventParams,
  InitializeParams,
} from "./types.js";

const hostDisconnectShutdownTimeoutMs = 1000;

interface JsonRpcRequest {
  jsonrpc: "2.0";
  id?: number | string | null;
  parentId?: number | string;
  method: string;
  params?: unknown;
}

export interface JsonRpcResponse {
  jsonrpc: "2.0";
  id: number | string | null;
  result?: unknown;
  error?: {
    code: number;
    message: string;
    data?: unknown;
  };
}

export type ExtensionRPCMessage = JsonRpcRequest | JsonRpcResponse;

export interface ExtensionRuntimeTransport {
  send(message: ExtensionRPCMessage): Promise<void>;
}

export class HostRPCError extends Error {
  readonly code: number;
  readonly data?: unknown;

  constructor(error: { code: number; message: string; data?: unknown }) {
    super(error.message);
    this.name = "HostRPCError";
    this.code = error.code;
    this.data = error.data;
  }
}

type RuntimeHost = Pick<ExtensionHostCore<ExtensionContexts>,
  "initialize" | "executeTool" | "executeCommand" | "executeShortcut" | "handleEvent"
>;

/** Only the Node adapter supplies a reverse channel and binds clients to async requests. */
export interface ReverseRPC {
  run(request: ActiveRequest | undefined, fn: () => Promise<unknown>): Promise<unknown>;
  handleResponse(response: JsonRpcResponse): void;
  handleNotification(method: string, params: unknown): void;
  finishRequest(request: ActiveRequest, error?: Error): void;
  close(error: Error): void;
}

type SessionEndHandler = (params: HandleEventParams<"session.end">, signal?: AbortSignal) => Promise<unknown>;

export class ActiveRequest {
  readonly controller = new AbortController();
  readonly cancelled: Promise<never>;
  active = true;
  private rejectCancellation!: (error: Error) => void;

  constructor(readonly id: number | string) {
    this.cancelled = new Promise<never>((_, reject) => {
      this.rejectCancellation = reject;
    });
  }

  cancel(error: Error): void {
    if (!this.active) {
      return;
    }
    this.active = false;
    this.controller.abort(error);
    this.rejectCancellation(error);
  }

  finish(): void {
    const wasActive = this.active;
    this.active = false;
    if (wasActive) {
      this.controller.abort(new Error("Extension request completed"));
    }
  }
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

/** Shared forward dispatcher for stdio and session-scoped relays. */
export class ExtensionRuntimeCore {
  private readonly activeRequests = new Map<number | string, ActiveRequest>();
  private readonly handleSessionEnd: SessionEndHandler;
  private closed = false;
  private closePromise?: Promise<void>;

  constructor(
    private readonly host: RuntimeHost,
    private readonly transport: ExtensionRuntimeTransport,
    private readonly reverse?: ReverseRPC,
  ) {
    this.handleSessionEnd = createSessionEndHandler(host);
  }

  receive(message: ExtensionRPCMessage): void {
    if (this.closed) throw new Error("Extension runtime is closed");
    if (!("method" in message)) {
      // Duplex IDs are independent: even unmatched responses are not requests.
      this.reverse?.handleResponse(message);
      return;
    }
    if (message.id === undefined || message.id === null) {
      if (message.method === "$/cancelRequest") {
        const params = message.params;
        if (isRecord(params) && (typeof params.id === "number" || typeof params.id === "string")) {
          const request = this.activeRequests.get(params.id);
          if (request) this.cancel(request, new Error("Extension request cancelled"));
        }
      } else {
        this.reverse?.handleNotification(message.method, message.params);
      }
      return;
    }
    this.startRequest(message.id, message);
  }

  close(error = new Error("Extension host disconnected")): Promise<void> {
    if (this.closePromise) return this.closePromise;
    this.closed = true;
    this.reverse?.close(error);
    for (const request of this.activeRequests.values()) {
      this.cancel(request, error);
    }
    this.activeRequests.clear();
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    const timeout = new Promise<void>((resolve) => {
      timer = setTimeout(() => {
        controller.abort(new Error("Extension shutdown timed out after host disconnect"));
        resolve();
      }, hostDisconnectShutdownTimeoutMs);
    });
    const cleanup = this.run(undefined, () => this.handleSessionEnd(
      { id: "host-disconnected", event: "session.end", context: {} }, controller.signal,
    )).then(() => undefined, () => undefined);
    this.closePromise = Promise.race([cleanup, timeout]).finally(() => {
      clearTimeout(timer);
      controller.abort(error);
    });
    return this.closePromise;
  }

  private run(request: ActiveRequest | undefined, fn: () => Promise<unknown>): Promise<unknown> {
    return this.reverse ? this.reverse.run(request, fn) : fn();
  }

  private cancel(request: ActiveRequest, error: Error): void {
    request.cancel(error);
    this.reverse?.finishRequest(request, error);
  }

  private finishRequest(request: ActiveRequest): void {
    request.finish();
    this.reverse?.finishRequest(request);
  }

  private send(message: JsonRpcResponse): void {
    if (this.closed) return;
    void Promise.resolve().then(() => {
      if (!this.closed) return this.transport.send(message);
    }).catch((error) => this.close(asError(error)));
  }

  private startRequest(requestId: number | string, request: JsonRpcRequest): void {
    const previous = this.activeRequests.get(requestId);
    if (previous) this.cancel(previous, new Error("Extension request id was reused"));
    const active = new ActiveRequest(requestId);
    this.activeRequests.set(requestId, active);

    const execution = this.run(active, () => dispatch(this.host, request, active.controller.signal, this.handleSessionEnd));
    void Promise.race([execution, active.cancelled])
      .then((result) => {
        const shouldRespond = active.active;
        this.finishRequest(active);
        if (shouldRespond) {
          this.send({ jsonrpc: "2.0", id: requestId, result: result ?? null });
        }
      })
      .catch((error) => {
        const shouldRespond = active.active;
        this.finishRequest(active);
        if (shouldRespond) {
          this.send({ jsonrpc: "2.0", id: requestId, error: { code: error instanceof HostRPCError ? error.code : -32000, message: errorMessage(error) } });
        }
      })
      .finally(() => {
        this.finishRequest(active);
        if (this.activeRequests.get(requestId) === active) {
          this.activeRequests.delete(requestId);
        }
      });
  }
}

function createSessionEndHandler(host: RuntimeHost): SessionEndHandler {
  let execution: Promise<unknown> | undefined;
  return (params, signal) => {
    execution ??= host.handleEvent(params, signal);
    return execution;
  };
}

async function dispatch(
  host: RuntimeHost,
  request: JsonRpcRequest,
  signal: AbortSignal,
  handleSessionEnd: SessionEndHandler,
): Promise<unknown> {
  switch (request.method) {
    case "extension.initialize":
      return await host.initialize(request.params as InitializeParams, signal);
    case "extension.tool.execute":
      return await host.executeTool(request.params as ExecuteToolParams, signal);
    case "extension.command.execute":
      return await host.executeCommand(request.params as ExecuteCommandParams, signal);
    case "extension.shortcut.execute":
      return (await host.executeShortcut(request.params as ExecuteShortcutParams, signal)) ?? null;
    case "extension.event.handle": {
      if (isRecord(request.params) && request.params.event === "session.end") {
        return await handleSessionEnd(request.params as unknown as HandleEventParams<"session.end">, signal);
      }
      return await host.handleEvent(request.params as HandleEventParams, signal);
    }
    default:
      throw new HostRPCError({ code: -32601, message: `Unknown JSON-RPC method: ${request.method}` });
  }
}

export function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

export function asError(error: unknown): Error {
  return error instanceof Error ? error : new Error(String(error));
}
