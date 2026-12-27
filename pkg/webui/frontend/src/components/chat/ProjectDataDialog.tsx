import React from 'react';
import { useLoaded } from '../../features/panels/useLoaded';
import { useProjectWatch } from '../../features/panels/useProjectWatch';
import apiService from '../../services/api';
import type {
  Project,
  ProjectChange,
  ProjectChangedItem,
  ProjectCollection,
  ProjectItem,
  ProjectItemValue,
} from '../../types';
import { formatCompactRelativeTime, plural } from '../../utils';
import { useAction } from './ActionDialog';
import { Actor, Disclosure, Muted, Row, Section, SmallButton } from './projectParts';
import { SettingsDialog } from './SettingsDialog';

const CHANGES_SHOWN = 5;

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

const Value = ({ data }: { data: unknown }) => (
  <pre className="m-0 max-h-60 overflow-auto rounded-md bg-[rgb(var(--kodelet-dark-rgb)/0.05)] p-2.5 font-mono text-[0.7rem] leading-5 whitespace-pre-wrap">
    {JSON.stringify(data, null, 2)}
  </pre>
);

type Act = (action: () => Promise<unknown>, success: string) => Promise<void>;

interface ItemProps {
  projectId: string;
  collection: string;
  item: ProjectItem;
  onAct: Act;
  onLeave: () => void;
}

const Item = ({ projectId, collection, item, onAct, onLeave }: ItemProps) => {
  const [open, setOpen] = React.useState(false);
  const history = useLoaded<ProjectItemValue[]>(
    open ? `history of ${item.id} in ${collection}, now at ${item.version}` : null,
    [],
    () => apiService.getProjectItemHistory(projectId, collection, item.id)
  );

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
          <Row>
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
          </Row>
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
  const items = useLoaded<ProjectItem[]>(
    open ? `items in ${collection.name}, refresh ${refresh}` : null,
    [],
    () => apiService.getProjectItems(projectId, collection.name)
  );

  return (
    <Disclosure
      note={plural(collection.count, 'item')}
      onToggle={() => setOpen(!open)}
      open={open}
      title={collection.name}
    >
      <Muted>{collection.description}</Muted>
      {items.length > 0 ? (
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
          danger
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
  const { error, setError, run } = useAction();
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
  useProjectWatch(project.id, load, { onError: setError });

  const act: Act = async (action, success) => {
    if (await run(action, success)) await run(load);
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
      error={error}
      initialFocus=".new-chat-secondary-button"
      onClose={onClose}
      returnFocusSelector="[data-testid='sidebar-new-project']"
      testId="project-data-dialog"
      title={`${project.name} data`}
    >
      {data && data.collections.length === 0 ? (
        <p className="m-0 text-[0.8rem] leading-6">
          There is no data yet. Ask an agent in this project to keep something here, such as tasks
          or decisions. Every chat in the project can then use it.
        </p>
      ) : null}
      {changes.length > 0 ? (
        <Section className="gap-2" title="Recent changes">
          <ul className="m-0 flex flex-col gap-2 p-0">
            {changes.slice(0, showAll ? undefined : CHANGES_SHOWN).map((change) => (
              <li key={change.revision}>
                <Row>
                  <span className="min-w-0 leading-5">
                    <Actor by={change.by} first onOpen={onClose} /> {describeChange(change.items)}{' '}
                    <Muted>{formatCompactRelativeTime(change.at)}</Muted>
                  </span>
                  <SmallButton
                    aria-label={`Undo: ${describeChange(change.items)}`}
                    onClick={() => undo(change)}
                  >
                    Undo
                  </SmallButton>
                </Row>
              </li>
            ))}
          </ul>
          {!showAll && changes.length > CHANGES_SHOWN ? (
            <div>
              <SmallButton onClick={() => setShowAll(true)}>Show earlier changes</SmallButton>
            </div>
          ) : null}
        </Section>
      ) : null}
      {shown.length > 0 ? (
        <Section className="mt-4 gap-1" title="Collections">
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
        </Section>
      ) : null}
      {deleted.length > 0 ? (
        <Section title="Deleted collections">
          {deleted.map((collection) => (
            <Row key={collection.name}>
              <span>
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
            </Row>
          ))}
        </Section>
      ) : null}
    </SettingsDialog>
  );
};

export default ProjectDataDialog;
