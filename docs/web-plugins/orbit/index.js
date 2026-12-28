// Orbit's private service owns the templates and explicitly bookmarked replies.
export default async function activate({ React, replace, service }) {
  if (!service) throw new Error('Orbit requires its companion service.');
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

  // Small, original SVG portraits; no external images or user-supplied markup.
  function avatar({ face }) {
    const { tint } = faces[face];
    const ink = '#211c32';
    const path = (d, fill = 'none', stroke = 'none', strokeWidth = 3) =>
      h('path', { d, fill, stroke, strokeWidth });
    const dot = (cx, cy, r, fill) => h('circle', { cx, cy, r, fill });
    const rect = (x, y, width, height, rx, fill) => h('rect', { x, y, width, height, rx, fill });
    const svg = (...children) =>
      h(
        'svg',
        {
          viewBox: '0 0 100 100',
          className: 'orbit-face',
          'aria-hidden': true,
          strokeLinecap: 'round',
          strokeLinejoin: 'round',
          style: { '--tint': tint },
        },
        ...children
      );
    if (face === 'cat')
      return svg(
        path(
          'M13 42Q10 7 17 8L39 22Q50 19 61 22L83 8Q90 7 87 42C105 93 -5 93 13 42Z',
          '#ffae62',
          ink,
          3
        ),
        path('M18 35L18 16L32 26M82 35L82 16L68 26', '#ec7560'),
        path(
          'M34 24L39 34L42 22M47 22L50 36L54 22M59 22L61 34L67 24M13 45L25 50L12 51M87 45L75 50L88 51',
          '#d57138'
        ),
        path('M17 64Q31 64 44 54Q50 49 56 54Q69 64 83 64C74 83 26 83 17 64', '#fff3d2'),
        dot(32, 47, 4.2, ink),
        dot(68, 47, 4.2, ink),
        dot(24, 56, 4, '#fa8273'),
        dot(76, 56, 4, '#fa8273'),
        path('M46 53L50 57L54 53Z', ink, ink, 2),
        path('M41 59Q46 64 50 57Q54 64 59 59', 'none', ink, 2.5),
        path('M24 74Q50 85 76 74L65 95L51 88L37 95Z', '#d65244', ink, 2),
        dot(51, 85, 5, '#ffda71')
      );
    if (face === 'robot')
      return svg(
        path('M50 25V12', 'none', ink, 4),
        dot(50, 11, 7, ink),
        dot(50, 11, 5, '#ffca64'),
        rect(4, 39, 92, 27, 9, ink),
        rect(6, 41, 88, 20, 7, '#4bb0a3'),
        rect(28, 69, 44, 29, 13, ink),
        rect(31, 70, 38, 28, 12, '#51b5a6'),
        rect(41, 83, 18, 6, 2, '#3e746c'),
        rect(12, 19, 76, 61, 21, ink),
        rect(15, 22, 70, 55, 18, tint),
        rect(21, 29, 58, 39, 14, '#11333b'),
        path('M22 31Q26 25 39 25', 'none', '#eaffef', 3),
        rect(31, 39, 7, 15, 4, '#98fceb'),
        rect(62, 39, 7, 15, 4, '#98fceb'),
        path('M45 55L48 58H52L55 55', 'none', '#98fceb', 3),
        dot(74, 71, 2.3, '#216f6a')
      );
    if (face === 'astro')
      return svg(
        rect(22, 68, 56, 38, 20, ink),
        rect(25, 71, 50, 36, 18, '#aba0f2'),
        rect(37, 81, 26, 18, 6, '#625592'),
        dot(44, 88, 3, '#b5ffdb'),
        dot(50, 44, 39, ink),
        dot(50, 44, 36, '#e4dbff'),
        dot(50, 47, 34, tint),
        rect(6, 34, 88, 27, 10, ink),
        rect(8, 37, 84, 21, 7, '#8e78eb'),
        rect(16, 21, 68, 51, 24, ink),
        rect(19, 24, 62, 45, 21, '#312a61'),
        path('M22 44C28 19 69 19 77 40Q51 29 22 44', '#514797'),
        path('M28 36Q33 30 42 30', 'none', '#b5adff', 3),
        rect(33, 43, 6, 11, 3, '#fff5d9'),
        rect(61, 43, 6, 11, 3, '#fff5d9'),
        path('M46 55Q50 59 54 55', 'none', '#f6e1ff', 2.5),
        path('M76 9L79 19L89 22L79 25L76 35L73 25L63 22L73 19Z', '#ffdd92', '#fff0ce', 1)
      );
    return svg(
      path(
        'M50 3L61 16L78 12L80 30L96 36L88 52L96 68L79 74L76 91L59 87L49 98L39 86L22 90L20 73L4 67L12 50L4 35L20 29L23 12L39 16Z',
        '#ff8b58',
        ink
      ),
      dot(50, 51, 32, '#fdac46'),
      dot(50, 48, 30, tint),
      dot(36, 46, 3.7, ink),
      dot(64, 46, 3.7, ink),
      dot(29, 55, 5, '#f79867'),
      dot(71, 55, 5, '#f79867'),
      path('M43 54Q50 64 57 54', 'none', ink, 3)
    );
  }

  // These slots are siblings. Keep draft selection and navigation in memory,
  // and update the shared shelf only after the service confirms a write.
  const listeners = new Set();
  const fromService = ({ version, clips, bots }) => ({ version, clips, bots: botTemplates(bots) });
  let shelf = {
    ...fromService(await service.call('shelf.get')),
    page: null,
    saving: false,
    error: '',
    pending: null,
    selected: null,
  };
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
  const open = (page) => update({ page, error: '' });
  async function persist(change) {
    if (shelf.saving) return false;
    update({ saving: true, error: '' });
    try {
      const result = await service.call('shelf.update', { version: shelf.version, ...change });
      update({ ...fromService(result), saving: false });
      return true;
    } catch (err) {
      const error =
        err.status === 409 ? err.message : 'Could not save to Orbit. Reload and try again.';
      update({ saving: false, error, page: shelf.page || 'saved' });
      return false;
    }
  }
  const remove = (clip) => persist({ clips: shelf.clips.filter((item) => item !== clip) });
  const savedBots = () => shelf.bots.filter((item) => !presets.some((p) => sameBot(item, p)));
  const choose = (bot) => update({ pending: { bot }, page: null });

  function botRow(bot, active, start, edit) {
    return h(
      'div',
      { className: 'orbit-bot-row', key: bot.name },
      button(
        `Chat with ${bot.name}`,
        () => start(bot),
        h(
          Fragment,
          null,
          avatar(bot),
          h('span', null, bot.name, h('small', null, bot.role)),
          active && icon('check', 16)
        ),
        { className: 'orbit-row', 'aria-pressed': active, title: bot.instructions }
      ),
      button(`Edit ${bot.name}`, () => edit(bot), icon('pen', 15), {
        className: 'orbit-icon',
        'aria-haspopup': 'dialog',
      })
    );
  }

  function Sidebar({ data, actions, BuiltIn }) {
    const [native, setNative] = useState(false);
    const [filter, setFilter] = useState(null);
    const { clips, bots, selected } = useShelf();
    const closeOnMobile = () => {
      // Close the native sidebar's focus trap before presenting a dialog.
      if (window.matchMedia('(max-width: 1023px)').matches) actions.hide();
    };
    function start(bot) {
      closeOnMobile();
      if (data.activeId) actions.newChat();
      choose(bot);
    }
    function editBot(edit) {
      closeOnMobile();
      open({ edit });
    }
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
          closeOnMobile();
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
          'Bots',
          button('Create a bot', () => editBot(), icon('plus', 16), { className: 'orbit-icon' })
        ),
        bots.map((bot) => botRow(bot, selected === bot.name, start, editBot)),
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
              historyTitle(chat),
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

  function historyTitle(chat) {
    const bot = identity(chat.sessionMetadata);
    return h(Fragment, null, bot && avatar(bot), h('span', null, chat.title));
  }

  function MessageActions({ data, BuiltIn }) {
    const { clips, saving } = useShelf();
    const { extensionId, streaming } = data;
    if (data.role === 'user') {
      // Only our own bubbles can omit the heading. Keep extension attribution visible.
      return data.extensionId
        ? h(BuiltIn)
        : h('div', { className: 'orbit-own-message' }, h(BuiltIn));
    }
    const bot = !extensionId && identity(data.session?.metadata);
    if (streaming && !bot) return h(BuiltIn);
    const saved = clips.find((c) => c.text === data.text && c.id === data.conversationId);
    return h(
      'div',
      { className: 'orbit-message' },
      bot &&
        h(
          'div',
          { className: 'orbit-byline' },
          button(`View ${bot.name}’s instructions`, () => open('profile'), avatar(bot), {
            className: 'orbit-inspect',
          }),
          h('span', null, bot.name),
          h('small', null, 'via Kodelet')
        ),
      h(BuiltIn),
      !streaming &&
        button(
          saved ? 'Remove from library' : 'Save reply to library',
          () => {
            if (saved) remove(saved);
            else persist({ clips: [{ id: data.conversationId, text: data.text }, ...shelf.clips] });
          },
          h(Fragment, null, icon(saved ? 'check' : 'bookmark', 15), saved ? 'Saved' : 'Save'),
          { 'aria-pressed': !!saved, disabled: saving }
        ),
      !streaming && saved && button('View saved replies', () => open('saved'), 'View in library')
    );
  }

  function Drawer({ title, children }) {
    const modal = useRef(null);
    useEffect(() => {
      const dialog = modal.current;
      dialog.showModal();
      return () => dialog.close();
    }, []);
    return h(
      'dialog',
      {
        ref: modal,
        'aria-label': title,
        className: 'orbit-shelf',
        onCancel: () => open(null),
        onClick: (e) => {
          if (e.target === modal.current) open(null);
        },
      },
      children
    );
  }

  function Library({ page, clips, insert }) {
    const { saving, error } = useShelf();
    const [query, search] = useState('');
    const prompts = page === 'prompts';
    const matches = (text) => text.toLowerCase().includes(query.trim().toLowerCase());
    const items = prompts
      ? starters.filter(([name, , text]) => matches(`${name} ${text}`))
      : clips.filter((c) => matches(c.text));
    return h(
      Drawer,
      { title: 'Orbit library' },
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
          error && h('p', { role: 'alert' }, error),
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
                      disabled: saving,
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
            : 'Saved on this server until you remove them, even if you delete the chat.'
        )
      )
    );
  }

  function botHeader(title) {
    return h(
      'header',
      null,
      icon('bots', 21),
      h('h2', null, title),
      button('Close bots', () => open(null), icon('close', 20), { className: 'orbit-icon' })
    );
  }

  function BotPicker({ selected, bots }) {
    const editBot = (edit) => open({ edit });
    const { saving, error } = useShelf();
    const saved = savedBots();
    // Never upload the previous browser-only templates without consent.
    const local = legacyBots().filter(
      (bot) => !saved.some((item) => item.name.toLowerCase() === bot.name.toLowerCase())
    );
    return h(
      Drawer,
      { title: 'Choose a bot' },
      h(
        'div',
        null,
        botHeader('Choose a bot'),
        h(
          'p',
          null,
          'Use the pencil to edit a bot for future chats. Click its large portrait to tailor just this chat.'
        ),
        h(
          'div',
          { className: 'orbit-shelf-scroll' },
          bots.map((bot) => botRow(bot, selected?.name === bot.name, choose, editBot)),
          error && h('p', { role: 'alert' }, error),
          local.length > 0 &&
            button(
              'Import local bots',
              () => persist({ bots: [...saved, ...local] }),
              `Copy local bots to this server · ${local.map((bot) => bot.name).join(', ')}`,
              { className: 'orbit-create', disabled: saving }
            ),
          button('Create a bot', () => open({}), h(Fragment, null, icon('plus'), 'Create a bot'), {
            className: 'orbit-create',
          }),
          selected &&
            button('Chat without a bot', () => choose(null), 'Chat without a bot', {
              className: 'orbit-create',
            })
        ),
        h('small', null, 'Bots use your selected model and existing tool permissions.')
      )
    );
  }

  function Profile({ bot, instructions, template }) {
    return h(
      Drawer,
      { title: 'Conversation instructions' },
      h(
        'div',
        null,
        botHeader('Conversation instructions'),
        h(
          'div',
          { className: 'orbit-profile' },
          avatar(bot),
          h('div', null, h('strong', null, bot.name), h('small', null, bot.role))
        ),
        h(
          'div',
          { className: 'orbit-shelf-scroll' },
          h('article', null, instructions),
          h('p', null, 'Saved with this conversation. Changes to the bot apply only to new chats.'),
          template &&
            button(
              'Edit bot for new chats',
              () => open({ edit: template }),
              h(Fragment, null, icon('pen', 16), 'Edit bot for new chats'),
              { className: 'orbit-create' }
            )
        )
      )
    );
  }

  function BotEditor({ edit, newChat, current }) {
    const { saving, error: serviceError } = useShelf();
    const [bot, setBot] = useState(edit || { name: '', role: '', instructions: '', face: 'sun' });
    const [error, setError] = useState('');
    const [confirming, confirm] = useState(false);
    const preset = !current && presets.find((item) => item.name === edit?.name);
    const title = current ? 'Edit for this chat' : edit ? `Edit ${edit.name}` : 'Create a bot';
    function change(field, value) {
      setError('');
      confirm(false);
      setBot({ ...bot, [field]: value });
    }
    async function save(remove) {
      if (saving) return;
      const next = {
        face: bot.face,
        name: bot.name.trim(),
        role: bot.role.trim(),
        instructions: bot.instructions.trim(),
      };
      if (!remove && !validBot(next)) return setError('Enter a name, role and instructions.');
      if (current) return choose(next);
      const remaining = shelf.bots.filter((item) => item.name !== edit?.name);
      if (
        !remove &&
        remaining.some((item) => item.name.toLowerCase() === next.name.toLowerCase())
      ) {
        return setError('Choose a different name. You already have a bot with that name.');
      }
      if (!remove) remaining.unshift(next);
      const saved = remaining.filter((item) => !presets.some((p) => sameBot(item, p)));
      const editor = shelf.page;
      if (!(await persist({ bots: saved })) || shelf.page !== editor) return;
      open(null);
      if (newChat && !remove) choose(next);
      if (newChat && remove && shelf.selected === edit.name) choose(preset || null);
    }
    function field(key, label, placeholder, maxLength) {
      return h(
        'label',
        null,
        label,
        h(key === 'instructions' ? 'textarea' : 'input', {
          value: bot[key],
          disabled: saving,
          maxLength,
          placeholder,
          required: true,
          onChange: (event) => change(key, event.target.value),
        })
      );
    }
    return h(
      Drawer,
      { title },
      h(
        'div',
        null,
        botHeader(title),
        h(
          'form',
          {
            className: 'orbit-bot-form orbit-shelf-scroll',
            onSubmit: (e) => {
              e.preventDefault();
              save(false);
            },
          },
          h(
            'div',
            { className: 'orbit-portraits', role: 'group', 'aria-label': 'Portrait' },
            Object.entries(faces).map(([face, { label }]) =>
              button(label, () => change('face', face), avatar({ face }), {
                disabled: saving,
                key: face,
                'aria-pressed': bot.face === face,
              })
            )
          ),
          !preset && field('name', 'Name', 'e.g. Sunny', 24),
          field('role', 'Role', 'e.g. Writing coach', 36),
          field(
            'instructions',
            'Instructions',
            'Start with one thing I did well. Suggest a specific edit, then ask a question.',
            maxInstructions
          ),
          h(
            'p',
            null,
            current
              ? 'This changes only the next chat, not your saved bot. Instructions are stored with the conversation when you send.'
              : 'Saved on this server for new chats. Existing chats keep their original instructions. Avoid secrets.'
          ),
          (error || serviceError) && h('p', { role: 'alert' }, error || serviceError),
          h(
            'button',
            { type: 'submit', className: 'orbit-create orbit-save', disabled: saving },
            saving ? 'Saving…' : current ? 'Apply to chat' : newChat ? 'Save and use' : 'Save bot'
          ),
          preset
            ? !sameBot(edit, preset) &&
                button('Restore defaults', () => save(true), 'Restore defaults', {
                  className: 'orbit-create',
                })
            : edit &&
                !current &&
                button(
                  confirming ? 'Confirm removal' : 'Remove bot',
                  () => (confirming ? save(true) : confirm(true)),
                  confirming ? 'Remove from this server?' : 'Remove bot',
                  { className: 'orbit-create orbit-remove' }
                )
        )
      )
    );
  }

  function Footer({ BuiltIn, data, actions }) {
    const { page, clips, bots, pending } = useShelf();
    const { draft, conversationId, session } = data;
    const { setDraft, setSession, focus } = actions;
    const newChat = !conversationId;
    const bot = identity(session?.metadata);
    const selected = bot?.name ?? null;
    useEffect(() => {
      if (shelf.selected !== selected) update({ selected });
    }, [selected]);
    // Navigation may restore an unsent draft. Never rewrite it to select a bot.
    useEffect(() => {
      if (!pending || !newChat || shelf.pending !== pending) return;
      if (!setSession) {
        update({ pending: null, page: 'unsupported' });
        return;
      }
      setSession(botSettings(session, pending.bot));
      update({ pending: null });
      focus();
    }, [pending, newChat, session, setSession, focus]);
    function editCurrent() {
      const prefix = introduction(bot);
      const prompt = session.instructions || '';
      open({
        current: true,
        edit: {
          ...bot,
          instructions: prompt.startsWith(prefix) ? prompt.slice(prefix.length) : prompt,
        },
      });
    }
    function insert(text) {
      // Never send a prompt or discard the user's existing text on selection.
      setDraft(draft && !draft.endsWith('\n\n') ? `${draft}\n\n${text}` : draft + text);
      open(null);
      requestAnimationFrame(focus);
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
        !newChat &&
          bot &&
          button(
            `View ${bot.name}’s profile`,
            () => open('profile'),
            h(Fragment, null, avatar(bot), h('span', null, bot.name)),
            { className: 'orbit-bot-toggle', 'aria-haspopup': 'dialog' }
          ),
        newChat &&
          button(
            'Choose a bot',
            () => open('bots'),
            h(
              Fragment,
              null,
              bot ? avatar(bot) : icon('bots', 17),
              h('span', null, bot ? bot.name : 'Bots')
            ),
            { className: 'orbit-bot-toggle', 'aria-haspopup': 'dialog' }
          ),
        page === 'profile'
          ? bot &&
              h(Profile, {
                bot,
                instructions: session.instructions,
                template: bots.find((item) => item.name === bot.name),
              })
          : page === 'unsupported'
            ? h(
                Drawer,
                { title: 'Update required' },
                h(
                  'div',
                  null,
                  botHeader('Update required'),
                  'This version of Kodelet does not support conversation settings.'
                )
              )
            : page === 'bots'
              ? h(BotPicker, { selected: bot, bots })
              : page && typeof page === 'object'
                ? h(BotEditor, { edit: page.edit, current: page.current, newChat })
                : page && h(Library, { page, clips, insert })
      ),
      newChat &&
        h(
          Fragment,
          null,
          h(
            'div',
            { className: 'orbit-hero' },
            bot
              ? h(
                  'div',
                  { className: 'orbit-portrait', style: { '--tint': faces[bot.face].tint } },
                  button(`Edit ${bot.name} for this chat`, editCurrent, avatar(bot), {
                    className: 'orbit-edit-portrait',
                    'aria-haspopup': 'dialog',
                  })
                )
              : h(Eclipse),
            h('h1', null, bot ? `Chat with ${bot.name}` : 'What’s on your mind?'),
            bot && h('p', null, bot.role)
          ),
          h(
            'div',
            { className: 'orbit-starters' },
            (bot ? bot.starters || personalStarters : starters.slice(0, 5)).map(
              ([name, symbol, text, color]) =>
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

const faces = {
  astro: { label: 'Astronaut', tint: '#c2adff' },
  robot: { label: 'Robot', tint: '#93e8d5' },
  cat: { label: 'Cat', tint: '#ffc386' },
  sun: { label: 'Sun', tint: '#ffe380' },
};
const presets = [
  {
    name: 'Nova',
    role: 'Science tutor',
    face: 'astro',
    instructions: 'Explain with a vivid analogy, then ask me a question.',
    starters: [
      ['Black holes', 'learn', 'What happens to time near a black hole?', faces.astro.tint],
      ['Moonlight', 'bulb', 'Why can we see the Moon during the day?', faces.sun.tint],
      ['Test me', 'book', 'Quiz me on the solar system, one question at a time.', faces.robot.tint],
    ],
  },
  {
    name: 'Pip',
    role: 'Coding partner',
    face: 'robot',
    instructions: 'Start with a tiny runnable example and point out an edge case.',
    starters: [
      ['Build', 'code', 'Show me a CSS-only loading spinner.', faces.robot.tint],
      ['Debug', 'search', 'Why does 0.1 + 0.2 differ from 0.3 in JavaScript?', faces.cat.tint],
      ['Teach me', 'learn', 'Show how a Go channel works.', faces.astro.tint],
    ],
  },
  {
    name: 'Miso',
    role: 'Travel guide',
    face: 'cat',
    instructions: 'Think like a local. Suggest a walk and a snack, and flag what to verify.',
    starters: [
      ['Kyoto', 'map', 'Plan a slow morning near the Kamo River.', faces.cat.tint],
      ['London', 'map', 'Where could I walk from London Bridge on a Sunday?', faces.robot.tint],
      ['Surprise me', 'bulb', 'Pick a seaside town for a day trip from Tokyo.', faces.astro.tint],
    ],
  },
];
const personalStarters = [
  [
    'Say hello',
    'book',
    'Introduce yourself and suggest two things we could do together.',
    faces.astro.tint,
  ],
  [
    'Get started',
    'bulb',
    'Ask me one question about my goal to help us get started.',
    faces.sun.tint,
  ],
];

// Read-only import from earlier versions of Orbit.
const botKey = 'orbit.personal-bots.v1';
// Leave room for the name and role under the daemon's 8 KiB UTF-8 limit.
const maxInstructions = 2048;
function sameBot(a, b) {
  return (
    a.name === b.name && a.role === b.role && a.face === b.face && a.instructions === b.instructions
  );
}
// Keep built-in names stable so overrides retain their starters and position.
function botTemplates(saved) {
  return [
    ...saved.filter((bot) => !presets.some((p) => p.name === bot.name)),
    ...presets.map((p) => saved.find((bot) => bot.name === p.name) || p),
  ];
}
function validBot(bot) {
  return (
    bot &&
    Object.hasOwn(faces, bot.face) &&
    typeof bot.name === 'string' &&
    typeof bot.role === 'string' &&
    /^[^\r\n]{1,24}$/.test(bot.name) &&
    /^[^\r\n]{1,36}$/.test(bot.role) &&
    typeof bot.instructions === 'string' &&
    bot.instructions.trim().length > 0 &&
    bot.instructions.length <= maxInstructions
  );
}
function legacyBots() {
  try {
    return JSON.parse(localStorage.getItem(botKey) || '[]')
      .filter(validBot)
      .map(({ name, role, face, instructions }) => ({ name, role, face, instructions }));
  } catch {
    return [];
  }
}
function introduction(bot) {
  return `Your name is ${bot.name}. Your role is ${bot.role}.\n`;
}
function identity(metadata) {
  const name = metadata?.['orbit.name'];
  const role = metadata?.['orbit.role'];
  const face = metadata?.['orbit.face'];
  if (!name || !role || !Object.hasOwn(faces, face)) return null;
  return { name, role, face, starters: presets.find((item) => item.name === name)?.starters };
}
function botSettings(session, bot) {
  const settings = { ...session };
  const metadata = { ...settings.metadata };
  if (bot) {
    metadata['orbit.name'] = bot.name;
    metadata['orbit.role'] = bot.role;
    metadata['orbit.face'] = bot.face;
    metadata['composer.placeholder'] = `Ask ${bot.name}…`;
    settings.instructions = introduction(bot) + bot.instructions;
  } else {
    for (const key of ['orbit.name', 'orbit.role', 'orbit.face', 'composer.placeholder'])
      delete metadata[key];
    delete settings.instructions;
  }
  if (Object.keys(metadata).length) settings.metadata = metadata;
  else delete settings.metadata;
  return Object.keys(settings).length ? settings : null;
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
  bots: 'M12 3v3M7 6h10q3 0 3 3v8q0 3-3 3H7q-3 0-3-3V9q0-3 3-3ZM9 11v3m6-3v3M2 11v4m20-4v4',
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
  .orbit-face { width: 33px; height: 33px; flex: none; border-radius: 50%; padding: 2px; background: color-mix(in srgb, var(--tint) 17%, #191920) }
  .orbit-bot-row { display: flex; align-items: center; gap: 3px; padding-right: 4px }
  .orbit-bot-row .orbit-row { min-height: 51px; min-width: 0; gap: 11px; padding: 5px 10px; font-size: 14px; font-weight: 550 }
  .orbit-bot-row .orbit-row small { display: block; margin-top: 1px; overflow: hidden; text-overflow: ellipsis; color: #a3a3af; font-weight: 400 }
  .orbit-bot-row .orbit-row > svg + span { flex: 1 }
  .orbit-history .orbit-face { width: 21px; height: 21px; padding: 0 }
  .orbit-history { min-height: 37px; font-size: 13.5px; font-weight: 400; color: #c4c4cc; gap: 9px }
  .orbit-history span { flex: 1 }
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
  .orbit-tools { display: flex; align-items: center; gap: 6px }
  .orbit-tools .orbit-face { width: 23px; height: 23px; padding: 0 }
  .orbit-tools .orbit-bot-toggle span { max-width: 98px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap }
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
  .composer-surface:has(.orbit-bot-toggle .orbit-face) .composer-instructions { display: none }
  .orbit-edit-portrait { pointer-events: auto; border-radius: 50%; cursor: pointer; transition: scale .2s }
  .orbit-edit-portrait:hover { scale: 1.04 }
  .orbit-edit-portrait:focus-visible { outline: 2px solid var(--tint); outline-offset: 4px }
  .orbit-inspect { border-radius: 50%; cursor: pointer }
  .orbit-profile { display: flex; align-items: center; gap: 14px; margin: 12px 0; font-size: 20px }
  .orbit-profile .orbit-face { width: 68px; height: 68px }
  .orbit-profile small { display: block; font-size: 14px; color: #abaaba }
  .orbit-profile + div article { white-space: pre-wrap; overflow-wrap: anywhere; line-height: 1.65; font-size: 15px }
  .orbit-hero canvas { height: var(--planet-h); width: 100%; object-fit: contain; mask-image: linear-gradient(transparent, black 10% 90%, transparent) }
  .orbit-hero h1 { margin-top: 7px; text-align: center; letter-spacing: -.045em; font-size: var(--headline); line-height: 1.2; font-weight: 500; color: #f2f2f4 }
  .orbit-portrait { width: 100%; height: var(--planet-h); display: grid; place-items: center; position: relative; isolation: isolate;
    background: radial-gradient(ellipse 38% 65%, color-mix(in srgb, var(--tint) 17%, transparent), transparent) }
  .orbit-portrait::before, .orbit-portrait::after { content: ''; position: absolute; height: 37%; width: min(74%,330px); border: 1px solid color-mix(in srgb,var(--tint) 28%,transparent); border-radius: 50%; transform: rotate(-14deg); z-index: -1 }
  .orbit-portrait::after { transform: rotate(14deg); width: min(64%,288px); opacity: .45 }
  .orbit-portrait .orbit-face { width: calc(var(--planet-h) * .68); height: auto; padding: 5px; background: #1d1d27; border: 1px solid color-mix(in srgb,var(--tint) 42%,transparent); box-shadow: 0 0 44px color-mix(in srgb,var(--tint) 20%,transparent) }
  .orbit-hero:has(.orbit-portrait) h1 { white-space: nowrap; max-width: 100%; overflow: hidden; text-overflow: ellipsis; font-size: min(34px,var(--headline)); padding-inline: 6px }
  .orbit-hero p { color: #b6b6c3; text-align: center; font: 15px/1.45 var(--orbit-font); margin-top: 6px; max-width: 100%; white-space: nowrap; overflow: hidden; text-overflow: ellipsis }
  .chat-main-panel:has(.chat-empty-state) .orbit-starters { position: absolute; inset: calc(100% + 22px) 0 auto; display: flex; justify-content: center; flex-wrap: wrap; gap: 9px }
  .orbit-starters button { font: 13px var(--orbit-font); display: flex; align-items: center; gap: 8px; color: #d6d6df; border-radius: 99px; padding: 10px 16px; border: 1px solid #ffffff18; background: #ffffff04 }
  .orbit-starters button:hover { background: #ffffff0b; border-color: #ffffff35; color: white }
  @container (max-width: 610px) {
    .orbit-tools { gap: 4px }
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
  @container (max-width: 410px) {
    .composer-dock .composer-control-grid:has(.orbit-bot-toggle) .composer-context-cluster { grid-row: 3; grid-column: 1 / -1; justify-content: center }
  }
  @container (350px < width <= 410px) {
    .composer-control-grid:has(.orbit-bot-toggle):not(:has(.composer-leading-actions button + button)) .orbit-tools > button { width: auto; padding: 0 10px }
    .composer-control-grid:has(.orbit-bot-toggle):not(:has(.composer-leading-actions button + button)) .orbit-tools > button span { display: inline-block; max-width: 64px }
  }
  @container (max-width: 350px) {
    .composer-dock .composer-control-grid .composer-context-cluster { grid-row: 3; grid-column: 1 / -1; justify-content: center }
    .composer-control-grid:not(:has(.composer-leading-actions button + button)) .orbit-tools > button:first-child { width: auto; padding: 0 12px }
    .composer-control-grid:not(:has(.composer-leading-actions button + button)) .orbit-tools > button:first-child span { display: inline }
  }
  @media (max-width: 650px) {
    .chat-main-panel:has(.orbit-hero):has(.chat-empty-state) { --planet-h: 141px; --headline: 28px }
    .orbit-hero canvas { width: 139%; max-width: none }
    .chat-main-panel:has(.chat-empty-state) .composer-dock:has(.orbit-hero) > div { padding-bottom: max(22dvh, 135px) }
    .orbit-nav .orbit-row, .orbit-project .orbit-icon { min-height: 42px }
  }
  @media (max-height: 600px) {
    .orbit-hero canvas, .orbit-portrait, .orbit-hero p { display: none }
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
  .chat-message-panel-assistant:has(.orbit-byline) .chat-message-heading { display: none }
  .chat-assistant-blocks > div:has(> .orbit-message .orbit-byline) { padding-top: 44px }
  .orbit-byline { position: absolute; inset: 0 0 auto; display: flex; align-items: center; gap: 9px; color: #f0f0f4; font: 550 16px var(--orbit-font); overflow-wrap: anywhere }
  .orbit-byline small { color: #9898a3; font: 12px var(--orbit-font); white-space: nowrap }
  .orbit-byline span { white-space: nowrap; text-overflow: ellipsis; overflow: hidden }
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
  .orbit-shelf .orbit-bot-row { margin-bottom: 8px; background: #1c1c20; border-radius: 16px; padding: 3px }
  .orbit-shelf .orbit-bot-row .orbit-row { min-height: 68px; font-size: 16px; gap: 14px }
  .orbit-shelf .orbit-bot-row small { text-align: left; font-size: 13px; margin-top: 3px }
  .orbit-shelf .orbit-face { width: 46px; height: 46px }
  .orbit-create { display: flex; align-items: center; justify-content: center; gap: 9px; width: 100%; min-height: 46px; border-radius: 14px; background: #ffffff0a; color: #e4e4ee; margin-top: 12px }
  .orbit-create:hover { background: #ffffff14 }
  .orbit-shelf .orbit-bot-form { padding: 3px; margin: -3px }
  .orbit-portraits { display: flex; align-items: center; justify-content: space-evenly; margin: 7px 0 28px }
  .orbit-portraits button { padding: 4px; border: 2px solid transparent; border-radius: 50% }
  .orbit-portraits button[aria-pressed=true] { border-color: #fafafa }
  .orbit-portraits .orbit-face { width: clamp(43px, 14vw, 66px); height: auto }
  .orbit-bot-form label, .orbit-bot-form label:focus-within { display: block; padding: 0; margin: 0 0 19px; color: #cccdd6; font-size: 14px; border: none }
  .orbit-bot-form :is(input,textarea) { display: block; width: 100%; padding: 12px 14px; margin-top: 7px; color: #f0f0f4; background: #1e1e22; border: 1px solid #ffffff22; border-radius: 13px; font: 16px/1.45 var(--orbit-font); outline: none }
  .orbit-bot-form :is(input,textarea):focus { border-color: #b3c9fa }
  .orbit-bot-form textarea { min-height: 130px; resize: vertical }
  .orbit-bot-form p { font-size: 13px; margin-bottom: 16px }
  .orbit-bot-form .orbit-save { background: #eeeef1; color: #111114; font-weight: 560 }
  .orbit-bot-form .orbit-save:hover { background: white }
  .orbit-shelf :is(.orbit-remove,[role=alert]) { color: #ffb59e }
`;
