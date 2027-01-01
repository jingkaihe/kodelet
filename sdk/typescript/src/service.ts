/** Node-only stdio services for trusted web plugins. */
import { z } from "zod";

import { validRPCMethodName } from "./plugin-names.js";
import { contextFor, environment, ServiceError, type ServiceContext } from "./service/context.js";
import { serve } from "./service/stdio.js";

export { z };
export { conflict, forbidden, type ServiceContext } from "./service/context.js";
export { sqlite, type KeyValueStore, type ServiceDatabase } from "./service/sqlite.js";

const params = z.object({ input: z.unknown().optional(), context: z.unknown() });

type Method = (input: unknown, ctx: ServiceContext, close: () => Promise<void>) => Promise<unknown>;

class Service {
  readonly #methods = new Map<string, Method>();

  /** Register a synchronous or asynchronous handler for the schema's parsed output. */
  method<S extends z.ZodType>(
    name: string,
    schema: S,
    handler: (input: z.output<S>, ctx: ServiceContext) => unknown,
  ): void {
    if (!validRPCMethodName(name)) throw new Error("Invalid service method name");
    if (this.#methods.has(name)) throw new Error(`Duplicate service method: ${name}`);
    this.#methods.set(name, async (input, ctx, close) => {
      const parsed = await schema.safeParseAsync(input);
      if (!parsed.success) throw new ServiceError(-32602, "Invalid input");
      ctx.signal.throwIfAborted();
      try {
        return await handler(parsed.data, ctx);
      } finally {
        await close();
      }
    });
  }

  static async run(service: Service): Promise<void> {
    const env = environment();
    await serve(async (name, value, exchange) => {
      const parsed = params.safeParse(value);
      if (!parsed.success) throw new ServiceError(-32602, "Invalid params");
      const { input = {}, context } = parsed.data;
      const ctx = contextFor(context, env, exchange);
      const method = service.#methods.get(name);
      if (!method) throw new ServiceError(-32601, "Method not found");
      const result = await method(input, ctx, exchange.close);
      ctx.signal.throwIfAborted();
      return result;
    });
  }
}

export type { Service };

export function defineService(): Service {
  return new Service();
}

/** Process one authenticated call at a time until the daemon closes stdin. */
export const runService = Service.run;
