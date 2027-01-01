import type { z } from 'zod';

export type Runner = {
  call(method: string, input: unknown, options?: { signal?: AbortSignal }): Promise<unknown>;
};

export type Query = { name: string; content: string; regex: boolean };
export type SearchInput = Partial<Query> & { hidden: boolean };
export type Match = { path: string; line?: number; snippet?: string };

// The same normalized input identifies a request and goes over the wire.
export function searchInput(query: Query | null, hidden: boolean): SearchInput | null {
  if (!query?.name && !query?.content) return null;
  const { name, content, regex } = query;
  return { hidden, ...(name && { name }), ...(content && { content, regex }) };
}

const hints = {
  missing: 'This item no longer exists. Refresh the folder to see what changed.',
  denied: 'The runner cannot read this item. Check its permissions.',
  unsupported: 'Files does not open links or special files.',
  too_many: 'This folder has more than 20,000 entries. Open a smaller workspace.',
  invalid_pattern:
    'Check your regular expression. Ripgrep does not support lookaround or backreferences.',
  no_rg: 'Content search needs ripgrep on the runner. You can still search by file name.',
  invalid_input: 'This path or page is invalid. Refresh the folder.',
  forbidden: 'You do not have permission to browse files on this runner.',
  stale_target: 'The workspace changed. Reconnect to the runner and reopen Files.',
  unavailable: 'Check the runner connection and make sure kodelet@files/files is installed there.',
  incompatible: 'Update the Files companion on this runner to match the web plugin.',
  busy: 'The runner is busy. Try again in a moment.',
  too_large: 'The runner response was too large.',
  timeout: 'The runner took too long to respond.',
  cancelled: 'The request was cancelled.',
  failed: 'Files could not read this item. Try refreshing the folder.',
};

// Do not display arbitrary messages, server payloads or validation errors.
export function hint(error: unknown) {
  const code = error && typeof error === 'object' && 'code' in error ? error.code : null;
  // The host's sanitized hints distinguish an offline runner from a missing
  // companion and an old runner from an old extension.
  if (
    (code === 'unavailable' || code === 'incompatible') &&
    error instanceof Error &&
    error.name === 'RunnerRPCError' &&
    error.message
  ) {
    return error.message[0].toUpperCase() + error.message.slice(1);
  }
  return typeof code === 'string' && Object.hasOwn(hints, code)
    ? hints[code as keyof typeof hints]
    : hints.failed;
}

export function client(zod: typeof z) {
  const encoder = new TextEncoder();
  const boundedText = (bytes: number) =>
    zod
      .string()
      .max(bytes)
      .refine((text) => encoder.encode(text).length <= bytes);
  const validName = (name: string) =>
    !!name && !/[/\0]/.test(name) && name !== '.' && name !== '..';
  const failure = zod.strictObject({
    error: zod.enum(['missing', 'denied', 'unsupported', 'too_many']),
  });
  const entry = zod.strictObject({
    name: zod.string().max(1024).refine(validName),
    kind: zod.enum(['directory', 'file', 'symlink', 'special']),
  });
  const listing = zod.union([
    failure,
    zod.strictObject({
      entries: zod.array(entry).max(200),
      nextCursor: zod
        .string()
        .regex(/^[1-9][0-9]{0,4}$/)
        .optional(),
    }),
  ]);
  const size = zod.int().nonnegative();
  const preview = zod.union([
    failure,
    zod.strictObject({ binary: zod.literal(true), size }),
    zod.strictObject({
      binary: zod.literal(false),
      size,
      text: boundedText(128 * 1024),
      truncated: zod.boolean(),
    }),
  ]);
  const pathMatch = zod.strictObject({
    path: boundedText(4096).refine((path) => path.split('/').every(validName)),
  });
  const lineMatch = pathMatch.extend({
    line: zod
      .int()
      .positive()
      .max(128 * 1024),
    snippet: zod.string().max(200),
  });
  const results = (match: typeof pathMatch | typeof lineMatch) =>
    zod.union([
      zod.strictObject({ limited: zod.boolean(), matches: zod.array(match).max(100) }),
      failure,
      zod.strictObject({ error: zod.enum(['invalid_pattern', 'no_rg']) }),
    ]);
  const byName = results(pathMatch);
  const byContent = results(lineMatch);

  return {
    async list(
      runner: Runner,
      path: string,
      hidden: boolean,
      cursor: string | undefined,
      signal: AbortSignal
    ) {
      const input = cursor ? { path, hidden, cursor } : { path, hidden };
      const page = listing.parse(await runner.call('files.list', input, { signal }));
      if ('error' in page) throw { code: page.error };
      if (
        page.nextCursor &&
        (+page.nextCursor !== Number(cursor ?? 0) + 200 || +page.nextCursor >= 20000)
      ) {
        throw new Error('Invalid cursor');
      }
      return page;
    },
    async read(runner: Runner, path: string, signal: AbortSignal) {
      const file = preview.parse(await runner.call('files.read', { path }, { signal }));
      if ('error' in file) throw { code: file.error };
      return file;
    },
    async search(runner: Runner, input: SearchInput, signal: AbortSignal) {
      const schema = input.content ? byContent : byName;
      const page = schema.parse(await runner.call('files.search', input, { signal }));
      if ('error' in page) throw { code: page.error };
      return page;
    },
  };
}

export type Page = Awaited<ReturnType<ReturnType<typeof client>['list']>>;
export type Entry = Page['entries'][number];

export function basename(path: string) {
  return path.slice(path.lastIndexOf('/') + 1);
}

export function parent(path: string) {
  return path.includes('/') ? path.slice(0, path.lastIndexOf('/')) : '.';
}

export function child(path: string, name: string) {
  return path === '.' ? name : `${path}/${name}`;
}

export function formatSize(bytes: number) {
  if (bytes < 1024) return bytes === 1 ? '1 byte' : `${bytes} bytes`;
  const units = ['KiB', 'MiB', 'GiB', 'TiB', 'PiB'];
  let unit = 0;
  let value = bytes / 1024;
  while (value >= 1024 && unit < units.length - 1) {
    unit++;
    value /= 1024;
  }
  return `${Number(value.toFixed(1))} ${units[unit]}`;
}
