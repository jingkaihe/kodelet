import type ReactType from 'react';
import type { z } from 'zod';
import {
  basename,
  child,
  client,
  formatSize,
  hint,
  type Page,
  parent,
  type Runner,
} from './client';
import styles from './files.module.css';
import { entryIcon, fileIcon, makeIcon, type SymbolName } from './icons';

type PanelProps = {
  visible: boolean;
  insertText: (text: string) => boolean;
};

type Host = {
  React: typeof ReactType;
  z: typeof z;
  useWorkspace?: () => { key: string; cwd: string; runner?: Runner } | null;
  registerWorkspacePanel?: (panel: {
    id: string;
    title: string;
    icon: 'folder';
    component: ReactType.ComponentType<PanelProps>;
    requiresRunner: boolean;
    keepMounted: boolean;
  }) => void;
};

type Tree = {
  runner: Runner;
  mobile: boolean;
  visible: boolean;
  hidden: boolean;
  expanded: Set<string>;
  selected: string;
  openFolder: (path: string) => void;
  openFile: (path: string) => void;
};

export default function activate(api: Host) {
  const { React, useWorkspace, registerWorkspacePanel } = api;
  if (!useWorkspace || !registerWorkspacePanel) return;
  const { useCallback, useEffect, useLayoutEffect, useRef, useState } = React;
  const files = client(api.z);
  const Icon = makeIcon(React);

  // A request belongs to a mounted path. Keep completed data when hidden, but
  // abort work on hide, supersession, refresh or a new workspace snapshot.
  function useRequest<T>(visible: boolean, load: (signal: AbortSignal) => Promise<T>) {
    const [result, setResult] = useState<{ data?: T; error?: string } | null>(null);
    useEffect(() => {
      if (!visible || result) return;
      const controller = new AbortController();
      const { signal } = controller;
      load(signal).then(
        (data) => {
          if (!signal.aborted) setResult({ data });
        },
        (error) => {
          if (!signal.aborted) setResult({ error: hint(error) });
        }
      );
      return () => controller.abort();
    }, [visible, result, load]);
    return { ...result, retry: () => setResult(null) };
  }

  function Tool({
    label,
    title = label,
    icon,
    onClick,
    pressed,
  }: {
    label: string;
    title?: string;
    icon: SymbolName;
    onClick: () => void;
    pressed?: boolean;
  }) {
    return (
      <button
        type="button"
        className={styles.tool}
        title={title}
        aria-label={label}
        aria-pressed={pressed}
        onClick={onClick}
      >
        <Icon name={icon} />
      </button>
    );
  }

  function Status({ error, retry }: { error?: string; retry: () => void }) {
    return error ? (
      <div className={styles.error} role="alert">
        <Icon name="alert" />
        <div>
          {error}{' '}
          <button type="button" onClick={retry}>
            Try again
          </button>
        </div>
      </div>
    ) : (
      <output className={styles.note}>Loading…</output>
    );
  }

  function Folder({ path, tree }: { path: string; tree: Tree }) {
    const { runner, mobile, visible, hidden } = tree;
    const [previous, setPrevious] = useState<Page>({ entries: [] });
    const load = useCallback(
      (signal: AbortSignal) => files.list(runner, path, hidden, previous.nextCursor, signal),
      [runner, path, hidden, previous.nextCursor]
    );
    const { data, error, retry } = useRequest(visible, load);
    // A concurrent edit can move an entry across a page boundary.
    const entries = new Map(previous.entries.map((entry) => [entry.name, entry]));
    for (const entry of data?.entries ?? []) entries.set(entry.name, entry);

    return (
      <ul className={styles.list}>
        {Array.from(entries.values(), (entry) => {
          const item = child(path, entry.name);
          const folder = entry.kind === 'directory';
          const expanded = folder && !mobile && tree.expanded.has(item);
          const blocked =
            entry.kind === 'symlink' ? 'Symlink' : entry.kind === 'special' ? 'Special file' : '';
          return (
            <li key={entry.name}>
              <button
                type="button"
                className={styles.row}
                disabled={!!blocked}
                aria-label={blocked ? `${entry.name} ${blocked}` : undefined}
                title={item}
                data-entry={item}
                aria-expanded={folder && !mobile ? expanded : undefined}
                aria-current={tree.selected === item || undefined}
                onClick={() => (folder ? tree.openFolder(item) : tree.openFile(item))}
              >
                {!mobile && (
                  <span className={styles.branch}>
                    {folder && <Icon name={expanded ? 'down' : 'right'} />}
                  </span>
                )}
                <Icon name={entryIcon(entry, expanded)} />
                <bdi className={styles.label}>{entry.name}</bdi>
                {blocked && <small>{blocked}</small>}
                {mobile && folder && <Icon name="right" />}
              </button>
              {expanded && <Folder path={item} tree={tree} />}
            </li>
          );
        })}
        {!data && (
          <li>
            <Status error={error} retry={retry} />
          </li>
        )}
        {data && entries.size === 0 && (
          <li>
            <output className={styles.note}>{hidden ? 'Empty folder' : 'No visible files'}</output>
          </li>
        )}
        {data?.nextCursor && (
          <li>
            <button
              type="button"
              className={styles.more}
              onClick={() => {
                setPrevious({ entries: [...entries.values()], nextCursor: data.nextCursor });
                retry();
              }}
            >
              <Icon name="down" /> Load more
            </button>
          </li>
        )}
      </ul>
    );
  }

  function Breadcrumbs({
    cwd,
    folder,
    go,
  }: {
    cwd: string;
    folder: string;
    go: (path: string) => void;
  }) {
    const nav = useRef<HTMLElement>(null);
    useLayoutEffect(() => {
      if (nav.current) nav.current.scrollLeft = nav.current.scrollWidth;
    }, [folder]);
    const paths = ['.'];
    if (folder !== '.') {
      for (const part of folder.split('/')) paths.push(child(paths[paths.length - 1], part));
    }
    return (
      <nav ref={nav} className={styles.crumbs} aria-label="Folder path">
        {paths.map((path) => {
          const root = path === '.';
          const title = root ? cwd : path;
          return (
            <React.Fragment key={path}>
              {!root && <Icon name="right" />}
              <button
                type="button"
                title={title}
                aria-label={`Go to ${title}`}
                aria-current={path === folder ? 'location' : undefined}
                onClick={() => go(path)}
              >
                {root && <Icon name="open" />}
                <bdi>{root ? basename(cwd) || '/' : basename(path)}</bdi>
              </button>
            </React.Fragment>
          );
        })}
      </nav>
    );
  }

  function TextPreview({ text, wrap }: { text: string; wrap: boolean }) {
    const gutter = React.useMemo(() => {
      if (wrap) return null;
      const lines = (text.match(/\n/g)?.length ?? 0) + (text.endsWith('\n') ? 0 : 1);
      return Array.from({ length: lines }, (_, i) => i + 1).join('\n');
    }, [text, wrap]);
    return (
      // biome-ignore lint/a11y/noNoninteractiveTabindex: Make the scrollable source keyboard-accessible.
      <section className={styles.text} data-wrap={wrap} tabIndex={0} aria-label="File contents">
        {gutter && <pre aria-hidden="true">{gutter}</pre>}
        <pre>{text}</pre>
      </section>
    );
  }

  function Preview({
    runner,
    path,
    insertText,
    visible,
    mobile,
    full,
    toggle,
    close,
  }: {
    runner: Runner;
    path: string;
    insertText: PanelProps['insertText'];
    visible: boolean;
    mobile: boolean;
    full: boolean;
    toggle: () => void;
    close: () => void;
  }) {
    const load = useCallback(
      (signal: AbortSignal) => files.read(runner, path, signal),
      [runner, path]
    );
    const { data, error, retry } = useRequest(visible, load);
    const [wrap, setWrap] = useState(mobile);
    return (
      <section className={styles.preview} aria-label="File preview">
        <header className={styles.bar}>
          {mobile && <Tool label="Back to folder" icon="back" onClick={close} />}
          <Icon name={fileIcon(basename(path))} />
          <span className={styles.path} title={path}>
            <bdi>{path}</bdi>
          </span>
          <PathActions path={path} insertText={insertText} />
          {data && <small>{formatSize(data.size)}</small>}
          {data && !data.binary && data.text && (
            <Tool label="Wrap lines" icon="wrap" pressed={wrap} onClick={() => setWrap(!wrap)} />
          )}
          {!mobile && (
            <>
              <Tool
                label={full ? 'Restore preview' : 'Expand preview'}
                icon={full ? 'shrink' : 'expand'}
                onClick={toggle}
              />
              <Tool label="Close preview" icon="close" onClick={close} />
            </>
          )}
        </header>
        {!data ? (
          <Status error={error} retry={retry} />
        ) : data.binary || !data.text ? (
          <output className={styles.empty}>
            <Icon name={data.binary ? 'special' : 'file'} />
            {data.binary ? 'Binary file · No text preview' : 'Empty file'}
          </output>
        ) : (
          <>
            {data.truncated && (
              <output className={styles.limit}>Preview limited to the first 128 KiB</output>
            )}
            <TextPreview text={data.text} wrap={wrap} />
          </>
        )}
      </section>
    );
  }

  function PathActions({
    path,
    insertText,
  }: {
    path: string;
    insertText: PanelProps['insertText'];
  }) {
    const [status, setStatus] = useState('');
    const copied = status === 'Copied';
    const inserted = status === 'Inserted';
    const success = copied || inserted;
    useEffect(() => {
      if (!status) return;
      const timer = window.setTimeout(() => setStatus(''), success ? 1800 : 6000);
      return () => window.clearTimeout(timer);
    }, [status, success]);

    async function copy() {
      try {
        await navigator.clipboard.writeText(path);
        setStatus('Copied');
      } catch {
        setStatus('Copy manually:');
      }
    }
    function insert() {
      setStatus(insertText(path) === false ? 'Cannot insert here' : 'Inserted');
    }
    return (
      <div className={styles.actions}>
        <Tool
          label="Copy path"
          title="Copy relative path"
          icon={copied ? 'check' : 'copy'}
          onClick={copy}
        />
        <Tool
          label="Insert path"
          title="Insert relative path into the draft"
          icon={inserted ? 'check' : 'insert'}
          onClick={insert}
        />
        <output className={styles.feedback} data-success={success}>
          {status}
          {status === 'Copy manually:' && <bdi>{path}</bdi>}
        </output>
      </div>
    );
  }

  function Navigator({
    runner,
    cwd,
    visible,
    insertText,
  }: PanelProps & { runner: Runner; cwd: string }) {
    const [media] = useState(() => window.matchMedia?.('(max-width: 1023px)'));
    const [mobile, setMobile] = useState(media?.matches ?? false);
    const [hidden, setHidden] = useState(false);
    const [expanded, setExpanded] = useState(new Set<string>());
    const [revision, setRevision] = useState(0);
    const [folder, setFolder] = useState('.');
    const [file, setFile] = useState('');
    const [full, setFull] = useState(false);
    const list = useRef<HTMLElement>(null);
    const restoreFocus = useRef('');
    const previewOnly = !!file && (mobile || full);
    const selected = file || folder;

    useEffect(() => {
      const resize = () => setMobile(media.matches);
      media?.addEventListener?.('change', resize);
      return () => media?.removeEventListener?.('change', resize);
    }, [media]);
    useLayoutEffect(() => {
      if (file && mobile) list.current?.nextElementSibling?.querySelector('button')?.focus();
      if (file && !previewOnly) {
        list.current?.querySelector('[aria-current]')?.scrollIntoView?.({ block: 'nearest' });
      }
      if (restoreFocus.current) {
        const rows = list.current?.querySelectorAll<HTMLButtonElement>('[data-entry]');
        if (rows) [...rows].find((row) => row.dataset.entry === restoreFocus.current)?.focus();
        restoreFocus.current = '';
      }
    }, [file, mobile, previewOnly]);

    function go(path: string) {
      setFile('');
      setFull(false);
      setFolder(path);
      if (mobile && folder !== path && list.current) {
        list.current.scrollTop = 0;
        list.current.focus();
      }
    }
    function openFolder(path: string) {
      const next = new Set(expanded);
      if (!mobile && next.has(path)) {
        next.delete(path);
        go(parent(path));
      } else {
        next.add(path);
        go(path);
      }
      setExpanded(next);
    }
    function openFile(path: string) {
      setFolder(parent(path));
      setFile(path);
    }
    function closePreview() {
      restoreFocus.current = file;
      go(folder);
    }
    function jump(path: string) {
      go(path);
      if (!list.current) return;
      if (mobile || path === '.') list.current.scrollTop = 0;
      else {
        const rows = list.current.querySelectorAll<HTMLButtonElement>('[data-entry]');
        [...rows].find((row) => row.dataset.entry === path)?.focus();
      }
    }
    function toggleHidden() {
      setHidden(!hidden);
      if (hidden) {
        const dotted = (path: string) => path.split('/').some((part) => part.startsWith('.'));
        setExpanded(new Set([...expanded].filter((path) => !dotted(path))));
        if (dotted(selected)) go('.');
      }
    }
    function navigate(event: ReactType.KeyboardEvent<HTMLElement>) {
      const row = event.target as HTMLButtonElement;
      const path = row.dataset.entry;
      if (!path || event.altKey || event.metaKey || event.ctrlKey) return;
      const rows = [
        ...event.currentTarget.querySelectorAll<HTMLButtonElement>('[data-entry]:enabled'),
      ];
      const index = rows.indexOf(row);
      switch (event.key) {
        case 'Home':
          rows[0]?.focus();
          break;
        case 'End':
          rows.at(-1)?.focus();
          break;
        case 'ArrowUp':
          rows[index - 1]?.focus();
          break;
        case 'ArrowDown':
          rows[index + 1]?.focus();
          break;
        case 'ArrowRight':
          if (row.ariaExpanded === 'true') rows[index + 1]?.focus();
          else row.click();
          break;
        case 'ArrowLeft':
          if (mobile) go(parent(folder));
          else if (row.ariaExpanded === 'true') row.click();
          else rows.find((r) => r.dataset.entry === parent(path))?.focus();
          break;
        default:
          return;
      }
      event.preventDefault();
    }

    const tree = {
      runner,
      mobile,
      visible: visible && !previewOnly,
      hidden,
      expanded,
      selected,
      openFolder,
      openFile,
    };
    const root = mobile ? folder : '.';
    return (
      <section className={styles.panel} aria-label="Files">
        <header className={styles.bar}>
          <h2>Files</h2>
          {!mobile && expanded.size > 0 && (
            <Tool
              label="Collapse folders"
              icon="collapse"
              onClick={() => {
                setExpanded(new Set());
                go('.');
              }}
            />
          )}
          <Tool label="Show hidden files" icon="hidden" pressed={hidden} onClick={toggleHidden} />
          <Tool label="Refresh files" icon="refresh" onClick={() => setRevision(revision + 1)} />
        </header>
        <div className={styles.folderBar}>
          <Breadcrumbs cwd={cwd} folder={folder} go={jump} />
          {!file && folder !== '.' && (
            <PathActions key={folder} path={folder} insertText={insertText} />
          )}
        </div>
        <nav
          ref={list}
          className={styles.tree}
          aria-label="Workspace files"
          tabIndex={-1}
          hidden={previewOnly}
          onKeyDown={navigate}
        >
          <Folder key={[revision, hidden, mobile, root].join(':')} path={root} tree={tree} />
        </nav>
        {file && (
          <Preview
            key={`${revision}:${file}`}
            path={file}
            insertText={insertText}
            runner={runner}
            visible={visible}
            mobile={mobile}
            full={full}
            toggle={() => setFull(!full)}
            close={closePreview}
          />
        )}
      </section>
    );
  }

  registerWorkspacePanel({
    id: 'files',
    title: 'Files',
    icon: 'folder',
    requiresRunner: true,
    keepMounted: true,
    component: function FilesPanel(props) {
      const workspace = useWorkspace();
      return workspace?.runner ? (
        <Navigator key={workspace.key} {...props} runner={workspace.runner} cwd={workspace.cwd} />
      ) : null;
    },
  });
}
