import type ReactType from 'react';
import type { z } from 'zod';
import {
  basename,
  child,
  client,
  formatSize,
  hint,
  type Match,
  type Page,
  parent,
  type Query,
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

  // A request belongs to a mounted path or query. Keep completed data when hidden, but
  // abort work on hide, supersession, refresh or a new workspace snapshot.
  function useRequest<T>(visible: boolean, load: (signal: AbortSignal) => Promise<T>, delay = 0) {
    const [result, setResult] = useState<{ data?: T; error?: string } | null>(null);
    useEffect(() => {
      if (!visible || result) return;
      const controller = new AbortController();
      const { signal } = controller;
      const start = () =>
        load(signal).then(
          (data) => {
            if (!signal.aborted) setResult({ data });
          },
          (error) => {
            if (!signal.aborted) setResult({ error: hint(error) });
          }
        );
      const timer = delay ? window.setTimeout(start, delay) : undefined;
      if (!delay) start();
      return () => {
        window.clearTimeout(timer);
        controller.abort();
      };
    }, [visible, result, load, delay]);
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

  // Editing a filter should not rebuild every expanded folder in the hidden tree.
  const BrowserTree = React.memo(Folder, (prev, next) => !prev.tree.visible && !next.tree.visible);

  function SearchResults({
    runner,
    query,
    visible,
    hidden,
    selected,
    open,
  }: {
    runner: Runner;
    query: Query;
    visible: boolean;
    hidden: boolean;
    selected: Match;
    open: (match: Match) => void;
  }) {
    const load = useCallback(
      (signal: AbortSignal) => files.search(runner, query, hidden, signal),
      [runner, query, hidden]
    );
    const { data, error, retry } = useRequest(visible, load, 150);
    if (!data) return <Status error={error} retry={retry} />;
    const count = data.matches.length;
    return (
      <>
        <output className={styles.note}>
          {count ? `${count} ${count === 1 ? 'match' : 'matches'}` : 'No matches'}
          {data.limited && ' · Partial results. Narrow your search.'}
        </output>
        <ul className={styles.list}>
          {data.matches.map(({ path, line, snippet }) => (
            <li key={`${line ?? 0}:${path}`}>
              <button
                type="button"
                className={styles.row}
                data-entry={path}
                title={line ? `${path}:${line}` : path}
                aria-current={(selected.path === path && selected.line === line) || undefined}
                onClick={() => open({ path, line })}
              >
                <Icon name={fileIcon(basename(path))} />
                <span className={styles.result}>
                  <span className={styles.location}>
                    <span className={styles.path}>
                      <bdi>{path}</bdi>
                    </span>
                    {line && <small>:{line}</small>}
                  </span>
                  {snippet && <code dir="auto">{snippet}</code>}
                </span>
              </button>
            </li>
          ))}
        </ul>
      </>
    );
  }

  function TextPreview({ text, wrap, line }: { text: string; wrap: boolean; line?: number }) {
    const mark = useRef<HTMLElement>(null);
    const contents = React.useMemo(() => {
      if (!line) return text;
      let start = 0;
      for (let i = 1; i < line; i++) {
        start = text.indexOf('\n', start) + 1;
        if (!start) return text;
      }
      const next = text.indexOf('\n', start);
      const end = next < 0 ? text.length : next;
      return (
        <>
          {text.slice(0, start)}
          <mark ref={mark}>{text.slice(start, end)}</mark>
          {text.slice(end)}
        </>
      );
    }, [text, line]);
    useLayoutEffect(() => {
      mark.current?.scrollIntoView?.({ block: 'center', inline: 'nearest' });
    }, [contents, wrap]);
    const gutter = React.useMemo(() => {
      if (wrap) return null;
      const lines = (text.match(/\n/g)?.length ?? 0) + (text.endsWith('\n') ? 0 : 1);
      return Array.from({ length: lines }, (_, i) => i + 1).join('\n');
    }, [text, wrap]);
    return (
      // biome-ignore lint/a11y/noNoninteractiveTabindex: Make the scrollable source keyboard-accessible.
      <section className={styles.text} data-wrap={wrap} tabIndex={0} aria-label="File contents">
        {gutter && <pre aria-hidden="true">{gutter}</pre>}
        <pre>{contents}</pre>
      </section>
    );
  }

  function Preview({
    runner,
    path,
    line,
    searching,
    insertText,
    visible,
    mobile,
    full,
    toggle,
    close,
  }: {
    runner: Runner;
    path: string;
    line?: number;
    searching: boolean;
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
          {mobile && (
            <Tool
              label={searching ? 'Back to results' : 'Back to folder'}
              icon="back"
              onClick={close}
            />
          )}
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
            <TextPreview text={data.text} wrap={wrap} line={line} />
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
    const [browsed, setBrowsed] = useState('');
    const [query, setQuery] = useState<Query | null>(null);
    const [hit, setHit] = useState<Match>({ path: '' });
    const [full, setFull] = useState(false);
    const list = useRef<HTMLElement>(null);
    const results = useRef<HTMLElement>(null);
    const nameField = useRef<HTMLInputElement>(null);
    const restoreFocus = useRef<HTMLElement | null>(null);
    const searching = !!query;
    const active = searching ? results : list;
    const file = searching ? hit.path : browsed;
    const previewOnly = !!file && (mobile || full);
    const selected = browsed || folder;

    useEffect(() => {
      const resize = () => setMobile(media.matches);
      media?.addEventListener?.('change', resize);
      return () => media?.removeEventListener?.('change', resize);
    }, [media]);
    useLayoutEffect(() => {
      if (searching) nameField.current?.focus();
    }, [searching]);
    useLayoutEffect(() => {
      if (file && mobile) active.current?.nextElementSibling?.querySelector('button')?.focus();
      if (file && !previewOnly) {
        active.current?.querySelector('[aria-current]')?.scrollIntoView?.({ block: 'nearest' });
      }
      restoreFocus.current?.focus();
      restoreFocus.current = null;
    }, [file, hit.line, mobile, previewOnly, active]);

    function go(path: string) {
      setBrowsed('');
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
      setBrowsed(path);
    }
    function closePreview() {
      restoreFocus.current =
        active.current?.querySelector<HTMLButtonElement>('[aria-current]') ?? null;
      if (query) {
        setHit({ path: '' });
        setFull(false);
      } else go(folder);
    }
    function resetResults() {
      setHit({ path: '' });
      setFull(false);
      if (results.current) results.current.scrollTop = 0;
    }
    function updateQuery(patch: Partial<Query>) {
      setQuery((current) => current && { ...current, ...patch });
      if (patch.regex === undefined || query?.content) resetResults();
    }
    function toggleSearch() {
      setQuery(query ? null : { name: '', content: '', regex: false });
      resetResults();
    }
    function shortcuts(event: ReactType.KeyboardEvent<HTMLElement>) {
      if (event.altKey || event.ctrlKey || event.metaKey || event.nativeEvent.isComposing) return;
      const input = (event.target as HTMLElement).tagName === 'INPUT';
      if (event.key === 'Escape' && query) {
        if (file) closePreview();
        else {
          restoreFocus.current = list.current;
          toggleSearch();
        }
      } else if (event.key === '/' && !input) {
        if (!query) toggleSearch();
        else nameField.current?.focus();
      } else if (input && (event.key === 'ArrowDown' || event.key === 'Enter')) {
        const first = results.current?.querySelector<HTMLButtonElement>('[data-entry]');
        first?.focus();
        if (event.key === 'Enter') first?.click();
      } else return;
      event.preventDefault();
      event.stopPropagation();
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
      if (query) resetResults();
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
          if (query) nameField.current?.focus();
          else if (mobile) go(parent(folder));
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
      visible: visible && !previewOnly && !query,
      hidden,
      expanded,
      selected,
      openFolder,
      openFile,
    };
    const root = mobile ? folder : '.';
    return (
      <section className={styles.panel} aria-label="Files" onKeyDown={shortcuts}>
        <header className={styles.bar}>
          <h2>{query ? 'Search files' : 'Files'}</h2>
          {!query && !mobile && expanded.size > 0 && (
            <Tool
              label="Collapse folders"
              icon="collapse"
              onClick={() => {
                setExpanded(new Set());
                go('.');
              }}
            />
          )}
          <Tool
            label={query ? 'Close search' : 'Search files'}
            title={query ? 'Close search (Esc)' : 'Search files (/)'}
            icon={query ? 'close' : 'search'}
            onClick={toggleSearch}
          />
          <Tool label="Show hidden files" icon="hidden" pressed={hidden} onClick={toggleHidden} />
          <Tool
            label="Refresh files"
            icon="refresh"
            onClick={() => {
              setRevision(revision + 1);
              if (query) resetResults();
            }}
          />
        </header>
        {query ? (
          !previewOnly && (
            <fieldset className={styles.filters} aria-label="Search files">
              <input
                type="search"
                ref={nameField}
                aria-label="File name or glob"
                placeholder="File name or glob, e.g. *.ts"
                spellCheck={false}
                autoComplete="off"
                autoCapitalize="off"
                maxLength={256}
                value={query.name}
                onChange={(event) => updateQuery({ name: event.target.value })}
              />
              <div>
                <input
                  type="search"
                  aria-label="File contents"
                  placeholder={query.regex ? 'Regular expression' : 'Text in files'}
                  title="Search the first 128 KiB of each text file"
                  spellCheck={false}
                  autoComplete="off"
                  autoCapitalize="off"
                  maxLength={256}
                  value={query.content}
                  onChange={(event) => updateQuery({ content: event.target.value })}
                />
                <Tool
                  icon="regex"
                  label="Use regular expression"
                  pressed={query.regex}
                  onClick={() => updateQuery({ regex: !query.regex })}
                />
              </div>
            </fieldset>
          )
        ) : (
          <div className={styles.folderBar}>
            <Breadcrumbs cwd={cwd} folder={folder} go={jump} />
            {!file && folder !== '.' && (
              <PathActions key={folder} path={folder} insertText={insertText} />
            )}
          </div>
        )}
        <nav
          ref={list}
          className={styles.tree}
          aria-label="Workspace files"
          tabIndex={-1}
          hidden={previewOnly || searching}
          onKeyDown={navigate}
        >
          <BrowserTree key={[revision, hidden, mobile, root].join(':')} path={root} tree={tree} />
        </nav>
        {query && (
          <nav
            ref={results}
            className={styles.tree}
            aria-label="Search results"
            hidden={previewOnly}
            onKeyDown={navigate}
          >
            {query.name || query.content ? (
              <SearchResults
                key={JSON.stringify([
                  revision,
                  hidden,
                  query.name,
                  query.content,
                  query.content && query.regex,
                ])}
                runner={runner}
                query={query}
                hidden={hidden}
                visible={visible && !previewOnly}
                selected={hit}
                open={setHit}
              />
            ) : (
              <output className={styles.note}>
                Search by name, text or both. Text search checks the first 128 KiB of each file.
              </output>
            )}
          </nav>
        )}
        {file && (
          <Preview
            key={`${revision}:${file}`}
            path={file}
            line={hit.line}
            searching={searching}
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
