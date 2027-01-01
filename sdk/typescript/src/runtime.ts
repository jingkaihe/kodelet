import nodeProcess from "node:process";

import { ExtensionHost } from "./api.js";
import { runWithHostRPCClient, type HostRPCClient } from "./context.js";
import {
  asError,
  errorMessage,
  ExtensionRuntimeCore,
  HostRPCError,
  type ActiveRequest,
  type ExtensionRPCMessage,
  type ExtensionRuntimeTransport as RuntimeTransport,
  type JsonRpcResponse,
  type ReverseRPC,
} from "./runtime-core.js";
import type { ExtensionEntrypoint } from "./types.js";

export type { ExtensionRPCMessage } from "./runtime-core.js";

export interface ExtensionRuntimeTransport extends RuntimeTransport {
  /** Return undefined to forward the request to the runner instead. */
  request?(method: string, params: unknown, signal: AbortSignal): Promise<unknown> | undefined;
}

interface PendingRequest {
  request?: ActiveRequest;
  resolve(value: unknown): void;
  reject(error: Error): void;
}

class RuntimeHostRPCClient implements HostRPCClient, ReverseRPC {
  private nextId = 0;
  private pending = new Map<number, PendingRequest>();
  private notificationHandlers = new Set<(method: string, params: unknown) => void>();
  private readonly controller = new AbortController();

  constructor(private readonly transport: ExtensionRuntimeTransport, private readonly fail: (error: Error) => void) {}

  run(request: ActiveRequest | undefined, fn: () => Promise<unknown>): Promise<unknown> {
    if (!request) return runWithHostRPCClient(this, fn);
    return runWithHostRPCClient({
      request: (method, params) => this.requestFor(request, method, params),
      requestPersistent: async (method, params) => {
        if (request.active) {
          return await this.requestFor(request, method, params);
        }
        return await this.request(method, params);
      },
      persistent: this,
    }, fn);
  }

  request(method: string, params?: unknown): Promise<unknown> {
    return this.requestFor(undefined, method, params);
  }

  notify(method: string, params?: unknown): Promise<void> {
    this.controller.signal.throwIfAborted();
    return this.transport.send({ jsonrpc: "2.0", method, params }).catch((error) => {
      this.fail(asError(error));
      throw error;
    });
  }

  onNotification(handler: (method: string, params: unknown) => void): () => void {
    this.notificationHandlers.add(handler);
    return () => this.notificationHandlers.delete(handler);
  }

  handleNotification(method: string, params: unknown): void {
    for (const handler of this.notificationHandlers) {
      handler(method, params);
    }
  }

  requestFor(request: ActiveRequest | undefined, method: string, params?: unknown): Promise<unknown> {
    this.controller.signal.throwIfAborted();
    if (request && !request.active) {
      throw new Error("Extension request is no longer active");
    }
    const id = ++this.nextId;
    return new Promise((resolve, reject) => {
      this.pending.set(id, { resolve, reject, request });
      void Promise.resolve().then(async () => {
        if (!this.pending.has(id)) return;
        const local = this.transport.request?.(method, params, request?.controller.signal ?? this.controller.signal);
        if (local !== undefined) {
          this.handleResponse({ jsonrpc: "2.0", id, result: await local });
        } else {
          try {
            await this.transport.send({ jsonrpc: "2.0", id, parentId: request?.id, method, params });
          } catch (error) {
            this.fail(asError(error));
          }
        }
      }).catch((error) => {
        this.pending.get(id)?.reject(asError(error));
        this.pending.delete(id);
      });
    });
  }

  close(error: Error): void {
    this.controller.abort(error);
    for (const pending of this.pending.values()) pending.reject(error);
    this.pending.clear();
    this.notificationHandlers.clear();
  }

  finishRequest(request: ActiveRequest, error = new Error("Extension request completed")): void {
    for (const [reverseId, pending] of this.pending) {
      if (pending.request === request) {
        this.pending.delete(reverseId);
        pending.reject(error);
      }
    }
  }

  handleResponse(response: JsonRpcResponse): boolean {
    if (typeof response.id !== "number") {
      return false;
    }
    const pending = this.pending.get(response.id);
    if (!pending) {
      return false;
    }
    this.pending.delete(response.id);
    if (response.error) {
      pending.reject(new HostRPCError(response.error));
    } else {
      pending.resolve(response.result);
    }
    return true;
  }
}

class StdioExtensionHost extends ExtensionHost {
  readonly workspaceRPC = this.rpc.dispatch;
}

export async function runExtension(entrypoint: ExtensionEntrypoint | { default: ExtensionEntrypoint }): Promise<void> {
  const resolvedEntrypoint = typeof entrypoint === "function" ? entrypoint : entrypoint.default;
  const host = new StdioExtensionHost();
  await resolvedEntrypoint(host);
  runStdioServer(host);
}

export class ExtensionRuntime extends ExtensionRuntimeCore {
  constructor(host: ExtensionHost, transport: ExtensionRuntimeTransport) {
    super(
      host,
      transport,
      new RuntimeHostRPCClient(transport, (error) => { void this.close(error); }),
      host instanceof StdioExtensionHost ? host.workspaceRPC : undefined,
    );
  }
}

function runStdioServer(host: ExtensionHost): void {
  let buffer: Buffer<ArrayBufferLike> = Buffer.alloc(0);
  const runtime = new ExtensionRuntime(host, { send: writeMessageAsync });
  const shutdownAfterHostDisconnect = (): void => {
    void runtime.close().finally(() => nodeProcess.exit(0));
  };

  nodeProcess.stdin.on("data", (chunk: Buffer) => {
    buffer = Buffer.concat([buffer, chunk]);
    while (true) {
      const frame = tryReadFrame(buffer);
      if (!frame) {
        break;
      }
      buffer = frame.remaining;
      let message: ExtensionRPCMessage;
      try {
        message = JSON.parse(frame.payload.toString("utf8")) as ExtensionRPCMessage;
      } catch (error) {
        void writeMessageAsync({ jsonrpc: "2.0", id: null, error: { code: -32700, message: errorMessage(error) } });
        continue;
      }
      runtime.receive(message);
    }
  });
  nodeProcess.stdin.once("end", shutdownAfterHostDisconnect);
  nodeProcess.stdin.once("close", shutdownAfterHostDisconnect);
  nodeProcess.stdin.once("error", shutdownAfterHostDisconnect);
  nodeProcess.stdin.resume();
}

function tryReadFrame(buffer: Buffer): { payload: Buffer; remaining: Buffer } | undefined {
  const headerEnd = buffer.indexOf("\r\n\r\n");
  const fallbackHeaderEnd = headerEnd === -1 ? buffer.indexOf("\n\n") : -1;
  const separatorIndex = headerEnd === -1 ? fallbackHeaderEnd : headerEnd;
  if (separatorIndex === -1) {
    return undefined;
  }

  const separatorLength = headerEnd === -1 ? 2 : 4;
  const header = buffer.subarray(0, separatorIndex).toString("ascii");
  const contentLength = parseContentLength(header);
  const payloadStart = separatorIndex + separatorLength;
  const payloadEnd = payloadStart + contentLength;
  if (buffer.length < payloadEnd) {
    return undefined;
  }
  return {
    payload: buffer.subarray(payloadStart, payloadEnd),
    remaining: buffer.subarray(payloadEnd),
  };
}

function parseContentLength(header: string): number {
  for (const line of header.split(/\r?\n/)) {
    const [key, value] = line.split(":", 2);
    if (key?.trim().toLowerCase() === "content-length") {
      const parsed = Number.parseInt(value?.trim() ?? "", 10);
      if (Number.isFinite(parsed) && parsed >= 0) {
        return parsed;
      }
    }
  }
  throw new Error("Missing Content-Length header");
}

function writeMessageAsync(message: ExtensionRPCMessage): Promise<void> {
  const payload = JSON.stringify(message);
  const frame = `Content-Length: ${Buffer.byteLength(payload, "utf8")}\r\n\r\n${payload}`;
  return new Promise((resolve, reject) => {
    nodeProcess.stdout.write(frame, (error) => {
      if (error) {
        reject(error);
      } else {
        resolve();
      }
    });
  });
}
