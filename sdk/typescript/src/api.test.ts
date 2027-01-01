import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { EventEmitter, once } from "node:events";
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import os from "node:os";
import path from "node:path";
import test, { type TestContext } from "node:test";

import { createToolContext, runWithHostRPCClient } from "./context.js";
import { ExtensionRuntime } from "./runtime.js";

import {
  type AgentFinishedEvent,
  type AgentFinishedEventPayload,
  type BackgroundTaskLease,
  type BrowserConnection,
  type ComposerButton,
  ConversationForkUnavailableError,
  ExtensionHost,
  type ExtensionProfileRegistration,
  type ExtensionToolData,
  HostRPCError,
  createTestHarness,
  defineExtension,
  renderTemplate,
  z,
  type JSONSchema,
  type InitializeParams,
  type PanelCollection,
  type PanelSidebar,
  type ToolCard,
  type ToolPresentation,
  type ToolAttachment,
} from "./index.js";

test("preserves declared image attachments in final tool results", async () => {
  const attachment: ToolAttachment = {
    type: "image", path: "/runner/generated.png", filename: "generated.png",
    mimeType: "image/png", alt: "Generated illustration",
  };
  const extension = defineExtension((ext) => {
    ext.registerTool({
      name: "generate_image", description: "Generate an image", inputSchema: z.object({}),
      execute: () => ({ content: "Generated an illustration", attachments: [attachment] }),
    });
  });
  const harness = await createTestHarness(extension);
  assert.deepEqual(await harness.executeTool({ name: "generate_image", input: {} }), {
    content: "Generated an illustration", attachments: [attachment],
  });
});

test("machine result schemas are isolated and structured content stays separate from presentation", async () => {
  const outputSchema = {
    type: "object",
    properties: { value: { type: ["string", "null"] } },
    additionalProperties: false,
  } satisfies JSONSchema;
  const expectedSchema = structuredClone(outputSchema);
  const harness = await createTestHarness(defineExtension(ext => {
    ext.registerTool({
      name: "structured", description: "Structured output", inputSchema: z.object({}),
      outputSchema, group: "mcp/server_with_underscores", short: "Return a structured value.",
      execute: () => ({
        content: "Human readable summary",
        data: { presentation: { summary: "Summary" } },
        structuredContent: { value: null },
      }),
    });
  }));
  outputSchema.properties.value.type.push("mutated-input");
  const initialized = await harness.initialize();
  assert.deepEqual(initialized.tools[0]?.outputSchema, expectedSchema);
  assert.equal(initialized.tools[0]?.group, "mcp/server_with_underscores");
  assert.equal(initialized.tools[0]?.short, "Return a structured value.");
  const snapshot = initialized.tools[0]?.outputSchema;
  assert.ok(snapshot);
  (snapshot.properties as Record<string, unknown>).value = "mutated-output";
  assert.deepEqual((await harness.initialize()).tools[0]?.outputSchema, expectedSchema);
  assert.deepEqual(await harness.executeTool({ name: "structured", input: {} }), {
    content: "Human readable summary",
    data: { presentation: { summary: "Summary" } },
    structuredContent: { value: null },
  });
});

test("machine result payloads preserve falsy and non-object JSON values", async () => {
  for (const structuredContent of [false, 0, "", null, [1, false]]) {
    const harness = await createTestHarness(defineExtension(ext => {
      ext.registerTool({
        name: "value", description: "Return JSON", inputSchema: {},
        execute: () => ({ content: "summary", structuredContent }),
      });
    }));
    const result = await harness.executeTool({ name: "value", input: {} });
    assert.deepEqual(result.structuredContent, structuredContent);
    assert.equal((await harness.initialize()).tools[0]?.outputSchema, undefined);
    assert.equal("short" in ((await harness.initialize()).tools[0] ?? {}), false, "short is omitted unless set");
  }
});

test("output hooks clear machine data before later handlers without changing the input", async () => {
  for (const eventName of ["tool.result", "tool.update"] as const) {
    const original = {
      toolName: "bash", success: true, data: { output: "secret" },
      metadata: { output: "secret", data: { presentation: { summary: "private" } } },
    };
    const harness = await createTestHarness(defineExtension(ext => {
      ext.on(eventName, { priority: 2 }, event => {
        const output = event.tool.output as typeof original;
        assert.deepEqual(output.data, { output: "secret" });
        return { output: { ...output, metadata: { output: "redacted", data: { presentation: { summary: "safe" } } } } };
      });
      ext.on(eventName, { priority: 1 }, event => {
        const output = event.tool.output as Record<string, unknown>;
        assert.equal(output.data, undefined);
        assert.deepEqual(output.metadata, { output: "redacted", data: { presentation: { summary: "safe" } } });
      });
    }));
    const result = await harness.handleEvent({
      id: "redact", event: eventName,
      payload: { tool: { name: "bash", input: {}, output: original } },
    });
    assert.deepEqual(result.output, {
      toolName: "bash", success: true,
      metadata: { output: "redacted", data: { presentation: { summary: "safe" } } },
    });
    assert.deepEqual(original.data, { output: "secret" });
    assert.equal(original.metadata.output, "secret");
  }
});

test("observational output hooks preserve machine data for later observers", async () => {
  const output = { toolName: "tool", success: true, data: { value: false } };
  let observed = 0;
  const harness = await createTestHarness(defineExtension(ext => {
    for (const priority of [2, 1]) {
      ext.on("tool.result", { priority }, event => {
        assert.deepEqual(event.tool.output, output);
        observed++;
      });
    }
  }));
  assert.deepEqual(await harness.handleEvent({
    id: "observe", event: "tool.result", payload: { tool: { name: "tool", input: {}, output } },
  }), {});
  assert.equal(observed, 2);
});

test("remote profiles preserve ordinary configuration JSON and isolate input and manifest snapshots", async () => {
  const params: InitializeParams = {
    protocolVersion: "test",
    extension: { id: "installed-id" },
    capabilities: { profiles: { remote: true } },
  };
  for (const provider of ["openai", "anthropic", "google"] as const) {
    const settings = {
      platform: { openai: "codex", anthropic: "copilot", google: "vertex" }[provider],
      api_mode: "responses",
      service_tier: "custom-tier",
      websocket_mode: false,
      base_url: "https://provider.invalid",
      api_key: "test-key",
      api_key_env_var: "PROVIDER_KEY",
      account: "work",
      future_setting: { values: [false, null, 1.5, "value"] },
    };
    const registration: ExtensionProfileRegistration = {
      name: "search",
      provider,
      model: "gpt-5.6-luna",
      weak_model: "weak-model",
      reasoning_effort: "none",
      max_tokens: 4096,
      weak_model_max_tokens: 1024,
      thinking_budget_tokens: 0,
      allowed_reasoning_efforts: ["none", "low"],
      compact_ratio: 0.7,
      retry: { attempts: 2 },
      aliases: { fast: "weak-model" },
      allowed_tools: ["file_read"],
      future_profile_setting: { values: [null, false, { value: 1.5 }] },
      [provider]: settings,
      ...(provider === "anthropic" ? { anthropic_api_access: "subscription", anthropic_account: "work" } : { hidden: true }),
    };
    const { name, hidden = false, ...options } = structuredClone(registration);
    const expected = [{ name, options, hidden }];
    const ext = new ExtensionHost();
    assert.equal(ext.registerProfile(registration), name);
    registration.model = "mutated-input";
    registration.hidden = !hidden;
    settings.future_setting.values.push("mutated-input");
    const manifest = await ext.initialize(params);
    assert.deepEqual(JSON.parse(JSON.stringify(manifest)).profiles, expected);
    assert.ok(manifest.profiles);
    const snapshot = manifest.profiles[0];
    snapshot.options.model = "mutated-output";
    snapshot.hidden = !hidden;
    (snapshot.options[provider] as typeof settings).future_setting.values.push("mutated-output");
    manifest.profiles.pop();
    assert.deepEqual((await ext.initialize(params)).profiles, expected);
    const empty = {
      provider,
      model: "custom-model",
      [provider]: {},
    };
    ext.registerProfile({ name: "empty", ...empty, hidden: false });
    assert.deepEqual((await ext.initialize(params)).profiles, [...expected, { name: "empty", options: empty, hidden: false }]);
  }
});

test("remote profiles reject invalid required fields, metadata and non-JSON configuration", async () => {
  const nonJSON = [undefined, () => {}, Symbol("setting"), 1n, NaN, Infinity, new Date()];
  for (const [index, options] of [
    { provider: undefined }, { model: undefined }, { provider: "unknown" }, { provider: null },
    { model: "" }, { model: " \n" }, { model: "a\0b" }, { model: null }, { model: 3 },
    { hidden: "false" }, { hidden: 0 }, { hidden: null },
    ...nonJSON.map((value) => ({ future_profile_setting: value })),
    ...nonJSON.map((value) => ({ openai: { future_setting: [value] } })),
  ].entries()) {
    const ext = new ExtensionHost();
    assert.throws(() => ext.registerProfile({
      name: "search",
      provider: "openai",
      model: "test-model",
      ...options,
    } as unknown as ExtensionProfileRegistration), `invalid configuration case ${index}`);
    assert.equal("profiles" in await ext.initialize({
      protocolVersion: "test",
      extension: { id: "test" },
    }), false);
  }
});

test("remote profiles validate names independently of extension metadata", async () => {
  const registration = {
    name: "search",
    provider: "openai",
    model: "gpt-5.6-luna",
  } as const;
  const ext = new ExtensionHost();
  for (const name of ["", "a/b", "a b", "-search", "_search", ".search", "écho", "search\n", "a\0b", "a".repeat(129)]) {
    assert.throws(() => ext.registerProfile({ ...registration, name }), /slug/);
  }
  for (const name of ["default", "DEFAULT", "Default"]) {
    assert.equal(ext.registerProfile({ ...registration, name }), name);
  }
  const profile = ext.registerProfile(registration);
  assert.equal(profile, "search");
  const params: InitializeParams = {
    protocolVersion: "test",
    extension: { id: "installed-id" },
    capabilities: { profiles: { remote: true } },
  };
  const manifest = await ext.initialize(params);
  for (const name of ["code-search", "default", "renamed extension", undefined]) {
    ext.setMetadata({ name });
    const updated = await ext.initialize(params);
    assert.equal(updated.name, name ?? "installed-id");
    assert.deepEqual(updated.profiles, manifest.profiles);
    assert.ok(updated.profiles?.some((entry) => entry.name === profile));
  }
  assert.throws(() => ext.registerProfile({ ...registration, model: "different" }), /Duplicate/);
  assert.deepEqual((await ext.initialize(params)).profiles, manifest.profiles);
  for (const name of ["A", "A" + "a".repeat(127), "0" + "._-".repeat(42) + "z"]) {
    assert.equal(ext.registerProfile({ ...registration, name }), name);
  }
});

test("remote profiles require explicit host support without affecting ordinary extensions", async () => {
  for (const capabilities of [
    undefined, {}, { profiles: null }, { profiles: {} }, { profiles: [] },
    { profiles: { remote: false } }, { profiles: { remote: "true" } }, { profiles: { remote: 1 } },
  ]) {
    const params: InitializeParams = { protocolVersion: "test", extension: { id: "test" }, capabilities };
    const ext = new ExtensionHost();
    ext.registerProfile({
      name: "search",
      provider: "openai",
      model: "gpt-5.6-luna",
    });
    await assert.rejects(ext.initialize(params), /update the Kodelet daemon and runner/);
    assert.equal("profiles" in await new ExtensionHost().initialize(params), false);
  }
});

test("initialize handlers register tools and profiles from extension config", async () => {
  const extension = defineExtension((ext) => {
    ext.registerTool({ name: "status", description: "Status", inputSchema: z.object({}), execute: () => "ok" });
    ext.onInitialize(async ({ extension: { config = {} } }) => {
      await Promise.resolve();
      if (config.allow_writes === true) {
        const environments = Array.isArray(config.environments) ? config.environments.map(String) : [];
        ext.registerTool({
          name: "deploy",
          description: "Deploy to one of: " + environments.join(", "),
          inputSchema: z.object({ environment: z.string() }),
          execute: (input) => "deployed " + input.environment,
        });
      }
      if (typeof config.model === "string") {
        ext.registerProfile({ name: "review", provider: "anthropic", model: config.model, hidden: true });
      }
    });
  });

  const configured = await createTestHarness(extension);
  const init = await configured.initialize({
    extension: {
      id: "deploy",
      config: { allow_writes: true, environments: ["staging", "production"], model: "claude-opus-4-8" },
    },
    capabilities: { profiles: { remote: true } },
  });
  assert.deepEqual(init.tools.map((tool) => [tool.name, tool.description]), [
    ["status", "Status"],
    ["deploy", "Deploy to one of: staging, production"],
  ]);
  assert.deepEqual(init.profiles, [
    { name: "review", options: { provider: "anthropic", model: "claude-opus-4-8" }, hidden: true },
  ]);
  assert.deepEqual(await configured.executeTool({ name: "deploy", input: { environment: "staging" } }), {
    content: "deployed staging",
  });

  const unconfigured = await createTestHarness(extension);
  const plain = await unconfigured.initialize();
  assert.deepEqual(plain.tools.map((tool) => tool.name), ["status"]);
  assert.equal("profiles" in plain, false);
});

test("panel templates are declared as registered and checked", async () => {
  const schema: Record<string, unknown> = { type: "object" };
  const board = {
    name: "board",
    title: "Task board",
    description: "Tasks by status.",
    icon: "board",
    sites: ["unpkg.com"],
    html: "<p>Board</p>",
    collections: [{ name: "tasks", description: "Work to do.", schema }],
  };
  const ext = new ExtensionHost();
  ext.registerPanelTemplate(board);
  schema.type = "changed later";
  ext.registerPanelTemplate({ name: "a", title: "A", html: "<p>A</p>" });
  const params = { protocolVersion: "1", extension: { id: "work" } };
  const { panelTemplates } = await ext.initialize(params);
  // The host's runtime test reads the same JSON.
  assert.deepEqual(panelTemplates, [
    { ...board, collections: [{ name: "tasks", description: "Work to do.", schema: { type: "object" } }] },
    { name: "a", title: "A", html: "<p>A</p>" },
  ]);

  assert.throws(() => ext.registerPanelTemplate({ name: "Board", title: "B", html: "<p>B</p>" }), /lowercase letters/);
  assert.throws(() => ext.registerPanelTemplate({ name: "b", title: " ", html: "<p>B</p>" }), /needs a title and html/);
  assert.throws(() => ext.registerPanelTemplate({ name: "b", title: "B", html: "" }), /needs a title and html/);
  const untyped = { name: "c", description: "C." } as PanelCollection;
  assert.throws(() => ext.registerPanelTemplate({ name: "b", title: "B", html: "<p>B</p>", collections: [untyped] }), /description and schema/);
  assert.throws(() => ext.registerPanelTemplate({ name: "a", title: "Again", html: "<p>A</p>" }), /Duplicate/);
  assert.equal("panelTemplates" in (await new ExtensionHost().initialize(params)), false);
});

test("initialize declares owned cards, primary command buttons and sidebar filters as snapshots", async () => {
  const card: ToolCard = { tool: "tasks", html: "<p>Tasks</p>" };
  const button: ComposerButton = { command: "review", title: "Review", icon: "check" };
  const where = { status: "open", archived: false, owner: null };
  const sidebar: PanelSidebar = { title: "Open tasks", collection: "work-items", label: "name", where };
  const harness = await createTestHarness(defineExtension((ext) => {
    ext.registerTool({ name: "tasks", description: "List tasks", inputSchema: {}, execute: () => "ok" });
    ext.registerToolCard(card);
    ext.registerCommand({ name: "/review", description: "Review", execute: () => undefined });
    ext.registerComposerButton(button);
    ext.registerPanelTemplate({ name: "board", title: "Tasks", html: "<main></main>", sidebar });
    ext.onInitialize(() => {
      ext.registerCommand({ name: "refresh", description: "Refresh", execute: () => undefined });
      ext.registerComposerButton({ command: "refresh", title: "Refresh" });
    });
  }));
  card.html = "changed";
  button.title = "changed";
  where.status = "closed";

  const result = await harness.initialize();
  assert.deepEqual(result.toolCards, [{ tool: "tasks", html: "<p>Tasks</p>" }]);
  assert.deepEqual(result.composerButtons, [
    { command: "review", title: "Review", icon: "check" },
    { command: "refresh", title: "Refresh" },
  ]);
  assert.deepEqual(result.panelTemplates?.[0].sidebar, {
    title: "Open tasks", collection: "work-items", label: "name", where: { status: "open", archived: false, owner: null },
  });
  result.toolCards![0].html = "changed again";
  result.composerButtons![0].title = "changed again";
  const next = await harness.initialize();
  assert.equal(next.toolCards?.[0].html, "<p>Tasks</p>");
  assert.equal(next.composerButtons?.[0].title, "Review");

  const empty = await new ExtensionHost().initialize({ protocolVersion: "1", extension: { id: "empty" } });
  assert.equal("toolCards" in empty, false);
  assert.equal("composerButtons" in empty, false);
});

test("tool cards require an owned tool and at most 64 KiB of nonblank inline HTML", () => {
  const ext = new ExtensionHost();
  ext.registerTool({ name: "tasks", description: "List tasks", inputSchema: {}, execute: () => "ok" });
  assert.throws(() => ext.registerToolCard({ tool: "other", html: "<p>Hi</p>" }), /registered by this extension/);
  const html = "é".repeat(32 * 1024);
  for (const invalid of ["", "  ", html + "x"]) {
    assert.throws(() => ext.registerToolCard({ tool: "tasks", html: invalid }), /HTML/);
  }
  ext.registerToolCard({ tool: "tasks", html });
  assert.throws(() => ext.registerToolCard({ tool: "tasks", html: "another" }), /Duplicate/);
});

test("composer buttons reject aliases, arguments, invalid titles or icons and duplicate commands", () => {
  const ext = new ExtensionHost();
  ext.registerCommand({ name: "/review", aliases: ["r"], description: "Review", execute: () => undefined });
  const button = { command: "review", title: "Review" };
  for (const command of ["", "other", "r", "/review"]) {
    assert.throws(() => ext.registerComposerButton({ ...button, command }), /command/);
  }
  for (const command of ["review --all", "rename", "reload"]) {
    ext.registerCommand({ name: command, description: "Test", execute: () => undefined });
    assert.throws(() => ext.registerComposerButton({ ...button, command }), /command/);
  }
  const withArgs = { ...button, args: ["--all"] };
  assert.throws(() => ext.registerComposerButton(withArgs), /args/);
  assert.throws(() => ext.registerComposerButton({ ...button, icon: "bad" as never }), /icon/);
  for (const title of [" ", "🔎".repeat(41)]) {
    assert.throws(() => ext.registerComposerButton({ ...button, title }), /title/);
  }
  ext.registerComposerButton({ ...button, title: "🔎".repeat(40), icon: "search" });
  assert.throws(() => ext.registerComposerButton(button), /Duplicate/);
});

test("panel sidebar validates collection names, character limits and JSON equality filters", () => {
  const ext = new ExtensionHost();
  const panel = { name: "board", title: "Tasks", html: "<p>Tasks</p>" };
  const sidebar = { title: "📋".repeat(60), collection: "a".repeat(63), label: "🔑".repeat(80) };
  for (const invalid of [
    { title: " " }, { title: sidebar.title + "a" }, { label: "" }, { label: sidebar.label + "a" },
    { collection: "Bad!" }, { collection: "-tasks" }, { collection: sidebar.collection + "a" },
    { where: [] }, { where: null }, { where: { status: () => "open" } },
  ]) {
    assert.throws(() => ext.registerPanelTemplate({ ...panel, sidebar: { ...sidebar, ...invalid } as PanelSidebar }));
  }
  ext.registerPanelTemplate({ ...panel, sidebar });
});

test("initialize handlers run once in registration order before declarations", async () => {
  const calls: string[] = [];
  let release!: () => void;
  const gate = new Promise<void>((resolve) => { release = resolve; });
  const ext = new ExtensionHost();
  ext.onInitialize(async (params, ctx) => {
    calls.push("first:" + params.extension.id + ":" + ctx.signal.aborted);
    await gate;
    ext.registerTool({ name: "late", description: "Late", inputSchema: z.object({}), execute: () => "late" });
  });
  ext.onInitialize(() => {
    calls.push("second");
    ext.onInitialize(() => { calls.push("added during initialization"); });
  });
  const params: InitializeParams = { protocolVersion: "test", extension: { id: "ordered" } };
  const pending = [ext.initialize(params), ext.initialize({ ...params, extension: { id: "concurrent" } })];
  await Promise.resolve();
  assert.deepEqual(calls, ["first:ordered:false"]);
  release();
  const results = await Promise.all(pending);
  assert.deepEqual(results.map((result) => result.tools.map((tool) => tool.name)), [["late"], ["late"]]);
  assert.deepEqual((await ext.initialize(params)).tools.map((tool) => tool.name), ["late"]);
  assert.deepEqual(calls, ["first:ordered:false", "second"]);
  assert.throws(() => ext.onInitialize(undefined as never), /onInitialize requires a function/);
});

test("initialize handler failures fail every initialization", async () => {
  let calls = 0;
  const harness = await createTestHarness(defineExtension((ext) => {
    ext.registerTool({ name: "noop", description: "Noop", inputSchema: z.object({}), execute: () => "noop" });
    ext.onInitialize(() => {
      calls++;
      throw new Error("invalid config");
    });
  }));
  await assert.rejects(harness.initialize(), /invalid config/);
  await assert.rejects(harness.initialize(), /invalid config/);
  await assert.rejects(harness.executeTool({ name: "noop", input: {} }), /invalid config/);
  assert.equal(calls, 1);

  const ext = new ExtensionHost();
  ext.onInitialize(() => {
    ext.registerProfile({ name: "review", provider: "openai", model: "gpt-5.6-luna" });
  });
  await assert.rejects(
    ext.initialize({ protocolVersion: "test", extension: { id: "test" } }),
    /update the Kodelet daemon and runner/,
  );
});

test("registers tools, commands, events and executes handlers", async () => {
  let shortcutContext: { conversationId?: string; cwd: string; profile?: string } | undefined;
  const extension = defineExtension((ext) => {
    ext.setMetadata({ name: "weather", version: "0.1.0" });

    const WeatherInput = z.object({ location: z.string() });
    ext.registerTool({
      name: "get_weather",
      description: "Get weather",
      inputSchema: WeatherInput,
      timeoutInSec: 600,
      execute(input) {
        return {
          content: `Weather for ${input.location}`,
          data: { location: input.location },
        };
      },
    });

    const DoctorInput = z.object({ verbose: z.boolean().default(false) });
    ext.registerCommand({
      name: "doctor",
      aliases: ["/doctor"],
      description: "Inspect extension health",
      inputSchema: DoctorInput,
      timeoutInSec: 30,
      async execute(input, ctx) {
        return {
          action: "respond",
          response: `${ctx.input.commandName}: ${input.verbose ? "healthy" : "ok"}`,
        };
      },
    });

    ext.registerShortcut("option+control+r", {
      description: "Refresh project context",
      async handler(ctx) {
        shortcutContext = { conversationId: ctx.conversationId, cwd: ctx.cwd, profile: ctx.profile };
        return { action: "submit", message: "/refresh" };
      },
    });

    ext.on("tool.call", { priority: 10, timeoutInSec: 5 }, async (event) => {
      if (event.tool.name === "get_weather") {
        return { input: { location: "Paris" } };
      }
      return undefined;
    });

    ext.on("agent.end", () => ({ followUpMessages: ["inspect tests"] }));
  });

  const harness = await createTestHarness(extension);
  const init = await harness.initialize({ extension: { id: "weather", cwd: process.cwd() } });
  assert.equal(init.name, "weather");
  assert.equal(init.version, "0.1.0");
  assert.equal(init.tools[0]?.name, "get_weather");
  assert.equal(init.tools[0]?.timeoutInSec, 600);
  assert.equal(init.tools[0]?.inputSchema.type, "object");
  assert.equal(init.commands[0]?.name, "doctor");
  assert.equal(init.commands[0]?.timeoutInSec, 30);
  assert.deepEqual(init.shortcuts, [{ key: "ctrl+alt+r", description: "Refresh project context" }]);
  assert.deepEqual(init.subscriptions, [
    { event: "tool.call", priority: 10, timeoutInSec: 5 },
    { event: "agent.end", priority: 0 },
  ]);

  const toolResult = await harness.executeTool({ name: "get_weather", input: { location: "London" } });
  assert.equal(toolResult.content, "Weather for London");
  assert.deepEqual(toolResult.data, { location: "London" });

  const commandResult = await harness.executeCommand({
    name: "doctor",
    input: { verbose: true },
    invocation: { raw: "/doctor verbose=true", commandName: "doctor", args: ["verbose=true"], flags: { verbose: "true" } },
  });
  assert.deepEqual(commandResult, { action: "respond", response: "doctor: healthy" });

  const shortcutResult = await harness.executeShortcut({
    key: "CTRL+ALT+R",
    context: { conversationId: "conv-shortcut", cwd: process.cwd(), profile: "default" },
  });
  assert.deepEqual(shortcutResult, { action: "submit", message: "/refresh" });
  assert.deepEqual(shortcutContext, { conversationId: "conv-shortcut", cwd: process.cwd(), profile: "default" });

  const eventResult = await harness.handleEvent({
    id: "evt_1",
    event: "tool.call",
    payload: { tool: { name: "get_weather", input: { location: "London" } } },
  });
  assert.deepEqual(eventResult, { input: { location: "Paris" } });

  const agentEndResult = await harness.handleEvent({
    id: "evt_2",
    event: "agent.end",
    payload: { messages: [{ role: "assistant", content: "done" }] },
  });
  assert.deepEqual(agentEndResult, { followUpMessages: ["inspect tests"] });
});

test("turn.end and agent.end aggregate structured and legacy follow-ups by priority", async () => {
  for (const event of ["turn.end", "agent.end"] as const) {
    const high = { text: "new mail", visibility: "hidden" as const, key: "mailbox:owner:contact", revision: 42 };
    const low = { text: "visible notification" };
    const harness = await createTestHarness(defineExtension((ext) => {
      ext.on(event, () => ({ followUps: [low], followUpMessages: ["legacy low"] }));
      ext.on(event, { priority: 10 }, () => ({ followUps: [high], followUpMessages: ["legacy high"] }));
    }));
    const result = await harness.handleEvent({ id: "evt-followup", event, payload: {} });
    assert.deepEqual(result, { followUps: [high, low], followUpMessages: ["legacy high", "legacy low"] });
  }
});

test("agent.finished subscriptions receive typed termination outcomes and call context", async () => {
  const observed: AgentFinishedEvent[] = [];
  const harness = await createTestHarness(defineExtension((ext) => {
    ext.on("agent.finished", (event, ctx) => {
      observed.push(event);
      assert.equal(ctx.conversationId, "conv-finished");
    });
  }));
  assert.deepEqual((await harness.initialize()).subscriptions, [
    { event: "agent.finished", priority: 0 },
  ]);

  const outcomes: AgentFinishedEventPayload[] = [
    { status: "canceled", reason: "canceled", error: "context canceled" },
    { status: "succeeded" },
  ];
  for (const [index, payload] of outcomes.entries()) {
    const id = `finished-${index}`;
    assert.deepEqual(await harness.handleEvent({
      id,
      event: "agent.finished",
      payload,
      context: { conversationId: "conv-finished" },
    }), {});
    assert.deepEqual(observed[index], { ...payload, id, event: "agent.finished" });
  }
  assert.equal(observed.length, outcomes.length);
});

test("tool results and updates preserve presentation data", async () => {
  const updatePresentation: ToolPresentation = {
    summary: "Fetching weather",
  };
  const resultPresentation: ToolPresentation = {
    summary: "Weather ready",
    body: "**London:** cloudy",
    format: "markdown",
  };
  const extension = defineExtension((ext) => {
    ext.registerTool({
      name: "present_weather",
      description: "Present weather",
      inputSchema: z.object({}),
      async execute(_input, ctx) {
        const updateData: ExtensionToolData = {
          phase: "fetching",
          presentation: updatePresentation,
        };
        await ctx.update("Fetching the full London forecast", updateData);

        const resultData: ExtensionToolData = {
          location: "London",
          presentation: resultPresentation,
        };
        return {
          content: "Weather for London: cloudy",
          data: resultData,
        };
      },
    });
  });
  const requests: Array<{ method: string; params?: unknown }> = [];
  const harness = await createTestHarness(extension, {
    async request(method, params) {
      requests.push({ method, params });
      return { accepted: true };
    },
  });

  const result = await harness.executeTool({ name: "present_weather", input: {} });

  assert.deepEqual(requests, [
    {
      method: "kodelet.tool.update",
      params: {
        content: "Fetching the full London forecast",
        data: { phase: "fetching", presentation: updatePresentation },
      },
    },
  ]);
  assert.deepEqual(result, {
    content: "Weather for London: cloudy",
    data: { location: "London", presentation: resultPresentation },
  });
});

test("normalizes the supported shortcut forms", async () => {
  const shortcuts = [
    ["Control+R", "ctrl+r"],
    ["option+p", "alt+p"],
    ["ALT+5", "alt+5"],
    ["option+control+r", "ctrl+alt+r"],
    ["F12", "f12"],
  ] as const;

  for (const [input, expected] of shortcuts) {
    const harness = await createTestHarness(
      defineExtension((ext) => {
        ext.registerShortcut(input, { handler() {} });
      }),
    );
    assert.deepEqual((await harness.initialize({ extension: { id: "shortcut", cwd: process.cwd() } })).shortcuts, [
      { key: expected },
    ]);
  }
});

test("rejects duplicate shortcut registrations", async () => {
  await assert.rejects(
    createTestHarness(
      defineExtension((ext) => {
        ext.registerShortcut("ctrl+alt+r", { handler() {} });
        ext.registerShortcut("option+control+r", { handler() {} });
      }),
    ),
    /Duplicate extension shortcut registration: ctrl\+alt\+r/,
  );
});

test("rejects unsupported and terminal-ambiguous shortcut forms", async () => {
  for (const shortcut of [
    "r",
    "shift+r",
    "ctrl+shift+r",
    "command+r",
    "ctrl+i",
    "ctrl+m",
    "ctrl+alt+i",
    "ctrl+1",
    "alt+space",
    "alt+f5",
    "ctrl+up",
    "f13",
    "ctrl+unknown",
    "ctrl+é",
    "alt+İ",
    "alt+K",
  ]) {
    await assert.rejects(
      createTestHarness(
        defineExtension((ext) => {
          ext.registerShortcut(shortcut, { handler() {} });
        }),
      ),
      /Unsupported extension shortcut|Invalid extension shortcut/,
      shortcut,
    );
  }
});

test("rejects shortcut submit results when the host does not advertise support", async () => {
  const harness = await createTestHarness(
    defineExtension((ext) => {
      ext.registerShortcut("ctrl+alt+r", {
        handler() {
          return { action: "submit", message: "/refresh" };
        },
      });
    }),
  );
  await harness.initialize({ capabilities: {} });

  await assert.rejects(
    harness.executeShortcut({ key: "ctrl+alt+r" }),
    /Shortcut submit results are not supported by this host/,
  );
});

test("registerTool preserves raw JSON Schema and passes input through", async () => {
  const inputSchema = {
    $schema: "https://json-schema.org/draft/2020-12/schema",
    type: "object",
    description: "A constrained search request",
    properties: {
      mode: {
        description: "Search strategy",
        enum: ["fast", "thorough"],
      },
      query: {
        type: "string",
        pattern: "^[a-z]+$",
        minLength: 3,
      },
      limit: {
        anyOf: [
          { type: "integer", minimum: 1, maximum: 10 },
          { const: "all" },
        ],
      },
    },
    required: ["mode", "query"],
    additionalProperties: false,
  } satisfies JSONSchema;

  const extension = defineExtension((ext) => {
    ext.registerTool({
      name: "raw_schema",
      description: "Use a raw JSON Schema",
      inputSchema,
      execute(input) {
        return JSON.stringify(input);
      },
    });
  });

  const harness = await createTestHarness(extension);
  const init = await harness.initialize({ extension: { id: "raw-schema", cwd: process.cwd() } });
  assert.deepEqual(init.tools[0]?.inputSchema, inputSchema);

  const valid = { mode: "fast", query: "code", limit: 3 };
  assert.equal((await harness.executeTool({ name: "raw_schema", input: valid })).content, JSON.stringify(valid));
  const unconstrained = { mode: "server-validates", extra: true };
  assert.equal((await harness.executeTool({ name: "raw_schema", input: unconstrained })).content, JSON.stringify(unconstrained));
});

test("command validation can pass to the next route", async () => {
  const extension = defineExtension((ext) => {
    ext.registerCommand({
      name: "review",
      description: "Review code",
      inputSchema: z.object({ target: z.string() }),
      async execute(input) {
        return {
          action: "runAgent",
          prompt: `Review ${input.target}`,
          display: `Please review ${input.target}`,
        };
      },
    });
  });

  const harness = await createTestHarness(extension);
  const result = await harness.executeCommand({
    name: "review",
    input: {},
    invocation: { raw: "/review", commandName: "review", args: [], flags: {} },
  });
  assert.deepEqual(result, { action: "pass" });

  const valid = await harness.executeCommand({
    name: "review",
    input: { target: "HEAD" },
    invocation: { raw: "/review target=HEAD", commandName: "review", args: ["target=HEAD"], flags: { target: "HEAD" } },
  });
  assert.deepEqual(valid, {
    action: "runAgent",
    prompt: "Review HEAD",
    display: "Please review HEAD",
  });
});

test("preserves explicit zero timeout and merges event timeout options", async () => {
  const extension = defineExtension((ext) => {
    ext.registerTool({
      name: "forever_tool",
      description: "Tool with no timeout",
      inputSchema: z.object({}),
      timeoutInSec: 0,
      execute() {
        return "ok";
      },
    });

    ext.registerCommand({
      name: "forever_command",
      description: "Command with no timeout",
      timeoutInSec: 0,
      execute() {
        return { action: "respond", response: "ok" };
      },
    });

    ext.on("tool.result", { priority: 1, timeoutInSec: 2 }, async () => undefined);
    ext.on("tool.result", { priority: 3, timeoutInSec: 0 }, async () => undefined);
    ext.on("tool.update", { priority: 2, timeoutInSec: 1 }, async () => undefined);
    ext.on("agent.end", { timeoutInSec: 4 }, async () => undefined);
    ext.on("agent.end", { timeoutInSec: 6 }, async () => undefined);
  });

  const harness = await createTestHarness(extension);
  const init = await harness.initialize({ extension: { id: "timeouts", cwd: process.cwd() } });

  assert.equal(init.tools[0]?.timeoutInSec, 0);
  assert.equal(init.commands[0]?.timeoutInSec, 0);
  assert.deepEqual(
    init.subscriptions.sort((a, b) => a.event.localeCompare(b.event)),
    [
      { event: "agent.end", priority: 0, timeoutInSec: 6 },
      { event: "tool.result", priority: 3, timeoutInSec: 0 },
      { event: "tool.update", priority: 2, timeoutInSec: 1 },
    ],
  );
});

test("tool context runner identity comes from initialize metadata", () => {
  assert.equal(createToolContext(undefined).runnerId, undefined);
  assert.equal(createToolContext({
    protocolVersion: "test", extension: { id: "search", runnerId: "selected-runner" },
  }).runnerId, "selected-runner");
});

test("a daemon extension declares its host and queries conversations", async () => {
  const requests: unknown[] = [];
  const extension = defineExtension((ext) => {
    ext.setMetadata({ name: "central", host: "daemon" });
    ext.registerTool({
      name: "ask",
      description: "Query saved conversations",
      inputSchema: z.object({}),
      async execute(_input, ctx) {
        const { rows } = await ctx.queryConversations(" SELECT 7 AS n ", { maxRows: 1 });
        return `${rows[0]?.[0]} for ${ctx.runnerId}`;
      },
    });
  });
  const harness = await createTestHarness(extension, {
    async request(method, params) {
      requests.push([method, params]);
      return { columns: ["n"], rows: [[7]], truncated: false, truncatedCells: 0, indexPending: 0, elapsedMs: 1 };
    },
  });
  const init = await harness.initialize({ capabilities: { conversations: { query: true } } });
  assert.equal(init.host, "daemon");
  const result = await harness.executeTool({ name: "ask", input: {}, context: { runnerId: "runner-7" } });
  assert.equal(result.content, "7 for runner-7");
  assert.deepEqual(requests, [["kodelet.conversations.query", { maxRows: 1, sql: "SELECT 7 AS n" }]]);
  await assert.rejects(createToolContext(undefined).queryConversations("SELECT 1"), /only to daemon extensions/);
});

test("agent.init can patch the system prompt and tool list", async () => {
  const extension = defineExtension((ext) => {
    ext.on("agent.init", (event, ctx) => {
      assert.equal(ctx.invokedBy, "subagent");
      assert.deepEqual(event.allowedTools, ["bash", "file_read"]);
      return {
        systemPrompt: { append: "Use safe tools only." },
        tools: { disable: ["bash"], enable: ["get_weather"] },
      };
    });
  });

  const harness = await createTestHarness(extension);
  const result = await harness.handleEvent({
    id: "evt_agent_init",
    event: "agent.init",
    payload: { systemPrompt: "base", allowedTools: ["bash", "file_read"] },
    context: { invokedBy: "subagent" },
  });

  assert.deepEqual(result, {
    systemPrompt: { append: "Use safe tools only." },
    tools: { disable: ["bash"], enable: ["get_weather"] },
  });
});

test("renders Mustache templates", () => {
  assert.equal(renderTemplate("Review {{target}} with {{focus}}", { target: "main", focus: "correctness" }), "Review main with correctness");
});

test("command context includes workspace, storage, env and process helpers", async () => {
  const workspace = await mkdtemp(path.join(os.tmpdir(), "kodelet-sdk-workspace-"));
  const dataDir = await mkdtemp(path.join(os.tmpdir(), "kodelet-sdk-data-"));
  await writeFile(path.join(workspace, "README.md"), "hello", "utf8");

  const extension = defineExtension((ext) => {
    ext.registerCommand({
      name: "open",
      description: "Open a path",
      inputSchema: z.object({ path: z.string().optional() }),
      async execute(input, ctx) {
        const target = ctx.path.resolveWorkspacePath(input.path ?? ".");
        const exists = await ctx.fs.exists(target);
        await ctx.storage.writeJson("state.json", { target: ctx.path.relativeToWorkspace(target) });
        const execResult = await ctx.process.exec(process.execPath, ["-e", "process.stdout.write('ok')"]);
        return {
          action: "respond",
          response: `${exists}:${ctx.path.relativeToWorkspace(target)}:${execResult.stdout}`,
        };
      },
    });
  });

  const harness = await createTestHarness(extension);
  await harness.initialize({ extension: { id: "ctx", cwd: workspace, dataDir } });
  const result = await harness.executeCommand({
    name: "open",
    input: { path: "README.md" },
    context: { cwd: workspace },
    invocation: { raw: "/open README.md", commandName: "open", args: ["README.md"], flags: {} },
  });
  assert.deepEqual(result, { action: "respond", response: "true:README.md:ok" });
});

test("call contexts expose the initialized extension config read-only", async () => {
  const seen: Array<Readonly<Record<string, unknown>>> = [];
  const extension = defineExtension((ext) => {
    ext.registerTool({
      name: "read_config",
      description: "Read config",
      inputSchema: z.object({}),
      execute(_, ctx) {
        seen.push(ctx.config);
        assert.throws(() => { (ctx.config as Record<string, unknown>).region = "us"; }, TypeError);
        assert.throws(() => { (ctx.config.limits as Record<string, unknown>).max = 1; }, TypeError);
        return String(ctx.config.region);
      },
    });
    ext.on("user.message", (_event, ctx) => {
      seen.push(ctx.config);
    });
  });

  const config = { region: "eu", limits: { max: 3 } };
  const harness = await createTestHarness(extension);
  await harness.initialize({ extension: { id: "configured", config } });
  assert.deepEqual(await harness.executeTool({ name: "read_config", input: {} }), { content: "eu" });
  await harness.handleEvent({ id: "evt_config", event: "user.message", payload: { message: "hello" } });
  assert.deepEqual(seen, [config, config]);
  assert.equal(seen[0], seen[1], "contexts from one initialization share a snapshot");
  config.region = "us";
  assert.equal(seen[0].region, "eu", "the snapshot is isolated from the initialize params");

  const uninitialized = createToolContext(undefined).config;
  assert.deepEqual(uninitialized, {});
  assert.ok(Object.isFrozen(uninitialized));
});

test("tool context can request host UI interactions", async () => {
  const extension = defineExtension((ext) => {
    ext.registerTool({
      name: "ask",
      description: "Ask for UI interactions",
      inputSchema: z.object({}),
      async execute(_, ctx) {
        await ctx.update("Working", { step: 1 });
        const answer = await ctx.ui.input({
          title: "Pick one",
          helpText: "1. A\n2. B",
          submitButtonText: "Select",
        });
        const confirmed = await ctx.ui.confirm({ title: "Allow?", message: "A tool call incoming" });
        const selection = await ctx.ui.select({ title: "Food", options: ["Pasta", "Pizza"] });
        await ctx.ui.notify("Done");
        return `answer=${answer};confirmed=${confirmed};selection=${selection}`;
      },
    });
  });

  const requests: Array<{ method: string; params?: unknown }> = [];
  const harness = await createTestHarness(extension, {
    async request(method, params) {
      requests.push({ method, params });
      if (method === "kodelet.ui.confirm") {
        return { status: "submitted", confirmed: true };
      }
      if (method === "kodelet.ui.select") {
        return { status: "submitted", value: "Pizza" };
      }
      return { status: "submitted", value: "2" };
    },
  });

  const result = await harness.executeTool({ name: "ask", input: {} });
  assert.deepEqual(result, { content: "answer=2;confirmed=true;selection=Pizza" });
  assert.deepEqual(requests.map((request) => request.method), [
    "kodelet.tool.update",
    "kodelet.ui.input",
    "kodelet.ui.confirm",
    "kodelet.ui.select",
    "kodelet.ui.notify",
  ]);
  assert.deepEqual(requests[0]?.params, { content: "Working", data: { step: 1 } });
  assert.deepEqual(requests[1]?.params, {
    title: "Pick one",
    helpText: "1. A\n2. B",
    submitButtonText: "Select",
  });
  assert.deepEqual(requests[2]?.params, { title: "Allow?", message: "A tool call incoming" });
  assert.deepEqual(requests[3]?.params, { title: "Food", options: ["Pasta", "Pizza"] });
  assert.deepEqual(requests[4]?.params, { message: "Done" });
});

test("tool updates are ignored when the host does not advertise support", async () => {
  const extension = defineExtension((ext) => {
    ext.registerTool({
      name: "stream",
      description: "Stream progress",
      inputSchema: z.object({}),
      async execute(_input, ctx) {
        await ctx.update("Working", { step: 1 });
        return "done";
      },
    });
  });
  const requests: string[] = [];
  const harness = await createTestHarness(extension, {
    async request(method) {
      requests.push(method);
      return { accepted: true };
    },
  });

  await harness.initialize({ capabilities: {} });
  assert.deepEqual(await harness.executeTool({ name: "stream", input: {} }), { content: "done" });
  assert.deepEqual(requests, []);
});

test("tool context preserves ordinary and explicit child fork requests", async (t) => {
  for (const { options, hierarchy, params } of [
    { options: { name: "  Investigate fork naming  " }, hierarchy: false, params: { name: "  Investigate fork naming  " } },
    { options: { name: "reviewer", asChild: true }, hierarchy: true, params: { name: "reviewer", asChild: true } },
    { options: { asChild: true }, hierarchy: true, params: { asChild: true } },
    { options: { asChild: false }, hierarchy: true, params: undefined },
  ]) {
    await t.test(JSON.stringify(options), async () => {
      const extension = defineExtension((ext) => {
        ext.registerTool({
          name: "fork",
          description: "Fork the current conversation",
          inputSchema: z.object({}),
          execute: (_input, ctx) => ctx.forkConversation(options),
        });
      });
      const requests: Array<{ method: string; params?: unknown }> = [];
      const harness = await createTestHarness(extension, {
        async request(method, params) {
          requests.push({ method, params });
          return { conversationId: " forked-conversation " };
        },
      });
      await harness.initialize({ capabilities: { conversations: { fork: true, ...(hierarchy ? { hierarchy } : {}) } } });

      assert.deepEqual(await harness.executeTool({ name: "fork", input: {} }), { content: "forked-conversation" });
      assert.deepEqual(requests, [{ method: "kodelet.conversation.fork", params }]);
    });
  }
});

test("tool context does not silently downgrade a child fork on older hosts", async () => {
  const extension = defineExtension((ext) => {
    ext.registerTool({
      name: "fork",
      description: "Fork as a child",
      inputSchema: z.object({}),
      async execute(_input, ctx) {
        await assert.rejects(ctx.forkConversation({ asChild: true }), /hierarchy support.*update Kodelet/);
        await assert.rejects(ctx.forkConversation({ asChild: "true" as never }), /asChild must be a boolean/);
        return "unsupported";
      },
    });
  });
  const harness = await createTestHarness(extension, {
    async request() {
      assert.fail("unsupported child fork must not be sent");
    },
  });
  await harness.initialize({ capabilities: { conversations: { fork: true } } });
  assert.deepEqual(await harness.executeTool({ name: "fork", input: {} }), { content: "unsupported" });
});

test("tool context rejects unavailable live conversation forks", async () => {
  const extension = defineExtension((ext) => {
    ext.registerTool({
      name: "fork",
      description: "Fork the current conversation",
      inputSchema: z.object({}),
      async execute(_input, ctx) {
        await assert.rejects(
          () => ctx.forkConversation(),
          (error) => error instanceof ConversationForkUnavailableError && /not supported/.test(error.message),
        );
        return "unsupported";
      },
    });
  });
  const harness = await createTestHarness(extension);
  await harness.initialize({ capabilities: {} });

  assert.deepEqual(await harness.executeTool({ name: "fork", input: {} }), { content: "unsupported" });
});

test("tool context translates fork unavailable host errors", async () => {
  const extension = defineExtension((ext) => {
    ext.registerTool({
      name: "fork",
      description: "Fork the current conversation",
      inputSchema: z.object({}),
      async execute(_input, ctx) {
        await assert.rejects(
          () => ctx.forkConversation(),
          (error) => error instanceof ConversationForkUnavailableError && /fork unavailable/.test(error.message),
        );
        return "unavailable";
      },
    });
  });
  const harness = await createTestHarness(extension, {
    async request() {
      throw new HostRPCError({ code: -32004, message: "fork unavailable" });
    },
  });
  await harness.initialize({ capabilities: { conversations: { fork: true } } });

  assert.deepEqual(await harness.executeTool({ name: "fork", input: {} }), { content: "unavailable" });
});

const browserConnectionInfo = {
  leaseId: "browser-lease-1",
  sessionId: "browser-session-1",
  cdpUrl: "ws://127.0.0.1:9222/devtools/browser/test",
  pageTargetId: "page-1",
};
const browserInit: InitializeParams = {
  protocolVersion: "test",
  extension: { id: "browser-test" },
  capabilities: { browser: { version: 1 } },
};

test("browser acquisition preserves connection details and shares concurrent release requests", async () => {
  const requests: Array<{ method: string; params?: unknown }> = [];
  const harness = await createTestHarness(defineExtension((ext) => {
    ext.registerTool({
      name: "browse",
      description: "Use the shared browser",
      inputSchema: z.object({}),
      async execute(_input, ctx) {
        const connection: BrowserConnection = await ctx.browser.acquire();
        const { release, ...details } = connection;
        assert.deepEqual(details, browserConnectionInfo);
        const releasing = release();
        assert.equal(release(), releasing, "concurrent releases must share the same promise");
        await releasing;
        assert.equal(release(), releasing, "successful release must not send another request");
        return "detached";
      },
    });
  }), {
    async request(method, params) {
      requests.push({ method, params });
      return method === "kodelet.browser.acquire" ? browserConnectionInfo : { released: true };
    },
    async requestPersistent() {
      assert.fail("browser leases must use the active tool request, not persistent RPC");
    },
  });
  await harness.initialize(browserInit);
  assert.deepEqual(await harness.executeTool({ name: "browse", input: {} }), { content: "detached" });
  assert.deepEqual(requests, [
    { method: "kodelet.browser.acquire", params: {} },
    { method: "kodelet.browser.release", params: { leaseId: browserConnectionInfo.leaseId } },
  ]);
});

test("browser acquisition requires capability version 1 and an active host client", async () => {
  const host = { async request() { assert.fail("unavailable browser must not send an RPC"); } };
  await runWithHostRPCClient(host, async () => {
    await assert.rejects(createToolContext(undefined).browser.acquire(), /not supported/);
    for (const capability of [undefined, null, false, [], {}, { version: 0 }, { version: 2 }, { version: "1" }]) {
      const ctx = createToolContext({ ...browserInit, capabilities: { browser: capability } });
      await assert.rejects(ctx.browser.acquire(), /not supported/);
    }
  });
  await runWithHostRPCClient(undefined, async () => {
    await assert.rejects(createToolContext(browserInit).browser.acquire(), /active tool request/);
  });
});

test("browser acquisition rejects malformed connection responses", async () => {
  const invalidResponses: unknown[] = [undefined, null, true, 1, "connection", [], {}];
  for (const key of Object.keys(browserConnectionInfo)) {
    for (const value of [undefined, null, 1, false, {}, "", " \n "]) {
      invalidResponses.push({ ...browserConnectionInfo, [key]: value });
    }
  }
  for (const response of invalidResponses) {
    await runWithHostRPCClient({ async request() { return response; } }, async () => {
      await assert.rejects(createToolContext(browserInit).browser.acquire(), /Invalid browser acquisition response/);
    });
  }
});

test("browser acquisition rejects cancellation before sending or returning a connection", async () => {
  for (const abortBeforeRequest of [true, false]) {
    const controller = new AbortController();
    const reason = new Error("tool request canceled");
    if (abortBeforeRequest) controller.abort(reason);
    let requests = 0;
    await runWithHostRPCClient({
      async request() {
        requests++;
        controller.abort(reason);
        return browserConnectionInfo;
      },
    }, async () => {
      const ctx = createToolContext(browserInit, {}, controller.signal);
      await assert.rejects(ctx.browser.acquire(), (error) => error === reason);
    });
    assert.equal(requests, abortBeforeRequest ? 0 : 1);
  }
});

test("browser acquisition preserves host authorization errors", async () => {
  const denied = new HostRPCError({ code: -32004, message: "browser access denied" });
  await runWithHostRPCClient({ async request() { throw denied; } }, async () => {
    await assert.rejects(createToolContext(browserInit).browser.acquire(), (error) => error === denied);
  });
});

test("browser release can retry a failed request without duplicating concurrent attempts", async () => {
  const failure = new Error("temporary release failure");
  let releases = 0;
  await runWithHostRPCClient({
    async request(method, params) {
      if (method === "kodelet.browser.acquire") return browserConnectionInfo;
      assert.equal(method, "kodelet.browser.release");
      assert.deepEqual(params, { leaseId: browserConnectionInfo.leaseId });
      if (++releases === 1) throw failure;
      return { released: true };
    },
  }, async () => {
    const connection = await createToolContext(browserInit).browser.acquire();
    const first = connection.release();
    assert.equal(connection.release(), first);
    await assert.rejects(first, (error) => error === failure);
    const retry = connection.release();
    assert.notEqual(retry, first);
    assert.equal(connection.release(), retry);
    await retry;
    await connection.release();
  });
  assert.equal(releases, 2);
});

test("background task leases use persistent host RPC and retry failed release", async () => {
  let lease: BackgroundTaskLease | undefined;
  let releaseAttempts = 0;
  const requests: Array<{ method: string; params?: unknown; persistent: boolean }> = [];
  const host = {
    async request(method: string, params?: unknown) {
      requests.push({ method, params, persistent: false });
      assert.equal(method, "kodelet.runtime.background.acquire");
      return { leaseId: " lease-1 " };
    },
    async requestPersistent(method: string, params?: unknown) {
      requests.push({ method, params, persistent: true });
      releaseAttempts++;
      if (releaseAttempts === 1) {
        throw new Error("temporary release failure");
      }
      return { released: true };
    },
  };
  const extension = defineExtension((ext) => {
    ext.registerTool({
      name: "background",
      description: "Start background work",
      inputSchema: z.object({}),
      async execute(_input, ctx) {
        lease = await ctx.acquireBackgroundTask("  index repository  ");
        return lease.id ?? "local";
      },
    });
  });
  const harness = await createTestHarness(extension, host);
  await harness.initialize({ capabilities: { runtime: { backgroundTasks: true } } });

  assert.deepEqual(await harness.executeTool({ name: "background", input: {} }), { content: "lease-1" });
  assert.ok(lease);
  await assert.rejects(lease.close(), /temporary release failure/);
  await lease.close();
  await lease.close();
  assert.deepEqual(requests, [
    {
      method: "kodelet.runtime.background.acquire",
      params: { description: "index repository" },
      persistent: false,
    },
    {
      method: "kodelet.runtime.background.release",
      params: { leaseId: "lease-1" },
      persistent: true,
    },
    {
      method: "kodelet.runtime.background.release",
      params: { leaseId: "lease-1" },
      persistent: true,
    },
  ]);
});

test("background task capability returns a local no-op lease and rejects unavailable hosts", async () => {
  let localLease: BackgroundTaskLease | undefined;
  const persistentRequests: Array<{ method: string; params?: unknown }> = [];
  const extension = defineExtension((ext) => {
    ext.registerTool({
      name: "background",
      description: "Start background work",
      inputSchema: z.object({}),
      async execute(_input, ctx) {
        localLease = await ctx.acquireBackgroundTask();
        return localLease.id ?? "local";
      },
    });
  });
  const harness = await createTestHarness(extension, {
    async request(method: string, params?: unknown) {
      persistentRequests.push({ method, params });
      return {};
    },
  });
  await harness.initialize({ capabilities: { runtime: { backgroundTasks: true } } });
  assert.deepEqual(await harness.executeTool({ name: "background", input: {} }), { content: "local" });
  assert.ok(localLease);
  await localLease.close();
  await localLease.close();
  assert.deepEqual(persistentRequests, [{ method: "kodelet.runtime.background.acquire", params: undefined }]);

  const legacyHarness = await createTestHarness(extension, {
    async request() {
      throw new HostRPCError({ code: -32601, message: "host request method not found" });
    },
  });
  await legacyHarness.initialize({ capabilities: { runtime: { backgroundTasks: true } } });
  assert.deepEqual(await legacyHarness.executeTool({ name: "background", input: {} }), { content: "local" });
  assert.ok(localLease);
  await localLease.close();

  const unavailableHarness = await createTestHarness(
    defineExtension((ext) => {
      ext.registerTool({
        name: "background",
        description: "Start background work",
        inputSchema: z.object({}),
        async execute(_input, ctx) {
          await assert.rejects(() => ctx.acquireBackgroundTask(), /not available/);
          return "unavailable";
        },
      });
    }),
  );
  await unavailableHarness.initialize({ capabilities: {} });
  assert.deepEqual(await unavailableHarness.executeTool({ name: "background", input: {} }), {
    content: "unavailable",
  });
});

test("native UI capability refresh updates only its client and closes only the matching surface opening", async () => {
  const clients = [0, 1].map(() => {
    const handlers = new Set<(method: string, params: unknown) => void>();
    const requests: Array<{ method: string; params?: unknown }> = [];
    return {
      handlers, requests,
      async request(method: string, params?: unknown) {
        requests.push({ method, params });
        return { accepted: true };
      },
      onNotification(handler: (method: string, params: unknown) => void) {
        handlers.add(handler);
        return () => handlers.delete(handler);
      },
      notify(method: string, params: unknown) {
        for (const handler of handlers) handler(method, params);
      },
    };
  });
  const init = { protocolVersion: "2026-05-30", kodelet: { version: "test" }, extension: { id: "native", cwd: process.cwd(), dataDir: "", config: {} }, capabilities: { ui: { widgets: false, surfaces: false, transcript: false } } };
  const contexts = await Promise.all(clients.map((client) => runWithHostRPCClient(client, async () => createToolContext(init, { uiScopeId: "conversation" }))));
  await assert.rejects(contexts[0].ui.openSurface({ id: "canvas" }), /not available/);
  clients[0].notify("kodelet.ui.capabilities", { widgets: true, surfaces: true, transcript: true });
  await assert.rejects(contexts[1].ui.openSurface({ id: "canvas" }), /not available/);
  assert.equal(init.capabilities.ui.surfaces, false, "notification must not mutate a shared initialization snapshot");
  const surface = await contexts[0].ui.openSurface({ id: "canvas" });
  const closed: string[] = [];
  surface.onClose(() => closed.push("original"));
  surface.onClose(() => closed.push("second subscriber"));
  const unsubscribe = surface.onClose(() => closed.push("unsubscribed"));
  unsubscribe();
  unsubscribe();
  const open = clients[0].requests.at(-1)?.params as { frame: { sequence: number } };
  clients[0].notify("extension.ui.surface.closed", { scopeId: "another", id: "canvas", openSequence: open.frame.sequence });
  await assert.rejects(contexts[0].ui.openSurface({ id: "canvas" }), /already open/);
  assert.equal(closed.length, 0);
  clients[0].notify("extension.ui.surface.closed", { scopeId: "conversation", id: "canvas", openSequence: open.frame.sequence });
  clients[0].notify("extension.ui.surface.closed", { scopeId: "conversation", id: "canvas", openSequence: open.frame.sequence });
  assert.deepEqual(closed, ["original", "second subscriber"]);
  const unsubscribeLate = surface.onClose(() => closed.push("late subscriber"));
  assert.deepEqual(closed, ["original", "second subscriber", "late subscriber"]);
  unsubscribeLate();
  const previousRequests = clients[0].requests.length;
  surface.update(["late frame"]);
  await surface.close();
  assert.equal(clients[0].requests.length, previousRequests, "revoked handles cannot issue frames or close a replacement");
  const replacement = await contexts[0].ui.openSurface({ id: "canvas" });
  replacement.onClose(() => closed.push("replacement"));
  clients[0].notify("extension.ui.surface.closed", { scopeId: "conversation", id: "canvas", openSequence: open.frame.sequence });
  await assert.rejects(contexts[0].ui.openSurface({ id: "canvas" }), /already open/);
  assert.deepEqual(closed, ["original", "second subscriber", "late subscriber"]);
  await replacement.close();
  await replacement.close();
  assert.deepEqual(closed, ["original", "second subscriber", "late subscriber", "replacement"]);
  replacement.onClose(() => closed.push("late explicit subscriber"));
  assert.equal(closed.at(-1), "late explicit subscriber");
  clients[0].notify("kodelet.ui.capabilities", { widgets: true, surfaces: false, transcript: false });
  await assert.rejects(contexts[0].ui.openSurface({ id: "canvas" }), /not available/);
  await contexts[0].ui.setWidget("background", ["still active"]);
  assert.equal(clients[0].requests.at(-1)?.method, "kodelet.ui.widget.set");
});

test("surface onClose notifies once when host closure races an explicit close", async () => {
  let notify: (method: string, params: unknown) => void = () => undefined;
  let finishClose: (value: unknown) => void = () => undefined;
  let closeRequests = 0;
  let openingSequence = 0;
  const host = {
    async request(method: string, params?: unknown): Promise<unknown> {
      if (method === "kodelet.ui.surface.open") {
        openingSequence ||= (params as { frame: { sequence: number } }).frame.sequence;
      }
      if (method === "kodelet.ui.surface.close" && closeRequests++ === 0) {
        return new Promise((resolve) => { finishClose = resolve; });
      }
      return { accepted: true };
    },
    onNotification(handler: typeof notify) { notify = handler; return () => undefined; },
  };
  const init = { protocolVersion: "2026-05-30", kodelet: { version: "test" }, extension: { id: "native", cwd: process.cwd(), dataDir: "", config: {} }, capabilities: { ui: { surfaces: true } } };
  const context = await runWithHostRPCClient(host, async () => createToolContext(init, { uiScopeId: "conversation" }));
  const surface = await context.ui.openSurface({ id: "canvas" });
  let closed = 0;
  let replacement = Promise.resolve(surface);
  surface.onClose(() => {
    closed++;
    replacement = context.ui.openSurface({ id: "canvas" });
  });
  const closing = surface.close();
  assert.equal(closed, 0);
  notify("extension.ui.surface.closed", { scopeId: "conversation", id: "canvas", openSequence: openingSequence });
  assert.equal(closed, 1);
  const reopened = await replacement;
  let replacementClosed = 0;
  reopened.onClose(() => replacementClosed++);
  finishClose({ accepted: true });
  await closing;
  notify("extension.ui.surface.closed", { scopeId: "conversation", id: "canvas", openSequence: openingSequence });
  assert.equal(closed, 1);
  assert.equal(replacementClosed, 0);
  await assert.rejects(context.ui.openSurface({ id: "canvas" }), /already open/);
  await reopened.close();
  assert.equal(replacementClosed, 1);
  assert.equal(closeRequests, 2);
});

test("native surface revoked while opening cannot activate a stale handle", async () => {
  let notify: (method: string, params: unknown) => void = () => undefined;
  let finishOpen: (value: unknown) => void = () => undefined;
  let openingSequence = 0;
  const host = {
    async request(method: string, params?: unknown): Promise<unknown> {
      if (openingSequence !== 0 || method !== "kodelet.ui.surface.open") {
        return { accepted: true };
      }
      const request = params as { frame: { sequence: number } };
      openingSequence = request.frame.sequence;
      return new Promise((resolve) => {
        finishOpen = resolve;
        notify("extension.ui.surface.closed", { scopeId: "conversation", id: "canvas", openSequence: request.frame.sequence });
      });
    },
    onNotification(handler: typeof notify) { notify = handler; return () => undefined; },
  };
  const init = { protocolVersion: "2026-05-30", kodelet: { version: "test" }, extension: { id: "native", cwd: process.cwd(), dataDir: "", config: {} }, capabilities: { ui: { surfaces: true } } };
  const context = await runWithHostRPCClient(host, async () => createToolContext(init, { uiScopeId: "conversation" }));
  const opening = context.ui.openSurface({ id: "canvas" });
  const replacement = await context.ui.openSurface({ id: "canvas" });
  let closed = 0;
  replacement.onClose(() => closed++);
  finishOpen({ accepted: true });
  await assert.rejects(opening, /closed.*while.*opening/);
  notify("extension.ui.surface.closed", { scopeId: "conversation", id: "canvas", openSequence: openingSequence });
  assert.equal(closed, 0);
  await assert.rejects(context.ui.openSurface({ id: "canvas" }), /already open/);
  await replacement.close();
  assert.equal(closed, 1);
});

test("widgets use sequences and surfaces route host events", async () => {
  let openedSurface: any;
  const inputEvents: unknown[] = [];
  const resizeEvents: unknown[] = [];
  const requests: Array<{ method: string; params?: unknown }> = [];
  const notificationHandlers = new Set<(method: string, params: unknown) => void>();
  const host = {
    async request(method: string, params?: unknown) {
      requests.push({ method, params });
      return { accepted: true, latestSequence: 1 };
    },
    onNotification(handler: (method: string, params: unknown) => void) {
      notificationHandlers.add(handler);
      return () => notificationHandlers.delete(handler);
    },
  };

  const extension = defineExtension((ext) => {
    ext.registerCommand({
      name: "ui",
      description: "Open extension UI",
      async execute(_input, ctx) {
        await ctx.ui.setWidget("status", [
          "ready",
          { spans: [{ text: "green", style: { foreground: "#00ff00", bold: true } }] },
        ]);
        await ctx.ui.setWidget("status", ["updated"], { placement: "belowComposer" });
        await ctx.ui.setWidget("status", undefined);
        await ctx.ui.appendTranscript({ title: "Saved", message: "./drawing.png" });
        openedSurface = await ctx.ui.openSurface({
          id: "game",
          initialLines: ["loading"],
          width: "75%",
          maxHeight: "95%",
          anchor: "center",
        });
        openedSurface.onInput((event: unknown) => inputEvents.push(event));
        openedSurface.onResize((event: unknown) => resizeEvents.push(event));
        return { action: "respond", response: "opened" };
      },
    });
  });

  const harness = await createTestHarness(extension, host);
  await harness.initialize({ capabilities: { ui: { widgets: true, surfaces: true, transcript: true } } });
  await harness.executeCommand({
    name: "ui",
    context: { uiScopeId: "conversation-a" },
    invocation: { raw: "/ui", commandName: "ui", args: [], flags: {} },
  });

  assert.deepEqual(requests.slice(0, 5), [
    {
      method: "kodelet.ui.widget.set",
      params: {
        scopeId: "conversation-a",
        id: "status",
        placement: "aboveComposer",
        frame: {
          sequence: 1,
          lines: ["ready", { spans: [{ text: "green", style: { foreground: "#00ff00", bold: true } }] }],
        },
      },
    },
    {
      method: "kodelet.ui.widget.set",
      params: { scopeId: "conversation-a", id: "status", placement: "belowComposer", frame: { sequence: 2, lines: ["updated"] } },
    },
    { method: "kodelet.ui.widget.remove", params: { scopeId: "conversation-a", id: "status", sequence: 3 } },
    { method: "kodelet.ui.transcript.append", params: { scopeId: "conversation-a", title: "Saved", message: "./drawing.png" } },
    {
      method: "kodelet.ui.surface.open",
      params: {
        scopeId: "conversation-a",
        id: "game",
        options: { width: "75%", maxHeight: "95%", anchor: "center" },
        frame: { sequence: 1, lines: ["loading"] },
      },
    },
  ]);

  for (const handler of notificationHandlers) {
    handler("extension.ui.surface.resize", { scopeId: "conversation-a", id: "game", sequence: 1, width: 80, height: 20 });
    handler("extension.ui.surface.input", { scopeId: "conversation-a", id: "game", sequence: 2, kind: "key", key: "q", text: "q" });
    handler("extension.ui.surface.resize", { scopeId: "conversation-a", id: "game", sequence: 1, width: 1, height: 1 });
  }
  assert.deepEqual(openedSurface.size, { width: 80, height: 20 });
  assert.deepEqual(resizeEvents, [{ sequence: 1, width: 80, height: 20 }]);
  assert.deepEqual(inputEvents, [{ scopeId: "conversation-a", id: "game", sequence: 2, kind: "key", key: "q", text: "q" }]);

  await openedSurface.close();
  assert.deepEqual(requests.at(-1), {
    method: "kodelet.ui.surface.close",
    params: { scopeId: "conversation-a", id: "game", sequence: 2 },
  });
});

test("same surface ID is isolated by UI scope and routes scoped events", async () => {
  const surfaces = new Map<string, any>();
  const inputs = new Map<string, unknown[]>([["conversation-a", []], ["conversation-b", []]]);
  const requests: Array<{ method: string; params?: unknown }> = [];
  const notificationHandlers = new Set<(method: string, params: unknown) => void>();
  const host = {
    async request(method: string, params?: unknown) {
      requests.push({ method, params });
      return { accepted: true };
    },
    onNotification(handler: (method: string, params: unknown) => void) {
      notificationHandlers.add(handler);
      return () => notificationHandlers.delete(handler);
    },
  };
  const extension = defineExtension((ext) => {
    ext.registerCommand({
      name: "scoped-surface",
      description: "Open one scoped surface",
      async execute(_input, ctx) {
        assert.ok(ctx.uiScopeId);
        const surface = await ctx.ui.openSurface({ id: "shared" });
        surfaces.set(ctx.uiScopeId, surface);
        surface.onInput((event: unknown) => inputs.get(ctx.uiScopeId as string)?.push(event));
        return { action: "respond", response: ctx.uiScopeId };
      },
    });
  });
  const harness = await createTestHarness(extension, host);
  await harness.initialize({ capabilities: { ui: { surfaces: true } } });

  for (const scopeId of ["conversation-a", "conversation-b"]) {
    await harness.executeCommand({
      name: "scoped-surface",
      context: { uiScopeId: scopeId },
      invocation: { raw: "/scoped-surface", commandName: "scoped-surface", args: [], flags: {} },
    });
  }

  assert.deepEqual(requests.map((request) => request.params), [
    { scopeId: "conversation-a", id: "shared", options: {}, frame: { sequence: 1, lines: [] } },
    { scopeId: "conversation-b", id: "shared", options: {}, frame: { sequence: 1, lines: [] } },
  ]);
  for (const handler of notificationHandlers) {
    handler("extension.ui.surface.input", { scopeId: "conversation-a", id: "shared", sequence: 1, kind: "key", key: "a" });
    handler("extension.ui.surface.input", { scopeId: "conversation-b", id: "shared", sequence: 1, kind: "key", key: "b" });
    handler("extension.ui.surface.input", { scopeId: "conversation-c", id: "shared", sequence: 1, kind: "key", key: "ignored" });
  }
  assert.deepEqual(inputs.get("conversation-a"), [
    { scopeId: "conversation-a", id: "shared", sequence: 1, kind: "key", key: "a" },
  ]);
  assert.deepEqual(inputs.get("conversation-b"), [
    { scopeId: "conversation-b", id: "shared", sequence: 1, kind: "key", key: "b" },
  ]);

  await surfaces.get("conversation-a")?.close();
  await surfaces.get("conversation-b")?.close();
  assert.deepEqual(requests.slice(-2).map((request) => request.params), [
    { scopeId: "conversation-a", id: "shared", sequence: 2 },
    { scopeId: "conversation-b", id: "shared", sequence: 2 },
  ]);
});

test("surface IDs reject overlapping ownership until the active handle closes", async () => {
  let openedSurface: any;
  let closed = 0;
  let releaseFirstOpen: ((response: { accepted: boolean }) => void) | undefined;
  let releaseFirstClose: ((response: { accepted: boolean }) => void) | undefined;
  let openRequests = 0;
  let closeRequests = 0;
  const requests: Array<{ method: string; params?: unknown }> = [];
  const host = {
    async request(method: string, params?: unknown) {
      requests.push({ method, params });
      if (method === "kodelet.ui.surface.open" && openRequests++ === 0) {
        return await new Promise<{ accepted: boolean }>((resolve) => {
          releaseFirstOpen = resolve;
        });
      }
      if (method === "kodelet.ui.surface.close" && closeRequests++ === 0) {
        return await new Promise<{ accepted: boolean }>((resolve) => {
          releaseFirstClose = resolve;
        });
      }
      return { accepted: true };
    },
  };
  const extension = defineExtension((ext) => {
    ext.registerCommand({
      name: "exclusive-surface",
      description: "Enforce exclusive surface IDs",
      async execute(_input, ctx) {
        const firstOpen = ctx.ui.openSurface({ id: "singleton" });
        await assert.rejects(ctx.ui.openSurface({ id: "singleton" }), /already open, opening, or closing/);
        releaseFirstOpen?.({ accepted: true });
        openedSurface = await firstOpen;
        openedSurface.onClose(() => closed++);
        await assert.rejects(ctx.ui.openSurface({ id: "singleton" }), /already open, opening, or closing/);
        const firstClose = openedSurface.close();
        const concurrentClose = openedSurface.close();
        await assert.rejects(ctx.ui.openSurface({ id: "singleton" }), /already open, opening, or closing/);
        assert.equal(closed, 0, "callbacks wait for a successful close acknowledgement");
        releaseFirstClose?.({ accepted: true });
        await Promise.all([firstClose, concurrentClose]);
        assert.equal(closed, 1);
        await openedSurface.close();
        assert.equal(closed, 1);
        openedSurface = await ctx.ui.openSurface({ id: "singleton" });
        return { action: "respond", response: "opened" };
      },
    });
  });

  const harness = await createTestHarness(extension, host);
  await harness.initialize({ capabilities: { ui: { surfaces: true } } });
  await harness.executeCommand({
    name: "exclusive-surface",
    invocation: { raw: "/exclusive-surface", commandName: "exclusive-surface", args: [], flags: {} },
  });

  assert.deepEqual(
    requests.map((request) => request.method),
    ["kodelet.ui.surface.open", "kodelet.ui.surface.close", "kodelet.ui.surface.open"],
  );
  assert.deepEqual(
    requests.map((request) => {
      const params = request.params as { sequence?: number; frame?: { sequence?: number } };
      return params.sequence ?? params.frame?.sequence;
    }),
    [1, 2, 3],
  );
  await openedSurface.close();
  assert.deepEqual(requests.at(-1), {
    method: "kodelet.ui.surface.close",
    params: { id: "singleton", sequence: 4, scopeId: "" },
  });
});

test("failed surface close keeps ownership and can be retried", async () => {
  let closeAttempts = 0;
  let closed = 0;
  const requests: Array<{ method: string; params?: unknown }> = [];
  const host = {
    async request(method: string, params?: unknown) {
      requests.push({ method, params });
      if (method === "kodelet.ui.surface.close") {
        closeAttempts++;
        if (closeAttempts === 1) {
          throw new Error("close failed");
        }
        if (closeAttempts === 2) {
          return { accepted: false, reason: "close rejected" };
        }
      }
      return { accepted: true };
    },
  };
  const extension = defineExtension((ext) => {
    ext.registerCommand({
      name: "retry-close",
      description: "Retry a failed close",
      async execute(_input, ctx) {
        const surface = await ctx.ui.openSurface({ id: "retryable" });
        surface.onClose(() => closed++);
        await assert.rejects(surface.close(), /close failed/);
        assert.equal(closed, 0);
        await assert.rejects(surface.close(), /close rejected/);
        assert.equal(closed, 0);
        await assert.rejects(ctx.ui.openSurface({ id: "retryable" }), /already open, opening, or closing/);
        await surface.close();
        assert.equal(closed, 1);
        const replacement = await ctx.ui.openSurface({ id: "retryable" });
        await replacement.close();
        return { action: "respond", response: "closed" };
      },
    });
  });
  const harness = await createTestHarness(extension, host);
  await harness.initialize({ capabilities: { ui: { surfaces: true } } });
  await harness.executeCommand({
    name: "retry-close",
    invocation: { raw: "/retry-close", commandName: "retry-close", args: [], flags: {} },
  });

  assert.deepEqual(requests.map((request) => request.method), [
    "kodelet.ui.surface.open",
    "kodelet.ui.surface.close",
    "kodelet.ui.surface.close",
    "kodelet.ui.surface.close",
    "kodelet.ui.surface.open",
    "kodelet.ui.surface.close",
  ]);
  assert.deepEqual(requests.map((request) => {
    const params = request.params as { sequence?: number; frame?: { sequence?: number } };
    return params.sequence ?? params.frame?.sequence;
  }), [1, 2, 3, 4, 5, 6]);
});

test("surface presentation keeps at most one frame in flight and one latest pending frame", async () => {
  let openedSurface: any;
  const notifications: Array<{ method: string; params?: unknown }> = [];
  const releaseNotifications: Array<() => void> = [];
  const notificationHandlers = new Set<(method: string, params: unknown) => void>();
  const host = {
    async request() {
      return { accepted: true };
    },
    notify(method: string, params?: unknown) {
      notifications.push({ method, params });
      return new Promise<void>((resolve) => releaseNotifications.push(resolve));
    },
    onNotification(handler: (method: string, params: unknown) => void) {
      notificationHandlers.add(handler);
      return () => notificationHandlers.delete(handler);
    },
  };
  const extension = defineExtension((ext) => {
    ext.registerCommand({
      name: "bounded-ui",
      description: "Open a bounded presentation surface",
      async execute(_input, ctx) {
        openedSurface = await ctx.ui.openSurface({ id: "bounded" });
        return { action: "respond", response: "opened" };
      },
    });
  });

  const harness = await createTestHarness(extension, host);
  await harness.initialize({ capabilities: { ui: { surfaces: true } } });
  await harness.executeCommand({
    name: "bounded-ui",
    invocation: { raw: "/bounded-ui", commandName: "bounded-ui", args: [], flags: {} },
  });

  openedSurface.update(["frame 1"]);
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(notifications.length, 1);

  openedSurface.update(["frame 2"]);
  openedSurface.update(["frame 3"]);
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(notifications.length, 1, "a blocked transport must not accumulate writes");

  releaseNotifications.shift()?.();
  await new Promise((resolve) => setImmediate(resolve));
  assert.deepEqual(notifications, [
    {
      method: "kodelet.ui.surface.frame",
      params: { id: "bounded", frame: { sequence: 2, lines: ["frame 1"] }, scopeId: "" },
    },
    {
      method: "kodelet.ui.surface.frame",
      params: { id: "bounded", frame: { sequence: 3, lines: ["frame 3"] }, scopeId: "" },
    },
  ]);

  releaseNotifications.shift()?.();
  await new Promise((resolve) => setImmediate(resolve));
  await openedSurface.close();
});

test("surface routing retains initial events until open listeners attach", async () => {
  let openedSurface: any;
  let unsubscribeInput: (() => void) | undefined;
  let unsubscribeResize: (() => void) | undefined;
  const inputEvents: unknown[] = [];
  const resizeEvents: unknown[] = [];
  const notificationHandlers = new Set<(method: string, params: unknown) => void>();
  const host = {
    async request(method: string) {
      if (method === "kodelet.ui.surface.open") {
        for (const handler of notificationHandlers) {
          handler("extension.ui.surface.resize", { id: "early", sequence: 1, width: 72, height: 18 });
          handler("extension.ui.surface.input", { id: "early", sequence: 2, kind: "key", key: "x", text: "x" });
          handler("extension.ui.surface.input", { id: "early", sequence: 3, kind: "focus" });
          handler("extension.ui.surface.input", {
            id: "early",
            sequence: 4,
            kind: "mouse",
            mouse: { x: 1, y: 1, button: "none", action: "motion" },
          });
        }
      }
      return { accepted: true };
    },
    onNotification(handler: (method: string, params: unknown) => void) {
      notificationHandlers.add(handler);
      return () => notificationHandlers.delete(handler);
    },
  };
  const extension = defineExtension((ext) => {
    ext.registerCommand({
      name: "early-resize",
      description: "Open a surface that receives an immediate resize",
      async execute(_input, ctx) {
        openedSurface = await ctx.ui.openSurface({ id: "early" });
        unsubscribeResize = openedSurface.onResize((event: unknown) => resizeEvents.push(event));
        unsubscribeInput = openedSurface.onInput((event: unknown) => inputEvents.push(event));
        return { action: "respond", response: "opened" };
      },
    });
  });

  const harness = await createTestHarness(extension, host);
  await harness.initialize({ capabilities: { ui: { surfaces: true } } });
  await harness.executeCommand({
    name: "early-resize",
    invocation: { raw: "/early-resize", commandName: "early-resize", args: [], flags: {} },
  });

  assert.deepEqual(openedSurface.size, { width: 72, height: 18 });
  assert.deepEqual(resizeEvents, [{ sequence: 1, width: 72, height: 18 }]);
  assert.deepEqual(inputEvents, [{ id: "early", sequence: 3, kind: "focus" }]);
  unsubscribeResize?.();
  unsubscribeInput?.();
  for (const handler of notificationHandlers) {
    handler("extension.ui.surface.input", { id: "early", sequence: 5, kind: "key", key: "x", text: "x" });
    handler("extension.ui.surface.input", { id: "early", sequence: 6, kind: "blur" });
    handler("extension.ui.surface.resize", { id: "early", sequence: 7, width: 73, height: 19 });
  }
  const replayedEvents: unknown[] = [];
  openedSurface.onInput((event: unknown) => replayedEvents.push(event));
  assert.deepEqual(replayedEvents, []);
  const replayedResizeEvents: unknown[] = [];
  openedSurface.onResize((event: unknown) => replayedResizeEvents.push(event));
  assert.deepEqual(replayedResizeEvents, []);
  await openedSurface.close();
});

test("UI object IDs reject surrounding whitespace before routing or sequencing", async () => {
  const requests: Array<{ method: string; params?: unknown }> = [];
  const extension = defineExtension((ext) => {
    ext.registerCommand({
      name: "validated-ui",
      description: "Validate UI object identifiers",
      async execute(_input, ctx) {
        await assert.rejects(ctx.ui.setWidget(" status ", ["invalid"]), /leading or trailing whitespace/);
        await ctx.ui.setWidget("status", ["valid"]);
        await assert.rejects(ctx.ui.openSurface({ id: " game " }), /leading or trailing whitespace/);
        const surface = await ctx.ui.openSurface({ id: "game" });
        await surface.close();
        return { action: "respond", response: "validated" };
      },
    });
  });
  const harness = await createTestHarness(extension, {
    async request(method, params) {
      requests.push({ method, params });
      return { accepted: true };
    },
  });
  await harness.initialize({ capabilities: { ui: { widgets: true, surfaces: true } } });

  await harness.executeCommand({
    name: "validated-ui",
    invocation: { raw: "/validated-ui", commandName: "validated-ui", args: [], flags: {} },
  });

  assert.deepEqual(
    requests.map((request) => request.method),
    ["kodelet.ui.widget.set", "kodelet.ui.surface.open", "kodelet.ui.surface.close"],
  );
  assert.deepEqual(
    requests.map((request) => {
      const params = request.params as { sequence?: number; frame?: { sequence?: number } };
      return params.sequence ?? params.frame?.sequence;
    }),
    [1, 1, 2],
  );
});

test("persistent UI APIs are capability gated", async () => {
  const requests: string[] = [];
  const extension = defineExtension((ext) => {
    ext.registerCommand({
      name: "ui",
      description: "Try extension UI",
      async execute(_input, ctx) {
        await ctx.ui.setWidget("status", ["ignored"]);
        await ctx.ui.appendTranscript("ignored");
        await assert.rejects(ctx.ui.openSurface({ id: "missing" }), /not available/);
        return { action: "respond", response: "done" };
      },
    });
  });
  const harness = await createTestHarness(extension, {
    async request(method) {
      requests.push(method);
      return {};
    },
  });
  await harness.initialize({ capabilities: {} });

  await harness.executeCommand({
    name: "ui",
    invocation: { raw: "/ui", commandName: "ui", args: [], flags: {} },
  });

  assert.deepEqual(requests, []);
});

const workspaceInit = {
  protocolVersion: "2026-05-30",
  extension: { id: "files", config: { limit: 12 } },
  capabilities: { workspaceRpc: { version: 1 } },
};
const workspaceRequest = {
  name: "files.list", version: 2, input: { path: "src" },
  context: { cwd: "/work", runnerId: "r1", userId: "u1", roles: ["admin"], plugin: "files" },
};

test("workspace RPC requires unique names, positive versions and JSON-compatible Zod schemas", () => {
  const host = new ExtensionHost();
  const method = {
    name: "files.list", version: 1,
    inputSchema: z.string(), outputSchema: z.boolean(), execute: () => true,
  };
  host.registerRPC(method);
  assert.throws(() => host.registerRPC({ ...method, version: 2 }), /Duplicate/);
  for (const name of ["", "1bad", "rpc.list", "files.*", "x".repeat(129)]) {
    assert.throws(() => host.registerRPC({ ...method, name }), /name/);
  }
  const next = { ...method, name: "files.read" };
  for (const version of [-1, 0, 0.5, NaN]) {
    assert.throws(() => host.registerRPC({ ...next, version }), /version/);
  }
  assert.throws(() => host.registerRPC({ ...next, inputSchema: z.date() }), /JSON Schema/);
  assert.throws(() => host.registerRPC({ ...next, outputSchema: z.date(), execute: () => new Date() }), /JSON Schema/);
});

test("Node inline extension cannot negotiate or execute a workspace RPC", async (t) => {
  const host = new ExtensionHost();
  await defineExtension(ext => {
    ext.onInitialize(params => { assert.equal(params.capabilities?.workspaceRpc, undefined); });
    ext.registerRPC({
      name: "files.list", version: 2,
      inputSchema: z.object({ path: z.string() }), outputSchema: z.string(),
      execute(input, ctx) {
        // @ts-expect-error RPCs do not have agent UI capabilities.
        assert.equal(ctx.ui, undefined);
        return input.path;
      },
    });
  })(host);
  const replies = new EventEmitter();
  const runtime = new ExtensionRuntime(host, { async send(message) { replies.emit("reply", message); } });
  t.after(() => runtime.close());
  const call = async (method: string, params: unknown) => {
    const reply = once(replies, "reply");
    runtime.receive({ jsonrpc: "2.0", id: 1, method, params });
    return (await reply)[0];
  };
  const init = await call("extension.initialize", workspaceInit);
  assert.equal(init.error, undefined);
  assert.equal(init.result.rpcMethods, undefined);
  assert.deepEqual(init.result.tools, []);
  assert.equal((await call("extension.rpc.execute", workspaceRequest)).error.code, -32601);
});

function workspaceProcess(t: TestContext) {
  const child = spawn(process.execPath, ["--import", "tsx", "--input-type=module", "--eval", `
    import { defineExtension, HostRPCError, runExtension, z } from "./src/index.ts";
    await runExtension(defineExtension(ext => {
      ext.on("session.end", () => process.exit(77));
      ext.registerProfile({ name: "example", provider: "openai", model: "example" });
      ext.onInitialize(params => {
        if (params.extension.id === "daemon") ext.setMetadata({ host: "daemon" });
        let calls = 0;
        ext.registerRPC({
          name: "files.list", version: 2,
          inputSchema: z.strictObject({ path: z.string().min(1) }),
          outputSchema: z.object({
            path: z.string(), calls: z.int(), context: z.unknown(), frozen: z.boolean(),
          }),
          async execute({ path }, ctx) {
            calls++;
            if (path === "error") throw new HostRPCError({ code: -32602, message: "secret" });
            if (path === "invalid") return { secret: "unvalidated output" };
            if (path === "wait") {
              process.stderr.write("ready");
              await new Promise(resolve => ctx.signal.addEventListener("abort", () => {
                process.stderr.write("aborted");
                resolve();
              }));
            }
            const { signal, ...context } = ctx;
            return { path, calls, context, frozen: Object.isFrozen(ctx.config) };
          },
        });
        ext.registerRPC({
          name: "files.echo", version: 1,
          inputSchema: z.unknown(), outputSchema: z.unknown(),
          execute: input => input === "not-json" ? BigInt(1) : input,
        });
      });
    }));
  `]);
  t.after(() => { if (child.exitCode === null) child.kill(); });
  return { child, client: new RpcTestClient(child.stdout, child.stdin) };
}

test("workspace stdio dispatch validates both schemas, forwards only runner context and masks errors", { timeout: 10000 }, async t => {
  const { child, client } = workspaceProcess(t);
  const init = await client.call("extension.initialize", workspaceInit);
  assert.equal(init.name, "files");
  assert.deepEqual(init.tools, []);
  assert.deepEqual(init.subscriptions, []);
  assert.equal(init.profiles, undefined);
  assert.deepEqual(init.rpcMethods.map(({ name, version }: { name: string; version: number }) => [name, version]),
    [["files.list", 2], ["files.echo", 1]]);
  const method = init.rpcMethods[0];
  assert.deepEqual(Object.keys(method).sort(), ["inputSchema", "name", "outputSchema", "version"]);
  assert.equal(method.inputSchema.properties.path.minLength, 1);
  assert.equal(method.outputSchema.properties.calls.type, "integer");
  await assert.rejects(client.call("extension.tool.execute", workspaceRequest), { code: -32601 });

  const execute = (changes: Record<string, unknown>) => client.call("extension.rpc.execute", { ...workspaceRequest, ...changes });
  for (const changes of [
    { input: null }, { input: undefined }, { input: { path: "" } }, { input: { path: "src", extra: true } },
    { version: 1 }, { name: "files.other" }, { context: {} },
  ]) {
    await assert.rejects(execute(changes), { code: -32602, message: "Invalid workspace RPC input" });
  }
  const context = workspaceRequest.context;
  assert.deepEqual(await execute({ context: { ...context, config: { limit: 99 }, ui: true, sessionId: "ignore" } }), {
    path: "src", calls: 1, context: { ...context, config: { limit: 12 } }, frozen: true,
  });
  const saved = await execute({ context: { ...context, conversationId: "c1" } });
  assert.equal(saved.context.conversationId, "c1");
  const failure = { code: -32603, message: "Workspace RPC failed" };
  for (const path of ["error", "invalid"]) await assert.rejects(execute({ input: { path } }), failure);
  const echo = (input: unknown) => execute({ name: "files.echo", version: 1, input });
  await assert.rejects(echo("not-json"), failure);
  assert.equal(await echo(false), false);
  assert.equal(await echo(null), null);

  const ready = once(child.stderr, "data");
  const pending = client.beginCall("extension.rpc.execute", { ...workspaceRequest, input: { path: "wait" } });
  assert.equal(String((await ready)[0]), "ready");
  const aborted = once(child.stderr, "data");
  client.notify("$/cancelRequest", { id: pending.id });
  assert.equal(String((await aborted)[0]), "aborted");
  assert.equal(await echo("done"), "done");
  const missing = Symbol();
  assert.equal(await Promise.race([pending.response, missing]), missing);
  assert.deepEqual(client.hostRequests, []);
  const exited = once(child, "exit");
  child.stdin.end();
  assert.equal((await exited)[0], 0, "must not run agent session.end");
});

test("workspace stdio requires the exact transport version and a runner extension", { timeout: 10000 }, async t => {
  const { client } = workspaceProcess(t);
  // A second initialize cannot repurpose an agent process, even at the supported version.
  for (const workspaceRpc of [{ version: 2 }, undefined, { version: 1 }]) {
    const init = await client.call("extension.initialize", {
      ...workspaceInit, capabilities: { profiles: { remote: true }, workspaceRpc },
    });
    assert.equal(init.rpcMethods, undefined);
    await assert.rejects(client.call("extension.rpc.execute", workspaceRequest), { code: -32601 });
  }
  for (const extension of [{ id: "files", host: "daemon" }, { id: "daemon" }]) {
    const daemon = workspaceProcess(t).client;
    await assert.rejects(daemon.call("extension.initialize", { ...workspaceInit, extension }),
      { code: -32603, message: "Workspace RPC failed" });
    await assert.rejects(daemon.call("extension.rpc.execute", workspaceRequest));
  }
});

test("runtime serves JSON-RPC over stdio", async (t) => {
  const extensionFile = path.join(await mkdtemp(path.join(os.tmpdir(), "kodelet-sdk-rpc-")), "extension.ts");
  await writeFile(
    extensionFile,
    `
      import { defineExtension, runExtension, z } from ${JSON.stringify(path.resolve("src/index.ts"))};

      runExtension(defineExtension((ext) => {
        ext.registerTool({
          name: "echo",
          description: "Echo text",
          inputSchema: z.object({ text: z.string() }),
          outputSchema: { type: "object", properties: { text: { type: "string" } }, required: ["text"] },
          group: "extension/rpc",
          execute(input) {
            return { content: input.text.toUpperCase(), structuredContent: { text: input.text.toUpperCase() } };
          },
        });
        ext.registerShortcut("ctrl+alt+e", {
          description: "Record shortcut context",
          handler(ctx) {
            if (ctx.conversationId !== "conv-rpc") throw new Error("missing shortcut context");
            return { action: "submit", message: "/echo" };
          },
        });
        ext.registerShortcut("alt+n", {
          description: "No result",
          handler() {},
        });
      }));
    `,
    "utf8",
  );

  const child = spawn(process.execPath, ["--import", "tsx", extensionFile], {
    cwd: process.cwd(),
    stdio: ["pipe", "pipe", "pipe"],
  });
  t.after(() => child.kill());

  const client = new RpcTestClient(child.stdout, child.stdin);
  const init = await client.call("extension.initialize", {
    protocolVersion: "2026-05-30",
    kodelet: { version: "test" },
    extension: { id: "rpc", cwd: process.cwd(), dataDir: "" },
    capabilities: { shortcuts: { submit: true } },
  });
  assert.equal(init.name, "rpc");
  assert.equal(init.tools[0].name, "echo");
  assert.deepEqual(init.tools[0].outputSchema, {
    type: "object", properties: { text: { type: "string" } }, required: ["text"],
  });
  assert.equal(init.tools[0].group, "extension/rpc");
  assert.deepEqual(init.shortcuts, [
    { key: "ctrl+alt+e", description: "Record shortcut context" },
    { key: "alt+n", description: "No result" },
  ]);

  const result = await client.call("extension.tool.execute", {
    name: "echo",
    input: { text: "hello" },
    context: { conversationId: "conv-rpc", cwd: process.cwd() },
  });
  assert.deepEqual(result, { content: "HELLO", structuredContent: { text: "HELLO" } });

  const shortcutResult = await client.call("extension.shortcut.execute", {
    key: "ctrl+alt+e",
    context: { conversationId: "conv-rpc", cwd: process.cwd() },
  });
  assert.deepEqual(shortcutResult, { action: "submit", message: "/echo" });

  const emptyShortcutResult = await client.call("extension.shortcut.execute", {
    key: "alt+n",
    context: { conversationId: "conv-rpc", cwd: process.cwd() },
  });
  assert.equal(emptyShortcutResult, null);
});

test("runtime registers from extension config during initialization", async (t) => {
  const extensionFile = path.join(await mkdtemp(path.join(os.tmpdir(), "kodelet-sdk-rpc-")), "extension.ts");
  await writeFile(
    extensionFile,
    `
      import { defineExtension, runExtension, z } from ${JSON.stringify(path.resolve("src/index.ts"))};

      runExtension(defineExtension((ext) => {
        ext.onInitialize(({ extension }, { signal }) => {
          if (!(signal instanceof AbortSignal)) throw new Error("missing initialize signal");
          const greeting = String(extension.config?.greeting ?? "hello");
          ext.registerTool({
            name: "greet",
            description: "Reply with " + greeting,
            inputSchema: z.object({}),
            execute: (_input, ctx) => String(ctx.config.greeting),
          });
        });
      }));
    `,
    "utf8",
  );

  const child = spawn(process.execPath, ["--import", "tsx", extensionFile], {
    cwd: process.cwd(),
    stdio: ["pipe", "pipe", "pipe"],
  });
  t.after(() => child.kill());

  const client = new RpcTestClient(child.stdout, child.stdin);
  const init = await client.call("extension.initialize", {
    protocolVersion: "2026-05-30",
    kodelet: { version: "test" },
    extension: { id: "configured", cwd: process.cwd(), dataDir: "", config: { greeting: "bonjour" } },
    capabilities: {},
  });
  assert.deepEqual(init.tools.map((tool: { name: string; description: string }) => [tool.name, tool.description]), [
    ["greet", "Reply with bonjour"],
  ]);
  assert.deepEqual(await client.call("extension.tool.execute", {
    name: "greet",
    input: {},
    context: { conversationId: "conv-rpc", cwd: process.cwd() },
  }), { content: "bonjour" });
});

test("runtime runs bounded session cleanup and exits when the host disconnects", async (t) => {
  const tempDir = await mkdtemp(path.join(os.tmpdir(), "kodelet-sdk-disconnect-"));
  const extensionFile = path.join(tempDir, "extension.ts");
  const markerFile = path.join(tempDir, "session-ended");
  await writeFile(
    extensionFile,
    `
      import { writeFileSync } from "node:fs";
      import { defineExtension, runExtension } from ${JSON.stringify(path.resolve("src/index.ts"))};

      setInterval(() => undefined, 1000);
      runExtension(defineExtension((ext) => {
        ext.on("session.end", async () => {
          writeFileSync(${JSON.stringify(markerFile)}, "ended");
          await new Promise<void>(() => undefined);
        });
      }));
    `,
    "utf8",
  );

  const child = spawn(process.execPath, ["--import", "tsx", extensionFile], {
    cwd: process.cwd(),
    stdio: ["pipe", "pipe", "pipe"],
  });
  t.after(() => {
    if (child.exitCode === null) {
      child.kill();
    }
  });

  const client = new RpcTestClient(child.stdout, child.stdin);
  await client.call("extension.initialize", {
    protocolVersion: "2026-05-30",
    extension: { id: "disconnect", cwd: process.cwd(), dataDir: tempDir },
    capabilities: {},
  });

  child.stdin.end();
  const exitCode = await new Promise<number | null>((resolve, reject) => {
    const timeout = setTimeout(() => reject(new Error("extension did not exit after host disconnect")), 3000);
    child.once("exit", (code) => {
      clearTimeout(timeout);
      resolve(code);
    });
  });

  assert.equal(exitCode, 0);
  assert.equal(await readFile(markerFile, "utf8"), "ended");
});

test("runtime supports extension-initiated host RPC", async (t) => {
  const extensionFile = path.join(await mkdtemp(path.join(os.tmpdir(), "kodelet-sdk-host-rpc-")), "extension.ts");
  t.after(() => rm(path.dirname(extensionFile), { recursive: true, force: true }));
  await writeFile(
    extensionFile,
    `
      import { defineExtension, runExtension, z } from ${JSON.stringify(path.resolve("src/index.ts"))};

      runExtension(defineExtension((ext) => {
        ext.registerTool({
          name: "ask",
          description: "Ask user",
          inputSchema: z.object({}),
          async execute(_, ctx) {
            await ctx.update("Working", { step: 1 });
            const conversationId = await ctx.forkConversation({ name: "Investigate fork naming" });
            const browser = await ctx.browser.acquire();
            await browser.release();
            const answer = await ctx.ui.input({ title: "Choose" });
            const confirmed = await ctx.ui.confirm({ title: "Allow?" });
            const selection = await ctx.ui.select({ title: "Food", options: ["Pasta", "Pizza"] });
            await ctx.ui.notify("Done");
            return { content: [conversationId, answer ?? "none", confirmed, selection ?? "none"].join(":") };
          },
        });
      }));
    `,
    "utf8",
  );

  const child = spawn(process.execPath, ["--import", "tsx", extensionFile], {
    cwd: process.cwd(),
    stdio: ["pipe", "pipe", "pipe"],
  });
  t.after(() => child.kill());

  const client = new RpcTestClient(child.stdout, child.stdin);
  const init = await client.call("extension.initialize", {
    protocolVersion: "2026-05-30",
    kodelet: { version: "test" },
    extension: { id: "rpc-ui", cwd: process.cwd(), dataDir: "" },
    capabilities: { browser: { version: 1 }, conversations: { fork: true }, toolUpdates: true, ui: { input: true } },
  });
  assert.equal(init.tools[0].name, "ask");

  const result = await client.call("extension.tool.execute", {
    name: "ask",
    input: {},
    context: { conversationId: "conv-rpc", cwd: process.cwd() },
  });
  assert.deepEqual(client.hostRequests.map((request) => request.method), [
    "kodelet.tool.update",
    "kodelet.conversation.fork",
    "kodelet.browser.acquire",
    "kodelet.browser.release",
    "kodelet.ui.input",
    "kodelet.ui.confirm",
    "kodelet.ui.select",
    "kodelet.ui.notify",
  ]);
  assert.deepEqual(client.hostRequests.map((request) => request.parentId), [2, 2, 2, 2, 2, 2, 2, 2]);
  assert.deepEqual(client.hostRequests[0]?.params, { content: "Working", data: { step: 1 } });
  assert.deepEqual(client.hostRequests[1]?.params, { name: "Investigate fork naming" });
  assert.deepEqual(client.hostRequests[2]?.params, {});
  assert.deepEqual(client.hostRequests[3]?.params, { leaseId: browserConnectionInfo.leaseId });
  assert.deepEqual(result, { content: "forked-conversation:from-host:true:Pizza" });
});

test("runtime preserves fork unavailable host errors", async (t) => {
  const extensionFile = path.join(await mkdtemp(path.join(os.tmpdir(), "kodelet-sdk-fork-error-")), "extension.ts");
  await writeFile(
    extensionFile,
    `
      import { ConversationForkUnavailableError, defineExtension, runExtension, z } from ${JSON.stringify(path.resolve("src/index.ts"))};

      runExtension(defineExtension((ext) => {
        ext.registerTool({
          name: "fork",
          description: "Fork context",
          inputSchema: z.object({}),
          async execute(_, ctx) {
            try {
              await ctx.forkConversation({ name: "Delegated task" });
              return "unexpected";
            } catch (error) {
              if (error instanceof ConversationForkUnavailableError) return "unavailable";
              throw error;
            }
          },
        });
      }));
    `,
    "utf8",
  );

  const child = spawn(process.execPath, ["--import", "tsx", extensionFile], {
    cwd: process.cwd(),
    stdio: ["pipe", "pipe", "pipe"],
  });
  t.after(() => child.kill());

  const client = new RpcTestClient(child.stdout, child.stdin, false);
  await client.call("extension.initialize", {
    protocolVersion: "2026-05-30",
    extension: { id: "fork-error", cwd: process.cwd(), dataDir: "" },
    capabilities: { conversations: { fork: true } },
  });
  const tool = client.beginCall("extension.tool.execute", {
    name: "fork",
    input: {},
    context: { conversationId: "conv-rpc", cwd: process.cwd() },
  });
  await client.waitForHostRequests(1);
  client.respondHostError(client.hostRequests[0]!.id, { code: -32004, message: "fork unavailable" });

  assert.deepEqual(await tool.response, { content: "unavailable" });
});

test("runtime correlates concurrent persistent widget requests", { timeout: 5000 }, async (t) => {
  const extensionFile = path.join(await mkdtemp(path.join(os.tmpdir(), "kodelet-sdk-concurrent-widgets-")), "extension.ts");
  await writeFile(
    extensionFile,
    `
      import { defineExtension, runExtension, z } from ${JSON.stringify(path.resolve("src/index.ts"))};

      let started = 0;
      let releaseBoth;
      const bothStarted = new Promise((resolve) => { releaseBoth = resolve; });
      runExtension(defineExtension((ext) => {
        ext.registerTool({
          name: "widget",
          description: "Update a persistent widget",
          inputSchema: z.object({ label: z.string() }),
          async execute(input, ctx) {
            started += 1;
            if (started === 2) releaseBoth();
            await bothStarted;
            await ctx.ui.setWidget("todo-progress", [input.label]);
            return input.label;
          },
        });
      }));
    `,
    "utf8",
  );

  const child = spawn(process.execPath, ["--import", "tsx", extensionFile], {
    cwd: process.cwd(),
    stdio: ["pipe", "pipe", "pipe"],
  });
  t.after(() => child.kill());

  const client = new RpcTestClient(child.stdout, child.stdin);
  await client.call("extension.initialize", {
    protocolVersion: "2026-05-30",
    extension: { id: "concurrent-widgets", cwd: process.cwd(), dataDir: "" },
    capabilities: { ui: { widgets: true } },
  });

  const first = client.beginCall("extension.tool.execute", {
    name: "widget",
    input: { label: "first" },
    context: { conversationId: "conversation-first", cwd: process.cwd() },
  });
  const second = client.beginCall("extension.tool.execute", {
    name: "widget",
    input: { label: "second" },
    context: { conversationId: "conversation-second", cwd: process.cwd() },
  });
  const results = await Promise.all([first.response, second.response]);

  const widgetRequests = client.hostRequests.filter((request) => request.method === "kodelet.ui.widget.set");
  assert.equal(widgetRequests.length, 2);
  const requestsByLabel = new Map(
    widgetRequests.map((request) => {
      const params = request.params as { frame: { sequence: number; lines: string[] } };
      return [params.frame.lines[0], { request, params }] as const;
    }),
  );
  assert.equal(requestsByLabel.get("first")?.request.parentId, first.id);
  assert.equal(requestsByLabel.get("second")?.request.parentId, second.id);
  assert.deepEqual(
    widgetRequests
      .map((request) => (request.params as { frame: { sequence: number } }).frame.sequence)
      .sort((left, right) => left - right),
    [1, 2],
  );
  assert.deepEqual(results, [{ content: "first" }, { content: "second" }]);
});

test("runtime keeps interactive surfaces alive after the opening command returns", async (t) => {
  const extensionFile = path.join(await mkdtemp(path.join(os.tmpdir(), "kodelet-sdk-surface-rpc-")), "extension.ts");
  await writeFile(
    extensionFile,
    `
      import { defineExtension, runExtension } from ${JSON.stringify(path.resolve("src/index.ts"))};

      runExtension(defineExtension((ext) => {
        ext.registerCommand({
          name: "game",
          description: "Open a persistent surface",
          async execute(_, ctx) {
            const surface = await ctx.ui.openSurface({ id: "game", initialLines: ["loading"], width: "50%" });
            surface.onResize((event) => {
              surface.update(["size=" + event.width + "x" + event.height]);
              void ctx.ui.appendTranscript({ title: "Resized", message: event.width + "x" + event.height });
            });
            surface.onInput((event) => {
              surface.update(["key=" + event.key + ";size=" + surface.size?.width + "x" + surface.size?.height]);
              if (event.key === "q") setTimeout(() => void surface.close(), 0);
            });
            return { action: "respond", response: "opened" };
          },
        });
      }));
    `,
    "utf8",
  );

  const child = spawn(process.execPath, ["--import", "tsx", extensionFile], {
    cwd: process.cwd(),
    stdio: ["pipe", "pipe", "pipe"],
  });
  t.after(() => child.kill());

  const client = new RpcTestClient(child.stdout, child.stdin);
  await client.call("extension.initialize", {
    protocolVersion: "2026-05-30",
    extension: { id: "surface", cwd: process.cwd(), dataDir: "" },
    capabilities: { ui: { surfaces: true, transcript: true } },
  });
  const result = await client.call("extension.command.execute", {
    name: "game",
    input: {},
    context: { uiScopeId: "conversation-a" },
    invocation: { raw: "/game", commandName: "game", args: [], flags: {} },
  });
  assert.deepEqual(result, { action: "respond", response: "opened" });
  const openRequest = client.hostRequests.find((request) => request.method === "kodelet.ui.surface.open");
  assert.equal(openRequest?.parentId, 2);

  client.notify("extension.ui.surface.resize", { scopeId: "conversation-a", id: "game", sequence: 1, width: 60, height: 18 });
  await client.waitForHostNotifications(1);
  assert.deepEqual(client.hostNotifications[0], {
    method: "kodelet.ui.surface.frame",
    params: { scopeId: "conversation-a", id: "game", frame: { sequence: 2, lines: ["size=60x18"] } },
  });
  await client.waitForHostRequests(2);
  const transcriptRequest = client.hostRequests.find((request) => request.method === "kodelet.ui.transcript.append");
  assert.equal(transcriptRequest?.parentId, undefined);
  assert.deepEqual(transcriptRequest?.params, { scopeId: "conversation-a", title: "Resized", message: "60x18" });

  const requestCountBeforeInput = client.hostRequests.length;
  client.notify("extension.ui.surface.input", { scopeId: "conversation-a", id: "game", sequence: 2, kind: "key", key: "q", text: "q" });
  await client.waitForHostNotifications(2);
  assert.deepEqual(client.hostNotifications[1], {
    method: "kodelet.ui.surface.frame",
    params: { scopeId: "conversation-a", id: "game", frame: { sequence: 3, lines: ["key=q;size=60x18"] } },
  });
  await client.waitForHostRequests(requestCountBeforeInput + 1);
  const closeRequest = client.hostRequests.find((request) => request.method === "kodelet.ui.surface.close");
  assert.equal(closeRequest?.parentId, undefined);
  assert.deepEqual(closeRequest?.params, { scopeId: "conversation-a", id: "game", sequence: 4 });
});

test("runtime does not replay a persistent UI request after its handler completes", async (t) => {
  const extensionFile = path.join(await mkdtemp(path.join(os.tmpdir(), "kodelet-sdk-persistent-once-")), "extension.ts");
  await writeFile(
    extensionFile,
    `
      import { defineExtension, runExtension } from ${JSON.stringify(path.resolve("src/index.ts"))};

      runExtension(defineExtension((ext) => {
        ext.registerCommand({
          name: "once",
          description: "Send one detached persistent request",
          execute(_, ctx) {
            void ctx.ui.appendTranscript("once").catch(() => undefined);
            return { action: "respond", response: "done" };
          },
        });
      }));
    `,
    "utf8",
  );
  const child = spawn(process.execPath, ["--import", "tsx", extensionFile], {
    cwd: process.cwd(),
    stdio: ["pipe", "pipe", "pipe"],
  });
  t.after(() => child.kill());
  const client = new RpcTestClient(child.stdout, child.stdin, false);
  await client.call("extension.initialize", {
    protocolVersion: "2026-05-30",
    extension: { id: "once", cwd: process.cwd(), dataDir: "" },
    capabilities: { ui: { transcript: true } },
  });

  const command = client.beginCall("extension.command.execute", {
    name: "once",
    input: {},
    context: { uiScopeId: "conversation-once" },
    invocation: { raw: "/once", commandName: "once", args: [], flags: {} },
  });
  assert.deepEqual(await command.response, { action: "respond", response: "done" });
  await new Promise((resolve) => setTimeout(resolve, 25));

  assert.equal(client.hostRequests.length, 1);
  assert.equal(client.hostRequests[0]?.parentId, command.id);
  assert.deepEqual(client.hostRequests[0]?.params, { scopeId: "conversation-once", message: "once" });
});

test("late reverse responses cannot cancel an active forward request with the same ID", { timeout: 5000 }, async (t) => {
  const directory = await mkdtemp(path.join(os.tmpdir(), "kodelet-sdk-duplex-ids-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const extensionFile = path.join(directory, "extension.ts");
  await writeFile(extensionFile, `
    import { defineExtension, runExtension, z } from ${JSON.stringify(path.resolve("src/index.ts"))};
    let release;
    const waiting = new Promise((resolve) => { release = resolve; });
    runExtension(defineExtension((ext) => {
      ext.registerTool({ name: "driver", description: "Wait across a late response", inputSchema: z.object({}),
        async execute() { await waiting; return "driver remained active"; }
      });
      ext.registerTool({ name: "orphan", description: "Leave unanswered reverse RPC", inputSchema: z.object({}),
        execute(_, ctx) {
          void ctx.ui.input("first").catch(() => undefined);
          void ctx.ui.input("second").catch(() => undefined);
          return "handler ended";
        }
      });
      ext.registerTool({ name: "release", description: "Release the driver", inputSchema: z.object({}),
        execute() { release(); return "released"; }
      });
    }));
  `);
  const child = spawn(process.execPath, ["--import", "tsx", extensionFile], { cwd: process.cwd(), stdio: ["pipe", "pipe", "pipe"] });
  t.after(() => child.kill());
  const client = new RpcTestClient(child.stdout, child.stdin, false);
  await client.call("extension.initialize", { protocolVersion: "2026-05-30", extension: { id: "duplex", cwd: process.cwd(), dataDir: "" }, capabilities: { ui: { input: true } } });
  const driver = client.beginCall("extension.tool.execute", { name: "driver", input: {} });
  assert.equal(driver.id, 2);
  const result = await client.call("extension.tool.execute", { name: "orphan", input: {} });
  assert.deepEqual(result, { content: "handler ended" });
  assert.equal(client.hostRequests.length, 2);
  assert.equal(client.hostRequests[1].id, driver.id);
  // Both pending reverse requests were removed when the orphan handler ended.
  client.respondHostError(2, { code: -1, message: "late error" });
  client.respondHostResult(2, { status: "submitted", value: "late result" });
  const released = client.call("extension.tool.execute", { name: "release", input: {} });
  assert.deepEqual(await driver.response, { content: "driver remained active" });
  assert.deepEqual(await released, { content: "released" });
});

test("runtime cancellation aborts handlers and blocks late host RPC", async (t) => {
  const extensionFile = path.join(await mkdtemp(path.join(os.tmpdir(), "kodelet-sdk-cancel-rpc-")), "extension.ts");
  await writeFile(
    extensionFile,
    `
      import { defineExtension, runExtension, z } from ${JSON.stringify(path.resolve("src/index.ts"))};

      runExtension(defineExtension((ext) => {
        ext.registerTool({
          name: "wait",
          description: "Wait for cancellation",
          inputSchema: z.object({ finishAbort: z.boolean().optional(), quick: z.boolean().optional() }),
          async execute(input, ctx) {
            if (input.quick) return "quick result";
            if (input.finishAbort) {
              ctx.signal.addEventListener("abort", () => {
                void ctx.update("completion update").catch(() => undefined);
              }, { once: true });
              return "finish result";
            }
            await ctx.update("started");
            await new Promise((resolve) => {
              if (ctx.signal.aborted) resolve(undefined);
              else ctx.signal.addEventListener("abort", () => resolve(undefined), { once: true });
            });
            try { await ctx.update("stale update"); } catch {}
            process.stderr.write("CANCELLED\\n");
            return "late result";
          },
        });
      }));
    `,
    "utf8",
  );

  const child = spawn(process.execPath, ["--import", "tsx", extensionFile], {
    cwd: process.cwd(),
    stdio: ["pipe", "pipe", "pipe"],
  });
  t.after(() => child.kill());
  const cancelled = new Promise<void>((resolve) => {
    child.stderr.on("data", (chunk) => {
      if (String(chunk).includes("CANCELLED")) resolve();
    });
  });
  const client = new RpcTestClient(child.stdout, child.stdin);
  await client.call("extension.initialize", {
    protocolVersion: "2026-05-30",
    extension: { id: "cancellable", cwd: process.cwd(), dataDir: "" },
    capabilities: { toolUpdates: true },
  });

  const pending = client.beginCall("extension.tool.execute", { name: "wait", input: {} });
  void pending.response.catch(() => undefined);
  await client.waitForHostRequests(1);
  client.notify("$/cancelRequest", { id: pending.id });
  await cancelled;

  const result = await client.callWithId(pending.id, "extension.tool.execute", {
    name: "wait",
    input: { quick: true },
  });
  assert.deepEqual(result, { content: "quick result" });
  const finishResult = await client.call("extension.tool.execute", {
    name: "wait",
    input: { finishAbort: true },
  });
  assert.deepEqual(finishResult, { content: "finish result" });
  await new Promise((resolve) => setTimeout(resolve, 20));
  assert.deepEqual(client.hostRequests.map((request) => request.params), [{ content: "started" }]);
});

class RpcTestClient {
  private buffer = Buffer.alloc(0);
  private nextId = 0;
  private waiters = new Map<number, { resolve(value: any): void; reject(error: Error): void }>();
  hostRequests: Array<{ id: number | string; parentId?: number | string; method: string; params?: unknown }> = [];
  hostNotifications: Array<{ method: string; params?: unknown }> = [];

  constructor(
    stdout: NodeJS.ReadableStream,
    private stdin: NodeJS.WritableStream,
    private readonly respondToHostRequests = true,
  ) {
    stdout.on("data", (chunk: Buffer) => {
      this.buffer = Buffer.concat([this.buffer, chunk]);
      this.drain();
    });
  }

  call(method: string, params: unknown): Promise<any> {
    return this.beginCall(method, params).response;
  }

  beginCall(method: string, params: unknown): { id: number; response: Promise<any> } {
    const id = ++this.nextId;
    return this.beginCallWithId(id, method, params);
  }

  callWithId(id: number, method: string, params: unknown): Promise<any> {
    return this.beginCallWithId(id, method, params).response;
  }

  private beginCallWithId(id: number, method: string, params: unknown): { id: number; response: Promise<any> } {
    this.nextId = Math.max(this.nextId, id);
    const payload = JSON.stringify({ jsonrpc: "2.0", id, method, params });
    this.stdin.write(`Content-Length: ${Buffer.byteLength(payload)}\r\n\r\n${payload}`);
    const response = new Promise<any>((resolve, reject) => {
      this.waiters.set(id, { resolve, reject });
    });
    return { id, response };
  }

  notify(method: string, params: unknown): void {
    const payload = JSON.stringify({ jsonrpc: "2.0", method, params });
    this.stdin.write(`Content-Length: ${Buffer.byteLength(payload)}\r\n\r\n${payload}`);
  }

  respondHostError(id: number | string, error: { code: number; message: string; data?: unknown }): void {
    const payload = JSON.stringify({ jsonrpc: "2.0", id, error });
    this.stdin.write(`Content-Length: ${Buffer.byteLength(payload)}\r\n\r\n${payload}`);
  }

  respondHostResult(id: number | string, result: unknown): void {
    const payload = JSON.stringify({ jsonrpc: "2.0", id, result });
    this.stdin.write(`Content-Length: ${Buffer.byteLength(payload)}\r\n\r\n${payload}`);
  }

  async waitForHostRequests(count: number): Promise<void> {
    while (this.hostRequests.length < count) {
      await new Promise((resolve) => setTimeout(resolve, 5));
    }
  }

  async waitForHostNotifications(count: number): Promise<void> {
    while (this.hostNotifications.length < count) {
      await new Promise((resolve) => setTimeout(resolve, 5));
    }
  }

  private drain(): void {
    while (true) {
      const headerEnd = this.buffer.indexOf("\r\n\r\n");
      if (headerEnd === -1) {
        return;
      }
      const header = this.buffer.subarray(0, headerEnd).toString("ascii");
      const match = /Content-Length:\s*(\d+)/i.exec(header);
      if (!match) {
        throw new Error("missing Content-Length");
      }
      const length = Number.parseInt(match[1], 10);
      const start = headerEnd + 4;
      const end = start + length;
      if (this.buffer.length < end) {
        return;
      }
      const response = JSON.parse(this.buffer.subarray(start, end).toString("utf8"));
      this.buffer = this.buffer.subarray(end);
      if (response.method) {
        if (response.id === undefined || response.id === null) {
          this.hostNotifications.push({ method: response.method, params: response.params });
          continue;
        }
        this.hostRequests.push(response);
        if (!this.respondToHostRequests) {
          continue;
        }
        let result: unknown;
        switch (response.method) {
          case "kodelet.browser.acquire":
            result = browserConnectionInfo;
            break;
          case "kodelet.browser.release":
            result = { released: true };
            break;
          case "kodelet.conversation.fork":
            result = { conversationId: "forked-conversation" };
            break;
          case "kodelet.ui.input":
            result = { status: "submitted", value: "from-host" };
            break;
          case "kodelet.ui.confirm":
            result = { status: "submitted", confirmed: true };
            break;
          case "kodelet.ui.select":
            result = { status: "submitted", value: "Pizza" };
            break;
          case "kodelet.ui.notify":
            result = { status: "submitted" };
            break;
          case "kodelet.ui.widget.set":
          case "kodelet.ui.widget.remove":
          case "kodelet.ui.surface.open":
          case "kodelet.ui.surface.close":
            result = { accepted: true, latestSequence: response.params?.sequence ?? response.params?.frame?.sequence ?? 0 };
            break;
        }
        const payload = JSON.stringify({ jsonrpc: "2.0", id: response.id, result });
        this.stdin.write(`Content-Length: ${Buffer.byteLength(payload)}\r\n\r\n${payload}`);
        continue;
      }
      const waiter = this.waiters.get(response.id);
      if (!waiter) {
        continue;
      }
      this.waiters.delete(response.id);
      if (response.error) {
        waiter.reject(Object.assign(new Error(response.error.message), { code: response.error.code }));
      } else {
        waiter.resolve(response.result);
      }
    }
  }
}
