import type { BaseCallContext, CallContext, InitializeParams } from "./types.js";

/** Select wire metadata explicitly. In particular, never copy host routing fields or capabilities. */
export function createCallContext(
  init: InitializeParams | undefined,
  context: BaseCallContext = {},
  signal: AbortSignal = new AbortController().signal,
): CallContext {
  return {
    signal,
    config: extensionConfig(init),
    sessionId: context.sessionId,
    runnerId: init?.extension.runnerId,
    conversationId: context.conversationId,
    cwd: context.cwd ?? init?.extension.cwd ?? "",
    provider: context.provider,
    model: context.model,
    profile: context.profile,
    recipeName: context.recipeName,
    invokedBy: context.invokedBy,
  };
}

const emptyConfig: Readonly<Record<string, unknown>> = Object.freeze({});
const configSnapshots = new WeakMap<InitializeParams, Readonly<Record<string, unknown>>>();

/** Returns a deeply frozen copy of the initialize config, shared by every context of that initialization. */
export function extensionConfig(init: InitializeParams | undefined): Readonly<Record<string, unknown>> {
  if (!init?.extension.config) {
    return emptyConfig;
  }
  let snapshot = configSnapshots.get(init);
  if (!snapshot) {
    snapshot = deepFreeze(structuredClone(init.extension.config));
    configSnapshots.set(init, snapshot);
  }
  return snapshot;
}

function deepFreeze<T>(value: T): T {
  if (value !== null && typeof value === "object" && !Object.isFrozen(value)) {
    Object.freeze(value);
    for (const child of Object.values(value)) {
      deepFreeze(child);
    }
  }
  return value;
}
