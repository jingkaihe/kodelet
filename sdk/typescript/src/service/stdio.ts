import { Console } from "node:console";
import { once } from "node:events";
import { z } from "zod";

import { validRPCMethodName } from "../plugin-names.js";
import { ServiceError } from "./context.js";

const maxBytes = 1 << 20;
const decoder = new TextDecoder("utf-8", { fatal: true });
const envelope = { jsonrpc: z.literal("2.0"), id: z.string() };
const request = z.object({
  ...envelope,
  method: z.string(),
  params: z.unknown().optional(),
});
const runnerReply = z.union([
  z.strictObject({ ...envelope, result: z.unknown() }),
  z.strictObject({
    ...envelope,
    error: z.object({
      code: z.literal(-32000),
      message: z.enum([
        "invalid_input", "forbidden", "stale_target", "unavailable", "incompatible",
        "busy", "too_large", "timeout", "cancelled", "failed",
      ]),
    }),
  }),
]);
type Dispatch = (method: string, params: unknown, exchange: ReturnType<typeof runnerExchange>) => Promise<unknown>;

// Read raw bytes so UTF-8 may span chunks. Discard an oversized frame through
// the next LF without accumulating its tail or dispatching part of it.
async function* frames(source: AsyncIterable<Buffer>): AsyncGenerator<Buffer | null, void> {
  const buffer = Buffer.allocUnsafe(maxBytes);
  let size = 0;
  for await (const chunk of source) {
    let start = 0;
    while (start < chunk.length) {
      const lf = chunk.indexOf(10, start);
      const end = lf === -1 ? chunk.length : lf;
      if (size + end - start <= maxBytes) chunk.copy(buffer, size, start, end);
      size += end - start;
      if (lf === -1) break;
      yield size > maxBytes ? null : buffer.subarray(0, size);
      size = 0;
      start = lf + 1;
    }
  }
  // EOF is not a delimiter. Never execute an unterminated request.
}

async function write(json: string): Promise<void> {
  if (!process.stdout.write(json + "\n")) await once(process.stdout, "drain");
}

class RunnerError extends Error {
  constructor(readonly code: string, message = code) {
    super(message);
  }
}

function runnerRequest(id: string, method: string, input: unknown): string {
  if (!validRPCMethodName(method)) throw new RunnerError("invalid_input");
  let body;
  try {
    body = JSON.stringify(input);
  } catch {
    throw new RunnerError("invalid_input");
  }
  if (body === undefined) throw new RunnerError("invalid_input");
  const params = `{"method":${JSON.stringify(method)},"input":${body}}`;
  const json = `{"jsonrpc":"2.0","id":${JSON.stringify(id)},"method":"rpc.runner.call","params":${params}}`;
  if (Buffer.byteLength(json) > maxBytes) throw new RunnerError("too_large");
  return json;
}

interface RunnerCall {
  method: string;
  input: unknown;
  resolve(value: unknown): void;
  reject(error: unknown): void;
}

function runnerExchange(outer: string, incoming: ReturnType<typeof frames>) {
  const signal = AbortSignal.timeout(30_000);
  const queued: RunnerCall[] = [];
  const pending = new Map<string, RunnerCall>();
  let limit = 1;
  let sequence = 0;
  let closed = false;
  let reader: Promise<void> | undefined;

  // Only one consumer may advance the shared frame buffer. A fast reply frees
  // its slot immediately, even when the oldest call is still running.
  async function readReplies() {
    try {
      while (pending.size) {
        const { value } = await incoming.next();
        if (!value) throw new Error();
        const reply = runnerReply.parse(JSON.parse(decoder.decode(value)));
        const call = pending.get(reply.id);
        if (!call) throw new Error();
        pending.delete(reply.id);
        if (signal.aborted) call.reject(new RunnerError("timeout"));
        else if ("error" in reply) call.reject(new RunnerError(reply.error.message));
        else call.resolve(reply.result);
        flush();
      }
    } catch {
      closed = true;
      for (const call of [...pending.values(), ...queued]) {
        call.reject(new RunnerError("failed", "Invalid runner reply"));
      }
      pending.clear();
      queued.length = 0;
    } finally {
      reader = undefined;
    }
  }

  function flush() {
    while (!closed && queued.length && pending.size < limit) {
      const call = queued.shift()!;
      const id = `${outer}:${sequence + 1}`;
      try {
        if (signal.aborted) throw new RunnerError("timeout");
        const json = runnerRequest(id, call.method, call.input);
        // Buffer at most one window of frames. Don't wait for drain before
        // reading: the daemon may itself be blocked writing a large reply.
        process.stdout.write(json + "\n");
        sequence++;
        pending.set(id, call);
      } catch (error) {
        call.reject(error);
      }
    }
    if (pending.size && !reader) reader = readReplies();
  }

  function call(method: string, input: unknown): Promise<unknown> {
    if (closed) return Promise.reject(new RunnerError("stale_target"));
    return new Promise((resolve, reject) => {
      queued.push({ method, input, resolve, reject });
      // Don't re-enter serialization from a user-provided toJSON.
      if (queued.length === 1) queueMicrotask(flush);
    });
  }

  async function close() {
    closed = true;
    for (const call of queued) call.reject(new RunnerError("stale_target"));
    queued.length = 0;
    // Never send queued work after handler exit. Drain already sent calls
    // before returning the input stream to the outer request loop.
    await reader;
  }

  function runner(concurrency: number) {
    limit = concurrency;
    return Object.freeze({ call });
  }
  return { signal, runner, close };
}

function failure(id: string | null, code: number, message: string): string {
  const error = { code, message };
  const json = JSON.stringify({ jsonrpc: "2.0", id, error });
  // Even the request ID alone may leave too little space for an error.
  return Buffer.byteLength(json) <= maxBytes ? json : JSON.stringify({ jsonrpc: "2.0", id: null, error });
}

async function respond(frame: Buffer | null, dispatch: Dispatch, incoming: ReturnType<typeof frames>): Promise<string> {
  if (!frame) return failure(null, -32600, "Request too large");
  let value: unknown;
  try {
    value = JSON.parse(decoder.decode(frame));
  } catch {
    return failure(null, -32700, "Parse error");
  }
  const parsed = request.safeParse(value);
  if (!parsed.success) return failure(null, -32600, "Invalid request");
  const { id, method, params } = parsed.data;
  try {
    const result = await dispatch(method, params, runnerExchange(id, incoming));
    const body = JSON.stringify(result ?? null);
    if (body !== undefined) {
      const json = `{"jsonrpc":"2.0","id":${JSON.stringify(id)},"result":${body}}`;
      if (Buffer.byteLength(json) <= maxBytes) return json;
    }
  } catch (error) {
    if (error instanceof ServiceError) return failure(id, error.code, error.message);
  }
  return failure(id, -32603, "Internal error");
}

export async function serve(dispatch: Dispatch): Promise<void> {
  const previous = globalThis.console;
  globalThis.console = new Console(process.stderr);
  try {
    const incoming = frames(process.stdin);
    for await (const frame of incoming) {
      await write(await respond(frame, dispatch, incoming));
    }
  } finally {
    globalThis.console = previous;
  }
}
