import { createCommandContext, createEventContext, createShortcutContext, createToolContext } from "./context.js";
import { bindExtensionHost, ExtensionHostCore } from "./host-core.js";
import type { NodeContexts } from "./types.js";

export { zodSchemaToJsonSchema } from "./host-core.js";

export class ExtensionHost extends ExtensionHostCore<NodeContexts> {
  constructor() {
    super({ createCommandContext, createEventContext, createShortcutContext, createToolContext });
  }
}

export const { defineExtension, createExtensionHost } = bindExtensionHost<NodeContexts, ExtensionHost>(ExtensionHost);
