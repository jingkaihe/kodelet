import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { mkdir, mkdtemp, rm } from "node:fs/promises";
import { isBuiltin } from "node:module";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createInterface } from "node:readline";
import { text } from "node:stream/consumers";
import test, { after, before } from "node:test";
import { fileURLToPath } from "node:url";
import { build } from "esbuild";

import { defineService, z } from "./service.js";

// Exercise the same single-file deployment as an uploaded server.mjs, without
// depending on a previous SDK build or installing anything in the service dir.
const server = `
import { defineService, runService, sqlite, conflict, forbidden, z } from "kodelet/service";
const db = process.argv.includes("--store") ? await sqlite() : undefined;
const service = defineService();
let busy = false;
service.method("hello", z.object({ name: z.string().transform(async s => s.trim()) }), async ({ name }, ctx) => {
  if (busy) throw new Error("overlapping requests");
  busy = true;
  console.log("handling hello");
  await new Promise(resolve => setTimeout(resolve, 10));
  busy = false;
  const { userId, roles, projectId, plugin, dataDir, signal } = ctx;
  return { name, userId, roles, projectId, plugin, dataDir, aborted: signal.aborted };
});
service.method("echo", z.unknown(), input => input);
service.method("size", z.string(), s => Buffer.byteLength(s));
service.method("generate", z.number(), n => "é".repeat(Math.floor(n / 2)) + "x".repeat(n % 2));
service.method("conflict", z.string(), message => { throw conflict(message); });
service.method("fail", z.string(), kind => {
  if (kind === "forbidden") throw forbidden();
  if (kind === "bigint") return 1n;
  if (kind === "void") return;
  throw Object.assign(new Error("private details"), { code: -32009 });
});
service.method("bump", z.object({ project: z.boolean(), expected: z.number() }), (input, ctx) => {
  const storage = db.scope(ctx);
  const store = input.project ? storage.project : storage.user;
  const count = store.get("count", z.number()) ?? 0;
  if (input.expected !== count) throw conflict("Stale count");
  store.set("count", count + 1);
  return store.get("count");
});
service.method("forget", z.object({}), (_, ctx) => db.scope(ctx).user.delete("count"));
service.method("forged", z.object({}), (_, ctx) => db.scope({ ...ctx, userId: "other" }).user.get("count"));
service.method("wrongSchema", z.object({}), (_, ctx) => db.scope(ctx).user.get("count", z.string()));
try { await runService(service); } finally { db?.close(); }
`;

let directory: string;
let dataDir: string;
const context = { userId: "alice", roles: ["admin"], plugin: "demo", projectId: "one" };
const limit = 1 << 20;

before(async () => {
  directory = await mkdtemp(join(tmpdir(), "kodelet-service-test-"));
  dataDir = join(directory, "data");
  await mkdir(dataDir);
  const bundle = await build({
    stdin: { contents: server, loader: "ts", resolveDir: directory },
    alias: { "kodelet/service": fileURLToPath(new URL("./service.ts", import.meta.url)) },
    bundle: true,
    platform: "node",
    format: "esm",
    target: "node20",
    outfile: join(directory, "server.mjs"),
    metafile: true,
  });
  const imports = Object.values(bundle.metafile.outputs)[0].imports;
  assert.ok(imports.every(({ path }) => path.startsWith("node:")));
  assert.ok(imports.some(({ path, kind }) => path === "node:sqlite" && kind === "dynamic-import"));
});

after(async () => {
  if (directory) await rm(directory, { recursive: true, force: true });
});

function call(id: string, method: string, input?: unknown, caller: unknown = context) {
  return JSON.stringify({ jsonrpc: "2.0", id, method, params: { input, context: caller } }) + "\n";
}

function start(args: string[] = [], env: NodeJS.ProcessEnv = {}) {
  const child = spawn(process.execPath, ["server.mjs", ...args], {
    cwd: directory,
    env: { ...process.env, KODELET_PLUGIN_NAME: "demo", KODELET_PLUGIN_DATA_DIR: dataDir, ...env },
    timeout: 10_000,
  });
  const done = Promise.all([once(child, "close"), text(child.stderr)]);
  return { child, done };
}

async function exchange(input: string | Buffer, args?: string[]) {
  const { child, done } = start(args);
  const stdout = text(child.stdout);
  child.stdin.end(input);
  const [[code], stderr] = await done;
  assert.equal(code, 0, stderr);
  const lines = (await stdout).split("\n");
  assert.equal(lines.pop(), "", "every response ends with LF");
  return lines.map((line) => {
    assert.ok(Buffer.byteLength(line) <= limit);
    const reply = JSON.parse(line);
    assert.equal(reply.jsonrpc, "2.0");
    assert.notEqual("result" in reply, "error" in reply);
    return reply;
  });
}

test("method registration infers transformed Zod outputs and rejects unusable names and duplicates", () => {
  const service = defineService();
  service.method("valid", z.string().transform(Number), (number, ctx) => number.toFixed() + ctx.userId);
  for (const name of ["valid", "", "rpc.internal", "a b", "a".repeat(129)]) {
    assert.throws(() => service.method(name, z.unknown(), () => null));
  }
});

test("bundled service serves a live pipe, serializes calls and keeps console output off stdout", async () => {
  const { child, done } = start();
  const lines = createInterface({ input: child.stdout })[Symbol.asyncIterator]();
  const first = call("a", "hello", { name: " Alex ", userId: "forged" }, { ...context, dataDir: "/forged" });
  const second = Buffer.from(call("b", "hello", { name: "⚡" }));
  const split = second.indexOf("⚡") + 1;
  child.stdin.write(Buffer.concat([Buffer.from(first), second.subarray(0, split)]));
  const result = { ...context, name: "Alex", dataDir, aborted: false };
  assert.deepEqual(JSON.parse((await lines.next()).value!), { jsonrpc: "2.0", id: "a", result });
  child.stdin.end(Buffer.concat([second.subarray(split), Buffer.from(call("c", "hello", { name: "C" }))]));
  for (const [id, name] of [["b", "⚡"], ["c", "C"]]) {
    assert.deepEqual(JSON.parse((await lines.next()).value!), { jsonrpc: "2.0", id, result: { ...result, name } });
  }
  assert.ok((await lines.next()).done);
  const [[code], stderr] = await done;
  assert.equal(code, 0, stderr);
  assert.match(stderr, /handling hello/);
});

test("framing rejects invalid UTF-8, malformed or incomplete messages and recovers at LF", async () => {
  const replies = await exchange(Buffer.concat([
    Buffer.from('"'), Buffer.from([0xff]), Buffer.from('"\nnot JSON\n{}\n'),
    Buffer.from(call("1", "echo").replace("\n", "\r\n") + call("2", "echo", null) + call("3", "echo").trimEnd()),
  ]));
  assert.deepEqual(replies.map(r => [r.id, r.error?.code ?? r.result]), [
    [null, -32700], [null, -32700], [null, -32600], ["1", {}], ["2", null],
  ]);
});

test("both 1 MiB limits include the envelope and count UTF-8 bytes rather than characters", async () => {
  const room = limit - Buffer.byteLength(call("1", "size", "")) + 1;
  const input = "é".repeat(Math.floor(room / 2)) + "x".repeat(room % 2);
  const outputSize = limit - Buffer.byteLength(JSON.stringify({ jsonrpc: "2.0", id: "3", result: "" }));
  const replies = await exchange(call("1", "size", input) + call("2", "size", input + "!") +
    call("3", "generate", outputSize) + call("4", "generate", outputSize + 1) + call("5", "echo", false));
  assert.equal(replies[0].result, room);
  assert.equal(replies[1].error.code, -32600);
  assert.equal(Buffer.byteLength(replies[2].result), outputSize);
  assert.equal(replies[3].error.code, -32603);
  assert.equal(replies[4].result, false);
});

test("only explicit bounded public errors cross the wire, not validation details or arbitrary throws", async () => {
  const replies = await exchange(call("1", "missing") + call("2", "hello", { name: ["sensitive"] }) +
    call("3", "fail", "unexpected") + call("4", "fail", "bigint") + call("5", "fail", "forbidden") +
    call("6", "conflict", "Try again") + call("7", "conflict", "é".repeat(300)) + call("8", "fail", "void"));
  assert.deepEqual(replies.map(r => r.id), ["1", "2", "3", "4", "5", "6", "7", "8"]);
  assert.deepEqual(replies.map(r => r.error?.code), [-32601, -32602, -32603, -32603, -32003, -32009, -32009, undefined]);
  assert.equal(replies[5].error.message, "Try again");
  assert.ok(Buffer.byteLength(replies[6].error.message) <= 512);
  assert.equal(replies[7].result, null);
  assert.doesNotMatch(JSON.stringify(replies), /sensitive|private details|stack/);
});

test("service requires the daemon's plugin and directory and rejects invalid identities", async () => {
  for (const env of [{ KODELET_PLUGIN_NAME: "" }, { KODELET_PLUGIN_DATA_DIR: "relative" }]) {
    const { child, done } = start([], env);
    const stdout = text(child.stdout);
    child.stdin.end();
    const [[code], stderr] = await done;
    assert.notEqual(code, 0);
    assert.match(stderr, /KODELET_PLUGIN_/);
    assert.equal(await stdout, "");
  }
  const bad = [{ userId: " " }, { projectId: "" }, { plugin: "other" }, { roles: null }, { userId: "a\0b" }];
  const replies = await exchange(bad.map(c => call("1", "echo", {}, { ...context, ...c })).join(""));
  assert.deepEqual(replies.map(r => r.error.code), bad.map(() => -32003));
});

test("optional SQLite scopes isolate users and projects and persist across processes", {
  skip: !isBuiltin("node:sqlite"),
}, async () => {
  const bump = (project: boolean, expected = 0, caller: unknown = context) =>
    call("1", "bump", { project, expected }, caller);
  const otherUser = { ...context, userId: "bob" };
  const otherProject = { ...context, projectId: "two" };
  const noProject = { ...context, projectId: undefined };
  const store = async (input: string) => (await exchange(input, ["--store"])).map(r => r.error?.code ?? r.result);
  assert.deepEqual(await store(bump(false) + bump(false) + bump(true) + bump(true, 0, otherUser) +
    bump(true, 0, otherProject) + bump(false, 0, otherUser) + bump(false, 1, otherProject)), [1, -32009, 1, 1, 1, 1, 2]);
  assert.deepEqual(await store(bump(true, 1) + bump(true, 2, noProject) + call("2", "forged") +
    call("3", "wrongSchema") + bump(false, 2, noProject) + call("4", "forget") + call("5", "forget") +
    bump(false) + bump(true, 2)), [2, -32003, -32003, -32603, 3, true, false, 1, 3]);
});
