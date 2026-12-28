/** Node-only stdio services for trusted web plugins. */
import { z } from "zod";

import { contextFor, environment, ServiceError, type ServiceContext } from "./service/context.js";
import { serve } from "./service/stdio.js";

export { z };
export { conflict, forbidden, type ServiceContext } from "./service/context.js";
export { sqlite, type KeyValueStore, type ServiceDatabase } from "./service/sqlite.js";

const methodName = z.string().regex(/^[A-Za-z][A-Za-z0-9_.-]{0,127}$/).refine((s) => !s.startsWith("rpc."));
const params = z.object({ input: z.unknown().optional(), context: z.unknown() });

type Method = (input: unknown, ctx: ServiceContext) => Promise<unknown>;

class Service {
  readonly #methods = new Map<string, Method>();

  /** Register a synchronous or asynchronous handler for the schema's parsed output. */
  method<S extends z.ZodType>(
    name: string,
    schema: S,
    handler: (input: z.output<S>, ctx: ServiceContext) => unknown,
  ): void {
    if (!methodName.safeParse(name).success) throw new Error("Invalid service method name");
    if (this.#methods.has(name)) throw new Error(`Duplicate service method: ${name}`);
    this.#methods.set(name, async (input, ctx) => {
      const parsed = await schema.safeParseAsync(input);
      if (!parsed.success) throw new ServiceError(-32602, "Invalid input");
      ctx.signal.throwIfAborted();
      return handler(parsed.data, ctx);
    });
  }

  static async run(service: Service): Promise<void> {
    const env = environment();
    await serve(async (name, value) => {
      const parsed = params.safeParse(value);
      if (!parsed.success) throw new ServiceError(-32602, "Invalid params");
      const { input = {}, context } = parsed.data;
      const ctx = contextFor(context, env);
      const method = service.#methods.get(name);
      if (!method) throw new ServiceError(-32601, "Method not found");
      const result = await method(input, ctx);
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
