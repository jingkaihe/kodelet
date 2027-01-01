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

type WorkspaceDispatch = (method: string, params: unknown, signal: AbortSignal) => Promise<unknown>;

/** Only the Node adapter supplies a reverse channel and binds clients to async requests. */
export interface ReverseRPC {
  run(request: ActiveRequest | undefined, fn: () => Promise<unknown>): Promise<unknown>;
  handleResponse(response: JsonRpcResponse): void;
  handleNotification(method: string, params: unknown): void;
  finishRequest(request: ActiveRequest, error?: Error): void;
  close(error: Error): void;
}

export class ActiveRequest {
  readonly controller = new AbortController();
  readonly cancelled: Promise<never>;
  private rejectCancellation!: (error: Error) => void;

  constructor(readonly id: number | string) {
    this.cancelled = new Promise<never>((_, reject) => {
      this.rejectCancellation = reject;
    });
    this.cancelled.catch(() => undefined); // Workspace calls don't wait for this.
  }

  get active(): boolean {
    return !this.controller.signal.aborted;
  }

  cancel(error: Error): void {
    if (!this.active) return;
    this.controller.abort(error);
    this.rejectCancellation(error);
  }

  finish(): void {
    if (this.active) this.controller.abort(new Error("Extension request completed"));
  }
}

export function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

/** Shared forward dispatcher for stdio and session-scoped relays. */
export class ExtensionRuntimeCore {
  private readonly activeRequests = new Map<number | string, ActiveRequest>();
  private sessionEnd?: Promise<unknown>;
  private workspaceRPC?: WorkspaceDispatch;
  private closed = false;
  private closePromise?: Promise<void>;

  constructor(
    private readonly host: RuntimeHost,
    private readonly transport: ExtensionRuntimeTransport,
    private readonly reverse?: ReverseRPC,
    private availableWorkspaceRPC?: WorkspaceDispatch,
  ) {}

  receive(message: ExtensionRPCMessage): void {
    if (this.closed) throw new Error("Extension runtime is closed");
    if (!("method" in message)) {
      // Duplex IDs are independent: even unmatched responses are not requests.
      this.reverse?.handleResponse(message);
      return;
    }
    const { id, method, params } = message;
    if (id != null) {
      if (this.availableWorkspaceRPC && method === "extension.initialize") {
        // Only the first initialization of an installed stdio process can select RPC mode.
        const capability = isRecord(params) && isRecord(params.capabilities) && params.capabilities.workspaceRpc;
        if (isRecord(capability) && capability.version === 1) this.workspaceRPC = this.availableWorkspaceRPC;
        this.availableWorkspaceRPC = undefined;
      }
      this.startRequest(id, message);
    } else if (method === "$/cancelRequest") {
      if (isRecord(params) && (typeof params.id === "number" || typeof params.id === "string")) {
        const request = this.activeRequests.get(params.id);
        const error = new Error("Extension request cancelled");
        // The runner keeps a cancelled workspace call open until the handler stops and this replies.
        if (this.workspaceRPC) request?.cancel(error);
        else if (request) this.finishRequest(request, error);
      }
    } else {
      this.reverse?.handleNotification(method, params);
    }
  }

  close(error = new Error("Extension host disconnected")): Promise<void> {
    if (this.closePromise) return this.closePromise;
    this.closed = true;
    this.reverse?.close(error);
    for (const request of this.activeRequests.values()) {
      this.finishRequest(request, error);
    }
    if (this.workspaceRPC) {
      this.closePromise = Promise.resolve();
      return this.closePromise;
    }
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    const timeout = new Promise<void>((resolve) => {
      timer = setTimeout(() => {
        controller.abort(new Error("Extension shutdown timed out after host disconnect"));
        resolve();
      }, hostDisconnectShutdownTimeoutMs);
    });
    const cleanup = this.run(undefined, () => this.handleEvent(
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

  private finishRequest(request: ActiveRequest, error?: Error): void {
    this.activeRequests.delete(request.id);
    if (error) request.cancel(error);
    else request.finish();
    this.reverse?.finishRequest(request, error);
  }

  private send(message: JsonRpcResponse): void {
    if (this.closed) return;
    void Promise.resolve().then(() => {
      if (!this.closed) return this.transport.send(message);
    }).catch((error) => this.close(asError(error)));
  }

  private startRequest(id: number | string, message: JsonRpcRequest): void {
    const previous = this.activeRequests.get(id);
    if (previous) this.finishRequest(previous, new Error("Extension request id was reused"));
    const request = new ActiveRequest(id);
    this.activeRequests.set(id, request);

    const respond = (reply: Pick<JsonRpcResponse, "result" | "error">) => {
      if (this.activeRequests.get(id) !== request) return;
      this.finishRequest(request);
      this.send({ jsonrpc: "2.0", id, ...reply });
    };
    // Workspace calls share cancellation and framing but never bind a reverse host client.
    const { signal } = request.controller;
    const execution = this.workspaceRPC
      ? this.workspaceRPC(message.method, message.params, signal).finally(() => signal.throwIfAborted())
      : Promise.race([this.run(request, () => this.dispatch(message, signal)), request.cancelled]);
    void execution
      .then((result) => respond({ result: result ?? null }))
      .catch((error) => {
        const code = error instanceof HostRPCError ? error.code : -32000;
        respond({ error: { code, message: errorMessage(error) } });
      });
  }

  private handleEvent(params: HandleEventParams, signal: AbortSignal): Promise<unknown> {
    if (isRecord(params) && params.event === "session.end") {
      return this.sessionEnd ??= this.host.handleEvent(params, signal);
    }
    return this.host.handleEvent(params, signal);
  }

  private async dispatch({ method, params }: JsonRpcRequest, signal: AbortSignal): Promise<unknown> {
    switch (method) {
      case "extension.initialize":
        return await this.host.initialize(params as InitializeParams, signal);
      case "extension.tool.execute":
        return await this.host.executeTool(params as ExecuteToolParams, signal);
      case "extension.command.execute":
        return await this.host.executeCommand(params as ExecuteCommandParams, signal);
      case "extension.shortcut.execute":
        return await this.host.executeShortcut(params as ExecuteShortcutParams, signal);
      case "extension.event.handle":
        return await this.handleEvent(params as HandleEventParams, signal);
      default:
        throw new HostRPCError({ code: -32601, message: `Unknown JSON-RPC method: ${method}` });
    }
  }
}

export function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

export function asError(error: unknown): Error {
  return error instanceof Error ? error : new Error(String(error));
}
