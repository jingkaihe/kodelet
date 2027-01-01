// Read-only runner companion for Files. Content search uses Kodelet's ripgrep.
import { spawnSync } from 'node:child_process';
import {
  accessSync,
  closeSync,
  constants,
  fstatSync,
  opendirSync,
  openSync,
  readSync,
} from 'node:fs';
import { homedir } from 'node:os';
import { setImmediate } from 'node:timers/promises';
import { defineExtension, z } from 'kodelet';

const textLimit = 128 * 1024;
const pageSize = 200;
export const limits = {
  folderEntries: 20_000,
  searchEntries: 50_000,
  searchBytes: 64 * 1024 * 1024,
  searchTime: 3000,
  batchBytes: 2 * 1024 * 1024,
  matches: 100,
};
const skippedFolders = new Set(['.git', '.hg', '.svn', '__pycache__', 'node_modules']);

// --- Opening files without following links ---

const linux = process.platform === 'linux';
const { O_DIRECTORY, O_NOCTTY, O_NOFOLLOW, O_NONBLOCK, O_RDONLY } = constants;
const reading = O_RDONLY | O_NONBLOCK | O_NOCTTY;
// Node doesn't name these flags. Passing through a folder needs search permission, not read.
const passing = O_DIRECTORY | (linux ? 0x200000 /* O_PATH */ : 0x40000000); /* O_EXEC */
const noLinks = linux ? O_NOFOLLOW : 0x20000000; /* O_NOFOLLOW_ANY */

// Linux can open a name inside a folder that's already open, so replacing the folder with a link
// has no effect. macOS can't, but its flag refuses a link anywhere in the path. Only listing a
// folder there takes no flags, so a link that replaces it at that moment is followed.
const inside = ({ fd, path }, name) => (linux ? `/proc/self/fd/${fd}` : path) + '/' + name;

function open(folder, name, flags) {
  return { fd: openSync(inside(folder, name), flags | noLinks), path: folder.path + '/' + name };
}

export function openFolder(root, parts) {
  // Kodelet shortens these paths on macOS, where they are links.
  const path = linux ? root : root.replace(/^(?=\/(tmp|var)(\/|$))/, '/private');
  const names = [...path.split('/').filter(Boolean), ...parts];
  let folder = { fd: openSync('/', reading | O_DIRECTORY), path: '' };
  for (const [index, name] of names.entries()) {
    const parent = folder;
    try {
      folder = open(parent, name, index + 1 < names.length ? passing : reading | O_DIRECTORY);
    } finally {
      closeSync(parent.fd);
    }
  }
  return folder;
}

function* entriesOf(folder) {
  const entries = opendirSync(inside(folder, '.'));
  try {
    for (let entry = entries.readSync(); entry; entry = entries.readSync()) yield entry;
  } finally {
    entries.closeSync();
  }
}

// Node replaces the bytes of a name that isn't UTF-8, so it can't be opened.
const isUnreadable = (name) => name.includes('\uFFFD');

// --- Methods ---

const compare = (a, b) => (a < b ? -1 : a > b ? 1 : 0);
const compareNames = (a, b) => compare(a.toLowerCase(), b.toLowerCase()) || compare(a, b);

function kindOf(entry) {
  if (entry.isSymbolicLink()) return 'symlink';
  if (entry.isDirectory()) return 'directory';
  return entry.isFile() ? 'file' : 'special';
}

export function list(root, { path, cursor, hidden }) {
  const folder = openFolder(root, path === '.' ? [] : path.split('/'));
  const rows = [];
  try {
    let count = 0;
    for (const entry of entriesOf(folder)) {
      // Don't sort a partial list as if it were complete.
      if (++count > limits.folderEntries) return { error: 'too_many' };
      if (isUnreadable(entry.name) || (!hidden && entry.name.startsWith('.'))) continue;
      rows.push({ name: entry.name, kind: kindOf(entry) });
    }
  } finally {
    closeSync(folder.fd);
  }
  const isFolder = ({ kind }) => Number(kind === 'directory');
  rows.sort((a, b) => isFolder(b) - isFolder(a) || compareNames(a.name, b.name));
  const end = Number(cursor) + pageSize;
  const entries = rows.slice(Number(cursor), end);
  return end < rows.length ? { entries, nextCursor: String(end) } : { entries };
}

export function preview(folder, name) {
  const { fd } = open(folder, name, reading);
  try {
    const info = fstatSync(fd);
    if (!info.isFile()) return { error: 'unsupported' };
    const { size } = info;
    const data = Buffer.allocUnsafe(textLimit + 1);
    const length = readSync(fd, data, 0, data.length, null);
    const truncated = length > textLimit;
    let text;
    try {
      // Streaming leaves out a character that the limit cuts in two.
      text = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(
        data.subarray(0, Math.min(length, textLimit)),
        { stream: truncated }
      );
    } catch {
      return { binary: true, size };
    }
    return text.includes('\0') ? { binary: true, size } : { binary: false, size, text, truncated };
  } finally {
    closeSync(fd);
  }
}

function read(root, { path }) {
  const parents = path.split('/');
  const name = parents.pop();
  const folder = openFolder(root, parents);
  try {
    return preview(folder, name);
  } finally {
    closeSync(folder.fd);
  }
}

/** Matches without a regular expression, which some patterns could make very slow. */
function matchesGlob(items, glob, star, same) {
  let item = 0;
  let next = 0;
  let retry;
  while (item < items.length) {
    if (glob[next] === star) {
      retry = { item, next: ++next };
    } else if (next < glob.length && same(items[item], glob[next])) {
      item++;
      next++;
    } else if (retry) {
      item = ++retry.item;
      next = retry.next;
    } else {
      return false;
    }
  }
  return glob.slice(next).every((part) => part === star);
}

const matchesPart = (name, glob) =>
  matchesGlob([...name], [...glob], '*', (char, wanted) => wanted === '?' || char === wanted);

function matchesName(path, pattern) {
  const name = path.toLowerCase();
  if (!/[*?]/.test(pattern)) return name.includes(pattern);
  if (!pattern.includes('/')) return matchesPart(name.slice(name.lastIndexOf('/') + 1), pattern);
  return matchesGlob(name.split('/'), pattern.split('/'), '**', matchesPart);
}

// Never look in the workspace or on PATH.
function ripgrep() {
  return [
    '/usr/libexec/kodelet/rg',
    homedir() + '/.kodelet/bin/rg',
    '/usr/bin/rg',
    '/usr/local/bin/rg',
    '/opt/homebrew/bin/rg',
  ].find((path) => {
    try {
      accessSync(path, constants.X_OK);
      return true;
    } catch {
      return false;
    }
  });
}

/** Returns the matching lines of a batch of files, or nothing if it takes too long. */
function grep(rg, { content, regex }, files) {
  const input = Buffer.concat(files.map(({ data }) => data));
  // rg reads only these previews, never a path or the user's settings.
  const options = ['--no-config', '--encoding=none', '--crlf', '--no-heading', '--no-filename'];
  options.push('--color=never', '-inb', '--column', '--max-columns=1', '--regex-size-limit=1M');
  options.push('--max-count=' + (limits.matches + 1), ...(regex ? [] : ['--fixed-strings']));
  const { status, stdout } = spawnSync(rg, [...options, '-e', content, '-'], {
    input,
    stdio: ['pipe', 'pipe', 'ignore'],
    timeout: 1000,
  });
  if (status === null) return undefined;
  if (status > 1) throw Object.assign(new Error('Invalid pattern'), { code: 'INVALID_PATTERN' });

  const matches = [];
  let index = 0;
  let fileStart = 0;
  for (const [, column, offset] of stdout.toString('latin1').matchAll(/^\d+:(\d+):(\d+):/gm)) {
    const start = Number(offset);
    while (fileStart + files[index].data.length <= start) fileStart += files[index++].data.length;
    let line = 1;
    for (let at = input.indexOf('\n', fileStart); at < start; at = input.indexOf('\n', at + 1))
      line++;
    // Keep the match in view when the line is long. This can cut characters at either end.
    const hit = start + Number(column) - 1;
    const end = Math.min(input.indexOf('\n', start), hit + 144);
    const snippet = input.toString('utf8', Math.max(start, hit - 48), end);
    matches.push({
      path: files[index].path,
      line,
      snippet: snippet.replace(/^\uFFFD+|\uFFFD+$/g, '').trim(),
    });
  }
  return matches;
}

export async function search(root, query, signal) {
  const rg = query.content && ripgrep();
  if (query.content && !rg) return { error: 'no_rg' };
  const pattern = query.name?.toLowerCase() ?? '';
  const deadline = Date.now() + limits.searchTime;
  let entries = 0;
  let limited = false;

  async function* findFiles(folder, prefix, depth) {
    for (const entry of entriesOf(folder)) {
      if (++entries % 256 === 0) await setImmediate(); // Let a cancellation arrive.
      signal.throwIfAborted();
      if (entries > limits.searchEntries || Date.now() >= deadline) {
        limited = true;
        return;
      }
      if (!query.hidden && entry.name.startsWith('.')) continue;
      const path = prefix + entry.name;
      const isFolder = entry.isDirectory();
      if (isFolder ? skippedFolders.has(entry.name) : !entry.isFile()) continue;
      if (isUnreadable(path) || Buffer.byteLength(path) > 4096 || (isFolder && depth >= 48)) {
        limited = true;
      } else if (!isFolder) {
        if (matchesName(path, pattern)) yield { folder, name: entry.name, path };
      } else {
        let child;
        try {
          child = open(folder, entry.name, reading | O_DIRECTORY);
          yield* findFiles(child, path + '/', depth + 1);
        } catch (error) {
          if (!error.syscall) throw error;
          limited = true;
        } finally {
          if (child) closeSync(child.fd);
        }
      }
    }
  }

  async function* findLines(files) {
    let batch = [];
    let batchBytes = 0;
    let scanned = 0;
    for await (const { folder, name, path } of files) {
      let file;
      try {
        file = preview(folder, name);
      } catch {
        limited = true;
        continue;
      }
      scanned += Math.min(file.size ?? 0, textLimit);
      if (scanned > limits.searchBytes) {
        limited = true;
        break;
      }
      if (!file.text) continue;
      // Keep the last line of a file apart from the next file.
      const data = Buffer.from(file.text.endsWith('\n') ? file.text : file.text + '\n');
      batch.push({ path, data });
      batchBytes += data.length;
      if (batchBytes < limits.batchBytes && batch.length < 512) continue;
      const lines = grep(rg, query, batch);
      if (!lines) {
        limited = true;
        return;
      }
      yield* lines;
      batch = [];
      batchBytes = 0;
    }
    // This also checks the pattern if there were no files.
    const lines = grep(rg, query, batch);
    if (lines) yield* lines;
    else limited = true;
  }

  const matches = [];
  // Leaves room in the 1 MiB reply, since JSON can take six bytes for one.
  let budget = 128 * 1024;
  const folder = openFolder(root, []);
  try {
    const files = findFiles(folder, '', 0);
    for await (const { path, line, snippet } of query.content ? findLines(files) : files) {
      budget -= Buffer.byteLength(path + (snippet ?? ''));
      if (budget < 0 || matches.length === limits.matches) {
        limited = true;
        break;
      }
      matches.push(query.content ? { path, line, snippet } : { path });
    }
  } finally {
    closeSync(folder.fd);
  }
  matches.sort((a, b) => compareNames(a.path, b.path) || a.line - b.line);
  return { matches, limited };
}

// --- Registration ---

const failures = {
  ENOENT: 'missing',
  EACCES: 'denied',
  EPERM: 'denied',
  ELOOP: 'unsupported',
  ENOTDIR: 'unsupported',
  ENXIO: 'unsupported', // A socket, which macOS reports as the next one.
  'Unknown system error -102': 'unsupported',
  INVALID_PATTERN: 'invalid_pattern',
};
const failure = z.object({
  error: z.enum(['missing', 'denied', 'unsupported', 'too_many', 'invalid_pattern', 'no_rg']),
});

const relativePath = z.string().refine((path) => {
  if (!path.isWellFormed() || path.includes('\0') || Buffer.byteLength(path) > 4096) return false;
  return path === '.' || path.split('/').every((part) => !['', '.', '..'].includes(part));
});
const text = z
  .string()
  .max(256)
  .regex(/^[^\x00\r\n]+$/);

export default defineExtension((ext) => {
  function register(name, inputSchema, result, run) {
    ext.registerRPC({
      name,
      version: 1,
      inputSchema,
      outputSchema: z.union([result, failure]),
      async execute(input, { cwd, signal }) {
        try {
          return await run(cwd, input, signal);
        } catch (error) {
          if (!Object.hasOwn(failures, error.code)) throw error;
          return { error: failures[error.code] };
        }
      },
    });
  }

  register(
    'files.list',
    z.strictObject({
      path: relativePath,
      cursor: z
        .string()
        .regex(/^[1-9][0-9]{0,4}$/)
        .refine((cursor) => cursor % pageSize === 0 && cursor < limits.folderEntries)
        .default('0'),
      hidden: z.boolean().default(false),
    }),
    z.object({
      entries: z.array(
        z.object({
          name: z.string(),
          kind: z.enum(['directory', 'file', 'symlink', 'special']),
        })
      ),
      nextCursor: z.string().optional(),
    }),
    list
  );
  register(
    'files.read',
    z.strictObject({ path: relativePath.refine((path) => path !== '.') }),
    z.object({
      binary: z.boolean(),
      size: z.int(),
      text: z.string().optional(),
      truncated: z.boolean().optional(),
    }),
    read
  );
  register(
    'files.search',
    z
      .strictObject({
        name: text.optional(),
        content: text.optional(),
        regex: z.boolean().default(false),
        hidden: z.boolean().default(false),
      })
      .refine(({ name, content, regex }) => content || (name && !regex)),
    z.object({
      matches: z.array(
        z.object({
          path: z.string(),
          line: z.int().optional(),
          snippet: z.string().optional(),
        })
      ),
      limited: z.boolean(),
    }),
    search
  );
});
