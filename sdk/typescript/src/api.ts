import { createCommandContext, createEventContext, createShortcutContext, createToolContext } from "./context.js";
import { bindExtensionHost, ExtensionHostCore } from "./host-core.js";
import type { AnyZodSchema, ExtensionAPI, NodeContexts, RPCRegistration } from "./types.js";
import { WorkspaceRPC } from "./workspace-rpc.js";

export { zodSchemaToJsonSchema } from "./host-core.js";

export class ExtensionHost extends ExtensionHostCore<NodeContexts> {
  protected readonly rpc = new WorkspaceRPC((params, signal) => this.initializeMetadata(params, signal));

  constructor() {
    super({ createCommandContext, createEventContext, createShortcutContext, createToolContext });
  }

  registerRPC<Input extends AnyZodSchema, Output extends AnyZodSchema>(registration: RPCRegistration<Input, Output>): void {
    this.rpc.register(registration);
  }
}

export const { defineExtension, createExtensionHost } = bindExtensionHost<ExtensionAPI, ExtensionHost>(ExtensionHost);
