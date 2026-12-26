import { ChevronRight } from 'lucide-react';
import React from 'react';
import { Link } from 'react-router';
import { useProjectWatch } from '../../features/chat/useProjectWatch';
import apiService from '../../services/api';
import type {
  Project,
  ProjectChange,
  ProjectChangedItem,
  ProjectCollection,
  ProjectItem,
  ProjectItemValue,
} from '../../types';
import { cn, formatCompactRelativeTime, showToast } from '../../utils';
import { SettingsDialog } from './SettingsDialog';

const CHANGES_SHOWN = 5;
const CONVERSATION_ACTOR = 'conversation:';

const plural = (count: number, noun: string) => `${count} ${noun}${count === 1 ? '' : 's'}`;

const itemTitle = (item: { id: string; data?: Record<string, unknown> }): string => {
  const title = item.data?.title ?? item.data?.name;
  return typeof title === 'string' && title ? title : item.id;
};

const describeItems = (items: ProjectChangedItem[]): string => {
  const names = items.slice(0, 3).map((item) => `“${item.title}”`);
  if (items.length > 3) names.push(plural(items.length - 3, 'more item'));
  const last = names.pop();
  return names.length > 0 ? `${names.join(', ')} and ${last}` : (last ?? '');
};

const verbs = { created: 'added', updated: 'changed', deleted: 'deleted' };

const describeChange = (items: ProjectChangedItem[]): string => {
  const actions = new Set(items.map((item) => item.action));
  const collections = [...new Set(items.map((item) => item.collection))].join(', ');
  const verb = actions.size === 1 ? verbs[items[0].action] : 'changed';
  return `${verb} ${describeItems(items)} in ${collections}`;
};

interface ActorProps {
  by: string;
  /** Begins a sentence. */
  first?: boolean;
  onOpen: () => void;
}

const Actor = ({ by, first, onOpen }: ActorProps) => {
  const article = first ? 'A' : 'a';
  if (by.startsWith(CONVERSATION_ACTOR)) {
    return (
      <Link
        className="underline underline-offset-2"
        onClick={onOpen}
        to={`/c/${encodeURIComponent(by.slice(CONVERSATION_ACTOR.length))}`}
      >
        {article}n agent
      </Link>
    );
  }
  return by.replace(/^user:?/, '') || `${article} user`;
};

const SectionTitle = ({ children }: { children: React.ReactNode }) => (
  <h3 className="m-0 font-mono text-[0.82rem] font-semibold">{children}</h3>
);

const Muted = ({ children, className }: { children: React.ReactNode; className?: string }) => (
  <span className={cn('text-[0.72rem] leading-5 text-[var(--kodelet-muted)]', className)}>
    {children}
  </span>
);

const SmallButton = (props: Omit<React.ButtonHTMLAttributes<HTMLButtonElement>, 'type'>) => (
  <button
    {...props}
    className="new-chat-secondary-button shrink-0"
    style={{ minHeight: '1.8rem', padding: '0 0.65rem', fontSize: '0.7rem' }}
    type="button"
  />
);

interface DisclosureProps {
  title: string;
  note?: React.ReactNode;
  open: boolean;
  onToggle: () => void;
  children: React.ReactNode;
}

const Disclosure = ({ title, note, open, onToggle, children }: DisclosureProps) => (
  <li className="list-none border-t font-mono border-[var(--sidebar-stroke-strong)] first:border-t-0">
    <button
      aria-expanded={open}
      className="flex min-h-10 w-full cursor-pointer items-center gap-2 border-0 bg-transparent p-0 text-left text-[0.78rem]"
      onClick={onToggle}
      type="button"
    >
      <ChevronRight
        aria-hidden="true"
        className={cn('h-3.5 w-3.5 shrink-0 transition-transform', open && 'rotate-90')}
      />
      <span className="min-w-0 flex-1 truncate">{title}</span>
      <Muted className="shrink-0">{note}</Muted>
    </button>
    {open ? <div className="flex flex-col gap-2 pb-3 pl-[1.375rem]">{children}</div> : null}
  </li>
);

const Value = ({ data }: { data: unknown }) => (
  <pre className="m-0 max-h-60 overflow-auto rounded-md bg-[rgb(var(--kodelet-dark-rgb)/0.05)] p-2.5 font-mono text-[0.7rem] leading-5 whitespace-pre-wrap">
    {JSON.stringify(data, null, 2)}
  </pre>
);

type Act = (action: () => Promise<unknown>, success: string) => void;

interface ItemProps {
  projectId: string;
  collection: string;
  item: ProjectItem;
  onAct: Act;
  onLeave: () => void;
}

const Item = ({ projectId, collection, item, onAct, onLeave }: ItemProps) => {
  const [open, setOpen] = React.useState(false);
  const [history, setHistory] = React.useState<ProjectItemValue[]>([]);
  // biome-ignore lint/correctness/useExhaustiveDependencies: A new version has a new earlier value.
  React.useEffect(() => {
    if (!open) return;
    let current = true;
    apiService
      .getProjectItemHistory(projectId, collection, item.id)
      .then((values) => current && setHistory(values))
      .catch((error) => console.error('Failed to load the item history', error));
    return () => {
      current = false;
    };
  }, [open, projectId, collection, item.id, item.version]);

  return (
    <Disclosure
      note={formatCompactRelativeTime(item.updated_at)}
      onToggle={() => setOpen(!open)}
      open={open}
      title={itemTitle(item)}
    >
      <Value data={item.data} />
      <Muted>
        {item.id} · last changed by <Actor by={item.updated_by ?? ''} onOpen={onLeave} />
      </Muted>
      {history.map((value) => (
        <div className="flex flex-col gap-1.5" key={value.version}>
          <div className="flex items-center justify-between gap-3">
            <Muted>
              Until {formatCompactRelativeTime(value.replaced_at)}, by{' '}
              <Actor by={value.updated_by} onOpen={onLeave} />
            </Muted>
            <SmallButton
              aria-label={`Restore ${itemTitle(value.data ? { id: item.id, data: value.data } : item)} from ${formatCompactRelativeTime(value.replaced_at)}`}
              onClick={() =>
                onAct(
                  () =>
                    apiService.applyProjectItems(projectId, collection, [
                      { id: item.id, version: item.version, restore: value.version },
                    ]),
                  'Earlier value restored'
                )
              }
            >
              Restore
            </SmallButton>
          </div>
          <Value data={value.data} />
        </div>
      ))}
    </Disclosure>
  );
};

interface CollectionProps {
  projectId: string;
  collection: ProjectCollection;
  /** Changes whenever the project's data does. */
  refresh: number;
  onAct: Act;
  onLeave: () => void;
}

const Collection = ({ projectId, collection, refresh, onAct, onLeave }: CollectionProps) => {
  const [open, setOpen] = React.useState(false);
  const [items, setItems] = React.useState<ProjectItem[] | null>(null);
  // biome-ignore lint/correctness/useExhaustiveDependencies: refresh asks for the current items.
  React.useEffect(() => {
    if (!open) return;
    let current = true;
    apiService
      .getProjectItems(projectId, collection.name)
      .then((loaded) => current && setItems(loaded))
      .catch((error) => console.error('Failed to load project items', error));
    return () => {
      current = false;
    };
  }, [open, projectId, collection.name, refresh]);

  return (
    <Disclosure
      note={plural(collection.count, 'item')}
      onToggle={() => setOpen(!open)}
      open={open}
      title={collection.name}
    >
      <Muted>{collection.description}</Muted>
      {items?.length ? (
        <ul className="m-0 p-0">
          {items.map((item) => (
            <Item
              collection={collection.name}
              item={item}
              key={item.id}
              onAct={onAct}
              onLeave={onLeave}
              projectId={projectId}
            />
          ))}
        </ul>
      ) : null}
      <div>
        <SmallButton
          onClick={() =>
            onAct(
              () => apiService.deleteProjectCollection(projectId, collection.name),
              `Deleted ${collection.name}. You can bring it back for 30 days.`
            )
          }
        >
          Delete collection
        </SmallButton>
      </div>
    </Disclosure>
  );
};

interface ProjectDataDialogProps {
  project: Project;
  onClose: () => void;
}

/** Shows a project's shared data, and undoes changes that agents, panels and users made. */
const ProjectDataDialog = ({ project, onClose }: ProjectDataDialogProps) => {
  const [data, setData] = React.useState<{
    collections: ProjectCollection[];
    changes: ProjectChange[];
  } | null>(null);
  const [error, setError] = React.useState('');
  const [refresh, setRefresh] = React.useState(0);
  const [showAll, setShowAll] = React.useState(false);

  const load = async () => {
    const [collections, changes] = await Promise.all([
      apiService.getProjectCollections(project.id),
      apiService.getProjectChanges(project.id),
    ]);
    setData({ collections, changes });
    setRefresh((count) => count + 1);
  };
  useProjectWatch(project.id, load, setError);

  const act: Act = (action, success) => {
    const run = async () => {
      setError('');
      await action();
      showToast(success, 'success');
      await load();
    };
    run().catch((failure) =>
      setError(failure instanceof Error ? failure.message : 'Could not save the change')
    );
  };

  const undo = (change: ProjectChange) =>
    act(async () => {
      const { skipped } = await apiService.undoProjectChange(project.id, change.revision);
      if (skipped.length > 0) {
        throw new Error(`Left ${describeItems(skipped)} alone, because it changed since.`);
      }
    }, 'Change undone');

  const shown = data?.collections.filter((collection) => !collection.deleted_at) ?? [];
  const deleted = data?.collections.filter((collection) => collection.deleted_at) ?? [];
  const changes = data?.changes ?? [];

  return (
    <SettingsDialog
      closeLabel="Close dialog"
      initialFocus=".new-chat-secondary-button"
      onClose={onClose}
      returnFocusSelector="[data-testid='sidebar-new-project']"
      testId="project-data-dialog"
      title={`${project.name} data`}
    >
      {error ? (
        <p className="composer-error" role="alert">
          {error}
        </p>
      ) : null}
      {data && data.collections.length === 0 ? (
        <p className="m-0 text-[0.8rem] leading-6">
          There is no data yet. Ask an agent in this project to keep something here, such as tasks
          or decisions. Every chat in the project can then use it.
        </p>
      ) : null}
      {changes.length > 0 ? (
        <section aria-label="Recent changes" className="flex flex-col gap-2">
          <SectionTitle>Recent changes</SectionTitle>
          <ul className="m-0 flex flex-col gap-2 p-0">
            {changes.slice(0, showAll ? undefined : CHANGES_SHOWN).map((change) => (
              <li className="flex items-center justify-between gap-3" key={change.revision}>
                <span className="min-w-0 text-[0.76rem] leading-5">
                  <Actor by={change.by} first onOpen={onClose} /> {describeChange(change.items)}{' '}
                  <Muted>{formatCompactRelativeTime(change.at)}</Muted>
                </span>
                <SmallButton
                  aria-label={`Undo: ${describeChange(change.items)}`}
                  onClick={() => undo(change)}
                >
                  Undo
                </SmallButton>
              </li>
            ))}
          </ul>
          {!showAll && changes.length > CHANGES_SHOWN ? (
            <div>
              <SmallButton onClick={() => setShowAll(true)}>Show earlier changes</SmallButton>
            </div>
          ) : null}
        </section>
      ) : null}
      {shown.length > 0 ? (
        <section aria-label="Collections" className="mt-4 flex flex-col gap-1">
          <SectionTitle>Collections</SectionTitle>
          <ul className="m-0 p-0">
            {shown.map((collection) => (
              <Collection
                collection={collection}
                key={collection.name}
                onAct={act}
                onLeave={onClose}
                projectId={project.id}
                refresh={refresh}
              />
            ))}
          </ul>
        </section>
      ) : null}
      {deleted.length > 0 ? (
        <section aria-label="Deleted collections" className="mt-4 flex flex-col gap-2">
          <SectionTitle>Deleted collections</SectionTitle>
          {deleted.map((collection) => (
            <div className="flex items-center justify-between gap-3" key={collection.name}>
              <span className="text-[0.76rem]">
                {collection.name}{' '}
                <Muted>
                  {plural(collection.count, 'item')}, deleted{' '}
                  {formatCompactRelativeTime(collection.deleted_at)}
                </Muted>
              </span>
              <SmallButton
                aria-label={`Bring back ${collection.name}`}
                onClick={() =>
                  act(
                    () => apiService.restoreProjectCollection(project.id, collection.name),
                    `${collection.name} is back`
                  )
                }
              >
                Bring back
              </SmallButton>
            </div>
          ))}
        </section>
      ) : null}
    </SettingsDialog>
  );
};

export default ProjectDataDialog;
