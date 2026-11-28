import { createExtensionHost } from "./api.js";
import { runWithHostRPCClient, type HostRPCClient } from "./context.js";
import type {
  CommandResult,
  EventName,
  EventResult,
  ExecuteCommandParams,
  ExecuteShortcutParams,
  ExecuteToolParams,
  ExtensionEntrypoint,
  HandleEventParams,
  InitializeParams,
  InitializeResult,
  ShortcutResult,
  ToolExecutionResult,
} from "./types.js";

export interface ExtensionTestHarness {
  /** Initializes the extension, running its initialize handlers on the first call. */
  initialize(params?: Partial<InitializeParams>): Promise<InitializeResult>;
  executeTool(params: ExecuteToolParams): Promise<ToolExecutionResult>;
  executeCommand(params: ExecuteCommandParams): Promise<CommandResult>;
  executeShortcut(params: ExecuteShortcutParams): Promise<ShortcutResult | void>;
  handleEvent<Name extends EventName>(params: HandleEventParams<Name>): Promise<EventResult>;
}

export async function createTestHarness(
  entrypoint: ExtensionEntrypoint,
  hostRPCClient?: HostRPCClient,
): Promise<ExtensionTestHarness> {
  const host = await createExtensionHost(entrypoint);
  // Calls wait for the latest initialization, so an unawaited initialize()
  // still completes before the extension handles them.
  let initialization: Promise<InitializeResult> | undefined;
  const defaultInit: InitializeParams = {
    protocolVersion: "2026-05-30",
    kodelet: { version: "test" },
    extension: {
      id: "test-extension",
      cwd: process.cwd(),
      dataDir: "",
      config: {},
    },
    capabilities: { toolUpdates: true, shortcuts: { submit: true } },
  };

  const ensureInitialized = async () => {
    initialization ??= host.initialize(defaultInit);
    await initialization;
  };

  return {
    initialize(params) {
      initialization = host.initialize({
        ...defaultInit,
        ...params,
        extension: {
          ...defaultInit.extension,
          ...params?.extension,
        },
      });
      return initialization;
    },
    async executeTool(params) {
      await ensureInitialized();
      return await runWithHostRPCClient(hostRPCClient, () => host.executeTool(params));
    },
    async executeCommand(params) {
      await ensureInitialized();
      return await runWithHostRPCClient(hostRPCClient, () => host.executeCommand(params));
    },
    async executeShortcut(params) {
      await ensureInitialized();
      return await runWithHostRPCClient(hostRPCClient, () => host.executeShortcut(params));
    },
    async handleEvent(params) {
      await ensureInitialized();
      return await runWithHostRPCClient(hostRPCClient, () => host.handleEvent(params));
    },
  };
}
