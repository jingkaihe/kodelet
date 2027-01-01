/** Browser-safe extensions: ordinary registrations and callbacks, without a reverse RPC channel. */
import { bindExtensionHost, ExtensionHostCore } from "./host-core.js";
import { ExtensionRuntimeCore, type ExtensionRuntimeTransport } from "./runtime-core.js";
import { createCallContext } from "./shared-context.js";
import type * as Types from "./types.js";

export { z } from "zod";
export type { ExtensionRPCMessage, ExtensionRuntimeTransport } from "./runtime-core.js";
export type { ExtensionProfileOptions } from "./execution.js";

/** cwd is the runner's path, not a browser filesystem path. It is empty when not supplied. */
export interface SharedContext extends Types.CallContext {
  /** Alias for the SDK and wire spelling, conversationId. */
  readonly conversationID: string | undefined;
}

export type ToolContext = SharedContext;
export type EventContext = SharedContext;
export type ShortcutContext = SharedContext;
export interface CommandContext extends SharedContext {
  input: Types.CommandInvocation;
}

interface PortableContexts {
  tool: ToolContext;
  command: CommandContext;
  shortcut: ShortcutContext;
  event: EventContext;
}

export type ExtensionAPI = Types.SharedExtensionAPI<PortableContexts>;
export type ExtensionEntrypoint = (ext: ExtensionAPI) => Types.Awaitable<void>;
export type ToolRegistration<Schema extends Types.ToolInputSchema = Types.ToolInputSchema> =
  Types.ToolRegistration<Schema, ToolContext>;
export type CommandRegistration<Schema extends Types.AnyZodSchema | undefined = undefined> =
  Types.CommandRegistration<Schema, CommandContext>;
export type ShortcutOptions = Types.ShortcutOptions<ShortcutContext>;
export type EventHandler<Name extends Types.EventName = Types.EventName> = Types.EventHandler<Name, EventContext>;

function createContext(...args: Parameters<typeof createCallContext>): SharedContext {
  const context = createCallContext(...args);
  return { ...context, conversationID: context.conversationId };
}

export class ExtensionHost extends ExtensionHostCore<PortableContexts> {
  constructor() {
    super({
      createToolContext: createContext,
      createEventContext: createContext,
      createShortcutContext: createContext,
      createCommandContext: (init, context, input, signal) => ({ ...createContext(init, context, signal), input }),
    });
  }
}

export const { defineExtension, createExtensionHost } = bindExtensionHost<ExtensionAPI, ExtensionHost>(ExtensionHost);

export class ExtensionRuntime extends ExtensionRuntimeCore {
  constructor(host: ExtensionHost, transport: ExtensionRuntimeTransport) {
    super(host, transport);
  }
}

export type {
  AgentEndEvent,
  AgentFinishedEvent,
  AgentFinishedEventPayload,
  AgentInitEvent,
  AgentStartEvent,
  Awaitable,
  BaseCallContext,
  CommandFlagValue,
  CommandInvocation,
  CommandKind,
  CommandPassResult,
  CommandRespondResult,
  CommandResult,
  CommandRunAgentResult,
  ComposerButton,
  EmptyEvent,
  EventBlock,
  EventName,
  EventPayload,
  EventPayloadMap,
  EventResult,
  EventSubscriptionOptions,
  ExecuteCommandParams,
  ExecuteShortcutParams,
  ExecuteToolParams,
  ExtensionEvent,
  ExtensionMetadata,
  ExtensionProfileRegistration,
  ExtensionToolData,
  FollowUp,
  HandleEventParams,
  InitializeContext,
  InitializeHandler,
  InitializeParams,
  InitializeResult,
  JSONSchema,
  PanelCollection,
  PanelSidebar,
  PanelTemplate,
  ResourcesDiscoverEvent,
  SessionEndEvent,
  SessionStartEvent,
  ShortcutResult,
  ShortcutSubmitResult,
  SystemPromptPatch,
  ToolAttachment,
  ToolCallDetails,
  ToolCallEvent,
  ToolCard,
  ToolExecutionResult,
  ToolInputSchema,
  ToolListPatch,
  ToolPresentation,
  ToolResultDetails,
  ToolResultEvent,
  ToolUpdateEvent,
  TurnEndEvent,
  TurnStartEvent,
  UserMessageEvent,
} from "./types.js";
