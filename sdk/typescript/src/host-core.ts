import { z } from "zod";

import { extensionProfileOptionsSchema } from "./execution.js";
import { isRecord } from "./runtime-core.js";
import { composerButtonIcons } from "./types.js";
import type {
  AnyZodSchema,
  Awaitable,
  BaseCallContext,
  CommandInvocation,
  CommandRegistration,
  CommandResult,
  ComposerButton,
  EventHandler,
  EventName,
  EventResult,
  EventSubscriptionOptions,
  ExecuteCommandParams,
  ExecuteShortcutParams,
  ExecuteToolParams,
  ExtensionContexts,
  ExtensionEvent,
  ExtensionMetadata,
  ExtensionProfileRegistration,
  HandleEventParams,
  InitializeHandler,
  InitializeParams,
  InitializeResult,
  PanelTemplate,
  SharedExtensionAPI,
  ShortcutOptions,
  ShortcutResult,
  ToolCard,
  ToolExecutionResult,
  ToolInputSchema,
  ToolRegistration,
} from "./types.js";

const panelNamePattern = /^[a-z0-9][a-z0-9-]{0,62}$/;

function displayText(limit: number) {
  return z.string().refine((value) => value.trim() !== "" && [...value].length <= limit, {
    message: `Expected 1–${limit} characters of nonblank text`,
  });
}

const panelSidebarSchema = z.strictObject({
  title: displayText(60),
  collection: z.string().regex(panelNamePattern),
  label: displayText(80),
  where: z.record(z.string(), z.json()).optional(),
});

const maxToolCardBytes = 64 * 1024;
const toolCardSchema = z.strictObject({
  tool: z.string().refine((name) => name.trim() !== "", "Tool card needs a tool name"),
  html: z.string().refine((html) => {
    return html.length <= maxToolCardBytes && html.trim() !== "" && new TextEncoder().encode(html).byteLength <= maxToolCardBytes;
  }, {
    message: "Tool card HTML must be nonempty and at most 64 KiB",
  }),
});

const composerButtonSchema = z.strictObject({
  command: z.string().regex(/^[^\p{White_Space}/]+$/u, "Composer button needs a command name without / or arguments"),
  title: displayText(40),
  icon: z.enum(composerButtonIcons).optional(),
});

type ContextFactory<T> = (init: InitializeParams | undefined, context?: BaseCallContext, signal?: AbortSignal) => T;

interface ContextFactories<C extends ExtensionContexts> {
  createToolContext: ContextFactory<C["tool"]>;
  createEventContext: ContextFactory<C["event"]>;
  createShortcutContext: ContextFactory<C["shortcut"]>;
  createCommandContext(
    init: InitializeParams | undefined,
    context: BaseCallContext | undefined,
    invocation: CommandInvocation,
    signal?: AbortSignal,
  ): C["command"];
}

interface RegisteredTool<C extends ExtensionContexts> {
  registration: ToolRegistration<ToolInputSchema, C["tool"]>;
  inputSchema: Record<string, unknown>;
  outputSchema?: Record<string, unknown>;
  parseInput(input: unknown): Promise<unknown>;
}

interface RegisteredCommand<C extends ExtensionContexts> {
  registration: CommandRegistration<AnyZodSchema | undefined, C["command"]>;
  inputSchema?: Record<string, unknown>;
}

interface RegisteredShortcut<C extends ExtensionContexts> {
  key: string;
  options: ShortcutOptions<C["shortcut"]>;
}

interface RegisteredEventHandler<C extends ExtensionContexts> {
  event: EventName;
  priority: number;
  timeoutInSec?: number;
  order: number;
  handler: EventHandler<EventName, C["event"]>;
}

/** One registration and execution path; only the callback capabilities vary by platform. */
export class ExtensionHostCore<C extends ExtensionContexts> implements SharedExtensionAPI<C> {
  private metadata: ExtensionMetadata = {};
  private profiles = new Map<string, NonNullable<InitializeResult["profiles"]>[number]>();
  private panelTemplates = new Map<string, PanelTemplate>();
  private tools = new Map<string, RegisteredTool<C>>();
  private toolCards = new Map<string, ToolCard>();
  private commands = new Map<string, RegisteredCommand<C>>();
  private composerButtons = new Map<string, ComposerButton>();
  private shortcuts = new Map<string, RegisteredShortcut<C>>();
  private handlers: RegisteredEventHandler<C>[] = [];
  private order = 0;
  private initParams?: InitializeParams;
  private initializeHandlers: InitializeHandler[] = [];
  private initializing?: Promise<void>;

  constructor(private readonly contexts: ContextFactories<C>) {}

  setMetadata(metadata: ExtensionMetadata): void {
    this.metadata = { ...this.metadata, ...metadata };
  }

  onInitialize(handler: InitializeHandler): void {
    if (typeof handler !== "function") {
      throw new TypeError("onInitialize requires a function");
    }
    this.initializeHandlers.push(handler);
  }

  registerProfile(registration: ExtensionProfileRegistration): string {
    const { name, hidden = false, ...options } = registration;
    validateProfileSlug(name);
    if (this.profiles.has(name)) {
      throw new Error(`Duplicate extension profile registration: ${name}`);
    }
    this.profiles.set(name, {
      name,
      options: clonePayload(extensionProfileOptionsSchema.parse(options)),
      hidden: z.boolean().parse(hidden),
    });
    return name;
  }

  registerPanelTemplate(template: PanelTemplate): void {
    const { name, title, html, collections = [] } = template;
    if (!panelNamePattern.test(name)) {
      throw new Error("Panel template names must have up to 63 lowercase letters, numbers and dashes");
    }
    if (!title?.trim() || !html?.trim()) {
      throw new Error(`Panel template ${name} needs a title and html`);
    }
    if (collections.some(({ name, description, schema }) => !name || !description || !isRecord(schema) || !Object.keys(schema).length)) {
      throw new Error(`Panel template ${name} collections need a name, description and schema`);
    }
    if (template.sidebar !== undefined) {
      panelSidebarSchema.parse(template.sidebar);
    }
    if (this.panelTemplates.has(name)) {
      throw new Error(`Duplicate panel template: ${name}`);
    }
    this.panelTemplates.set(name, clonePayload(template));
  }

  registerTool<Schema extends ToolInputSchema>(registration: ToolRegistration<Schema, C["tool"]>): void {
    if (this.tools.has(registration.name)) {
      throw new Error(`Duplicate extension tool registration: ${registration.name}`);
    }
    const inputSchema = registration.inputSchema;
    this.tools.set(registration.name, {
      registration: registration as ToolRegistration<ToolInputSchema, C["tool"]>,
      inputSchema: isZodSchema(inputSchema) ? zodSchemaToJsonSchema(inputSchema) : inputSchema,
      outputSchema: registration.outputSchema === undefined ? undefined : clonePayload(registration.outputSchema),
      parseInput: isZodSchema(inputSchema)
        ? (input) => inputSchema.parseAsync(input)
        : async (input) => input,
    });
  }

  registerToolCard(card: ToolCard): void {
    const parsed = toolCardSchema.parse(card);
    if (!this.tools.has(parsed.tool)) {
      throw new Error(`Tool card requires a tool registered by this extension: ${parsed.tool}`);
    }
    if (this.toolCards.has(parsed.tool)) {
      throw new Error(`Duplicate tool card: ${parsed.tool}`);
    }
    this.toolCards.set(parsed.tool, parsed);
  }

  registerCommand<Schema extends AnyZodSchema | undefined = undefined>(registration: CommandRegistration<Schema, C["command"]>): void {
    const primaryName = normalizeCommandName(registration.name);
    const names = [primaryName, ...(registration.aliases ?? []).map(normalizeCommandName).filter((name) => name && name !== primaryName)];
    if (new Set(names).size !== names.length) {
      throw new Error(`Duplicate extension command registration: ${registration.name}`);
    }
    for (const name of names) {
      if (this.commands.has(name)) {
        throw new Error(`Duplicate extension command registration: ${name}`);
      }
    }
    this.commands.set(primaryName, {
      registration: registration as CommandRegistration<AnyZodSchema | undefined, C["command"]>,
      inputSchema: registration.inputSchema ? zodSchemaToJsonSchema(registration.inputSchema) : undefined,
    });
  }

  registerComposerButton(button: ComposerButton): void {
    const parsed = composerButtonSchema.parse(button);
    if (parsed.command === "rename" || parsed.command === "reload") {
      throw new Error(`Composer button cannot target a built-in command: ${parsed.command}`);
    }
    if (!this.commands.has(parsed.command)) {
      throw new Error(`Composer button requires a primary command registered by this extension: ${parsed.command}`);
    }
    if (this.composerButtons.has(parsed.command)) {
      throw new Error(`Duplicate composer button: ${parsed.command}`);
    }
    this.composerButtons.set(parsed.command, parsed);
  }

  registerShortcut(shortcut: string, options: ShortcutOptions<C["shortcut"]>): void {
    const key = normalizeShortcutKey(shortcut);
    if (this.shortcuts.has(key)) {
      throw new Error(`Duplicate extension shortcut registration: ${key}`);
    }
    this.shortcuts.set(key, { key, options });
  }

  on<Name extends EventName>(event: Name, handler: EventHandler<Name, C["event"]>): void;
  on<Name extends EventName>(event: Name, options: EventSubscriptionOptions, handler: EventHandler<Name, C["event"]>): void;
  on<Name extends EventName>(
    event: Name,
    optionsOrHandler: EventSubscriptionOptions | EventHandler<Name, C["event"]>,
    maybeHandler?: EventHandler<Name, C["event"]>,
  ): void {
    const options = typeof optionsOrHandler === "function" ? {} : optionsOrHandler;
    const handler = typeof optionsOrHandler === "function" ? optionsOrHandler : maybeHandler;
    if (!handler) {
      throw new Error(`Missing handler for extension event ${event}`);
    }
    this.handlers.push({
      event,
      priority: options.priority ?? 0,
      timeoutInSec: options.timeoutInSec,
      order: this.order++,
      handler: handler as EventHandler<EventName, C["event"]>,
    });
  }

  /**
   * Runs initialize handlers on the first call, then declares the registrations.
   * Later calls reuse the first outcome, including its failure.
   */
  async initialize(params: InitializeParams, signal: AbortSignal = new AbortController().signal): Promise<InitializeResult> {
    // The ordinary agent/inline path cannot negotiate a workspace RPC connection.
    if (params.capabilities?.workspaceRpc !== undefined) {
      const capabilities = { ...params.capabilities };
      delete capabilities.workspaceRpc;
      params = { ...params, capabilities };
    }
    const metadata = await this.initializeMetadata(params, signal);
    const profilesCapability = params.capabilities?.profiles;
    if (this.profiles.size && (!isRecord(profilesCapability) || profilesCapability.remote !== true)) {
      throw new Error("Remote extension profiles are not supported by this host; update the Kodelet daemon and runner (capabilities.profiles.remote is required)");
    }
    this.initParams = params;
    return {
      ...metadata,
      ...(this.profiles.size ? { profiles: structuredClone([...this.profiles.values()]) } : {}),
      ...(this.panelTemplates.size ? { panelTemplates: structuredClone([...this.panelTemplates.values()]) } : {}),
      ...(this.toolCards.size ? { toolCards: structuredClone([...this.toolCards.values()]) } : {}),
      ...(this.composerButtons.size ? { composerButtons: structuredClone([...this.composerButtons.values()]) } : {}),
      tools: [...this.tools.values()].map(({ registration, inputSchema, outputSchema }) => ({
        name: registration.name,
        description: registration.description,
        inputSchema,
        ...(outputSchema === undefined ? {} : { outputSchema: clonePayload(outputSchema) }),
        ...(registration.group === undefined ? {} : { group: registration.group }),
        ...(registration.short === undefined ? {} : { short: registration.short }),
        ...optionalTimeout(registration.timeoutInSec),
      })),
      commands: [...this.commands.values()].map(({ registration, inputSchema }) => ({
        name: registration.name,
        aliases: registration.aliases,
        description: registration.description,
        inputSchema,
        kind: registration.kind,
        ...optionalTimeout(registration.timeoutInSec),
      })),
      shortcuts: [...this.shortcuts.values()].map(({ key, options }) => ({
        key,
        ...(options.description === undefined ? {} : { description: options.description }),
      })),
      subscriptions: this.subscriptions(),
    };
  }

  async executeTool(params: ExecuteToolParams, signal?: AbortSignal): Promise<ToolExecutionResult> {
    const tool = this.tools.get(params.name);
    if (!tool) {
      throw new Error(`Unknown extension tool: ${params.name}`);
    }
    const input = await tool.parseInput(params.input);
    const ctx = this.contexts.createToolContext(this.initParams, params.context, signal);
    const result = await tool.registration.execute(input as never, ctx);
    if (typeof result === "string") {
      return { content: result };
    }
    return result;
  }

  async executeCommand(params: ExecuteCommandParams, signal?: AbortSignal): Promise<CommandResult> {
    const command = this.commands.get(normalizeCommandName(params.name));
    if (!command) {
      throw new Error(`Unknown extension command: ${params.name}`);
    }

    let input: unknown = params.input ?? {};
    if (command.registration.inputSchema) {
      const parsed = await command.registration.inputSchema.safeParseAsync(input);
      if (!parsed.success) {
        return { action: "pass" };
      }
      input = parsed.data;
    }

    const result = await command.registration.execute(
      input as never,
      this.contexts.createCommandContext(this.initParams, params.context, params.invocation, signal),
    );
    return result ?? { action: "pass" };
  }

  async executeShortcut(params: ExecuteShortcutParams, signal?: AbortSignal): Promise<ShortcutResult | void> {
    const key = normalizeShortcutKey(params.key);
    const shortcut = this.shortcuts.get(key);
    if (!shortcut) {
      throw new Error(`Unknown extension shortcut: ${key}`);
    }
    const ctx = this.contexts.createShortcutContext(this.initParams, params.context, signal);
    const result = await shortcut.options.handler(ctx);
    if (result !== undefined && !shortcutSubmitSupported(this.initParams)) {
      throw new Error("Shortcut submit results are not supported by this host");
    }
    return result;
  }

  async handleEvent<Name extends EventName>(params: HandleEventParams<Name>, signal?: AbortSignal): Promise<EventResult> {
    const handlers = this.handlers
      .filter((handler) => handler.event === params.event)
      .sort((a, b) => b.priority - a.priority || a.order - b.order);

    const payload = clonePayload(params.payload ?? {}) as Record<string, unknown>;
    const event = Object.assign(payload, {
      id: params.id,
      event: params.event,
    }) as ExtensionEvent<Name>;
    const ctx = this.contexts.createEventContext(this.initParams, params.context, signal);
    const aggregate: EventResult = {};

    for (const entry of handlers) {
      const result = await entry.handler(event as ExtensionEvent<EventName>, ctx);
      if (!result) {
        continue;
      }
      if (result.input !== undefined) {
        aggregate.input = result.input;
        setNestedToolField(event as unknown as Record<string, unknown>, "input", result.input);
      }
      if (result.output !== undefined) {
        let output = result.output;
        if ((params.event === "tool.result" || params.event === "tool.update") && isRecord(output)) {
          // A legacy redactor may replace display output while spreading the
          // original result. Clear its machine copy before subsequent hooks.
          output = { ...output };
          delete (output as Record<string, unknown>).data;
        }
        aggregate.output = output;
        setNestedToolField(event as unknown as Record<string, unknown>, "output", output);
      }
      if (result.message !== undefined) {
        aggregate.message = result.message;
      }
      if (result.systemPrompt !== undefined) {
        aggregate.systemPrompt = result.systemPrompt;
      }
      if (result.tools !== undefined) {
        aggregate.tools = mergeToolPatch(aggregate.tools, result.tools);
      }
      if (result.followUpMessages !== undefined) {
        aggregate.followUpMessages = [...(aggregate.followUpMessages ?? []), ...result.followUpMessages];
      }
      if (result.followUps !== undefined) {
        aggregate.followUps = [...(aggregate.followUps ?? []), ...result.followUps];
      }
      if (result.resources !== undefined) {
        aggregate.resources = result.resources;
      }
      if (result.block) {
        aggregate.block = result.block;
        return aggregate;
      }
    }

    return aggregate;
  }

  protected async initializeMetadata(params: InitializeParams, signal: AbortSignal) {
    this.initializing ??= this.runInitializeHandlers(params, signal);
    await this.initializing;
    return {
      name: this.metadata.name ?? params.extension.id,
      version: this.metadata.version,
      ...(this.metadata.host ? { host: this.metadata.host } : {}),
    };
  }

  private async runInitializeHandlers(params: InitializeParams, signal: AbortSignal): Promise<void> {
    for (const handler of [...this.initializeHandlers]) {
      await handler(params, { signal });
    }
  }

  private subscriptions(): InitializeResult["subscriptions"] {
    const byEvent = new Map<string, { priority: number; timeoutInSec?: number }>();
    for (const handler of this.handlers) {
      const previous = byEvent.get(handler.event);
      if (previous === undefined) {
        byEvent.set(handler.event, { priority: handler.priority, timeoutInSec: handler.timeoutInSec });
        continue;
      }
      byEvent.set(handler.event, {
        priority: Math.max(previous.priority, handler.priority),
        timeoutInSec: mergeTimeoutInSec(previous.timeoutInSec, handler.timeoutInSec),
      });
    }
    return [...byEvent.entries()].map(([event, options]) => ({
      event,
      priority: options.priority,
      ...optionalTimeout(options.timeoutInSec),
    }));
  }
}

function optionalTimeout(timeoutInSec: number | undefined): { timeoutInSec?: number } {
  return timeoutInSec === undefined ? {} : { timeoutInSec };
}

function mergeTimeoutInSec(current: number | undefined, next: number | undefined): number | undefined {
  if (current === 0 || next === 0) {
    return 0;
  }
  if (current === undefined) {
    return next;
  }
  if (next === undefined) {
    return current;
  }
  return Math.max(current, next);
}

export function bindExtensionHost<API, H extends API>(Host: new () => H) {
  type Entrypoint = (ext: API) => Awaitable<void>;

  function defineExtension(entrypoint: Entrypoint): Entrypoint {
    return entrypoint;
  }

  async function createExtensionHost(entrypoint: Entrypoint): Promise<H> {
    const host = new Host();
    await entrypoint(host);
    return host;
  }

  return { defineExtension, createExtensionHost };
}

export function zodSchemaToJsonSchema(schema: AnyZodSchema): Record<string, unknown> {
  const converter = (z as unknown as { toJSONSchema?: (schema: AnyZodSchema, options?: Record<string, unknown>) => unknown })
    .toJSONSchema;
  if (typeof converter === "function") {
    const converted = converter(schema, { target: "draft-7", unrepresentable: "any" });
    if (isRecord(converted)) {
      return converted;
    }
  }
  return { type: "object", additionalProperties: true };
}

function isZodSchema(schema: ToolInputSchema): schema is AnyZodSchema {
  return "_zod" in schema && typeof schema.parseAsync === "function";
}

function clonePayload<T>(payload: T): T {
  return JSON.parse(JSON.stringify(payload)) as T;
}

function setNestedToolField(event: Record<string, unknown>, field: "input" | "output", value: unknown): void {
  const tool = event.tool;
  if (isRecord(tool)) {
    tool[field] = value;
  }
}

function mergeToolPatch(
  current: EventResult["tools"] | undefined,
  next: EventResult["tools"],
): EventResult["tools"] {
  if (!next) {
    return current;
  }
  return {
    disable: [...(current?.disable ?? []), ...(next.disable ?? [])],
    enable: [...(current?.enable ?? []), ...(next.enable ?? [])],
  };
}

function validateProfileSlug(name: unknown): asserts name is string {
  if (typeof name !== "string" || name.length > 128 || !/^[A-Za-z0-9]/.test(name) || /[^A-Za-z0-9._-]/.test(name)) {
    throw new Error("Extension profile names must be ASCII slugs matching [A-Za-z0-9][A-Za-z0-9._-]* (1–128 characters)");
  }
}

function shortcutSubmitSupported(init: InitializeParams | undefined): boolean {
  const shortcuts = init?.capabilities?.shortcuts;
  return isRecord(shortcuts) && shortcuts.submit === true;
}

function normalizeCommandName(name: string): string {
  return name.trim().replace(/^\/+/, "");
}

function normalizeShortcutKey(shortcut: string): string {
  const trimmed = shortcut.trim();
  if (!trimmed) {
    throw new Error("Extension shortcut key is required");
  }
  if ([...trimmed].some((character) => (character.codePointAt(0) ?? 0) > 0x7f)) {
    throw new Error(`Unsupported extension shortcut: ${shortcut}; shortcut identifiers must use ASCII characters`);
  }
  const value = trimmed.toLowerCase();
  if (/\s/.test(value)) {
    throw new Error(`Invalid extension shortcut: ${shortcut}`);
  }

  const modifierAliases: Record<string, string> = {
    control: "ctrl",
    option: "alt",
  };
  const parts = value.split("+");
  if (parts.some((part) => !part)) {
    throw new Error(`Invalid extension shortcut: ${shortcut}`);
  }

  const modifiers = new Set<string>();
  let base = "";
  for (const rawPart of parts) {
    const part = modifierAliases[rawPart] ?? rawPart;
    if (part === "ctrl" || part === "alt") {
      if (modifiers.has(part)) {
        throw new Error(`Invalid extension shortcut: ${shortcut}`);
      }
      modifiers.add(part);
      continue;
    }
    if (part === "shift") {
      throw new Error(`Unsupported extension shortcut modifier: ${rawPart}`);
    }
    if (part === "cmd" || part === "command" || part === "meta" || part === "super") {
      throw new Error(`Unsupported extension shortcut modifier: ${rawPart}`);
    }
    if (base) {
      throw new Error(`Invalid extension shortcut: ${shortcut}`);
    }
    base = part;
  }
  if (!base) {
    throw new Error(`Invalid extension shortcut: ${shortcut}`);
  }

  const ctrl = modifiers.has("ctrl");
  const alt = modifiers.has("alt");
  const functionKey = /^f(?:[1-9]|1[0-2])$/.test(base);
  if (functionKey) {
    if (ctrl || alt) {
      throw new Error(`Unsupported extension shortcut: ${shortcut}; function keys must not use modifiers`);
    }
    return base;
  }
  if (!ctrl && !alt) {
    throw new Error(
      `Unsupported extension shortcut: ${shortcut}; use ctrl+letter, alt+letter-or-digit, ctrl+alt+letter, or f1 through f12`,
    );
  }

  const asciiLetter = /^[a-z]$/.test(base);
  const asciiDigit = /^[0-9]$/.test(base);
  if (!asciiLetter && !(alt && !ctrl && asciiDigit)) {
    throw new Error(`Unsupported extension shortcut key: ${shortcut}`);
  }
  if (ctrl && (base === "i" || base === "m")) {
    const terminalKey = base === "i" ? "tab" : "enter";
    throw new Error(`Unsupported extension shortcut: ${shortcut}; terminals report ctrl+${base} as ${terminalKey}`);
  }

  const orderedModifiers = ["ctrl", "alt"].filter((modifier) => modifiers.has(modifier));
  return [...orderedModifiers, base].join("+");
}
