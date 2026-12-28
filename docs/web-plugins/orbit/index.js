// The build inlines the artwork and stylesheet in one browser module.
import citadel from './citadel.webp';
import portraits from './portraits.webp';
import faces from './portraits.json';
import css from './orbit.css';

const stylesheet = `${css}
.chat-main-panel { --orbit-citadel: url(${citadel}) }
.orbit-face { background-image: url(${portraits}) }`;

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

  // The portrait sheet reads left to right. The first four IDs predate it and
  // remain valid in personal templates and immutable conversation snapshots.
  const faceIds = Object.keys(faces);
  function avatar({ face }) {
    const index = faceIds.indexOf(face);
    return h('span', {
      className: 'orbit-face',
      'aria-hidden': true,
      style: {
        backgroundPosition: `${((index % 4) * 100) / 3}% ${(Math.floor(index / 4) * 100) / 3}%`,
      },
    });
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

  // Keep the original template names as storage keys. A personal bot with the
  // same name as a new call sign takes precedence, even if the case differs.
  function callSign(name) {
    const alias = presets.find((item) => item.name === name)?.callSign;
    if (!alias || shelf.bots.some((item) => item.name.toLowerCase() === alias.toLowerCase())) {
      return name;
    }
    return alias;
  }
  const chooseTemplate = (bot) => choose(bot && { ...bot, name: callSign(bot.name) });

  function botRow(bot, active, start, edit) {
    const name = callSign(bot.name);
    return h(
      'div',
      { className: 'orbit-bot-row', key: bot.name },
      button(
        `Chat with ${name}`,
        () => start(bot),
        h(
          Fragment,
          null,
          avatar(bot),
          h('span', null, name, h('small', null, bot.role)),
          active && icon('check', 16)
        ),
        { className: 'orbit-row', 'aria-pressed': active, title: bot.instructions }
      ),
      button(`Edit ${name}`, () => edit(bot), icon('pen', 15), {
        className: 'orbit-icon',
        'aria-haspopup': 'dialog',
      })
    );
  }

  function crest() {
    // Three lancets and a suspended diamond echo the citadel in the panorama.
    return h(
      'svg',
      {
        viewBox: '0 0 40 48',
        width: 34,
        height: 42,
        fill: 'none',
        stroke: 'currentColor',
        strokeWidth: 1.5,
        'aria-hidden': true,
      },
      h('path', { d: 'M20 2 31 16V33L20 45 9 33V16Z M9 20 3 14V31L13 41 M31 20 37 14V31L27 41' }),
      h('path', { d: 'M20 8V39M14 29V19L20 11 26 19V29L20 36Z' }),
      h('path', { d: 'M20 15 25 24 20 32 15 24Z', fill: 'currentColor' })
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
      chooseTemplate(bot);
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
        crest(),
        h('span', null, 'Orbit'),
        h('small', null, 'by Kodelet'),
        button('Collapse sidebar', actions.hide, icon('collapse', 19), { className: 'orbit-icon' })
      ),
      button(
        'New chat',
        () => {
          setFilter(null);
          actions.newChat();
        },
        h(Fragment, null, icon('plus', 19), 'New chat'),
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
        data.projects.map((p) =>
          h(
            'div',
            {
              className: 'orbit-project',
              key: p.id,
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
            ? items.map(([name, symbol, text]) =>
                button(
                  `Insert ${name}`,
                  () => insert(text),
                  h(
                    Fragment,
                    null,
                    h('strong', null, icon(symbol), name, icon('insert', 16)),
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
          'Use the pencil to edit a bot for future chats. Select its portrait above the composer to tailor just this chat.'
        ),
        h(
          'div',
          { className: 'orbit-shelf-scroll' },
          bots.map((bot) => botRow(bot, selected === bot.name, chooseTemplate, editBot)),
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
    const title = current
      ? 'Edit for this chat'
      : edit
        ? `Edit ${callSign(edit.name)}`
        : 'Create a bot';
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
        remaining.some((item) =>
          [item.name, callSign(item.name)].some(
            (name) => name.toLowerCase() === next.name.toLowerCase()
          )
        )
      ) {
        return setError('Choose a different name. You already have a bot with that name.');
      }
      if (!remove) remaining.unshift(next);
      const saved = remaining.filter((item) => !presets.some((p) => sameBot(item, p)));
      const editor = shelf.page;
      if (!(await persist({ bots: saved })) || shelf.page !== editor) return;
      open(null);
      if (newChat && !remove) chooseTemplate(next);
      if (newChat && remove && shelf.selected === edit.name) chooseTemplate(preset || null);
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
            { className: 'orbit-portrait-label' },
            'Avatar',
            h('span', null, faces[bot.face])
          ),
          h(
            'div',
            { className: 'orbit-portraits', role: 'group', 'aria-label': 'Avatar' },
            Object.entries(faces).map(([face, label]) =>
              button(label, () => change('face', face), avatar({ face }), {
                disabled: saving,
                key: face,
                'aria-pressed': bot.face === face,
              })
            )
          ),
          !preset && field('name', 'Name', 'e.g. Orion', 24),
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
    const template =
      bot && bots.find((item) => item.name === bot.name || callSign(item.name) === bot.name);
    const selected = template?.name ?? bot?.name ?? null;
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
      h('style', null, stylesheet),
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
                template,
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
              ? h(BotPicker, { selected, bots })
              : page && typeof page === 'object'
                ? h(BotEditor, { edit: page.edit, current: page.current, newChat })
                : page && h(Library, { page, clips, insert })
      ),
      newChat && h(Welcome, { bot, selected, editCurrent, insert })
    );
  }

  function Welcome({ bot, selected, editCurrent, insert }) {
    const [offset, setOffset] = useState(0);
    const ideas = bot
      ? presets.find((item) => item.name === selected)?.starters || personalStarters
      : starters;
    const visible = bot ? ideas : [0, 1, 2].map((i) => ideas[(offset + i) % ideas.length]);
    const [date] = useState(() =>
      new Date().toLocaleDateString('en', { weekday: 'long', month: 'long', day: 'numeric' })
    );
    return h(
      Fragment,
      null,
      h(
        'div',
        { className: 'orbit-hero' },
        bot
          ? button(
              `Edit ${bot.name} for this chat`,
              editCurrent,
              h(
                Fragment,
                null,
                h('span', { className: 'orbit-portrait' }, avatar(bot), icon('pen', 14)),
                h(
                  'span',
                  { className: 'orbit-intro' },
                  h('strong', null, bot.name),
                  h('span', null, bot.role)
                )
              ),
              { className: 'orbit-edit-portrait', 'aria-haspopup': 'dialog' }
            )
          : h(
              'div',
              { className: 'orbit-greeting' },
              h('p', null, icon('calendar', 16), date),
              h('h1', null, 'Command deck')
            )
      ),
      h(
        'section',
        { className: 'orbit-starters', 'aria-label': 'Prompt ideas' },
        h(
          'header',
          null,
          h('h2', null, 'Prompt ideas'),
          bot
            ? button(
                'Browse prompts',
                () => open('prompts'),
                h(Fragment, null, 'Browse prompts', icon('arrow', 16))
              )
            : button(
                'More ideas',
                () => setOffset((i) => (i + 3) % ideas.length),
                h(Fragment, null, icon('cycle', 16), 'More ideas')
              )
        ),
        h(
          'div',
          { 'aria-live': 'polite' },
          visible.map(([name, symbol, text]) =>
            button(
              name,
              () => insert(text),
              h(
                Fragment,
                null,
                h('strong', null, icon(symbol, 19), name, icon('insert', 16)),
                h('span', null, text)
              ),
              { key: name, title: text, 'aria-description': text }
            )
          )
        )
      )
    );
  }

  replace('sidebar', Sidebar);
  replace('composer.footer', Footer);
  replace('message.footer', MessageActions);
}

const presets = [
  {
    name: 'Nova',
    callSign: 'Asterion',
    role: 'Science tutor',
    face: 'astro',
    instructions: 'Explain with a vivid analogy, then ask me a question.',
    starters: [
      ['Black holes', 'learn', 'What happens to time near a black hole?'],
      ['Moonlight', 'bulb', 'Why can we see the Moon during the day?'],
      ['Test me', 'book', 'Quiz me on the solar system, one question at a time.'],
    ],
  },
  {
    name: 'Pip',
    callSign: 'Helix-9',
    role: 'Coding partner',
    face: 'robot',
    instructions: 'Start with a tiny runnable example and point out an edge case.',
    starters: [
      ['Build', 'code', 'Show me a CSS-only loading spinner.'],
      ['Debug', 'search', 'Why does 0.1 + 0.2 differ from 0.3 in JavaScript?'],
      ['Teach me', 'learn', 'Show how a Go channel works.'],
    ],
  },
  {
    name: 'Miso',
    callSign: 'Vesper',
    role: 'Travel guide',
    face: 'cat',
    instructions: 'Think like a local. Suggest a walk and a snack, and flag what to verify.',
    starters: [
      ['Kyoto', 'map', 'Plan a slow morning near the Kamo River.'],
      ['London', 'map', 'Where could I walk from London Bridge on a Sunday?'],
      ['Surprise me', 'bulb', 'Pick a seaside town for a day trip from Tokyo.'],
    ],
  },
];
const personalStarters = [
  ['Say hello', 'book', 'Introduce yourself and suggest two things we could do together.'],
  ['Get started', 'bulb', 'Ask me one question about my goal to help us get started.'],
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
  return { name, role, face };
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
  ],
  [
    'Write',
    'pen',
    'Write a short opening scene set on a night train. Let the sounds tell the story.',
  ],
  [
    'Code',
    'code',
    'Build a tiny interactive star map in one HTML file. Explain how to change its colours.',
  ],
  [
    'Learn',
    'learn',
    'Explain why the Moon always shows us the same face. Use an everyday analogy.',
  ],
  ['Plan', 'map', 'Plan a quiet day in Kyoto by bike, with three stops and a break for lunch.'],
  [
    'Compare',
    'grid',
    'Compare two approaches to my problem, including the main trade-off and when to pick each one.',
  ],
  [
    'Review',
    'search',
    'Review my draft for clarity. Suggest three concrete edits and explain why they help.',
  ],
  [
    'Summarize',
    'book',
    'Summarize this conversation in three points. Separate decisions from open questions.',
  ],
];

const paths = {
  bots: 'M12 2 19 9 12 16 5 9ZM3 9v8l9 5 9-5V9M12 16v6',
  calendar:
    'M5 5h14q2 0 2 2v12q0 2-2 2H5q-2 0-2-2V7q0-2 2-2M7 3v4m10-4v4M3 10h18M7 14h2m3 0h2m-7 3h2',
  arrow: 'M4 12h16m-7-7 7 7-7 7',
  cycle: 'M20 10a8 8 0 0 0-14-3L4 10m0-6v6h6m-6 4a8 8 0 0 0 14 3l2-3m0 6v-6h-6',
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
