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
    upload: (name, html) => request(`panels/${name}?title=${name}`, { method: 'PUT', body: html }),
  };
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
  const { collection, definition, sample } = task;
  if (!task.extension) await project.apply(collection, sample, definition);
  const before = await project.request('data');
  const items = task.extension ? [] : await project.items(collection);
  return {
    args: ['--project', project.id],
    async save(folder) {
      const { panels } = await project.request('panels');
      const [panel] = panels;
      if (!task.extension && panel) {
        writeFileSync(join(folder, 'published.html'), publishedHTML(daemon.state, panel));
      }
      return {
        panels: panels.length,
        sites: panel?.sites ?? [],
        unchanged:
          isDeepStrictEqual(before, await project.request('data')) &&
          (task.extension || isDeepStrictEqual(items, await project.items(collection))),
      };
    },
  };
}
