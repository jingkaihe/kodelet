import assert from "node:assert/strict";
import { EventEmitter, once } from "node:events";
import test, { type TestContext } from "node:test";
import { setImmediate as tick } from "node:timers/promises";

import {
  createExtensionHost,
  defineExtension,
  ExtensionRuntime,
  z,
  type EventContext,
  type ExtensionEntrypoint,
  type ExtensionRPCMessage,
  type ExtensionRuntimeTransport,
  type InitializeResult,
  type ToolContext,
} from "./portable.js";

const init = {
  protocolVersion: "2026-05-30",
  extension: {
    id: "session:inline-1", runnerId: "runner", cwd: "/remote/work", config: { settings: { enabled: true } },
  },
  capabilities: { browser: { version: 1 }, toolUpdates: true, conversations: { fork: true }, ui: { notify: true } },
};

async function attach(t: TestContext, entrypoint: ExtensionEntrypoint) {
  const host = await createExtensionHost(entrypoint);
  const replies = new EventEmitter();
  const send = t.mock.fn<ExtensionRuntimeTransport["send"]>(async message => { replies.emit("reply", message); });
  const runtime = new ExtensionRuntime(host, { send });
  t.after(() => runtime.close());

  let nextId = 0;
  async function request(method: string, params: unknown) {
    const id = ++nextId;
    const response = once(replies, "reply");
    runtime.receive({ jsonrpc: "2.0", id, method, params });
    const [message] = await response as [ExtensionRPCMessage];
    assert.ok(!("method" in message), "portable callbacks must not initiate RPC");
    assert.equal(message.id, id);
    return message;
  }
  async function call(method: string, params: unknown) {
    const response = await request(method, params);
    assert.equal(response.error, undefined);
    return response.result;
  }
  return { runtime, send, request, call };
}

function checkContext(ctx: EventContext | ToolContext) {
  assert.equal(ctx.conversationId, "conv");
  assert.equal(ctx.conversationID, "conv");
  assert.equal(ctx.runnerId, "runner");
  assert.equal(ctx.signal.aborted, false);
  assert.deepEqual(ctx.config, init.extension.config);
  assert.ok(Object.isFrozen(ctx.config.settings));
  // @ts-expect-error The portable context does not have the Node SDK's filesystem.
  assert.equal(ctx.fs, undefined);
  for (const key of ["process", "env", "storage", "path", "browser", "ui", "uiScopeId", "acquireBackgroundTask",
    "forkConversation", "update", "request", "persistent"]) {
    assert.ok(!(key in ctx), key);
  }
}

test("portable callbacks cannot register or invoke workspace RPCs", async t => {
  const { call, request } = await attach(t, defineExtension(ext => {
    // @ts-expect-error Only installed Node extensions can register runner RPCs.
    assert.equal(ext.registerRPC, undefined);
  }));
  const result = await call("extension.initialize", { ...init, capabilities: { workspaceRpc: { version: 1 } } });
  assert.equal((result as InitializeResult).rpcMethods, undefined);
  assert.equal((await request("extension.rpc.execute", {})).error?.code, -32601);
});

test("portable runtime dispatches live hooks with ordered mutations and data-only contexts", async (t) => {
  const events: string[] = [];
  const { call } = await attach(t, defineExtension((ext) => {
    ext.on("agent.init", (event, ctx) => {
      checkContext(ctx);
      assert.equal(ctx.cwd, "/remote/work");
      events.push(event.event);
      return { systemPrompt: { append: "Use echo" }, tools: { enable: ["echo"] } };
    });
    ext.on("tool.call", (event) => {
      events.push(event.event);
      assert.deepEqual(event.tool.input, { text: "edited" });
    });
    ext.on("tool.call", { priority: 10 }, () => ({ input: { text: "edited" } }));
    ext.on("tool.result", (event) => {
      events.push(event.event);
      assert.equal(event.tool.name, "echo");
      return { output: { content: "safe", data: { old: true } } };
    });
    ext.on("turn.end", (event) => {
      events.push(event.event);
      return { followUps: [{ text: event.response }] };
    });
    ext.on("agent.finished", (event) => { events.push(event.event + ":" + event.status); });
  }));
  const manifest = await call("extension.initialize", init) as InitializeResult;
  assert.deepEqual(manifest.subscriptions.map((s) => s.event), ["agent.init", "tool.call", "tool.result", "turn.end", "agent.finished"]);
  const context = { conversationId: "conv", uiScopeId: "internal", fs: true, request: true };
  const event = (event: string, payload: unknown) => call("extension.event.handle", { id: event, event, payload, context });
  assert.deepEqual(await event("agent.init", {}), {
    systemPrompt: { append: "Use echo" }, tools: { disable: [], enable: ["echo"] },
  });
  const tool = { name: "echo", input: { text: "original" } };
  assert.deepEqual(await event("tool.call", { tool }), { input: { text: "edited" } });
  assert.deepEqual(await event("tool.result", { tool: { ...tool, output: {} } }), { output: { content: "safe" } });
  assert.deepEqual(await event("turn.end", { response: "more" }), { followUps: [{ text: "more" }] });
  assert.deepEqual(await event("agent.finished", { status: "succeeded" }), {});
  assert.deepEqual(events, ["agent.init", "tool.call", "tool.result", "turn.end", "agent.finished:succeeded"]);
});

test("portable tools use Zod schemas, runner metadata, and no reverse RPC even with advertised capabilities", async (t) => {
  let signal: AbortSignal | undefined;
  const { call, request } = await attach(t, defineExtension(async (ext) => {
    await Promise.resolve();
    ext.onInitialize(() => {
      ext.registerTool({
        name: "echo", description: "Echo a word", inputSchema: z.object({ text: z.string().trim() }),
        execute({ text }, ctx) {
          checkContext(ctx);
          // @ts-expect-error A portable tool has no runner browser lease or live RPC client.
          assert.equal(ctx.browser, undefined);
          assert.equal(ctx.cwd, "workspace/subdir");
          signal = ctx.signal;
          return text.toUpperCase();
        },
      });
      ext.registerToolCard({ tool: "echo", html: "<p>echo</p>" });
    });
  }));
  const manifest = await call("extension.initialize", init) as InitializeResult;
  assert.deepEqual(manifest.tools[0].inputSchema.required, ["text"]);
  assert.equal(manifest.toolCards?.[0].tool, "echo");
  const context = { conversationId: "conv", runnerId: "ignore", cwd: "workspace/subdir", browser: true, signal: {} };
  const execute = (text: unknown) => request("extension.tool.execute", { name: "echo", input: { text }, context });
  assert.equal((await execute(42)).error?.code, -32000);
  assert.deepEqual((await execute(" hello ")).result, { content: "HELLO" });
  assert.ok(signal?.aborted);
  assert.equal((await request("kodelet.browser.acquire", {})).error?.code, -32601);
});

test("ID reuse, cancellation and disconnect abort callbacks without late replies and end a session once", async (t) => {
  const signals: AbortSignal[] = [];
  let ended = 0;
  const { runtime, send } = await attach(t, (ext) => {
    ext.on("turn.end", async (_, ctx) => {
      signals.push(ctx.signal);
      await once(ctx.signal, "abort");
      return { followUpMessages: ["too late"] };
    });
    ext.on("session.end", () => { ended++; });
  });
  const start = (id: string) => runtime.receive({
    jsonrpc: "2.0", id, method: "extension.event.handle", params: { id, event: "turn.end", payload: { response: "" } },
  });
  start("a");
  start("b");
  runtime.receive({ jsonrpc: "2.0", method: "$/cancelRequest", params: { id: "a" } });
  assert.deepEqual(signals.map((signal) => signal.aborted), [true, false]);
  start("b");
  await tick();
  assert.deepEqual(signals.map((signal) => signal.aborted), [true, true, false]);
  assert.equal(send.mock.callCount(), 0);
  await Promise.all([runtime.close(), runtime.close()]);
  assert.ok(signals[2].aborted);
  assert.equal(ended, 1);
  assert.equal(send.mock.callCount(), 0);
  assert.throws(() => start("c"), /closed/);
});
