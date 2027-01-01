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

function runnerExchange(outer: string, incoming: ReturnType<typeof frames>) {
  const signal = AbortSignal.timeout(30_000);
  let sequence = 0;
  let closed = false;
  let pending: Promise<void> | undefined;

  async function send(method: string, input: unknown): Promise<unknown> {
    if (closed) throw new RunnerError("stale_target", "Service request has ended");
    if (signal.aborted) throw new RunnerError("timeout");
    if (sequence >= 32) throw new RunnerError("too_large", "Runner call limit reached");
    const id = `${outer}:${sequence + 1}`;
    const json = runnerRequest(id, method, input);
    sequence++;
    let reply;
    try {
      await write(json);
      const { value } = await incoming.next();
      if (value) reply = runnerReply.parse(JSON.parse(decoder.decode(value)));
    } catch {
      // Never expose transport or parsing details to the handler.
    }
    if (!reply || reply.id !== id) {
      closed = true;
      throw new RunnerError("failed", "Invalid runner reply");
    }
    if (signal.aborted) throw new RunnerError("timeout");
    if ("error" in reply) throw new RunnerError(reply.error.message);
    return reply.result;
  }

  function clear() { pending = undefined; }

  function call(method: string, input: unknown): Promise<unknown> {
    if (pending) return Promise.reject(new RunnerError("busy", "Await the previous runner call"));
    // Reserve the reader before any user-supplied toJSON can re-enter call.
    const result = Promise.resolve().then(() => send(method, input));
    pending = result.then(clear, clear);
    return result;
  }

  async function close() {
    closed = true;
    // Even if the handler didn't await its call, consume its reply before
    // handing the reader back to the outer request loop.
    await pending;
  }

  return { signal, runner: Object.freeze({ call }), close };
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
