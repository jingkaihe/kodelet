import {
  clip,
  cutShort,
  isJeeves,
  lastReply,
  metadataOf,
  readOnlyTools,
  readUpdates,
  receive,
  textOf,
  titleOf,
  transcript,
  writePrompt,
  writeUpdates,
} from './core.js';
import css from './jeeves.css';
import { createTranscript } from './transcript.jsx';

const maxAgents = 8;
const isMac = /Mac|iPhone|iPad/.test(navigator.userAgent);
const shortcut = isMac ? '⌘J' : 'Ctrl+J';
const pause = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

// Remembers which chat to reopen and which agents to report on, even after the browser
// restarts. Everything else is read back from the daemon.
function stored(key, value) {
  try {
    if (value === undefined) return JSON.parse(localStorage.getItem(key));
    if (value === null) localStorage.removeItem(key);
    else localStorage.setItem(key, JSON.stringify(value));
  } catch {
    // Private windows can refuse storage. Jeeves then starts with a new chat.
  }
  return null;
}

export default function activate({ React, replace, client, defineExtension, z }) {
  const { useEffect, useLayoutEffect, useRef, useSyncExternalStore } = React;
  const { api } = client;

  // The panel can unmount while Jeeves works, so its state lives outside React.
  let version = 0;
  let frame = 0;
  const listeners = new Set();
  const subscribe = (notify) => {
    listeners.add(notify);
    return () => listeners.delete(notify);
  };
  const useStore = () => useSyncExternalStore(subscribe, () => version);
  function changed() {
    version += 1;
    for (const notify of listeners) notify();
  }
  function changedSoon() {
    if (frame) return;
    frame = requestAnimationFrame(() => {
      frame = 0;
      changed();
    });
  }

  let page = null; // The tab strip's latest data and actions.
  const ui = { open: false, view: 'chat', confirm: null };
  const history = { chats: [], offset: 0, more: false, loading: false, error: '' };
  const chats = new Map();
  const agents = new Map();
  const blank = () => ({
    id: null,
    title: 'New chat',
    entries: [],
    live: null,
    queue: [],
    steered: [],
    updates: [],
    draft: '',
    error: '',
    session: null,
    saved: false,
    loading: false,
    syncing: false,
    running: false,
    elsewhere: false,
    unread: false,
  });
  let current = blank();

  // --- Conversations with Jeeves ---

  async function refresh(chat) {
    const saved = await api.getConversation(chat.id);
    chat.entries = transcript(saved);
    chat.title = titleOf(saved);
    chat.startedAt = saved.createdAt;
    chat.saved = true;
    chat.live = null;
    return saved;
  }

  async function send(chat, message) {
    chat.running = true;
    chat.error = '';
    const updates = readUpdates(message);
    const parts = [];
    chat.live = [
      updates.length ? { role: 'update', updates } : { role: 'user', text: message },
      { role: 'jeeves', parts },
    ];
    chat.abort = new AbortController();
    changed();
    try {
      // Tools attach for one turn at a time, so another tab can continue the chat.
      const extensions = [butler(chat)];
      const { signal } = chat.abort;
      chat.session = await client.createSession(
        chat.saved
          ? { resume: chat.id, extensions, signal }
          : {
              // The daemon fixes this list for the life of the chat.
              allowedTools,
              metadata: {
                'jeeves.role': 'butler',
                'composer.placeholder': 'Press ' + shortcut + ' to continue this chat with Jeeves',
              },
              extensions,
              signal,
            }
      );
      chat.id = chat.session.id;
      chats.set(chat.id, chat);
      if (chat === current) stored('jeeves.chat', chat.id);
      await chat.session.send(message, {
        signal,
        onEvent(event) {
          if (event.kind === 'user-message' && chat.steered.length) {
            const text = textOf(event.content).trim();
            if (chat.steered[0] === text) {
              chat.steered.shift();
              const next = [];
              chat.live.push({ role: 'user', text }, { role: 'jeeves', parts: next });
              changed();
              return;
            }
          }
          if (receive(chat.live.at(-1).parts, event)) changedSoon();
        },
      });
    } catch (error) {
      if (error.name !== 'AbortError') chat.error = error.message;
    }
    if (ui.confirm?.chat === chat) answer(false);
    await chat.session?.close().catch(() => {});
    chat.session = null;
    chat.steered = [];
    try {
      if (chat.id) await refresh(chat);
    } catch {
      if (!chat.saved) {
        // Nothing was saved, so let the user try the same message again.
        chat.id = null;
        chat.live = null;
        chat.draft ||= updates.length ? '' : message;
        if (chat === current) stored('jeeves.chat', null);
      }
    }
    const sent = !chat.error;
    chat.running = false;
    chat.unread = !ui.open || chat !== current;
    changed();
    next(chat);
    return sent;
  }

  function next(chat) {
    if (chat.running || chat.elsewhere || chat.syncing) return;
    if (chat.queue.length) void send(chat, chat.queue.shift());
    else if (chat.updates.length) {
      const updates = chat.updates.splice(0);
      void send(chat, writeUpdates(updates)).then((sent) => {
        for (const { resolve } of updates) resolve(sent);
      });
    }
  }

  function submit(chat, message) {
    const text = message.trim();
    if (!text) return;
    if (chat.running && chat.session) {
      chat.steered = [...chat.steered, text];
      changed();
      chat.session.steer(text).catch(() => {
        // The turn ended first. Send it as the next message instead.
        chat.steered = chat.steered.filter((item) => item !== text);
        chat.queue.push(text);
        next(chat);
      });
      return;
    }
    chat.queue.push(text);
    next(chat);
  }

  async function openChat(id) {
    ui.view = 'chat';
    let chat = chats.get(id);
    if (!chat) {
      chat = { ...blank(), id, saved: true, loading: true };
      chats.set(id, chat);
    }
    current = chat;
    if (ui.open) chat.unread = false;
    stored('jeeves.chat', id);
    changed();
    if (chat.running || chat.elsewhere || chat.syncing) return;
    // Hold new turns until the saved messages have loaded.
    chat.syncing = true;
    try {
      const saved = await refresh(chat);
      chat.error = '';
      if (saved.isRunning && !chat.running) {
        // Another tab owns this turn, or a reload interrupted it.
        chat.elsewhere = true;
        void follow(id).then(async () => {
          chat.elsewhere = false;
          await refresh(chat).catch(() => {});
          changed();
          next(chat);
        });
      }
    } catch (error) {
      if (error.status === 404) {
        chats.delete(id);
        if (current === chat) startChat();
      } else chat.error = error.message;
    }
    chat.loading = false;
    chat.syncing = false;
    changed();
    next(chat);
  }

  function startChat() {
    current = blank();
    ui.view = 'chat';
    stored('jeeves.chat', null);
    changed();
  }

  async function loadHistory(offset) {
    history.loading = true;
    history.error = '';
    changed();
    try {
      const list = await api.getConversations({
        sortBy: 'updated',
        sortOrder: 'desc',
        limit: 100,
        offset,
      });
      const found = list.conversations.filter(isJeeves);
      const known = offset ? history.chats : [];
      const fresh = found.filter(({ id }) => !known.some((chat) => chat.id === id));
      history.chats = [...known, ...fresh];
      history.offset = offset + list.conversations.length;
      history.more = list.hasMore;
    } catch (error) {
      history.error = error.message;
    }
    history.loading = false;
    changed();
  }

  // --- Agents ---

  /** Resolves when a chat's current run ends, including one that ended just now. */
  async function follow(id) {
    for (let failures = 0; failures < 20; ) {
      const controller = new AbortController();
      let error = '';
      const ended = new Promise((resolve) => {
        api
          .streamConversation(id, {
            level: 'lifecycle',
            signal: controller.signal,
            onEvent(event) {
              if (event.kind === 'error') error = event.error || 'The run failed.';
              if (event.kind === 'done')
                resolve(event.cancelled ? 'stopped' : error ? 'failed' : 'finished');
            },
          })
          .then(
            () => resolve(''),
            () => resolve('')
          );
      });
      try {
        const chat = await api.getConversation(id);
        const status = chat.isRunning ? await ended : 'finished';
        if (status) return { status, result: error || lastReply(await api.getConversation(id)) };
      } catch (cause) {
        if (cause.status === 404) return { status: 'deleted', result: 'This chat was deleted.' };
      } finally {
        controller.abort();
      }
      failures += 1;
      await pause(3000);
    }
    return { status: 'lost', result: 'The page lost contact with this chat.' };
  }

  const watchPrefix = 'jeeves.agent.';
  const watchKey = ({ id, owner }) => watchPrefix + owner + '.' + id;
  const watching = (id, owner) => agents.get(watchKey({ id, owner }))?.status === 'running';

  /** Lets one tab report on an agent. If that tab closes, one that is waiting takes over. */
  const exclusively = (key, act) =>
    navigator.locks ? navigator.locks.request(key, act) : Promise.resolve().then(act);

  /** Gives Jeeves an update as soon as his chat is free. Resolves to whether he got it. */
  async function tell(owner, update) {
    let chat = chats.get(owner);
    if (!chat) {
      chat = { ...blank(), id: owner, saved: true };
      chats.set(owner, chat);
    }
    try {
      // Another tab may be using the chat.
      if (!chat.running && (await api.getConversation(owner)).isRunning) await follow(owner);
    } catch (error) {
      if (error.status === 404) return true; // The user deleted it, so nobody is waiting.
    }
    return new Promise((resolve) => {
      chat.updates.push({ ...update, resolve });
      next(chat);
    });
  }

  async function report(key, agent, outcome) {
    const { status, result } = await outcome;
    if (agents.get(key) !== agent) return;
    agent.status = status;
    changed();
    const { id, title, owner } = agent;
    // The user already knows about an agent they had Jeeves stop. Keep the record of an
    // update that did not arrive, so that the next page load tries again.
    if (agent.quiet || (await tell(owner, { id, title, status, result }))) stored(key, null);
  }

  function watch(details, outcome = follow(details.id)) {
    const key = watchKey(details);
    const agent = { ...details, status: 'running' };
    agents.set(key, agent);
    stored(key, details);
    changed();
    void exclusively(key, () => {
      stored(key, details); // An earlier report may have cleared it while this one waited.
      return report(key, agent, outcome);
    });
  }

  /** Picks up an agent that an earlier page, or another tab, was following. */
  function resume(key) {
    const details = stored(key);
    if (!details) return;
    const agent = { ...details, status: 'running' };
    agents.set(key, agent);
    changed();
    void exclusively(key, () => {
      if (stored(key)) return report(key, agent, follow(agent.id));
      agents.delete(key); // The other tab has reported it.
      changed();
    });
  }

  /** Starts a turn without waiting for its reply. The object stops await from unwrapping it. */
  async function dispatch(session, message) {
    let accept;
    const accepted = new Promise((resolve) => {
      accept = resolve;
    });
    const outcome = session
      .send(message, { onEvent: () => accept(null) })
      .then(
        ({ content }) => ({ status: 'finished', result: content }),
        (error) => ({
          status: error.name === 'AbortError' ? 'stopped' : 'failed',
          result: error.message,
          error,
        })
      )
      .finally(() => session.close().catch(() => {}));
    const early = await Promise.race([accepted, outcome]);
    if (early?.error) throw early.error;
    return { outcome };
  }

  // --- What Jeeves can do on this page ---

  // One question at a time: the model can call several tools at once.
  let asking = Promise.resolve();
  function confirm(chat, request, signal) {
    const answered = asking.then(() => {
      if (signal.aborted) return false;
      ui.open = true;
      ui.view = 'chat';
      chat.unread = false;
      current = chat;
      return new Promise((resolve) => {
        const pending = { ...request, chat, resolve };
        ui.confirm = pending;
        signal.addEventListener('abort', () => ui.confirm === pending && answer(false), {
          once: true,
        });
        changed();
      });
    });
    asking = answered;
    return answered;
  }
  function answer(yes) {
    const { confirm: pending } = ui;
    ui.confirm = null;
    pending?.resolve(yes);
    changed();
  }

  async function projectNames() {
    return new Map((await api.getProjects()).map(({ id, name }) => [id, name]));
  }
  const describe = (chat, projects) => ({
    id: chat.id,
    title: titleOf(chat),
    status: chat.isRunning ? 'running' : 'idle',
    project: projects.get(chat.projectId),
    folder: chat.cwd,
    updated: chat.updatedAt,
  });
  const reply = (value) => ({ content: JSON.stringify(value, null, 1), structuredContent: value });
  const chatId = z
    .string()
    .regex(/^[\w-]+$/)
    .describe('The exact chat ID');

  const chatIds = z
    .array(chatId)
    .min(1)
    .max(25)
    .transform((ids) => [...new Set(ids)]);
  const projectId = z.string().min(1).describe('The exact project ID');
  const projectSettings = {
    folder: z.string().optional().describe('An existing absolute path on the runner'),
    runner_id: z.string().optional(),
    profile: z.string().optional().describe('The model profile for new chats'),
  };
  // Changing or stopping things waits for the user's answer.
  const patient = { timeoutInSec: 300 };
  const declined = 'The user declined, so nothing was deleted.';

  const butler = (chat) =>
    defineExtension((ext) => {
      ext.on('agent.init', () => ({ systemPrompt: { replace: writePrompt(new Date()) } }));
      addTools(ext, chat);
    });

  function addTools(ext, chat) {
    const tool = (name, description, inputSchema, execute, options) =>
      ext.registerTool({
        name: 'jeeves_' + name,
        description,
        inputSchema: z.object(inputSchema),
        ...options,
        execute,
      });

    tool(
      'page',
      "See the user's page: the chat they are viewing, its project and folder, their open tabs and their local time.",
      {},
      async () => {
        const { activeId, tabs } = page.data;
        const active = tabs.find(({ id }) => id === activeId);
        let viewing = 'A new chat with no messages yet';
        if (active && !active.draft) {
          const [saved, projects] = await Promise.all([
            api.getConversation(activeId),
            projectNames(),
          ]);
          viewing = { ...describe(saved, projects), projectId: saved.projectId };
        }
        return reply({
          viewing,
          tabs: tabs
            .filter(({ draft }) => !draft)
            .map(({ id, title, status }) => ({ id, title, status })),
          localTime: new Date().toString(),
        });
      }
    );

    tool(
      'chats',
      "List or search the user's chats and agents, newest first.",
      {
        search: z.string().optional().describe('Words to find in chats'),
        project_id: z.string().optional(),
        running_only: z.boolean().optional(),
        limit: z.number().int().min(1).max(50).default(20),
      },
      async ({ search, project_id: projectId, running_only: runningOnly, limit }) => {
        const [list, projects] = await Promise.all([
          api.getConversations({
            searchTerm: search,
            projectId,
            sortBy: 'updated',
            sortOrder: 'desc',
            limit: 100,
          }),
          projectNames(),
        ]);
        const found = list.conversations.filter(
          (item) => item.id !== chat.id && (!runningOnly || item.isRunning)
        );
        return reply({
          chats: found.slice(0, limit).map((item) => describe(item, projects)),
          more: list.hasMore || found.length > limit,
          stillIndexing: Boolean(list.searchPending),
        });
      }
    );

    tool(
      'read_chat',
      "Read a chat's status and its latest messages.",
      { id: chatId, last: z.number().int().min(1).max(30).default(6) },
      async ({ id, last }) => {
        const [saved, projects] = await Promise.all([api.getConversation(id), projectNames()]);
        const messages = (saved.messages ?? [])
          .map(({ role, content }) => ({ role, text: textOf(content).trim() }))
          .filter(({ text }) => text)
          .slice(-last)
          .map(({ role, text }) => ({ role, text: clip(text, 4000) }));
        return reply({ ...describe(saved, projects), messages });
      }
    );

    tool(
      'projects',
      'List projects with their settings, the runners (machines) where agents can work, and model profiles.',
      {},
      async () => {
        const [projects, { runners }, { profiles }] = await Promise.all([
          api.getProjects(),
          api.getRunners(),
          api.getChatSettings(),
        ]);
        return reply({
          projects: projects.map(({ id, name, cwd, runnerId, profile, conversationCount }) => ({
            id,
            name,
            folder: cwd,
            runnerId,
            profile,
            chats: conversationCount,
          })),
          profiles: profiles.filter(({ hidden }) => !hidden).map(({ name }) => name),
          runners: runners.map(({ id, displayName, host, workspace, connected }) => ({
            id,
            name: displayName || host?.hostname,
            folder: workspace?.path,
            connected,
          })),
        });
      }
    );

    tool(
      'start_agent',
      'Start an agent in its own chat and return its ID straight away. Its result arrives later as an [Agent update]. Choose a project, or a folder, or neither for the default workspace.',
      {
        title: z.string().min(1).max(80).describe('A short name for the work'),
        task: z.string().min(1).describe('Complete instructions; the agent sees nothing else'),
        project_id: z.string().optional(),
        folder: z.string().optional().describe('An absolute path on the runner'),
        runner_id: z.string().optional().describe('Only without a project'),
      },
      async ({ title, task, project_id: projectId, folder: cwd, runner_id: runner }) => {
        const running = [...agents.values()].filter(({ status }) => status === 'running');
        if (running.length >= maxAgents)
          throw new Error(
            'Already following ' + maxAgents + ' running agents. Wait for one to finish.'
          );
        const session = await client.createSession({
          projectId,
          cwd,
          runner: projectId ? undefined : runner,
          metadata: { 'jeeves.title': title.replace(/\s+/g, ' ').trim(), 'jeeves.chat': chat.id },
        });
        const { outcome } = await dispatch(session, task);
        watch({ id: session.id, title, owner: chat.id }, outcome);
        return reply({ id: session.id, title, status: 'running', link: '/c/' + session.id });
      }
    );

    tool(
      'message_agent',
      'Send a message to another chat. It steers a chat that is working and starts a new turn in one that is idle. The outcome arrives later as an [Agent update].',
      { id: chatId, message: z.string().min(1) },
      async ({ id, message }) => {
        if (id === chat.id) throw new Error('That is this chat.');
        const saved = await api.getConversation(id);
        if (isJeeves(saved)) throw new Error('That is another chat with you, not an agent.');
        const title = titleOf(saved);
        if (saved.isRunning) {
          await api.steerConversation(id, message);
          if (!watching(id, chat.id)) watch({ id, title, owner: chat.id });
          return reply({ id, title, sent: 'It will read this while it works.' });
        }
        const session = await client.createSession({ resume: id });
        const { outcome } = await dispatch(session, message);
        watch({ id, title, owner: chat.id }, outcome);
        return reply({ id, title, sent: 'It has started working on this.' });
      }
    );

    tool(
      'watch_chat',
      'Follow a running chat and receive an [Agent update] when it finishes.',
      { id: chatId },
      async ({ id }) => {
        const saved = await api.getConversation(id);
        const title = titleOf(saved);
        if (!saved.isRunning)
          return reply({ id, status: 'idle', lastReply: clip(lastReply(saved), 4000) });
        if (id === chat.id) throw new Error('That is this chat.');
        if (!watching(id, chat.id)) watch({ id, title, owner: chat.id });
        return reply({ id, title, status: 'watching' });
      }
    );

    tool(
      'stop_agent',
      'Stop a running chat. The user confirms unless Jeeves started it. The chat and its history remain.',
      { id: chatId },
      async ({ id }, { signal }) => {
        const saved = await api.getConversation(id);
        if (id === chat.id) throw new Error('That is this chat.');
        if (!saved.isRunning) return reply({ id, status: 'not running' });
        if (
          !metadataOf(saved)['jeeves.chat'] &&
          !(await confirm(
            chat,
            { question: 'Stop “' + titleOf(saved) + '”?', action: 'Stop it' },
            signal
          ))
        )
          return reply({ id, status: 'The user declined, so it is still running.' });
        const followed = [...agents.values()].filter((agent) => agent.id === id);
        for (const agent of followed) agent.quiet = true;
        const { stopped } = await api.stopConversation(id);
        if (!stopped) for (const agent of followed) agent.quiet = false;
        return reply({ id, stopped });
      },
      patient
    );

    tool(
      'open_chat',
      "Show a chat on the user's page. Use it only when they ask to see one.",
      { id: chatId },
      async ({ id }) => {
        await api.getConversation(id);
        page.actions.select(id);
        return reply({ opened: id });
      }
    );

    tool(
      'delete_chats',
      'Delete chats for good, after the panel shows the user their titles and they confirm. Running chats must be stopped first.',
      { ids: chatIds },
      async ({ ids }, { signal }) => {
        if (ids.includes(chat.id)) throw new Error('One of those is this chat.');
        const saved = await Promise.all(ids.map((id) => api.getConversation(id)));
        const running = saved.filter(({ isRunning }) => isRunning);
        if (running.length)
          throw new Error(
            'Still running: ' + running.map(titleOf).join(', ') + '. Stop them first.'
          );
        const question =
          saved.length === 1 ? 'Delete this chat?' : 'Delete these ' + saved.length + ' chats?';
        const items = saved.map(titleOf);
        const note = 'This cannot be undone.';
        if (!(await confirm(chat, { question, items, note, action: 'Delete' }, signal)))
          return reply({ status: declined });
        const results = await each(saved, async ({ id }) => {
          await api.deleteConversation(id);
          chats.delete(id);
          if (page.data.tabs.some((tab) => tab.id === id)) page.actions.close(id);
          return 'deleted';
        });
        return reply({ results });
      },
      patient
    );

    // The host's client can do these, but the v1 plugin contract doesn't promise them.
    const methods = ['createProject', 'updateProject', 'deleteProject', 'setConversationProject'];
    if (methods.some((name) => typeof api[name] !== 'function')) return;

    tool(
      'create_project',
      'Create a project for related chats. Agents started in it work in its folder.',
      { name: z.string().min(1).max(80), ...projectSettings },
      async ({ name, folder: cwd, runner_id: runnerId, profile }) => {
        const { id } = await api.createProject({ name, cwd, runnerId, profile });
        return reply({ id, name });
      }
    );

    tool(
      'update_project',
      'Rename a project or change its settings. Omitted settings stay the same, and existing chats keep their own.',
      { id: projectId, name: z.string().min(1).max(80).optional(), ...projectSettings },
      async ({ id, name, folder: cwd, runner_id: runnerId, profile }) => {
        const before = await api.getProject(id);
        const after = await api.updateProject(id, { name, cwd, runnerId, profile });
        return reply({ before, after });
      }
    );

    tool(
      'delete_project',
      'Delete a project, after the user confirms in the panel. Its chats are kept, outside any project. Its settings, data and panels are deleted for good.',
      { id: projectId },
      async ({ id }, { signal }) => {
        const { name } = await api.getProject(id);
        const question = 'Delete the project “' + name + '”?';
        const note =
          'Its chats are kept, outside any project. Its settings, data and panels are deleted for good.';
        if (!(await confirm(chat, { question, note, action: 'Delete' }, signal)))
          return reply({ status: declined });
        await api.deleteProject(id);
        return reply({ id, status: 'deleted' });
      },
      patient
    );

    tool(
      'move_chats',
      'Move chats into a project, or out of any project. Returns where each one was, so that you can move it back.',
      { ids: chatIds, project_id: projectId.nullable().describe('null for no project') },
      async ({ ids, project_id: to }) => {
        if (to) await api.getProject(to);
        const saved = await Promise.all(ids.map((id) => api.getConversation(id)));
        const results = await each(saved, async ({ id, projectId: from = null }) => {
          await api.setConversationProject(id, to);
          return { from, to };
        });
        return reply({ results });
      }
    );
  }

  /** Works through chats in order, so one failure does not hide what happened to the rest. */
  async function each(list, act) {
    const results = [];
    for (const item of list) {
      const { id } = item;
      try {
        results.push({ id, title: titleOf(item), result: await act(item) });
      } catch (error) {
        results.push({ id, title: titleOf(item), error: error.message });
      }
    }
    return results;
  }

  const allowedTools = [...readOnlyTools];
  addTools({ registerTool: ({ name }) => allowedTools.push(name) });

  // --- The panel ---

  function open(show = !ui.open) {
    ui.open = show;
    // Another tab may have continued this chat since it was last shown.
    if (show && current.id) void openChat(current.id);
    else changed();
  }

  const { Icon, Portrait, Transcript } = createTranscript(React, {
    openChat(id) {
      page.actions.select(id);
      // The panel covers the chat on a small screen.
      if (window.matchMedia('(max-width: 767px)').matches) open(false);
    },
    statusOf: (id) => agents.get(watchKey({ id, owner: current.id }))?.status,
  });

  function IconButton({ label, icon, className = '', ...props }) {
    return (
      <button
        type="button"
        aria-label={label}
        title={label}
        className={'jeeves-icon ' + className}
        {...props}
      >
        <Icon name={icon} />
      </button>
    );
  }

  const suggestions = [
    ['What’s running right now?', true],
    ['Catch me up on today’s chats', true],
    ['Find the chat where ', false],
    ['Start an agent to ', false],
  ];

  function Welcome({ fill }) {
    return (
      <div className="jeeves-welcome">
        <Portrait />
        <p>I can set agents to work, keep your projects in order and recall past chats.</p>
        <ul>
          {suggestions.map(([text, ready]) => (
            <li key={text}>
              <button type="button" onClick={() => (ready ? submit(current, text) : fill(text))}>
                {ready ? text : text.trim() + '…'}
              </button>
            </li>
          ))}
        </ul>
      </div>
    );
  }

  function Confirm({ question, items, note, action }) {
    const button = useRef(null);
    useEffect(() => button.current?.focus(), []);
    return (
      <div className="jeeves-confirm" role="alertdialog" aria-label={question}>
        <p>{question}</p>
        {items && (
          <ul>
            {items.map((item, index) => (
              <li key={index}>{item}</li>
            ))}
          </ul>
        )}
        {note && <p className="jeeves-note">{note}</p>}
        <button type="button" className="is-danger" onClick={() => answer(true)}>
          {action}
        </button>
        <button type="button" ref={button} onClick={() => answer(false)}>
          Cancel
        </button>
      </div>
    );
  }

  function Conversation({ chat }) {
    const input = useRef(null);
    const scroller = useRef(null);
    const pinned = useRef(true);
    const waiting = [...chat.steered, ...chat.queue];
    const entries = [...chat.entries, ...(chat.live ?? [])];
    useEffect(() => {
      pinned.current = true;
      input.current?.focus();
    }, [chat]);
    useLayoutEffect(() => {
      const box = input.current;
      box.style.height = 'auto';
      box.style.height = Math.min(box.scrollHeight, 180) + 'px';
    }, [chat.draft]);
    // Follow new text unless the user has scrolled up to read.
    useLayoutEffect(() => {
      if (pinned.current) scroller.current.scrollTop = scroller.current.scrollHeight;
    });
    function edit(text) {
      chat.draft = text;
      changed();
    }
    function post(event) {
      event?.preventDefault();
      if (chat.elsewhere || chat.loading || !chat.draft.trim()) return;
      pinned.current = true;
      const text = chat.draft;
      chat.draft = '';
      submit(chat, text);
      changed();
    }
    return (
      <>
        <div
          className="jeeves-scroll chat-message-panel"
          ref={scroller}
          onScroll={({ currentTarget: box }) => {
            pinned.current = box.scrollHeight - box.scrollTop - box.clientHeight < 40;
          }}
        >
          <Transcript entries={entries} running={chat.running} startedAt={chat.startedAt} />
          {waiting.length > 0 && (
            <Transcript entries={waiting.map((text) => ({ role: 'user', text, pending: true }))} />
          )}
          {!entries.length && !chat.loading && !chat.error && (
            <Welcome
              fill={(text) => {
                edit(text);
                input.current.focus();
              }}
            />
          )}
          {chat.loading && <p className="jeeves-note">Loading…</p>}
          {chat.elsewhere && (
            <output className="jeeves-note">
              This chat is still working from another tab or before a reload. Its reply will appear
              here.
            </output>
          )}
          {!chat.running &&
            !chat.elsewhere &&
            !chat.loading &&
            !chat.error &&
            cutShort(entries) && (
              <p className="jeeves-note">This reply was cut short. Ask again to continue.</p>
            )}
          {chat.error && (
            <p className="jeeves-note is-error" role="alert">
              {chat.error}
            </p>
          )}
        </div>
        {ui.confirm?.chat === chat && <Confirm key={ui.confirm.question} {...ui.confirm} />}
        {/* The main composer's classes, so that the two match. */}
        <form className="jeeves-composer composer-surface" onSubmit={post}>
          <textarea
            ref={input}
            className="composer-editor"
            rows={1}
            value={chat.draft}
            aria-label="Message Jeeves"
            placeholder={chat.running ? 'Add something...' : 'Ask Jeeves...'}
            onChange={(event) => edit(event.target.value)}
            onKeyDown={(event) => {
              if (event.key === 'Enter' && event.shiftKey && !event.nativeEvent.isComposing)
                post(event);
            }}
          />
          {chat.running && (
            <button
              type="button"
              className="composer-action-icon-button composer-action-icon-button-stop"
              aria-label="Stop Jeeves"
              title="Stop Jeeves"
              onClick={() => chat.abort.abort()}
            >
              <Icon name="stop" />
            </button>
          )}
          <button
            type="submit"
            className="composer-action-icon-button composer-action-icon-button-submit"
            aria-label="Send to Jeeves"
            title="Send to Jeeves (Shift+Enter)"
            disabled={!chat.draft.trim() || chat.elsewhere || chat.loading}
          >
            <Icon name="send" />
          </button>
        </form>
      </>
    );
  }

  function History() {
    useEffect(() => void loadHistory(0), []);
    return (
      <div className="jeeves-scroll jeeves-history">
        {history.chats.map((chat) => (
          <button
            type="button"
            key={chat.id}
            onClick={() => void openChat(chat.id)}
            aria-current={chat.id === current.id || undefined}
          >
            <span>
              {chats.get(chat.id)?.unread && <strong>New: </strong>}
              {titleOf(chat)}
            </span>
            <time dateTime={chat.updatedAt}>
              {new Date(chat.updatedAt).toLocaleDateString(undefined, {
                day: 'numeric',
                month: 'short',
              })}
            </time>
          </button>
        ))}
        {!history.loading && !history.chats.length && !history.error && (
          <p className="jeeves-note">
            {history.more ? 'Nothing recent.' : 'No chats with Jeeves yet.'}
          </p>
        )}
        {history.error && (
          <p className="jeeves-note is-error" role="alert">
            {history.error}
          </p>
        )}
        {history.loading && <p className="jeeves-note">Loading…</p>}
        {history.more && !history.loading && (
          <button
            type="button"
            className="is-more"
            onClick={() => void loadHistory(history.offset)}
          >
            Look further back
          </button>
        )}
      </div>
    );
  }

  function Panel() {
    const listing = ui.view === 'history';
    const waiting = [...chats.values()].some((chat) => chat.unread && chat !== current);
    const helpers = [...agents.values()].filter(
      ({ owner, status }) => owner === current.id && status === 'running'
    ).length;
    function show(view) {
      ui.view = view;
      changed();
    }
    return (
      <section
        className="jeeves-panel"
        aria-label="Jeeves"
        onKeyDown={(event) => {
          if (event.key !== 'Escape' || event.nativeEvent.isComposing) return;
          event.stopPropagation();
          if (ui.confirm) answer(false);
          else if (listing) show('chat');
          else open(false);
        }}
      >
        <header>
          {listing ? (
            <IconButton label="Back to chat" icon="back" onClick={() => show('chat')} />
          ) : (
            <Portrait />
          )}
          <h2>
            {listing ? 'Earlier chats' : 'Jeeves'}
            {!listing && helpers > 0 && (
              <small>{helpers === 1 ? '1 agent working' : helpers + ' agents working'}</small>
            )}
          </h2>
          {!listing && (
            <IconButton
              label={
                waiting
                  ? 'Earlier chats with Jeeves, one has a new reply'
                  : 'Earlier chats with Jeeves'
              }
              icon="clock"
              className={waiting ? 'is-unread' : ''}
              onClick={() => show('history')}
            />
          )}
          <IconButton label="New chat with Jeeves" icon="plus" onClick={startChat} />
          <IconButton label="Close Jeeves" icon="close" onClick={() => open(false)} />
        </header>
        {listing ? <History /> : <Conversation chat={current} />}
      </section>
    );
  }

  let restored = false;
  function restore() {
    if (restored) return;
    restored = true;
    const id = stored('jeeves.chat');
    if (typeof id === 'string') void openChat(id);
    try {
      for (const key of Object.keys(localStorage)) if (key.startsWith(watchPrefix)) resume(key);
    } catch {
      // Storage is unavailable, so there is nothing to pick up.
    }
  }

  replace('conversation.tabs', function Jeeves({ BuiltIn, data, actions }) {
    useStore();
    page = { data, actions };
    const launcher = useRef(null);
    const wasOpen = useRef(false);
    useEffect(() => {
      restore();
      function onKeyDown(event) {
        const wanted = isMac ? event.metaKey && !event.ctrlKey : event.ctrlKey && !event.metaKey;
        if (!wanted || event.shiftKey || event.altKey || event.key.toLowerCase() !== 'j') return;
        // Ctrl+J is a newline in a shell.
        if (!isMac && event.target.closest?.('.workspace-terminal-host')) return;
        event.preventDefault();
        event.stopPropagation();
        if (!event.repeat) open();
      }
      window.addEventListener('keydown', onKeyDown, true);
      return () => window.removeEventListener('keydown', onKeyDown, true);
    }, []);
    useEffect(() => {
      if (wasOpen.current && !ui.open) launcher.current?.focus();
      wasOpen.current = ui.open;
    }, [ui.open]);
    const known = [current, ...chats.values()];
    const unread = known.some((chat) => chat.unread);
    const busy =
      known.some((chat) => chat.running) ||
      [...agents.values()].some(({ status }) => status === 'running');
    return (
      <>
        <style>{css}</style>
        <BuiltIn />
        <button
          type="button"
          ref={launcher}
          className="jeeves-launcher"
          aria-expanded={ui.open}
          aria-label={unread ? 'Jeeves has replied' : 'Jeeves'}
          title={'Jeeves (' + shortcut + ')'}
          onClick={() => open()}
        >
          <Portrait />
          {(unread || busy) && <span className={unread ? 'is-unread' : 'is-busy'} />}
        </button>
        {ui.open && <Panel />}
      </>
    );
  });
}
