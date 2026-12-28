import { Console } from "node:console";
import { pipeline } from "node:stream/promises";
import { z } from "zod";

import { ServiceError } from "./context.js";

const maxBytes = 1 << 20;
const decoder = new TextDecoder("utf-8", { fatal: true });
const request = z.object({
  jsonrpc: z.literal("2.0"),
  id: z.string(),
  method: z.string(),
  params: z.unknown().optional(),
});
type Dispatch = (method: string, params: unknown) => Promise<unknown>;

// Read raw bytes so UTF-8 may span chunks. Discard an oversized frame through
// the next LF without accumulating its tail or dispatching part of it.
async function* frames(source: AsyncIterable<Buffer>): AsyncGenerator<Buffer | null> {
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

function failure(id: string | null, code: number, message: string): string {
  const error = { code, message };
  const json = JSON.stringify({ jsonrpc: "2.0", id, error });
  // Even the request ID alone may leave too little space for an error.
  return Buffer.byteLength(json) <= maxBytes ? json : JSON.stringify({ jsonrpc: "2.0", id: null, error });
}

async function respond(frame: Buffer | null, dispatch: Dispatch): Promise<string> {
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
    const result = await dispatch(method, params);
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
    await pipeline(process.stdin, async function* (source) {
      for await (const frame of frames(source)) {
        yield (await respond(frame, dispatch)) + "\n";
      }
    }, process.stdout, { end: false });
  } finally {
    globalThis.console = previous;
  }
}
