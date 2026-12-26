/** Tasks shared by the mock agent and the mock panel. */
export interface MockTask {
  id: string;
  title: string;
  status: 'open' | 'doing' | 'done';
  by: string;
}

export interface PanelTheme {
  scheme: string;
  background: string;
  text: string;
  muted: string;
  accent: string;
  line: string;
  font: string;
}

/** Everything the mock panel may ask of the page around it. */
export type PanelRequest =
  | { kind: 'ready' }
  | { kind: 'create'; title: string }
  | { kind: 'toggle'; id: string };

/**
 * A stand-in for the single HTML document an agent would save to a project. It runs in a real
 * sandboxed frame, so it can reach nothing except the messages below.
 */
export const taskPanelDocument = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; form-action 'none'">
<title>Tasks</title>
<style>
  * { box-sizing: border-box; }
  body { margin: 0; padding: 14px 16px; background: var(--background); color: var(--text); font: 13px/1.5 var(--font); }
  form { display: flex; gap: 8px; margin-bottom: 14px; }
  input[type=text] { flex: 1; min-width: 0; min-height: 38px; padding: 0 10px; border: 1px solid var(--line); border-radius: 2px; background: transparent; color: inherit; font: inherit; }
  input[type=text]::placeholder { color: var(--muted); opacity: 1; }
  button { min-height: 38px; padding: 0 14px; border: 1px solid var(--line); border-radius: 2px; background: transparent; color: inherit; font: inherit; cursor: pointer; }
  :focus-visible { outline: 2px solid var(--accent); outline-offset: 1px; }
  h2 { margin: 16px 0 4px; color: var(--muted); font-size: 11.5px; font-weight: 400; }
  ul { margin: 0; padding: 0; list-style: none; }
  label { display: grid; grid-template-columns: 18px minmax(0, 1fr) auto; gap: 10px; align-items: start; padding: 9px 0; border-bottom: 1px solid var(--line); cursor: pointer; }
  input[type=checkbox] { width: 15px; height: 15px; margin: 2px 0 0; accent-color: var(--accent); }
  .title { overflow-wrap: anywhere; }
  .done .title { color: var(--muted); text-decoration: line-through; }
  .by { color: var(--muted); font-size: 11.5px; white-space: nowrap; }
  .doing .by { color: var(--accent); }
</style>
</head>
<body>
<form id="add"><input id="title" type="text" aria-label="New task" placeholder="Add a task" autocomplete="off"><button>Add</button></form>
<main id="list"></main>
<script>
  const send = (message) => parent.postMessage(message, '*');
  const list = document.getElementById('list');
  const title = document.getElementById('title');
  document.getElementById('add').addEventListener('submit', (event) => {
    event.preventDefault();
    if (title.value.trim()) send({ kind: 'create', title: title.value.trim() });
    title.value = '';
  });
  const group = (name, tasks) => {
    if (!tasks.length) return;
    const heading = document.createElement('h2');
    heading.textContent = name + ' (' + tasks.length + ')';
    const items = document.createElement('ul');
    for (const task of tasks) {
      const item = document.createElement('li');
      const label = document.createElement('label');
      const box = document.createElement('input');
      const text = document.createElement('span');
      const by = document.createElement('span');
      label.className = task.status;
      box.type = 'checkbox';
      box.checked = task.status === 'done';
      box.addEventListener('change', () => send({ kind: 'toggle', id: task.id }));
      text.className = 'title';
      text.textContent = task.title;
      by.className = 'by';
      by.textContent = task.by;
      label.append(box, text, by);
      item.append(label);
      items.append(item);
    }
    list.append(heading, items);
  };
  addEventListener('message', (event) => {
    if (event.source !== parent) return;
    const { tasks, theme } = event.data;
    document.documentElement.style.colorScheme = theme.scheme;
    for (const name of ['background', 'text', 'muted', 'accent', 'line', 'font'])
      document.documentElement.style.setProperty('--' + name, theme[name]);
    list.replaceChildren();
    group('In progress', tasks.filter((task) => task.status === 'doing'));
    group('To do', tasks.filter((task) => task.status === 'open'));
    group('Done', tasks.filter((task) => task.status === 'done'));
  });
  send({ kind: 'ready' });
</script>
</body>
</html>`;
