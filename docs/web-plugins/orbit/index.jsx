// The build inlines the artwork and stylesheet in one browser module.
import citadel from './citadel.webp';
import css from './orbit.css';
import faces from './portraits.json';
import portraits from './portraits.webp';

const stylesheet = `${css}
.chat-main-panel { --orbit-citadel: url(${citadel}) }
.orbit-face { background-image: url(${portraits}) }`;

export default async function activate({ React, replace, service }) {
  if (!service) throw new Error('Orbit requires its companion service.');
  const { useRef, useState, useEffect, useSyncExternalStore } = React;

  function icon(name, size = 18) {
    return (
      <svg
        width={size}
        height={size}
        viewBox="0 0 24 24"
        fill="none"
        stroke="currentColor"
        strokeWidth={1.7}
        strokeLinecap="round"
        strokeLinejoin="round"
        aria-hidden="true"
      >
        <path d={paths[name]} />
      </svg>
    );
  }

  function Button({ label, children = label, ...props }) {
    return (
      <button type="button" aria-label={label} title={label} {...props}>
        {children}
      </button>
    );
  }

  function IconButton({ symbol, size = 16, ...props }) {
    return (
      <Button className="orbit-icon" {...props}>
        {icon(symbol, size)}
      </Button>
    );
  }

  const faceIds = Object.keys(faces);
  function avatar({ face }) {
    const index = faceIds.indexOf(face);
    const backgroundPosition = `${((index % 4) * 100) / 3}% ${(Math.floor(index / 4) * 100) / 3}%`;
    return <span className="orbit-face" aria-hidden="true" style={{ backgroundPosition }} />;
  }

  // Sibling slots share navigation and the last confirmed service snapshot.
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
  const savedBots = (bots) => bots.filter((item) => !presets.some((p) => sameBot(item, p)));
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

  function BotRows({ bots, selected, start, edit }) {
    return bots.map((bot) => {
      const name = callSign(bot.name);
      const active = selected === bot.name;
      return (
        <div className="orbit-bot-row" key={bot.name}>
          <Button
            label={`Chat with ${name}`}
            onClick={() => start(bot)}
            className="orbit-row"
            aria-pressed={active}
            title={bot.instructions}
          >
            {avatar(bot)}
            <span>
              {name}
              <small>{bot.role}</small>
            </span>
            {active && icon('check', 16)}
          </Button>
          <IconButton
            label={`Edit ${name}`}
            onClick={() => edit(bot)}
            symbol="pen"
            size={15}
            aria-haspopup="dialog"
          />
        </div>
      );
    });
  }

  function Crest() {
    return (
      <svg
        viewBox="0 0 40 48"
        width={34}
        height={42}
        fill="none"
        stroke="currentColor"
        strokeWidth={1.5}
        aria-hidden="true"
      >
        <path d="M20 2 31 16V33L20 45 9 33V16Z M9 20 3 14V31L13 41 M31 20 37 14V31L27 41" />
        <path d="M20 8V39M14 29V19L20 11 26 19V29L20 36Z" />
        <path d="M20 15 25 24 20 32 15 24Z" fill="currentColor" />
      </svg>
    );
  }

  function Sidebar({ data, actions, BuiltIn }) {
    const [native, setNative] = useState(false);
    const [filter, setFilter] = useState(null);
    const { clips, bots, selected } = useShelf();
    function closeOnMobile() {
      // Release the mobile sidebar's focus trap before showing a dialog.
      if (window.matchMedia('(max-width: 1023px)').matches) actions.hide();
    }
    function start(bot) {
      closeOnMobile();
      if (data.activeId) actions.newChat();
      chooseTemplate(bot);
    }
    function show(page) {
      closeOnMobile();
      open(page);
    }
    function newChat(id) {
      setFilter(id ?? null);
      actions.newChat(id);
    }
    if (native)
      return (
        <div className="orbit-native">
          <Button label="Back to Orbit" onClick={() => setNative(false)}>
            {icon('back')}Back to Orbit
          </Button>
          <div>
            <BuiltIn />
          </div>
        </div>
      );
    const project = data.projects.find((p) => p.id === filter);
    const chats = data.conversations.filter((chat) => !project || chat.projectId === project.id);
    const online = data.runners.filter((r) => r.connected).length;
    return (
      <nav className="orbit-nav" aria-label="Orbit sidebar">
        <header>
          <Crest />
          <span>Orbit</span>
          <IconButton label="Collapse sidebar" symbol="collapse" size={19} onClick={actions.hide} />
        </header>
        <Button label="New chat" className="orbit-row orbit-new" onClick={() => newChat()}>
          {icon('plus', 19)}New chat
        </Button>
        <Button label="Search chats" className="orbit-row" onClick={actions.search}>
          {icon('search')}Search chats<kbd>{/Mac/.test(navigator.platform) ? '⌘ K' : 'Ctrl K'}</kbd>
        </Button>
        <Button
          label="Open library"
          className="orbit-row"
          onClick={() => show(clips.length ? 'saved' : 'prompts')}
        >
          {icon('book')}Library{clips.length > 0 && <small>{clips.length}</small>}
        </Button>
        <div className="orbit-nav-scroll">
          <h2>
            Bots
            <IconButton label="Create a bot" symbol="plus" onClick={() => show({})} />
          </h2>
          <BotRows bots={bots} selected={selected} start={start} edit={(edit) => show({ edit })} />
          <h2>
            Projects
            <IconButton label="New project" symbol="plus" onClick={actions.newProject} />
          </h2>
          {data.projects.map((p) => (
            <div className="orbit-project" key={p.id}>
              <Button
                label={`Filter by ${p.name}`}
                onClick={() => setFilter(project === p ? null : p.id)}
                className="orbit-row"
                aria-pressed={project === p}
              >
                {icon('folder')}
                <span>{p.name}</span>
              </Button>
              <IconButton
                label={`New chat in ${p.name}`}
                symbol="plus"
                onClick={() => newChat(p.id)}
              />
            </div>
          ))}
          {!data.projects.length && (
            <Button label="Create a project" className="orbit-row" onClick={actions.newProject} />
          )}
          <h2>
            {project ? <span>{project.name}</span> : 'Recent'}
            {project && (
              <IconButton label="Show all chats" symbol="close" onClick={() => setFilter(null)} />
            )}
          </h2>
          {chats.map((chat) => {
            const bot = identity(chat.sessionMetadata);
            return (
              <Button
                key={chat.id}
                label={chat.title}
                onClick={() => actions.select(chat.id)}
                className="orbit-row orbit-history"
                aria-current={chat.id === data.activeId ? 'page' : undefined}
              >
                {bot && avatar(bot)}
                <span>{chat.title}</span>
                {chat.running && <i role="img" aria-label="Running" />}
              </Button>
            );
          })}
          {!chats.length && <p>{data.loading ? 'Loading…' : 'No chats here yet.'}</p>}
          {data.hasMore && (
            <Button
              label="Load older chats"
              className="orbit-row"
              onClick={() => actions.loadOlder(project?.id)}
            />
          )}
        </div>
        <Button
          label="Show original Kodelet sidebar and settings"
          className="orbit-account"
          onClick={() => setNative(true)}
        >
          <span className="orbit-avatar">{icon('terminal', 17)}</span>
          <div>
            Kodelet
            <small>
              {online > 0 && <i />}
              {online
                ? `${online} ${online === 1 ? 'runner' : 'runners'} online`
                : 'No runners online'}
            </small>
          </div>
          {icon('settings', 17)}
        </Button>
      </nav>
    );
  }

  function MessageActions({ data, BuiltIn }) {
    const { clips, saving } = useShelf();
    const { role, extensionId, streaming, conversationId, text } = data;
    if (role === 'user') {
      return extensionId ? (
        <BuiltIn />
      ) : (
        <div className="orbit-own-message">
          <BuiltIn />
        </div>
      );
    }
    const bot = !extensionId && identity(data.session?.metadata);
    if (streaming && !bot) return <BuiltIn />;
    const saved = clips.find((c) => c.text === text && c.id === conversationId);
    function toggleSaved() {
      if (saved) remove(saved);
      else persist({ clips: [{ id: conversationId, text }, ...shelf.clips] });
    }
    return (
      <div className="orbit-message">
        {bot && (
          <div className="orbit-byline">
            <Button
              label={`View ${bot.name}’s instructions`}
              onClick={() => open('profile')}
              className="orbit-inspect"
            >
              {avatar(bot)}
            </Button>
            <span>{bot.name}</span>
          </div>
        )}
        <BuiltIn />
        {!streaming && (
          <Button
            label={saved ? 'Remove from library' : 'Save reply to library'}
            onClick={toggleSaved}
            aria-pressed={!!saved}
            disabled={saving}
          >
            {icon(saved ? 'check' : 'bookmark', 15)}
            {saved ? 'Saved' : 'Save'}
          </Button>
        )}
        {!streaming && saved && (
          <Button label="View saved replies" onClick={() => open('saved')}>
            View in library
          </Button>
        )}
      </div>
    );
  }

  function Drawer({ title, library = false, children }) {
    const modal = useRef(null);
    useEffect(() => {
      const dialog = modal.current;
      dialog.showModal();
      return () => dialog.close();
    }, []);
    return (
      <dialog
        ref={modal}
        aria-label={library ? 'Orbit library' : title}
        className="orbit-shelf"
        onCancel={() => open(null)}
        onPointerUp={(e) => {
          if (e.target === modal.current) open(null);
        }}
      >
        <div>
          <header>
            {icon(library ? 'book' : 'bots', 21)}
            <h2>{title}</h2>
            <IconButton
              label={library ? 'Close library' : 'Close bots'}
              symbol="close"
              size={20}
              onClick={() => open(null)}
            />
          </header>
          {children}
        </div>
      </dialog>
    );
  }

  function Prompt({ item, insert, library = false }) {
    const [name, symbol, text] = item;
    const label = library ? `Insert ${name}` : name;
    return (
      <Button
        label={label}
        title={library ? label : text}
        className={library ? 'orbit-prompt' : undefined}
        aria-description={library ? undefined : text}
        onClick={() => insert(text)}
      >
        <strong>
          {icon(symbol, library ? 18 : 19)}
          {name}
          {icon('insert', 16)}
        </strong>
        <span>{text}</span>
      </Button>
    );
  }

  function Library({ page, insert }) {
    const { clips, saving, error } = useShelf();
    const [query, search] = useState('');
    const prompts = page === 'prompts';
    const matches = (text) => text.toLowerCase().includes(query.trim().toLowerCase());
    const items = prompts
      ? starters.filter(([name, , text]) => matches(`${name} ${text}`))
      : clips.filter((c) => matches(c.text));
    function switchPage(next) {
      search('');
      open(next);
    }
    return (
      <Drawer title="Library" library>
        <div className="orbit-switch">
          <Button label="Prompts" onClick={() => switchPage('prompts')} aria-pressed={prompts} />
          <Button label="Saved replies" onClick={() => switchPage('saved')} aria-pressed={!prompts}>
            Saved · {clips.length}
          </Button>
        </div>
        <label>
          {icon('search', 17)}
          <input
            type="search"
            placeholder={prompts ? 'Search prompts' : 'Search saved replies'}
            aria-label="Search library"
            value={query}
            onChange={(e) => search(e.target.value)}
          />
        </label>
        <div className="orbit-shelf-scroll">
          {error && <p role="alert">{error}</p>}
          {!items.length && (
            <p>
              {query ? 'No matches. Try another word.' : 'Use Save under a reply to keep it here.'}
            </p>
          )}
          {prompts
            ? items.map((item) => <Prompt key={item[0]} item={item} insert={insert} library />)
            : items.map((clip) => (
                <article key={clips.indexOf(clip)}>
                  <p>{clip.text}</p>
                  <footer>
                    <Button
                      label="Quote in draft"
                      onClick={() => insert(`> ${clip.text.replaceAll('\n', '\n> ')}\n\n`)}
                    />
                    <IconButton
                      label="Remove saved reply"
                      symbol="trash"
                      onClick={() => remove(clip)}
                      disabled={saving}
                    />
                  </footer>
                </article>
              ))}
        </div>
        <small>
          {prompts
            ? 'Insert a prompt, edit it, then send when ready.'
            : 'Saved on this server until you remove them, even if you delete the chat.'}
        </small>
      </Drawer>
    );
  }

  function BotPicker({ selected, bots }) {
    const { saving, error } = useShelf();
    const saved = savedBots(bots);
    // Import browser-only templates only on request, never over a saved name.
    const local = legacyBots().filter(
      (bot) => !saved.some((item) => item.name.toLowerCase() === bot.name.toLowerCase())
    );
    return (
      <Drawer title="Choose a bot">
        <p>
          Use the pencil to edit a bot for future chats. Select its portrait above the composer to
          tailor just this chat.
        </p>
        <div className="orbit-shelf-scroll">
          <BotRows
            bots={bots}
            selected={selected}
            start={chooseTemplate}
            edit={(edit) => open({ edit })}
          />
          {error && <p role="alert">{error}</p>}
          {local.length > 0 && (
            <Button
              label="Import local bots"
              onClick={() => persist({ bots: [...saved, ...local] })}
              className="orbit-create"
              disabled={saving}
            >
              Copy local bots to this server · {local.map((bot) => bot.name).join(', ')}
            </Button>
          )}
          <Button label="Create a bot" onClick={() => open({})} className="orbit-create">
            {icon('plus')}Create a bot
          </Button>
          {selected && (
            <Button
              label="Chat without a bot"
              onClick={() => choose(null)}
              className="orbit-create"
            />
          )}
        </div>
        <small>Bots use your selected model and existing tool permissions.</small>
      </Drawer>
    );
  }

  function Profile({ bot, instructions, template }) {
    return (
      <Drawer title="Conversation instructions">
        <div className="orbit-profile">
          {avatar(bot)}
          <div>
            <strong>{bot.name}</strong>
            <small>{bot.role}</small>
          </div>
        </div>
        <div className="orbit-shelf-scroll">
          <article>{instructions}</article>
          <p>Saved with this conversation. Changes to the bot apply only to new chats.</p>
          {template && (
            <Button
              label="Edit bot for new chats"
              onClick={() => open({ edit: template })}
              className="orbit-create"
            >
              {icon('pen', 16)}Edit bot for new chats
            </Button>
          )}
        </div>
      </Drawer>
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
      const saved = savedBots(remaining);
      const editor = shelf.page;
      if (!(await persist({ bots: saved })) || shelf.page !== editor) return;
      open(null);
      if (newChat && !remove) chooseTemplate(next);
      if (newChat && remove && shelf.selected === edit.name) chooseTemplate(preset || null);
    }
    function field(key, label, placeholder, maxLength) {
      const Input = key === 'instructions' ? 'textarea' : 'input';
      return (
        <label htmlFor={`orbit-${key}`}>
          {label}
          <Input
            id={`orbit-${key}`}
            value={bot[key]}
            disabled={saving}
            maxLength={maxLength}
            placeholder={placeholder}
            required
            onChange={(e) => change(key, e.target.value)}
          />
        </label>
      );
    }
    function submit(event) {
      event.preventDefault();
      save(false);
    }
    const saveLabel = current ? 'Apply to chat' : newChat ? 'Save and use' : 'Save bot';
    return (
      <Drawer title={title}>
        <form className="orbit-bot-form orbit-shelf-scroll" onSubmit={submit}>
          <div className="orbit-portrait-label">
            Avatar<span>{faces[bot.face]}</span>
          </div>
          <fieldset className="orbit-portraits" aria-label="Avatar">
            {Object.entries(faces).map(([face, label]) => (
              <Button
                key={face}
                label={label}
                onClick={() => change('face', face)}
                disabled={saving}
                aria-pressed={bot.face === face}
              >
                {avatar({ face })}
              </Button>
            ))}
          </fieldset>
          {!preset && field('name', 'Name', 'e.g. Orion', 24)}
          {field('role', 'Role', 'e.g. Writing coach', 36)}
          {field(
            'instructions',
            'Instructions',
            'Start with one thing I did well. Suggest a specific edit, then ask a question.',
            maxInstructions
          )}
          <p>
            {current
              ? 'This changes only the next chat, not your saved bot. Instructions are stored with the conversation when you send.'
              : 'Saved on this server for new chats. Existing chats keep their original instructions. Avoid secrets.'}
          </p>
          {(error || serviceError) && <p role="alert">{error || serviceError}</p>}
          <button type="submit" className="orbit-create orbit-save" disabled={saving}>
            {saving ? 'Saving…' : saveLabel}
          </button>
          {preset && !sameBot(edit, preset) && (
            <Button label="Restore defaults" onClick={() => save(true)} className="orbit-create" />
          )}
          {edit && !current && !preset && (
            <Button
              label={confirming ? 'Confirm removal' : 'Remove bot'}
              onClick={() => (confirming ? save(true) : confirm(true))}
              className="orbit-create orbit-remove"
            >
              {confirming ? 'Remove from this server?' : 'Remove bot'}
            </Button>
          )}
        </form>
      </Drawer>
    );
  }

  function Footer({ BuiltIn, data, actions }) {
    const { page, bots, pending } = useShelf();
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
      setDraft(draft && !draft.endsWith('\n\n') ? `${draft}\n\n${text}` : draft + text);
      open(null);
      requestAnimationFrame(focus);
    }
    return (
      <>
        <style>{stylesheet}</style>
        <BuiltIn />
        <div className="orbit-tools">
          <Button label="Prompt library" onClick={() => open('prompts')} aria-haspopup="dialog">
            {icon('grid', 16)}
            <span>Prompts</span>
          </Button>
          {(newChat || bot) && (
            <Button
              label={newChat ? 'Choose a bot' : `View ${bot.name}’s profile`}
              onClick={() => open(newChat ? 'bots' : 'profile')}
              className="orbit-bot-toggle"
              aria-haspopup="dialog"
            >
              {bot ? avatar(bot) : icon('bots', 17)}
              <span>{bot?.name ?? 'Bots'}</span>
            </Button>
          )}
          {page === 'profile' && bot && (
            <Profile bot={bot} instructions={session.instructions} template={template} />
          )}
          {page === 'unsupported' && (
            <Drawer title="Update required">
              This version of Kodelet does not support conversation settings.
            </Drawer>
          )}
          {page === 'bots' && <BotPicker selected={selected} bots={bots} />}
          {page && typeof page === 'object' && <BotEditor {...page} newChat={newChat} />}
          {(page === 'saved' || page === 'prompts') && <Library page={page} insert={insert} />}
        </div>
        {newChat && (
          <Welcome bot={bot} selected={selected} editCurrent={editCurrent} insert={insert} />
        )}
      </>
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
    return (
      <>
        <div className="orbit-hero">
          {bot ? (
            <Button
              label={`Edit ${bot.name} for this chat`}
              onClick={editCurrent}
              className="orbit-edit-portrait"
              aria-haspopup="dialog"
            >
              <span className="orbit-portrait">
                {avatar(bot)}
                {icon('pen', 14)}
              </span>
              <span className="orbit-intro">
                <strong>{bot.name}</strong>
                <span>{bot.role}</span>
              </span>
            </Button>
          ) : (
            <div className="orbit-greeting">
              <p>
                {icon('calendar', 16)}
                {date}
              </p>
              <h1>Command deck</h1>
            </div>
          )}
        </div>
        <section className="orbit-starters" aria-label="Prompt ideas">
          <header>
            <h2>Prompt ideas</h2>
            {bot ? (
              <Button label="Browse prompts" onClick={() => open('prompts')}>
                Browse prompts{icon('arrow', 16)}
              </Button>
            ) : (
              <Button label="More ideas" onClick={() => setOffset((i) => (i + 3) % ideas.length)}>
                {icon('cycle', 16)}More ideas
              </Button>
            )}
          </header>
          <div aria-live="polite">
            {visible.map((item) => (
              <Prompt key={item[0]} item={item} insert={insert} />
            ))}
          </div>
        </section>
      </>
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
