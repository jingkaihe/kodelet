/** Browser entry point. Keep the Node ACP client and stdio runtime out of this graph. */
export {
  Client,
  Session,
  type AgentResponse,
  type Call,
  type CallOptions,
  type CreateSessionOptions,
  type RunOptions,
} from './web/client.js';
export {
  DaemonAPI,
  generateConversationId,
  type PluginCallOptions,
  type PluginRunner,
  type PluginRunnerTarget,
  type RunnerRPCCode,
  RunnerRPCError,
  type PluginService,
  type WebPluginManifest,
} from './web/transport.js';
export * from './web/call.js';
export * from './web/microphone.js';
export * from './web/types.js';
export * from './web/chatEvents.js';
export * from './web/chatEventDelivery.js';
export { defineExtension, z } from './portable.js';
export type {
  ExtensionAPI,
  ExtensionEntrypoint,
  EventName,
  EventContext,
  EventHandler,
  ExtensionEvent,
  EventResult,
  EventSubscriptionOptions,
  ToolContext,
  ToolRegistration,
  ToolExecutionResult,
  SystemPromptPatch,
  ToolListPatch,
  AgentInitEvent,
  AgentFinishedEvent,
  ToolCallEvent,
  ToolResultEvent,
  TurnEndEvent,
  FollowUp,
  UserMessageEvent,
  CommandContext,
  CommandRegistration,
} from './portable.js';
export { executionOptionsSchema, type ExecutionOptions } from './execution.js';
