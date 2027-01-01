import { isAbsolute } from "node:path";
import { z } from "zod";

import { pluginNamePattern } from "../plugin-names.js";

export function environment() {
  const plugin = process.env.KODELET_PLUGIN_NAME;
  const dataDir = process.env.KODELET_PLUGIN_DATA_DIR;
  if (!plugin || !pluginNamePattern.test(plugin)) {
    throw new Error("Expected a valid KODELET_PLUGIN_NAME");
  }
  if (!dataDir || !isAbsolute(dataDir)) {
    throw new Error("Expected an absolute KODELET_PLUGIN_DATA_DIR");
  }
  return { plugin, dataDir };
}

export class ServiceError extends Error {
  constructor(readonly code: number, message: string) {
    super(message);
  }
}

/** Only pass text safe for the authenticated caller to read. */
export function conflict(message: string): Error {
  const safe = message.replace(/[\p{Cc}\p{Cs}]/gu, " ").trim();
  return new ServiceError(-32009, safe && Buffer.byteLength(safe) <= 512 ? safe : "Conflict");
}

export function forbidden(): Error {
  return new ServiceError(-32003, "Forbidden");
}

// Don't normalize identities or let malformed UTF-16 collapse to the same SQLite key.
export const identifier = z.string().min(1).refine((s) => s === s.trim() && !/[\p{Cc}\p{Cs}]/u.test(s));
const identity = z.object({
  userId: identifier,
  roles: z.array(identifier).readonly(),
  projectId: identifier.optional(),
  plugin: z.string(),
});
const caller = identity.extend({
  runner: z.unknown().optional(),
  runnerConcurrency: z.int().positive().default(1),
});

export type ServiceContext = Readonly<z.output<typeof identity> & {
  dataDir: string;
  signal: AbortSignal;
  /** Only for a bound workspace. Independent calls may overlap; await them before returning. */
  runner?: Readonly<{ call(method: string, input: unknown): Promise<unknown> }>;
}>;

const authenticated = new WeakSet<ServiceContext>();

export function contextFor(
  value: unknown,
  env: ReturnType<typeof environment>,
  { signal, runner }: { signal: AbortSignal; runner: (limit: number) => ServiceContext["runner"] },
): ServiceContext {
  const parsed = caller.safeParse(value);
  if (!parsed.success || parsed.data.plugin !== env.plugin) throw forbidden();
  const { runnerConcurrency, ...scope } = parsed.data;
  const ctx = Object.freeze({
    ...scope,
    dataDir: env.dataDir,
    signal,
    runner: scope.runner === true ? runner(runnerConcurrency) : undefined,
  });
  authenticated.add(ctx);
  return ctx;
}

export function checkScope(ctx: ServiceContext, env: ReturnType<typeof environment>): void {
  if (!authenticated.has(ctx) || ctx.plugin !== env.plugin || ctx.dataDir !== env.dataDir) throw forbidden();
}
