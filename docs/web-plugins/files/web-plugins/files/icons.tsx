import type ReactType from 'react';
import type { Entry } from './client';
import styles from './files.module.css';

const paths = {
  right: 'm9 6 6 6-6 6',
  down: 'm6 9 6 6 6-6',
  back: 'm10 5-7 7 7 7M3 12h18',
  close: 'M6 6l12 12M6 18 18 6',
  expand: 'M9 4H4v5M15 4h5v5M4 15v5h5M20 15v5h-5',
  shrink: 'M4 9h5V4M20 9h-5V4M9 20v-5H4M15 20v-5h5',
  refresh: 'M20 10a8 8 0 1 0-.5 5M20 4v6h-6',
  search: 'M17 10a7 7 0 1 1-14 0 7 7 0 1 1 14 0Zm-2 5 6 6',
  regex: 'M14 3v12M9 6l10 6M9 12l10-6M6 18a1 1 0 1 1-2 0 1 1 0 1 1 2 0Z',
  hidden: 'M2 12q10-15 20 0-10 15-20 0ZM15 12a3 3 0 1 1-6 0 3 3 0 1 1 6 0Z',
  collapse: 'M4 16V5q0-1 1-1h11M9 8h10q1 0 1 1v10q0 1-1 1H9q-1 0-1-1V9q0-1 1-1ZM11 14h6',
  folder: 'M3 7V6q0-2 2-2h5l2 2h7q2 0 2 2v10q0 2-2 2H5q-2 0-2-2ZM3 9h18',
  open: 'M3 18V6q0-2 2-2h5l2 2h7q2 0 2 2M3 18l2-7h17l-2 7q-.5 2-2 2H5q-2 0-2-2Z',
  file: 'M5 4q0-2 2-2h7l5 5v13q0 2-2 2H7q-2 0-2-2ZM13 2v6h6M9 12h6M9 16h4',
  code: 'm7 7-5 5 5 5M17 7l5 5-5 5M14 4l-4 16',
  data: 'M9 3H8q-2 0-2 3v3q0 3-3 3 3 0 3 3v3q0 3 2 3h1M15 3h1q2 0 2 3v3q0 3 3 3-3 0-3 3v3q0 3-2 3h-1',
  image: 'M5 4h14q2 0 2 2v12q0 2-2 2H5q-2 0-2-2V6q0-2 2-2ZM3 17l6-6 5 5 3-3 4 4M15 9h.1',
  book: 'M12 6Q7 3 2 5v14q5-2 10 1 5-3 10-1V5Q17 3 12 6Zm0 0v14',
  symlink: 'M5 18v-4q0-7 7-7h8m-5-5 5 5-5 5',
  special: 'm12 3 9 5v9l-9 5-9-5V8Zm0 19v-9l9-5M3 8l9 5',
  copy: 'M7 15H5q-2 0-2-2V5q0-2 2-2h8q2 0 2 2v2M11 9h8q2 0 2 2v8q0 2-2 2h-8q-2 0-2-2v-8q0-2 2-2Z',
  insert: 'M5 3h14q2 0 2 2v11q0 2-2 2h-9l-5 4v-4q-2 0-2-2V5q0-2 2-2ZM8 10.5h8M12 7v7',
  check: 'm4 12 5 5L20 6',
  wrap: 'M3 5h18M3 10h14a4 4 0 1 1 0 8h-5m3-3-3 3 3 3M3 15h5',
  alert: 'M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0ZM12 7v6m0 3v.1',
};

export type SymbolName = keyof typeof paths;

export function fileIcon(name: string): SymbolName {
  if (/\.(c|cpp|css|go|h|html?|java|[mc]?[jt]sx?|kt|php|py|rb|rs|sh|swift|vue)$/i.test(name))
    return 'code';
  if (/\.(json|jsonl|toml|sql|ya?ml|xml)$/i.test(name)) return 'data';
  if (/\.(gif|jpe?g|png|svg|webp)$/i.test(name)) return 'image';
  if (/\.(md|mdx|rst)$/i.test(name)) return 'book';
  return 'file';
}

export function entryIcon(entry: Entry, open: boolean): SymbolName {
  if (entry.kind === 'directory') return open ? 'open' : 'folder';
  return entry.kind === 'file' ? fileIcon(entry.name) : entry.kind;
}

export function makeIcon(React: typeof ReactType) {
  return React.memo(function Icon({ name }: { name: SymbolName }) {
    return (
      <svg
        aria-hidden="true"
        className={styles.icon}
        data-icon={name}
        viewBox="0 0 24 24"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.8"
        strokeLinecap="round"
        strokeLinejoin="round"
      >
        <path d={paths[name]} />
      </svg>
    );
  });
}
