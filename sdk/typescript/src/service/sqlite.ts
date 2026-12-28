import { join } from "node:path";
import type { z } from "zod";

import { checkScope, environment, forbidden, identifier, type ServiceContext } from "./context.js";

export interface KeyValueStore {
  get<T>(key: string, schema: z.ZodType<T>): T | undefined;
  get(key: string): unknown;
  set(key: string, value: unknown): void;
  delete(key: string): boolean;
}

export interface ServiceDatabase {
  scope(ctx: ServiceContext): { readonly user: KeyValueStore; readonly project: KeyValueStore };
  close(): void;
}

/** Open this plugin's own JSON key/value database. Requires Node.js 22.13+. */
export async function sqlite(): Promise<ServiceDatabase> {
  const env = environment();
  const { DatabaseSync } = await import("node:sqlite").catch((cause) => {
    throw new Error("sqlite() requires Node.js 22.13 or later with node:sqlite", { cause });
  });
  const db = new DatabaseSync(join(env.dataDir, "kv.sqlite"));
  try {
    db.exec(`CREATE TABLE IF NOT EXISTS kv (
      user_id TEXT NOT NULL, project_id TEXT NOT NULL, key TEXT NOT NULL, value TEXT NOT NULL,
      PRIMARY KEY (user_id, project_id, key)
    ) WITHOUT ROWID`);
    const where = "WHERE user_id = ? AND project_id = ? AND key = ?";
    const read = db.prepare("SELECT value FROM kv " + where);
    const remove = db.prepare("DELETE FROM kv " + where);
    const write = db.prepare(`INSERT INTO kv (user_id, project_id, key, value) VALUES (?, ?, ?, ?)
      ON CONFLICT (user_id, project_id, key) DO UPDATE SET value = excluded.value`);

    function store(user: string, project: string): KeyValueStore {
      return {
        get(key: string, schema?: z.ZodType) {
          const row = read.get(user, project, identifier.parse(key));
          if (!row) return undefined;
          const value: unknown = JSON.parse(row.value as string);
          return schema ? schema.parse(value) : value;
        },
        set(key, value) {
          const json = JSON.stringify(value);
          if (json === undefined) throw new Error("Expected a JSON value");
          write.run(user, project, identifier.parse(key), json);
        },
        delete(key) {
          return remove.run(user, project, identifier.parse(key)).changes !== 0;
        },
      };
    }

    return {
      scope(ctx) {
        checkScope(ctx, env);
        return {
          // An empty project ID is reserved for the user-wide namespace.
          user: store(ctx.userId, ""),
          get project() {
            if (!ctx.projectId) throw forbidden();
            return store(ctx.userId, ctx.projectId);
          },
        };
      },
      close: () => db.close(),
    };
  } catch (error) {
    db.close();
    throw error;
  }
}
