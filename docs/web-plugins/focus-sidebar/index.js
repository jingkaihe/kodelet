// Self-contained example: no framework imports, network calls or host DOM selectors.
export default function activate({ React, replace }) {
  const h = React.createElement;
  const time = new Intl.DateTimeFormat(undefined, { hour: 'numeric', minute: '2-digit' });

  replace('sidebar', function FocusSidebar({ data, actions }) {
    const [filter, setFilter] = React.useState('');
    const [runningOnly, setRunningOnly] = React.useState(false);
    const projects = new Map(data.projects.map(({ id, name }) => [id, name]));
    const query = filter.trim().toLowerCase();
    const matches = data.conversations.filter((chat) =>
      (!runningOnly || chat.running) &&
      [chat.title, projects.get(chat.projectId)].some((value) => value?.toLowerCase().includes(query))
    );
    const online = data.runners.filter((runner) => runner.connected).length;

    return h('nav', { className: 'focus-sidebar', 'aria-label': 'Focus sidebar' },
      h('style', null, styles),
      h('header', null,
        h('h2', null, 'Focus'),
        h('button', { type: 'button', onClick: actions.hide }, 'Hide')),
      h('button', { type: 'button', className: 'focus-new', onClick: () => actions.newChat() }, '+ New chat'),
      h('input', {
        type: 'search', placeholder: 'Filter chats or projects', 'aria-label': 'Filter chats or projects',
        value: filter, onChange: (event) => setFilter(event.target.value),
      }),
      h('div', { className: 'focus-switch' },
        h('button', { type: 'button', 'aria-pressed': !runningOnly, onClick: () => setRunningOnly(false) }, 'Recent'),
        h('button', { type: 'button', 'aria-pressed': runningOnly, onClick: () => setRunningOnly(true) }, 'Running')),
      h('div', { className: 'focus-list' },
        matches.map((chat) => h('button', {
          type: 'button', key: chat.id, 'aria-current': chat.id === data.activeId ? 'page' : undefined,
          onClick: () => actions.select(chat.id),
        },
        h('small', null,
          h('span', null, projects.get(chat.projectId) || 'Chat'),
          chat.running ? 'Running' : Number.isFinite(Date.parse(chat.updatedAt)) && time.format(new Date(chat.updatedAt))),
        chat.title)),
        !matches.length && h('p', null, data.loading ? 'Loading…' : 'No matching chats'),
        data.hasMore && h('button', { type: 'button', onClick: () => actions.loadOlder() }, 'Load older chats')),
      h('footer', null,
        h('span', null, online + ' runner' + (online === 1 ? '' : 's') + ' online'),
        h('button', { type: 'button', onClick: actions.search }, 'Search all')));
  });
}

const styles = `
  .focus-sidebar {
    display:flex; flex-direction:column; gap:14px; height:100%; padding:22px 18px;
    font:14px/1.4 var(--font-heading); color:var(--kodelet-dark);
    background:var(--kodelet-surface); border-right:1px solid var(--sidebar-stroke-strong);
  }
  .focus-sidebar :is(header, footer, small) { display:flex; justify-content:space-between; align-items:center; gap:8px }
  .focus-sidebar h2 { font:bold 23px var(--font-heading); letter-spacing:-0.6px }
  .focus-sidebar :is(input, button) { border:1px solid transparent; padding:7px 9px; border-radius:8px }
  .focus-sidebar button:hover { border-color:var(--kodelet-link) }
  .focus-sidebar input { background:var(--kodelet-light); border-color:var(--sidebar-stroke-strong) }
  .focus-sidebar .focus-new { background:var(--kodelet-dark); color:var(--kodelet-light); padding:11px; font-weight:600 }
  .focus-sidebar .focus-switch { display:flex; gap:5px }
  .focus-sidebar [aria-pressed=true], .focus-sidebar [aria-current] {
    background:color-mix(in srgb,var(--kodelet-link) 9%,transparent); color:var(--kodelet-link);
  }
  .focus-sidebar .focus-list { flex:1; min-height:0; overflow:auto }
  .focus-sidebar .focus-list button { display:block; width:100%; padding:12px; text-align:left; overflow-wrap:anywhere; margin-bottom:6px }
  .focus-sidebar [aria-current] { border-color:var(--kodelet-link) }
  .focus-sidebar :is(footer, small, p, header button) { color:var(--kodelet-muted); font-size:12px }
  .focus-sidebar small { margin-bottom:6px; white-space:nowrap }
  .focus-sidebar small span { text-overflow:ellipsis; overflow:hidden }
  .focus-sidebar footer { border-top:1px solid var(--sidebar-stroke-strong); padding-top:10px }
  .focus-sidebar footer button { color:var(--kodelet-link); font-weight:600 }
`;
