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
service.method("list", z.unknown(), (input, { runner }) => runner.call("files.list", input));
service.method("run", z.array(z.unknown()), async (inputs, { runner }) => {
  if (runner === undefined) return "unbound";
  console.log("calling runner");
  const results = [];
  for (const input of inputs) {
    results.push(await runner.call("files.list", input).catch(e => e.code));
  }
  return results;
});
service.method("overlap", z.array(z.unknown()), (inputs, { runner }) =>
  Promise.all(inputs.map(input => runner.call("files.list", input).catch(e => e.code))));
service.method("early", z.unknown(), (_, { runner }) => {
  for (const input of [1, 2, 3]) runner.call("files.list", input).catch(() => {});
  return true;
});
service.method("bytes", z.number(), async (n, { runner }) => {
  const input = "é".repeat(Math.floor(n / 2)) + "x".repeat(n % 2);
  const invalid = await runner.call("files.list", 1n).catch(e => e.code);
  const large = await runner.call("files.list", input + "!").catch(e => e.code);
  return [invalid, large, Buffer.byteLength(await runner.call("files.list", input))];
});
let saved, background;
service.method("save", z.boolean(), async (fail, { runner }) => {
  saved = runner.call;
  const first = fail ? Promise.resolve() : runner.call("files.list", "started");
  background = first.then(() => runner.call("files.list", "late")).catch(e => e.code);
  if (fail) throw forbidden();
  return "saved";
});
service.method("reuse", z.unknown(), async (_, { runner }) => [
  await background,
  await saved("files.list", "old").catch(e => e.code),
  await runner?.call("files.list", "new"),
]);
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
const bound = { ...context, runner: true };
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

function runnerRequest(id: string, input: unknown) {
  return { jsonrpc: "2.0", id, method: "rpc.runner.call", params: { method: "files.list", input } };
}

function result(id: string, result: unknown) {
  return JSON.stringify({ jsonrpc: "2.0", id, result }) + "\n";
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
    if ("method" in reply) {
      assert.equal(reply.method, "rpc.runner.call");
      assert.ok(!("result" in reply || "error" in reply));
    } else {
      assert.notEqual("result" in reply, "error" in reply);
    }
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

test("only a literal runner grant enables live, correlated calls and handled runner errors", async (t) => {
  const { child, done } = start();
  t.after(() => { child.kill(); });
  const lines = createInterface({ input: child.stdout })[Symbol.asyncIterator]();
  const read = async () => JSON.parse((await lines.next()).value!);
  for (const runner of [undefined, false, "true"]) {
    child.stdin.write(call("a", "run", [{ runner: true }], { ...context, runner }));
    assert.deepEqual(await read(), { jsonrpc: "2.0", id: "a", result: "unbound" });
  }
  child.stdin.write(call("b", "run", [{ path: "." }, null, 3], bound));
  assert.deepEqual(await read(), runnerRequest("b:1", { path: "." }));
  child.stdin.write(result("b:1", ["file"]));
  assert.deepEqual(await read(), runnerRequest("b:2", null));
  child.stdin.write('{"jsonrpc":"2.0","id":"b:2","error":{"code":-32000,"message":"forbidden"}}\n');
  assert.deepEqual(await read(), runnerRequest("b:3", 3));
  child.stdin.end(result("b:3", null));
  assert.deepEqual(await read(), { jsonrpc: "2.0", id: "b", result: [["file"], "forbidden", null] });
  assert.ok((await lines.next()).done);
  const [[code], stderr] = await done;
  assert.equal(code, 0, stderr);
  assert.match(stderr, /calling runner/);
});

test("runner access ends at handler return or throw, even for unfinished calls and reused IDs", async () => {
  const replies = await exchange(call("a", "save", false, bound) + result("a:1", true) +
    call("a", "reuse", {}, bound) + result("a:1", false) +
    call("b", "save", true, bound) + call("c", "reuse"));
  assert.deepEqual(replies, [
    runnerRequest("a:1", "started"),
    { jsonrpc: "2.0", id: "a", result: "saved" },
    runnerRequest("a:1", "new"),
    { jsonrpc: "2.0", id: "a", result: ["stale_target", "stale_target", false] },
    { jsonrpc: "2.0", id: "b", error: { code: -32003, message: "Forbidden" } },
    { jsonrpc: "2.0", id: "c", result: ["stale_target", "stale_target", null] },
  ]);
});

test("Promise.all refills the advertised window and correlates out-of-order replies past 32 calls", async t => {
  const { child, done } = start();
  t.after(() => { child.kill(); });
  const lines = createInterface({ input: child.stdout })[Symbol.asyncIterator]();
  const read = async () => JSON.parse((await lines.next()).value!);
  const inputs = Array.from({ length: 40 }, (_, i) => i + 1);
  child.stdin.write(call("a", "overlap", inputs, { ...bound, runnerConcurrency: 2 }));
  assert.deepEqual(await read(), runnerRequest("a:1", 1));
  for (const i of inputs.slice(1)) {
    assert.deepEqual(await read(), runnerRequest(`a:${i}`, i));
    child.stdin.write(i === 3
      ? '{"jsonrpc":"2.0","id":"a:3","error":{"code":-32000,"message":"forbidden"}}\n'
      : result(`a:${i}`, i));
  }
  child.stdin.end(result("a:1", "last"));
  assert.deepEqual(await read(), {
    jsonrpc: "2.0", id: "a", result: ["last", 2, "forbidden", ...inputs.slice(3)],
  });
  assert.ok((await lines.next()).done);
  const [[code], stderr] = await done;
  assert.equal(code, 0, stderr);
});

test("handler exit drains active calls, drops queued work and never lends replies to the next request", async () => {
  const replies = await exchange(call("a", "early", {}, { ...bound, runnerConcurrency: 2 }) +
    result("a:2", 2) + result("a:1", 1) + call("b", "echo", "next"));
  assert.deepEqual(replies, [
    runnerRequest("a:1", 1), runnerRequest("a:2", 2),
    { jsonrpc: "2.0", id: "a", result: true },
    { jsonrpc: "2.0", id: "b", result: "next" },
  ]);
});

test("a duplicate reply fails all outstanding and queued calls", async () => {
  const replies = await exchange(call("a", "overlap", [1, 2, 3, 4], { ...bound, runnerConcurrency: 2 }) +
    result("a:2", "ok") + result("a:2", "duplicate"));
  assert.deepEqual(replies, [
    runnerRequest("a:1", 1), runnerRequest("a:2", 2), runnerRequest("a:3", 3),
    { jsonrpc: "2.0", id: "a", result: ["failed", "ok", "failed", "failed"] },
  ]);
});

test("runner frames count UTF-8 envelope bytes and local rejections do not skip IDs", async () => {
  const room = limit - Buffer.byteLength(JSON.stringify(runnerRequest("a:1", "")));
  const size = limit - Buffer.byteLength(result("a:1", "")) + 1;
  const replies = await exchange(call("a", "bytes", room, bound) + result("a:1", "x".repeat(size)) +
    call("b", "run", [0], bound) + result("b:1", "x".repeat(size + 1)) + call("c", "echo", true));
  assert.equal(Buffer.byteLength(JSON.stringify(replies[0])), limit);
  assert.equal(replies[0].id, "a:1");
  assert.deepEqual(replies.slice(1), [
    { jsonrpc: "2.0", id: "a", result: ["invalid_input", "too_large", size] },
    runnerRequest("b:1", 0),
    { jsonrpc: "2.0", id: "b", result: ["failed"] },
    { jsonrpc: "2.0", id: "c", result: true },
  ]);
});

test("malformed or mismatched runner replies close the exchange; uncaught errors stay private", async () => {
  const bad = [
    result("a:2", "wrong"),
    '{"jsonrpc":"1.0","id":"a:1","result":true}\n',
    '{"jsonrpc":"2.0","id":"a:1"}\n',
    '{"jsonrpc":"2.0","id":"a:1","result":null,"error":{"code":-32000,"message":"busy"}}\n',
    '{"jsonrpc":"2.0","id":"a:1","error":{"code":-32003,"message":"forbidden"}}\n',
    '{"jsonrpc":"2.0","id":"a:1","error":{"code":-32000,"message":"private_details"}}\n',
    "not JSON\n",
  ];
  const replies = await exchange(bad.map(frame => call("a", "run", [1, 2], bound) + frame).join("") +
    call("b", "list", {}, bound) + '{"jsonrpc":"2.0","id":"b:1","error":{"code":-32000,"message":"forbidden"}}\n' +
    call("c", "run", [0], bound) + result("c:1", true).trimEnd());
  assert.deepEqual(replies, [
    ...bad.flatMap(() => [runnerRequest("a:1", 1), { jsonrpc: "2.0", id: "a", result: ["failed", "stale_target"] }]),
    runnerRequest("b:1", {}),
    { jsonrpc: "2.0", id: "b", error: { code: -32603, message: "Internal error" } },
    runnerRequest("c:1", 0),
    { jsonrpc: "2.0", id: "c", result: ["failed"] },
  ]);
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
