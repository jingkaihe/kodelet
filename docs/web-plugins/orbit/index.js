// Orbit. One self-contained web plugin, using only the host's React and v1 actions.
// No imports, network requests or persistent copies of messages.
export default function activate({ React, replace }) {
  const { createElement: h, Fragment, useRef, useState, useEffect, useSyncExternalStore } = React;

  function icon(name, size = 18) {
    return h(
      'svg',
      {
        width: size,
        height: size,
        viewBox: '0 0 24 24',
        fill: 'none',
        stroke: 'currentColor',
        strokeWidth: 1.7,
        strokeLinecap: 'round',
        strokeLinejoin: 'round',
        'aria-hidden': true,
      },
      h('path', { d: paths[name] })
    );
  }

  function button(label, onClick, content, props) {
    return h(
      'button',
      { type: 'button', 'aria-label': label, title: label, onClick, ...props },
      content
    );
  }

  // These slots are siblings in the layout. Share one shelf,
  // in memory only: a reload or a new browser tab starts with no clippings.
  const listeners = new Set();
  let shelf = { page: null, clips: [] };
  const subscribe = (notify) => {
    listeners.add(notify);
    return () => listeners.delete(notify);
  };
  const snapshot = () => shelf;
  const useShelf = () => useSyncExternalStore(subscribe, snapshot);
  function update(change) {
    shelf = { ...shelf, ...change };
    for (const notify of listeners) notify();
  }
  const open = (page) => update({ page });
  const remove = (clip) => update({ clips: shelf.clips.filter((item) => item !== clip) });

  function Sidebar({ data, actions, BuiltIn }) {
    const [native, setNative] = useState(false);
    const [filter, setFilter] = useState(null);
    const { clips } = useShelf();
    if (native) {
      return h(
        'div',
        { className: 'orbit-native' },
        button(
          'Back to Orbit',
          () => setNative(false),
          h(Fragment, null, icon('back'), 'Back to Orbit')
        ),
        h('div', null, h(BuiltIn))
      );
    }
    const project = data.projects.find((p) => p.id === filter);
    const chats = data.conversations.filter((chat) => !project || chat.projectId === project.id);
    const online = data.runners.filter((r) => r.connected).length;
    return h(
      'nav',
      { className: 'orbit-nav', 'aria-label': 'Orbit sidebar' },
      h(
        'header',
        null,
        h(
          'svg',
          { width: 32, height: 32, viewBox: '0 0 32 32', fill: 'none', 'aria-hidden': true },
          h('circle', { cx: 16, cy: 16, r: 10.6, stroke: 'currentColor', strokeWidth: 2.3 }),
          h('ellipse', {
            cx: 16,
            cy: 16,
            rx: 16.7,
            ry: 4.7,
            transform: 'rotate(-35 16 16)',
            stroke: 'currentColor',
            strokeWidth: 1.65,
          }),
          h('circle', { cx: 25.4, cy: 4.25, r: 2.4, fill: '#ffb97b' })
        ),
        'Orbit',
        button('Collapse sidebar', actions.hide, icon('collapse', 19), { className: 'orbit-icon' })
      ),
      button(
        'New chat',
        () => {
          setFilter(null);
          actions.newChat();
        },
        h(Fragment, null, icon('edit'), 'New chat', icon('plus', 17)),
        { className: 'orbit-row orbit-new' }
      ),
      button(
        'Search chats',
        actions.search,
        h(
          Fragment,
          null,
          icon('search'),
          'Search chats',
          h('kbd', null, /Mac/.test(navigator.platform) ? '⌘ K' : 'Ctrl K')
        ),
        { className: 'orbit-row' }
      ),
      button(
        'Open library',
        () => {
          // Close the native sidebar's mobile focus trap before presenting the dialog.
          if (window.matchMedia('(max-width: 1023px)').matches) actions.hide();
          open(clips.length ? 'saved' : 'prompts');
        },
        h(
          Fragment,
          null,
          icon('book'),
          'Library',
          clips.length > 0 && h('small', null, clips.length)
        ),
        { className: 'orbit-row' }
      ),
      h(
        'div',
        { className: 'orbit-nav-scroll' },
        h(
          'h2',
          null,
          'Projects',
          button('New project', actions.newProject, icon('plus', 16), { className: 'orbit-icon' })
        ),
        data.projects.map((p, i) =>
          h(
            'div',
            {
              className: 'orbit-project',
              key: p.id,
              style: { '--tint': ['#c0a8ff', '#8cbfff', '#f2b48d', '#8ed6bb'][i % 4] },
            },
            button(
              `Filter by ${p.name}`,
              () => setFilter(project === p ? null : p.id),
              h(Fragment, null, icon('folder'), h('span', null, p.name)),
              { className: 'orbit-row', 'aria-pressed': project === p }
            ),
            button(
              `New chat in ${p.name}`,
              () => {
                setFilter(p.id);
                actions.newChat(p.id);
              },
              icon('plus', 16),
              { className: 'orbit-icon' }
            )
          )
        ),
        !data.projects.length &&
          button('Create a project', actions.newProject, 'Create a project', {
            className: 'orbit-row',
          }),
        h(
          'h2',
          null,
          project ? h('span', null, project.name) : 'Recent',
          project &&
            button('Show all chats', () => setFilter(null), icon('close', 16), {
              className: 'orbit-icon',
            })
        ),
        chats.map((chat) =>
          button(
            chat.title,
            () => actions.select(chat.id),
            h(
              Fragment,
              null,
              h('span', null, chat.title),
              chat.running && h('i', { 'aria-label': 'Running' })
            ),
            {
              key: chat.id,
              className: 'orbit-row orbit-history',
              'aria-current': chat.id === data.activeId ? 'page' : undefined,
            }
          )
        ),
        !chats.length && h('p', null, data.loading ? 'Loading…' : 'No chats here yet.'),
        data.hasMore &&
          button('Load older chats', () => actions.loadOlder(project?.id), 'Load older chats', {
            className: 'orbit-row',
          })
      ),
      button(
        'Show original Kodelet sidebar and settings',
        () => setNative(true),
        h(
          Fragment,
          null,
          h('span', { className: 'orbit-avatar' }, icon('terminal', 17)),
          h(
            'div',
            null,
            'Kodelet',
            h(
              'small',
              null,
              online ? h('i') : null,
              online
                ? `${online} ${online === 1 ? 'runner' : 'runners'} online`
                : 'No runners online'
            )
          ),
          icon('settings', 17)
        ),
        { className: 'orbit-account' }
      )
    );
  }

  function MessageActions({ data, BuiltIn }) {
    const { clips } = useShelf();
    if (data.role === 'user') {
      // Only our own bubbles can omit the heading. Keep extension attribution visible.
      return data.extensionId
        ? h(BuiltIn)
        : h('div', { className: 'orbit-own-message' }, h(BuiltIn));
    }
    if (data.streaming) return h(BuiltIn);
    const saved = clips.find((c) => c.text === data.text && c.id === data.conversationId);
    return h(
      'div',
      { className: 'orbit-message' },
      h(BuiltIn),
      button(
        saved ? 'Remove from library' : 'Save reply in this tab',
        () => {
          if (saved) remove(saved);
          else update({ clips: [{ id: data.conversationId, text: data.text }, ...shelf.clips] });
        },
        h(Fragment, null, icon(saved ? 'check' : 'bookmark', 15), saved ? 'Saved' : 'Save'),
        { 'aria-pressed': !!saved }
      ),
      saved && button('View saved replies', () => open('saved'), 'View in library')
    );
  }

  function Library({ page, clips, insert }) {
    const modal = useRef(null);
    const [query, search] = useState('');
    useEffect(() => {
      const dialog = modal.current;
      dialog.showModal();
      return () => dialog.close();
    }, []);
    const prompts = page === 'prompts';
    const matches = (text) => text.toLowerCase().includes(query.trim().toLowerCase());
    const items = prompts
      ? starters.filter(([name, , text]) => matches(`${name} ${text}`))
      : clips.filter((c) => matches(c.text));
    return h(
      'dialog',
      {
        ref: modal,
        'aria-label': 'Orbit library',
        className: 'orbit-shelf',
        onCancel: () => open(null),
        onClick: (e) => {
          if (e.target === modal.current) open(null);
        },
      },
      h(
        'div',
        null,
        h(
          'header',
          null,
          icon('book', 21),
          h('h2', null, 'Library'),
          button('Close library', () => open(null), icon('close', 20), { className: 'orbit-icon' })
        ),
        h(
          'div',
          { className: 'orbit-switch' },
          button(
            'Prompts',
            () => {
              search('');
              open('prompts');
            },
            'Prompts',
            { 'aria-pressed': prompts }
          ),
          button(
            'Saved replies',
            () => {
              search('');
              open('saved');
            },
            `Saved · ${clips.length}`,
            { 'aria-pressed': !prompts }
          )
        ),
        h(
          'label',
          null,
          icon('search', 17),
          h('input', {
            type: 'search',
            placeholder: prompts ? 'Search prompts' : 'Search saved replies',
            'aria-label': 'Search library',
            value: query,
            onChange: (e) => search(e.target.value),
          })
        ),
        h(
          'div',
          { className: 'orbit-shelf-scroll' },
          !items.length &&
            h(
              'p',
              null,
              query ? 'No matches. Try another word.' : 'Use Save under a reply to keep it here.'
            ),
          prompts
            ? items.map(([name, symbol, text, color]) =>
                button(
                  `Insert ${name}`,
                  () => insert(text),
                  h(
                    Fragment,
                    null,
                    h(
                      'strong',
                      null,
                      h('span', { style: { color } }, icon(symbol)),
                      name,
                      icon('insert', 16)
                    ),
                    h('span', null, text)
                  ),
                  { key: name, className: 'orbit-prompt' }
                )
              )
            : items.map((clip) =>
                h(
                  'article',
                  { key: clips.indexOf(clip) },
                  h('p', null, clip.text),
                  h(
                    'footer',
                    null,
                    button(
                      'Quote in draft',
                      () => insert(`> ${clip.text.replaceAll('\n', '\n> ')}\n\n`),
                      'Quote in draft'
                    ),
                    button('Remove saved reply', () => remove(clip), icon('trash', 16), {
                      className: 'orbit-icon',
                    })
                  )
                )
              )
        ),
        h(
          'small',
          null,
          prompts
            ? 'Insert a prompt, edit it, then send when ready.'
            : 'Saved in this tab only, until you reload.'
        )
      )
    );
  }

  function Footer({ BuiltIn, data, actions }) {
    const { page, clips } = useShelf();
    function insert(text) {
      // Never send a prompt or discard the user's existing text on selection.
      actions.setDraft(data.draft ? `${data.draft}\n\n${text}` : text);
      open(null);
      requestAnimationFrame(actions.focus);
    }
    return h(
      Fragment,
      null,
      h('style', null, css),
      h(BuiltIn),
      h(
        'div',
        { className: 'orbit-tools' },
        button(
          'Prompt library',
          () => open('prompts'),
          h(Fragment, null, icon('grid', 16), h('span', null, 'Prompts')),
          { 'aria-haspopup': 'dialog' }
        ),
        page && h(Library, { page, clips, insert })
      ),
      !data.conversationId &&
        h(
          Fragment,
          null,
          h('div', { className: 'orbit-hero' }, h(Eclipse), h('h1', null, 'What’s on your mind?')),
          h(
            'div',
            { className: 'orbit-starters' },
            starters
              .slice(0, 5)
              .map(([name, symbol, text, color]) =>
                button(
                  name,
                  () => insert(text),
                  h(Fragment, null, h('span', { style: { color } }, icon(symbol, 16)), name),
                  { key: name, title: text }
                )
              )
          )
        )
    );
  }

  function Eclipse() {
    const ref = useRef(null);
    useEffect(() => {
      paintSky(ref.current);
    }, []);
    return h('canvas', { ref, width: 1400, height: 420, 'aria-hidden': true });
  }

  replace('sidebar', Sidebar);
  replace('composer.footer', Footer);
  replace('message.footer', MessageActions);
}

const starters = [
  [
    'Brainstorm',
    'bulb',
    'Suggest five unexpected ideas for a weekend project inspired by the night sky.',
    '#f0c186',
  ],
  [
    'Write',
    'pen',
    'Write a short opening scene set on a night train. Let the sounds tell the story.',
    '#e4abcc',
  ],
  [
    'Code',
    'code',
    'Build a tiny interactive star map in one HTML file. Explain how to change its colours.',
    '#9dc9ff',
  ],
  [
    'Learn',
    'learn',
    'Explain why the Moon always shows us the same face. Use an everyday analogy.',
    '#bda7ff',
  ],
  [
    'Plan',
    'map',
    'Plan a quiet day in Kyoto by bike, with three stops and a break for lunch.',
    '#88d7bd',
  ],
  [
    'Compare',
    'grid',
    'Compare two approaches to my problem, including the main trade-off and when to pick each one.',
    '#a0cefb',
  ],
  [
    'Review',
    'search',
    'Review my draft for clarity. Suggest three concrete edits and explain why they help.',
    '#efa77c',
  ],
  [
    'Summarize',
    'book',
    'Summarize this conversation in three points. Separate decisions from open questions.',
    '#93daca',
  ],
];

const paths = {
  edit: 'M12 4H5a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2h13a2 2 0 0 0 2-2v-7 M17 3a2.8 2.8 0 0 1 4 4L11 17l-5 1 1-5z',
  plus: 'M5 12h14M12 5v14',
  close: 'M6 6l12 12M6 18 18 6',
  back: 'M20 12H4m7-7-7 7 7 7',
  search: 'M17.5 10a7.5 7.5 0 1 1-15 0 7.5 7.5 0 0 1 15 0ZM15.5 15.5 21 21',
  folder: 'M3 6a2 2 0 0 1 2-2h4l3 3h7a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z',
  collapse: 'M5 4h14q2 0 2 2v12q0 2-2 2H5q-2 0-2-2V6q0-2 2-2Zm4 0v16',
  book: 'M4 4v16M9 4v16M14 5l5 15M18 4l4 13',
  bookmark: 'M6 21V5q0-2 2-2h8q2 0 2 2v16l-6-4z',
  grid: 'M4 4h6v6H4zM14 4h6v6h-6zM4 14h6v6H4zM14 14h6v6h-6z',
  check: 'M4 12l5 5L20 6',
  settings:
    'M3 7h5m4 0h9M3 17h9m4 0h5M12 7a2 2 0 1 1-4 0 2 2 0 0 1 4 0ZM16 17a2 2 0 1 1-4 0 2 2 0 0 1 4 0Z',
  bulb: 'M9 17c0-3-4-4-4-8a7 7 0 0 1 14 0c0 4-4 5-4 8ZM10 21h4M12 17v-5',
  pen: 'M3 21 16 8M6 18l1-8 6-6a5 5 0 0 1 7 7l-3 3h-4l2 2-1 1z',
  code: 'M7 6l-6 6 6 6M17 6l6 6-6 6M14 4l-4 16',
  terminal: 'm4 6 6 6-6 6m9 0h7',
  learn: 'm2 9 10-5 10 5-10 5zM6 11v5q6 6 12 0v-5M22 9v7',
  map: 'M3 6l6-3 6 3 6-3v15l-6 3-6-3-6 3zM9 3v15m6 3V6',
  insert: 'M18 5v10H5m5-5-5 5 5 5',
  trash: 'M3 6h18M9 6V3h6v3M6 6l1 15h10l1-15M10 10v7m4-7v7',
};

// Original illustration at 2×. Draw once, not on every draft update or animation frame.
function paintSky(canvas) {
  const ctx = canvas.getContext('2d');
  if (!ctx) return;
  let seed = 177;
  const random = () => {
    seed = (Math.imul(1664525, seed) + 1013904223) >>> 0;
    return seed / 4294967296;
  };
  ctx.setTransform(2, 0, 0, 2, 700, 215);
  ctx.clearRect(-350, -110, 700, 220);
  const tau = Math.PI * 2;
  function disc(x, y, r, fill) {
    ctx.fillStyle = fill;
    ctx.beginPath();
    ctx.arc(x, y, r, 0, tau);
    ctx.fill();
  }
  function glow(x, y, r, color, strength) {
    const gradient = ctx.createRadialGradient(x, y, 0, x, y, r);
    for (const [distance, opacity] of [
      [0, 1],
      [0.22, 0.46],
      [0.55, 0.12],
      [1, 0],
    ]) {
      gradient.addColorStop(distance, `rgba(${color},${opacity * strength})`);
    }
    disc(x, y, r, gradient);
  }
  ctx.save();
  ctx.scale(1.6, 0.68);
  glow(-36, 0, 183, '73,96,179', 0.29);
  glow(50, -20, 128, '204,129,75', 0.24);
  ctx.restore();
  for (let i = 0; i < 780; i++) {
    const x = (random() - 0.5) * 670;
    const y = (random() - 0.5) * 208;
    ctx.globalAlpha = random() * Math.max(0, 1 - (x / 340) ** 2 - (y / 108) ** 2);
    disc(x, y, 0.18 + random() ** 5 * 0.9, '#e6edf9');
  }
  ctx.globalAlpha = 1;
  for (const [x, y, size] of [
    [-188, -17, 3.1],
    [164, 14, 2.1],
    [74, -77, 2],
    [-119, -51, 1.4],
  ]) {
    glow(x, y, size * 4, '184,209,255', 0.4);
    ctx.fillStyle = '#fff';
    ctx.fillRect(x - 0.25, y - size, 0.5, size * 2);
    ctx.fillRect(x - size, y - 0.25, size * 2, 0.5);
  }
  // Draw the far half of the rings first; only the near half passes over the planet.
  function rings(start) {
    ctx.save();
    ctx.rotate(-0.325);
    for (const [r, alpha] of [
      [180, 0.24],
      [151, 0.48],
      [145, 0.15],
      [120, 0.3],
      [106, 0.13],
    ]) {
      ctx.beginPath();
      ctx.ellipse(0, 0, r, r * 0.19, 0, start, start + Math.PI);
      ctx.strokeStyle = `rgba(255,240,223,${alpha})`;
      ctx.lineWidth = 0.65;
      ctx.stroke();
    }
    for (let i = 0; i < 7700; i++) {
      const radius = 129 + (random() - 0.5) * (random() < 0.83 ? 17 : 65);
      const t = start + Math.PI * random();
      const x = Math.cos(t) * radius;
      const y = Math.sin(t) * radius * 0.19 + (random() - 0.5) ** 3 * 24;
      ctx.globalAlpha = random() * 0.77;
      ctx.fillStyle = x < -36 ? '#bdd9ff' : '#ffddb7';
      ctx.fillRect(x, y, 0.25 + random() * 0.77, 0.6);
    }
    ctx.restore();
  }
  rings(Math.PI);
  glow(-42, 22, 84, '106,151,255', 0.7);
  glow(43, -35, 85, '255,154,80', 0.9);
  const rim = ctx.createLinearGradient(-52, 35, 44, -42);
  ['#b7d8ff', '#243049', '#0c0d10', '#7c574e', '#fff4cf'].forEach((c, i) => {
    rim.addColorStop(i / 4, c);
  });
  disc(0, 0, 63, rim);
  const planet = ctx.createRadialGradient(-12, 13, 18, -10, 10, 80);
  ['#070709', '#0b0c11', '#141620', '#26222a', '#533930', '#f6a06b', '#fff9da'].forEach((c, i) => {
    planet.addColorStop([0, 0.46, 0.72, 0.84, 0.92, 0.98, 1][i], c);
  });
  disc(-0.45, 0.6, 62.3, planet);
  ctx.save();
  ctx.clip();
  glow(-54, 44, 53, '78,109,176', 0.36);
  ctx.globalAlpha = 0.075;
  for (let i = 0; i < 16000; i++) {
    ctx.fillStyle = i % 2 ? '#efe4d4' : '#000';
    ctx.fillRect(random() * 128 - 64, random() * 128 - 64, 0.5, 0.5);
  }
  ctx.restore();
  rings(0);
  glow(46, -43, 34, '255,180,110', 0.85);
  glow(46, -43, 10, '255,247,208', 1);
  glow(-169.2, 57.5, 10, '177,209,255', 0.5);
  disc(-169.2, 57.5, 2.2, '#ebf4ff');
}

// The slots expose behaviour; the rest is a removable skin over the host's layout.
const css = `
  body {
    color-scheme: dark;
    --orbit-font: -apple-system, BlinkMacSystemFont, 'Helvetica Neue', 'Segoe UI', sans-serif;
    --font-heading: var(--orbit-font); --font-body: var(--orbit-font);
    --kodelet-dark-rgb: 241 241 243; --kodelet-light-rgb: 10 10 12;
    --kodelet-mid-gray-rgb: 68 68 74; --kodelet-light-gray-rgb: 46 46 50;
    --kodelet-dark: #f1f1f3; --kodelet-light: #0a0a0c; --kodelet-mid-gray: #44444a;
    --kodelet-light-gray: #2e2e32; --kodelet-muted: #a3a3ad; --kodelet-surface: #141416;
    --kodelet-elevated: #222226; --kodelet-panel: #19191d; --kodelet-on-accent: #101013;
    --kodelet-link: #a9c9ff; --kodelet-success: #88dbb5; --kodelet-error: #ff9b90;
    --kodelet-syntax-type: #d3b7ff; --kodelet-syntax-number: #ffd19c; --kodelet-syntax-string: #95d7b5;
    --sidebar-surface-ink: var(--kodelet-dark); --sidebar-surface-opaque: #151517;
    --sidebar-surface-muted: var(--kodelet-muted); --sidebar-stroke-strong: #ffffff17;
    --tui-surface: #ffffff17; --color-base-100: #171719; --color-base-200: #202024; --color-base-content: #eee;
    background: var(--kodelet-light); color: var(--kodelet-dark); font-family: var(--orbit-font);
  }
  body::before { display: none }
  :is(.orbit-nav,.orbit-tools,.orbit-shelf,.orbit-starters,.orbit-message,.orbit-native) button {
    transition: color .15s, background-color .15s, border-color .15s; letter-spacing: normal; transform: none;
  }
  :is(.orbit-nav,.orbit-tools,.orbit-shelf,.orbit-starters,.orbit-message,.orbit-native) button:focus-visible {
    outline: 2px solid #b8d7ff; outline-offset: -2px;
  }
  :is(.orbit-nav,.orbit-shelf,.orbit-starters,.orbit-tools,.orbit-message) svg { flex: none }
  .orbit-icon { display: grid; place-items: center; color: #9e9ea6; border-radius: 9px; width: 32px; height: 32px; flex: none }
  .orbit-icon:hover { color: #fff; background: #ffffff0c }
  .orbit-nav { height: 100%; background: #131315; border-right: 1px solid #ffffff0d; display: flex; flex-direction: column;
    padding: calc(18px + env(safe-area-inset-top)) 16px 0; font: 14px/1.4 var(--orbit-font) }
  .orbit-nav header { display: flex; align-items: center; font-size: 22px; font-weight: 610; letter-spacing: -1px; gap: 9px; padding: 2px 5px 25px 8px }
  .orbit-nav header button, .orbit-nav h2 button, .orbit-row kbd, .orbit-row small, .orbit-new svg:last-child, .orbit-account > svg { margin-left: auto }
  .orbit-row, .orbit-account, .orbit-native > button { display: flex; align-items: center; gap: 12px; color: #dddde2; font-weight: 450; padding: 0 13px; border-radius: 12px; width: 100%; min-height: 42px; text-align: left }
  .orbit-row kbd, .orbit-row small { color: #92929b; font: 12px var(--orbit-font) }
  .orbit-row:is(:hover,[aria-pressed=true],[aria-current]), .orbit-account:hover, .orbit-native > button:hover { color: white; background: #ffffff0d }
  .orbit-new { background: #efeff1; color: #161619; font-weight: 550; margin-bottom: 10px; min-height: 43px; border-radius: 14px }
  .orbit-new:hover { background: white; color: #050507 }
  .orbit-nav-scroll { flex: 1; overflow: auto; padding-bottom: 18px; scrollbar-width: thin; scrollbar-color: #353539 transparent }
  .orbit-nav h2 { display: flex; align-items: center; margin: 20px 4px 4px 13px; min-height: 32px; color: #909099; font-size: 12.5px; font-weight: 510; letter-spacing: .01em }
  .orbit-nav-scroll p { margin-left: 13px; color: #94949e; font-size: 13px }
  .orbit-project { display: flex; align-items: center; gap: 3px; padding-right: 4px }
  .orbit-project .orbit-row { min-width: 0; min-height: 38px }
  .orbit-project .orbit-row svg { color: var(--tint) }
  .orbit-project .orbit-icon { color: #8c8c96 }
  .orbit-history { min-height: 37px; font-size: 13.5px; font-weight: 400; color: #c4c4cc; justify-content: space-between }
  .orbit-row span, .orbit-nav h2 span { white-space: nowrap; text-overflow: ellipsis; overflow: hidden }
  .orbit-nav i { display: inline-block; width: 6px; height: 6px; border-radius: 50%; background: #73d6a3; flex: none }
  .orbit-account { padding: 10px; margin-top: 8px; margin-bottom: calc(12px + env(safe-area-inset-bottom)); flex: none }
  .orbit-account small { display: flex; align-items: center; gap: 6px; margin-top: 2px; font-size: 12px; color: #a0a0ab }
  .orbit-account > svg { color: #b9b9c3 }
  .orbit-avatar { display: grid; place-items: center; background: #28282c; border-radius: 50%; color: #e1e1e6; width: 36px; height: 36px; border: 1px solid #ffffff0d }
  .orbit-native { display: flex; flex-direction: column; height: 100%; background: #151517 }
  .orbit-native > div { flex: 1; min-height: 0 }
  .orbit-native > button { justify-content: center; font-size: 14px; margin-top: env(safe-area-inset-top) }
  .chat-tabs-header { border: 0; font: 13px var(--orbit-font); color: var(--kodelet-muted) }
  .chat-tabs-header :is(.chat-tab,.chat-tabs-switcher) { border-radius: 11px; border-color: transparent }
  .chat-tabs-header .chat-tab-select { font-size: 13px }
  .chat-tabs-header .chat-tab.is-draft .chat-tab-title { font-style: normal }
  .workspace-tools-shell:not(.is-open) { border: 0; background: var(--kodelet-light) }
  .workspace-tools-rail button { border-radius: 12px }
  .workspace-tools-rail button:hover { background: #ffffff0d }
  :is(.new-chat-context-dialog,.conversation-search-dialog,.ui-input-dialog,.provider-settings-dialog) {
    --font-mono: var(--orbit-font); border-radius: 20px; box-shadow: 0 18px 60px #0006;
  }
  .new-chat-context-dialog :is(.new-chat-field-control,.new-chat-directory-shell,.new-chat-primary-button,.new-chat-secondary-button,.new-chat-select-menu) { border-radius: 11px; font-size: 14px }
  .new-chat-context-dialog .new-chat-field-label { font-size: 13px }
  @media (min-width: 1181px) {
    .chat-tabs-header { padding: 10px 16px; min-height: 58px }
    .workspace-tools-rail { padding-top: 12px }
  }

  /* Leave the real editor, keyboard shortcuts, model picker, attachment, stop and send actions in place. */
  .composer-dock > div, .chat-main-scroll > .max-w-5xl { max-width: 846px; container-type: inline-size }
  .composer-dock .composer-surface { position: relative; border-radius: 25px; border: 1px solid #39393f; padding: 11px 13px 12px; background: #1c1c20; box-shadow: 0 6px 24px #0002 }
  .composer-dock .composer-surface:focus-within { border-color: #56565e }
  .composer-dock .composer-control-grid { grid-template-columns: auto auto minmax(0,1fr) auto; gap: 2px 6px; align-items: center }
  .composer-dock .composer-control-grid .composer-editor { grid-column: 1/-1; grid-row: 1; min-height: 60px; padding: 8px 10px; font: 16px/1.55 var(--orbit-font) }
  .composer-editor::placeholder { color: #a6a6af }
  .composer-dock .composer-control-grid :is(.composer-leading-actions, .composer-context-cluster, .composer-status-actions, .orbit-tools) { grid-row: 2; align-self: center; min-height: 0; padding: 0; margin: 0 }
  .composer-dock .composer-control-grid .composer-leading-actions { grid-column: 1 }
  .composer-dock .composer-control-grid .orbit-tools { grid-column: 2 }
  .composer-dock .composer-control-grid .composer-context-cluster { grid-column: 3; justify-self: stretch; max-width: 100%; justify-content: flex-end }
  .composer-dock .composer-control-grid .composer-status-actions { grid-column: 4 }
  .composer-dock .composer-footer-divider { display: none }
  .composer-dock .composer-icon-button, .composer-dock .composer-action-icon-button, .orbit-tools > button { display: inline-flex; align-items: center; justify-content: center; gap: 7px; width: 37px; height: 37px; border-radius: 50%; color: #dedee4 }
  .composer-dock .composer-attachment-icon { width: 19px; height: 19px }
  .composer-dock .composer-icon-button, .orbit-tools > button { border: 1px solid #ffffff20 }
  .orbit-tools > button { width: auto; border-radius: 22px; padding: 0 13px; font: 13px var(--orbit-font) }
  .orbit-tools > button:hover, .composer-dock .composer-icon-button:hover:not(:disabled) { background: #ffffff0e; color: #fff }
  .composer-dock .composer-action-icon-button-submit { background: #f1f1f3; color: #101012 }
  .composer-dock .composer-action-icon-button-submit:disabled { background: #6c6c75; color: #111; opacity: .85 }
  .composer-dock .composer-action-submit-icon { width: 19px; height: 19px }
  .composer-dock .composer-inline-context { min-height: 32px }
  .composer-dock .composer-inline-context-value { font: 13px var(--orbit-font); color: #c6c6ce }
  .composer-dock .composer-quick-pick { min-height: 36px; gap: 7px; margin-right: 5px }
  .composer-dock .composer-quick-pick-settings { width: 26px }
  .composer-dock .composer-select-menu { border-radius: 13px; box-shadow: 0 12px 40px #0007 }
  .composer-dock .composer-select-option { font: 13px var(--orbit-font) }
  .orbit-hero, .orbit-starters { display: none }
  .chat-main-panel:has(.orbit-hero):has(.chat-empty-state) {
    --planet-h: clamp(125px, 22dvh, 210px);
    --headline: clamp(26px, 4.7cqw, 40px);
    background: radial-gradient(ellipse 60% 55% at 50% 38%, #11111777, transparent 83%), #0a0a0c;
  }
  .chat-main-panel:has(.orbit-hero) .chat-main-scroll:has(.chat-empty-state) { flex: none; height: 0; visibility: hidden }
  .chat-main-panel:has(.chat-empty-state) .composer-dock:has(.orbit-hero) { flex: 1; overflow-y: auto; min-height: 0; position: relative; display: flex; align-items: safe center; padding: 0; background: none; backdrop-filter: none; scrollbar-width: thin }
  .chat-main-panel:has(.chat-empty-state) .composer-dock:has(.orbit-hero) > div { padding-top: calc(var(--planet-h) + 98px); padding-bottom: max(24dvh, 116px); margin-block: auto }
  .chat-main-panel:has(.chat-empty-state) .orbit-hero { position: absolute; inset: auto 0 calc(100% + 31px); display: flex; flex-direction: column; align-items: center; pointer-events: none; overflow: clip }
  /* Notices and extension commands above the editor take precedence over the illustration. */
  .chat-main-panel:has(.chat-empty-state) .composer-surface:not(:first-child) .orbit-hero { display: none }
  .chat-main-panel:has(.chat-empty-state) .composer-dock:has(.orbit-hero) > div:has(.composer-surface:not(:first-child)) { padding-top: 24px }
  .orbit-hero canvas { height: var(--planet-h); width: 100%; object-fit: contain; mask-image: linear-gradient(transparent, black 10% 90%, transparent) }
  .orbit-hero h1 { margin-top: 7px; text-align: center; letter-spacing: -.045em; font-size: var(--headline); line-height: 1.2; font-weight: 500; color: #f2f2f4 }
  .chat-main-panel:has(.chat-empty-state) .orbit-starters { position: absolute; inset: calc(100% + 22px) 0 auto; display: flex; justify-content: center; flex-wrap: wrap; gap: 9px }
  .orbit-starters button { font: 13px var(--orbit-font); display: flex; align-items: center; gap: 8px; color: #d6d6df; border-radius: 99px; padding: 10px 16px; border: 1px solid #ffffff18; background: #ffffff04 }
  .orbit-starters button:hover { background: #ffffff0b; border-color: #ffffff35; color: white }
  @container (max-width: 610px) {
    .orbit-tools > button { width: 37px; padding: 0 }
    .orbit-tools > button span { display: none }
    .orbit-starters button { padding: 10px 13px }
    .composer-dock .composer-inline-context-value { font-size: 12px }
    .composer-dock .composer-quick-pick { gap: 3px; margin: 0 }
    .composer-dock .composer-surface { padding: 8px; border-radius: 21px }
    .composer-dock .composer-control-grid { column-gap: 4px }
  }
  @container (max-width: 540px) {
    .orbit-starters { max-width: 385px; margin-inline: auto }
    .composer-dock .composer-control-grid:has(:is(.composer-leading-actions, .composer-status-actions) button + button) .composer-context-cluster { grid-row: 3; grid-column: 1 / -1; justify-content: center }
  }
  @container (max-width: 350px) {
    .composer-dock .composer-control-grid .composer-context-cluster { grid-row: 3; grid-column: 1 / -1; justify-content: center }
    .composer-control-grid:not(:has(.composer-leading-actions button + button)) .orbit-tools > button { width: auto; padding: 0 12px }
    .composer-control-grid:not(:has(.composer-leading-actions button + button)) .orbit-tools > button span { display: inline }
  }
  @media (max-width: 650px) {
    .chat-main-panel:has(.orbit-hero):has(.chat-empty-state) { --planet-h: 141px; --headline: 28px }
    .orbit-hero canvas { width: 139%; max-width: none }
    .chat-main-panel:has(.chat-empty-state) .composer-dock:has(.orbit-hero) > div { padding-bottom: max(22dvh, 135px) }
    .orbit-nav .orbit-row, .orbit-project .orbit-icon { min-height: 42px }
  }
  @media (max-height: 600px) {
    .orbit-hero canvas { display: none }
    .chat-main-panel:has(.chat-empty-state) .composer-dock:has(.orbit-hero) > div { padding-top: 74px; padding-bottom: 120px }
  }
  @media (max-height: 410px) {
    .chat-main-panel:has(.chat-empty-state) :is(.orbit-starters,.orbit-hero) { display: none }
    .chat-main-panel:has(.chat-empty-state) .composer-dock:has(.orbit-hero) > div { padding-block: 12px }
  }

  .chat-message-panel-user { width: fit-content; max-width: min(90%, 44rem); margin-left: auto; background: #222226; border: none; border-radius: 21px; padding: 12px 18px; position: relative }
  .orbit-own-message { display: contents }
  .chat-message-panel-user:has(.orbit-own-message) .chat-message-heading { position: absolute; width: 1px; height: 1px; overflow: hidden; clip-path: inset(50%) }
  .chat-message-panel-user .chat-message-actions { position: absolute; top: 100%; right: 0 }
  .chat-message-panel-assistant .chat-message-role { color: #efeff2; font: 550 15px var(--orbit-font); display: flex; align-items: center; gap: 8px }
  .chat-message-panel-assistant .chat-message-role span { font-size: 0; display: block; width: 20px; height: 20px; border: 1px solid #ede4db88; background: radial-gradient(circle at 25% 70%,#171824 16%,#272435 55%,#ffb37a 80%,#fff); border-radius: 50% }
  .chat-message-panel .chat-prose, .chat-message-panel .chat-prose :is(h1,h2,h3,h4) { font-family: var(--orbit-font) }
  .chat-message-panel .chat-prose, .chat-message-panel-user .whitespace-pre-wrap { font-size: 16px; line-height: 1.65; font-family: var(--orbit-font); color: #e3e3e7 }
  .orbit-message { display: flex; align-items: center; gap: 8px; color: #aaaab3; font: 13px var(--orbit-font); margin-top: 10px }
  .orbit-message .chat-message-actions { position: static; pointer-events: auto; margin: 0 }
  .orbit-message .chat-message-actions button { opacity: 1; pointer-events: auto }
  .orbit-message > button { display: flex; align-items: center; gap: 6px; min-height: 32px; padding: 0 7px; border-radius: 9px }
  .orbit-message > button:hover { color: white; background: #ffffff0a }
  .orbit-message > button[aria-pressed=true] { color: #a9e6c0 }
  .orbit-shelf { position: fixed; inset: 0 0 0 auto; margin: 0; padding: 0; width: min(430px,100%); max-width: none; height: 100dvh; max-height: 100%; background: #141416; color: #eeeef2; border: 0; border-left: 1px solid #ffffff17; box-shadow: -15px 0 80px #0004; font: 14px/1.45 var(--orbit-font) }
  .orbit-shelf::backdrop { background: #04040791; backdrop-filter: blur(3px) }
  .orbit-shelf > div { height: 100%; display: flex; flex-direction: column; padding: calc(23px + env(safe-area-inset-top)) 22px calc(18px + env(safe-area-inset-bottom)); gap: 16px }
  .orbit-shelf header, .orbit-prompt strong, .orbit-shelf footer, .orbit-shelf label { display: flex; align-items: center; gap: 11px }
  .orbit-shelf h2 { flex: 1; font-size: 21px; font-weight: 560; letter-spacing: -.5px }
  .orbit-switch { display: flex; background: #09090c; padding: 4px; border-radius: 14px }
  .orbit-switch button { flex: 1; padding: 8px; color: #aaaab6; border-radius: 11px }
  .orbit-switch [aria-pressed=true] { color: #fafafe; background: #2a2a30; box-shadow: 0 1px 3px #0004 }
  .orbit-shelf label { border: 1px solid #ffffff26; border-radius: 13px; padding: 11px 14px; color: #a8a8b4 }
  .orbit-shelf label:focus-within { border-color: #98bbe9 }
  .orbit-shelf input { flex: 1; min-width: 0; background: transparent; border: 0; outline: none; color: white; font: inherit }
  .orbit-shelf-scroll { flex: 1; min-height: 0; overflow-y: auto; overscroll-behavior: contain; scrollbar-width: thin; scrollbar-color: #3a3a42 transparent }
  .orbit-prompt, .orbit-shelf article { display: block; text-align: left; width: 100%; border-radius: 16px; padding: 16px; margin-bottom: 10px; background: #1d1d21; border: 1px solid #ffffff0e }
  .orbit-prompt:hover { border-color: #ffffff2e; background: #242428 }
  .orbit-prompt strong { margin-bottom: 7px; font-weight: 540; font-size: 15px }
  .orbit-prompt strong > svg { margin-left: auto; color: #92929f }
  .orbit-prompt > span, .orbit-shelf p { color: #bcbcc7; margin: 0; line-height: 1.55; white-space: pre-wrap; overflow-wrap: anywhere }
  .orbit-shelf footer { margin-top: 10px; justify-content: space-between; color: #abceff }
  .orbit-shelf small { color: #aaaab3; font-size: 12px; text-align: center }
`;
