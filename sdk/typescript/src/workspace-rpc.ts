import { z } from "zod";

import { HostRPCError } from "./runtime-core.js";
import { extensionConfig } from "./shared-context.js";
import type { AnyZodSchema, InitializeParams, InitializeResult, RPCContext, RPCRegistration } from "./types.js";

const request = z.object({
  name: z.string(),
  version: z.int().positive(),
  input: z.unknown(),
  // Project only the caller and workspace fields. In particular, never take config from the request.
  context: z.object({
    cwd: z.string().min(1),
    runnerId: z.string().min(1),
    conversationId: z.string().min(1).optional(),
    userId: z.string().min(1),
    roles: z.array(z.string()),
    plugin: z.string().min(1),
  }),
});
const jsonValue = z.json();

interface RegisteredRPC {
  declaration: NonNullable<InitializeResult["rpcMethods"]>[number];
  execute(input: unknown, context: RPCContext): Promise<unknown>;
}

function invalidInput() {
  return new HostRPCError({ code: -32602, message: "Invalid workspace RPC input" });
}

function failed() {
  return new HostRPCError({ code: -32603, message: "Workspace RPC failed" });
}

/** One installed extension's registrations. Only the stdio adapter connects dispatch. */
export class WorkspaceRPC {
  private readonly methods = new Map<string, RegisteredRPC>();
  private started = false;
  private config?: RPCContext["config"];

  constructor(private readonly initializeMetadata: (
    params: InitializeParams, signal: AbortSignal,
  ) => Promise<Pick<InitializeResult, "name" | "version" | "host">>) {}

  register<Input extends AnyZodSchema, Output extends AnyZodSchema>(registration: RPCRegistration<Input, Output>): void {
    const { name, version, inputSchema, outputSchema, execute } = registration;
    if (typeof name !== "string" || !/^[A-Za-z][A-Za-z0-9_.-]{0,127}$/.test(name) || name.startsWith("rpc.")) {
      throw new Error("Invalid RPC method name");
    }
    if (!Number.isSafeInteger(version) || version <= 0 || typeof execute !== "function") {
      throw new Error("RPC methods need a positive integer version and an execute handler");
    }
    if (this.config) throw new Error("Cannot register RPC methods after initialization");
    if (this.methods.has(name)) throw new Error(`Duplicate RPC registration: ${name}`);
    this.methods.set(name, {
      declaration: {
        name,
        version,
        inputSchema: z.toJSONSchema(inputSchema, { target: "draft-7", io: "input" }),
        outputSchema: z.toJSONSchema(outputSchema, { target: "draft-7", io: "output" }),
      },
      async execute(input, ctx) {
        const parsed = await inputSchema.safeParseAsync(input).catch(() => { throw failed(); });
        if (!parsed.success) throw invalidInput();
        try {
          ctx.signal.throwIfAborted();
          const result = await execute(parsed.data, ctx);
          return jsonValue.parse(await outputSchema.parseAsync(result));
        } catch {
          // Even a handler-thrown HostRPCError must not choose a public code or message.
          throw failed();
        }
      },
    });
  }

  readonly dispatch = async (method: string, params: unknown, signal: AbortSignal): Promise<unknown> => {
    if (method === "extension.initialize" && !this.started) {
      this.started = true;
      try {
        const init = params as InitializeParams;
        if (init.extension.host && init.extension.host !== "runner") throw failed();
        const metadata = await this.initializeMetadata(init, signal);
        if (metadata.host && metadata.host !== "runner") throw failed();
        signal.throwIfAborted();
        this.config = extensionConfig(init);
        return {
          ...metadata,
          rpcMethods: [...this.methods.values()].map(({ declaration }) => declaration),
          tools: [], commands: [], shortcuts: [], subscriptions: [],
        } satisfies InitializeResult;
      } catch {
        throw failed();
      }
    }
    if (method !== "extension.rpc.execute") {
      throw new HostRPCError({ code: -32601, message: "Unknown JSON-RPC method" });
    }
    const parsed = request.safeParse(params);
    if (!parsed.success || !this.config) throw invalidInput();
    const { name, version, input, context } = parsed.data;
    const rpc = this.methods.get(name);
    if (!rpc || rpc.declaration.version !== version) throw invalidInput();
    return rpc.execute(input, { ...context, config: this.config, signal });
  };
}
