import { writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { DatabaseSync } from 'node:sqlite';
import { isDeepStrictEqual } from 'node:util';
import { gunzipSync } from 'node:zlib';

const post = (body) => ({ method: 'POST', body: JSON.stringify(body) });

export async function createProject(daemon, name, cwd = daemon.workspace) {
  const { runners } = await daemon.request('/api/runners');
  const runnerId = runners.find((runner) => runner.connected).id;
  const { id } = await daemon.request('/api/projects', post({ name, runnerId, cwd }));
  const request = (path, options) => daemon.request(`/api/projects/${id}/${path}`, options);
  return {
    id,
    request,
    apply: (collection, items, definition) =>
      request('data/apply', post({ collection, items, definition })),
    items: async (collection) => (await request('data/' + collection)).items,
    add: (id) => request('panel-templates', post({ id })),
    upload: (name, html, title = name) =>
      request(`panels/${name}?title=${encodeURIComponent(title)}`, { method: 'PUT', body: html }),
  };
}

// A collection holds 1,000 items, but a single apply accepts at most 200.
export async function seed(project, collection, items, definition) {
  const size = 200;
  const { items: saved } = await project.apply(collection, items.slice(0, size), definition);
  for (let i = size; i < items.length; i += size) {
    const batch = await project.apply(collection, items.slice(i, i + size));
    saved.push(...batch.items);
  }
  return saved;
}

// Compare every ID and version, allowing only the grader's own corrections.
export async function unchanged(project, collection, initial, corrections) {
  const versions = new Map([...initial, ...corrections].map(({ id, version }) => [id, version]));
  const rows = await project.items(collection);
  return rows.length === versions.size && rows.every((r) => r.version === versions.get(r.id));
}

// Archive the actual published version, not a draft left in the workspace. The HTTP
// document includes an injected bridge and would get a second one on re-upload.
function publishedHTML(state, panel) {
  const db = new DatabaseSync(join(state, 'storage.db'), { readOnly: true });
  try {
    const row = db
      .prepare('SELECT html_gzip FROM project_panel_versions WHERE panel_id = ? AND version = ?')
      .get(panel.id, panel.version);
    return gunzipSync(row.html_gzip);
  } finally {
    db.close();
  }
}

export async function prepare({ task, daemon, name, workspace }) {
  const project = await createProject(daemon, name, workspace);
  const { collection, definition, sample, existing } = task;
  if (!task.extension) await seed(project, collection, sample, definition);
  const original = existing && (await project.upload(existing.name, existing.html, existing.title));
  const before = await project.request('data');
  const items = task.extension ? [] : await project.items(collection);
  return {
    args: ['--project', project.id],
    async save(folder) {
      const { panels } = await project.request('panels');
      const panel = panels.find((p) => p.id === original?.id) ?? panels[0];
      if (!task.extension && panel) {
        writeFileSync(join(folder, 'published.html'), publishedHTML(daemon.state, panel));
      }
      return {
        panels: panels.length,
        sites: panel?.sites ?? [],
        ...(original && {
          edited:
            panel?.id === original.id &&
            panel.version > original.version &&
            panel.name === original.name &&
            panel.title === original.title,
        }),
        unchanged:
          isDeepStrictEqual(before, await project.request('data')) &&
          (task.extension || isDeepStrictEqual(items, await project.items(collection))),
      };
    },
  };
}
