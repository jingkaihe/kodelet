import { avatars } from './avatars.js';
import {
  addCaption,
  cleanName,
  clip,
  contentOf,
  cutShort,
  lastReply,
  maxImages,
  maxName,
  metadataOf,
  numberImages,
  openAgents,
  pickImages,
  readMessage,
  readOnlyTools,
  readUpdates,
  receive,
  textOf,
  titleOf,
  transcript,
  writeMessage,
  writePersona,
  writePrompt,
  writeUpdates,
} from './core.js';
import { adjustBox, edgeRange, fitBox, fitDock } from './floating.js';
import { pastedImages, prepareImage } from './images.jsx';
import css from './jeeves.css';
import { keepProject } from './project.js';
import { createTranscript } from './transcript.jsx';
import { createVoice } from './voice.jsx';
import { voiceFor } from './voices.js';

const maxAgents = 8;
const tooMany = 'A message can have up to ' + maxImages + ' images.';
const isMac = /Mac|iPhone|iPad/.test(navigator.userAgent);
const shortcut = isMac ? '⌘J' : 'Ctrl+J';

/** A chat with Jeeves. Its id is null until the first message is sent. */
const newChat = (id = null) => ({
  id,
  entries: [], // saved on the daemon
  live: [], // the turn in progress, or everything since a call began
  steered: [], // messages waiting for that turn to read them
  updates: new Map(), // how agents ended, until Jeeves has heard
  watched: new Set(), // IDs of running agents
  telling: Promise.resolve(),
  session: null, // resolves to the chat's session, while a turn or call in this tab needs it
  closed: null, // resolves when the last session has closed, as a chat can have only one
  sending: false, // whether the turn can still take a message
  call: null, // the call in progress
  spoken: null, // ends the turn that its voice started
  draft: '',
  images: [], // attached to the draft
  preparing: 0, // how many more will be
  attaching: null, // resolves when files have become images
  refused: '', // why some did not, or why the user could not speak
  error: '',
  loading: null, // resolves when the saved chat has been read
  running: false,
  unread: false,
});
const newReply = () => ({ role: 'jeeves', parts: [], live: true });

export default function activate({ React, replace, client, defineExtension, z, service, voice }) {
  const { useEffect, useLayoutEffect, useRef, useState, useSyncExternalStore } = React;
  const { api } = client;

  // The panel can unmount while Jeeves works, so its state lives outside React.
  let page = null; // the tab strip's latest data and actions
  let current = newChat();
  const chats = new Map();
  const ui = { open: false, view: 'chat', confirm: null, dragging: false };

  let version = 0;
  let frame = 0;
  const listeners = new Set();
  function subscribe(listener) {
    listeners.add(listener);
    return () => listeners.delete(listener);
  }
  function changed() {
    version += 1;
    for (const listener of listeners) listener();
  }
  function changedSoon() {
    if (frame) return;
    frame = requestAnimationFrame(() => {
      frame = 0;
      changed();
    });
  }

  // This browser reopens the last chat. Private windows can refuse storage.
  function store(key, value) {
    try {
      localStorage.setItem('jeeves.' + key, JSON.stringify(value));
    } catch {}
  }
  function stored(key) {
    try {
      return JSON.parse(localStorage.getItem('jeeves.' + key));
    } catch {
      return null;
    }
  }
  const remember = () => store('chat', current.id);

  // The server has the name and avatar. The copy here shows them as soon as the page loads.
  const look = {
    chosen: stored('look'),
    error: '',
    get name() {
      return cleanName(this.chosen?.name);
    },
    get avatar() {
      return avatars.find(({ id }) => id === this.chosen?.avatar) ?? avatars[0];
    },
  };
  function wear(chosen) {
    look.chosen = chosen;
    store('look', chosen);
    changed();
  }
  // One call at a time, each with the latest choice, so that the last one wins.
  let syncing = Promise.resolve();
  let naming;
  function choose(change) {
    wear({ ...look.chosen, ...change });
    clearTimeout(naming);
    naming = setTimeout(nameProject, 1000); // once the user stops typing
    syncing = syncing
      .then(() => service.call('look.set', look.chosen))
      .then(
        () => '',
        (error) => 'Could not save this on the server: ' + error.message
      )
      .then((error) => {
        look.error = error;
        changed();
      });
  }
  /** Picks up a choice made on another device or tab. */
  function refresh() {
    syncing = syncing.then(async () => {
      const before = look.chosen;
      const saved = await service.call('look.get').catch(() => before);
      if (look.chosen === before) wear(saved);
    });
  }

  const ownProject = keepProject(api, service);
  function nameProject() {
    syncing = syncing.then(() => ownProject.find(look.name)).catch(() => {});
  }
  /** Finds the project for a new chat, which can also start without one. */
  async function placeNewChat() {
    refresh(); // Another device may have changed the name.
    await syncing;
    return ownProject.findOrCreate(look.name).catch(() => undefined);
  }

  // --- Conversations with Jeeves ---

  /**
   * Reads a chat back from the daemon. A deleted one becomes a new chat. During a call, this page
   * already has all of it.
   */
  function load(chat) {
    if (chat.call) return Promise.resolve();
    chat.loading = read(chat).then(() => {
      chat.loading = null;
      remember();
      changed();
    });
    changed();
    return chat.loading;
  }

  async function read(chat) {
    try {
      const saved = await api.getConversation(chat.id);
      // One that came too late for its turn waits on the daemon for the next.
      const steered = (saved.pendingSteer ?? []).map(({ content }) => readMessage(content));
      Object.assign(chat, { entries: transcript(saved), live: [], steered });
      if (saved.isRunning) {
        // Another tab owns this turn, or a reload interrupted it.
        chat.running = true;
        chat.live = [newReply()];
        chat.turn = follow(chat.id).then(
          () => {
            chat.running = false;
            return load(chat);
          },
          (error) => {
            chat.running = false;
            chat.error = error.message;
          }
        );
      }
    } catch (error) {
      if (error.status === 404) {
        chats.delete(chat.id);
        Object.assign(chat, { id: null, entries: [] });
      } else chat.error ||= error.message;
    }
  }

  /** Attaches this page's tools. A chat's turns and its call share its only session. */
  async function createSession(chat, title) {
    const extensions = [butler(chat)];
    const metadata = {
      'jeeves.role': 'butler',
      'composer.placeholder': 'Press ' + shortcut + ' to continue this chat in its own panel',
    };
    if (title) metadata['jeeves.title'] = title;
    await chat.closed;
    const session = await client.createSession(
      chat.id
        ? { resume: chat.id, extensions }
        : { projectId: await placeNewChat(), allowedTools, metadata, extensions }
    );
    chat.id = session.id;
    chats.set(chat.id, chat);
    remember();
    return session;
  }

  /** Closes a session that nothing needs any more, so that another tab can continue the chat. */
  async function letGo(chat) {
    const { session } = chat;
    if (chat.abort || chat.call) return;
    chat.session = null;
    chat.closed = session.then((held) => held.close()).catch(() => {});
    await chat.closed;
  }

  /** Adds an event to the reply in progress. */
  function hear(chat, event) {
    const reply = chat.live.findLast(({ live }) => live);
    const [next] = chat.steered;
    const heard = next && event.kind === 'user-message' && readMessage(event.content);
    if (heard && writeMessage(heard) === writeMessage(next)) {
      reply.live = false;
      chat.live.push({ role: 'user', ...chat.steered.shift() }, newReply());
    } else if (!receive(reply.parts, event)) return;
    changedSoon();
  }

  function finish(chat) {
    chat.sending = false;
    chat.live.findLast(({ live }) => live).live = false; // Reading it back can take a while.
  }

  function send(chat, message) {
    chat.turn = takeTurn(chat, message);
    return chat.turn;
  }

  async function takeTurn(chat, message) {
    const text = writeMessage(message);
    const updates = readUpdates(text);
    const first = updates.length ? { role: 'update', updates } : { role: 'user', ...message };
    const abort = new AbortController();
    const { signal } = abort;
    const live = [...chat.live, first, newReply()];
    Object.assign(chat, { running: true, error: '', abort, live });
    changed();
    try {
      // Kodelet names a chat after its first block, which for Claude is an image if there is one.
      const title = message.images.length ? titleOf({ summary: message.text || 'Image' }) : '';
      const session = await (chat.session ??= createSession(chat, title));
      chat.sending = true;
      const content = contentOf(text, message.images);
      const onEvent = (event) => hear(chat, event);
      for (let isSent = false; !isSent; ) {
        try {
          await session.send(text, { content, signal, onEvent });
          isSent = true;
        } catch (error) {
          // The voice in a call can start a turn just before this. Wait for that to end.
          if (error.status !== 409 || !chat.call) throw error;
          await new Promise((resolve) => setTimeout(resolve, 1000));
        }
      }
    } catch (error) {
      if (error.name !== 'AbortError') chat.error = error.message;
    }
    finish(chat);
    chat.abort = null;
    await letGo(chat);
    Object.assign(chat, { running: false, unread: !ui.open || chat !== current });
    if (chat.id) await load(chat);
    if (!chat.id) chat.live = [];
    // Return a message that was never saved, so that the user can try again.
    const saved = chat.entries.some(
      (entry) => entry.role === 'user' && writeMessage(entry) === text
    );
    if (chat.error && !saved && !updates.length) putBack(chat, message);
    changed();
  }

  /**
   * Talks with the user until the microphone is off. The voice is another model, which hands
   * each request to Jeeves as a turn and says what came of it. Rejects if the call failed.
   */
  async function converse(chat, { onCall, ...options }) {
    const mine = {};
    Object.assign(chat, { call: mine, error: '' });
    try {
      // Ask each time, as the server refuses a voice it no longer offers.
      const offered = await api.getRealtimeCapabilities(options.signal).catch(() => null);
      await chat.loading;
      const session = await (chat.session ??= createSession(chat));
      const call = session.call({
        ...options,
        instructions: writePersona(look.name),
        voice: voiceFor(look.avatar.id, offered?.voices),
        onEvent(event) {
          if (event.kind === 'transcript') addCaption(chat.live, event);
          if (event.kind === 'warning') chat.refused = event.text;
          changedSoon();
        },
        onTurnEvent: (event) => hearSpoken(chat, event),
      });
      onCall(call);
      await call.ended;
    } finally {
      void hangUp(chat, mine);
    }
  }

  /** Follows a turn that the voice starts. A typed one, which it can add to, reports itself. */
  function hearSpoken(chat, event) {
    if (chat.abort) return;
    if (event.delegatedUser && !chat.spoken) {
      chat.turn = new Promise((resolve) => (chat.spoken = resolve));
      chat.live.push(newReply());
      Object.assign(chat, { running: true, sending: true, error: '' });
    }
    if (!chat.spoken) return;
    hear(chat, event);
    if (event.kind === 'error') chat.error = event.error;
    if (event.kind === 'error' || event.kind === 'done') endSpoken(chat);
  }

  function endSpoken(chat) {
    finish(chat);
    chat.spoken();
    Object.assign(chat, { spoken: null, running: false, unread: !ui.open || chat !== current });
    changed();
  }

  /** Lets work that was asked for aloud finish with this page's tools, then reads it back. */
  async function hangUp(chat, mine) {
    if (chat.spoken) await follow(chat.id).catch(() => {});
    if (chat.call !== mine) return; // The user has called again.
    if (chat.spoken) endSpoken(chat);
    chat.call = null;
    await letGo(chat);
    if (chat.id && !chat.running) await load(chat);
  }

  /** Returns an unsent message to the box, above anything typed since. */
  function putBack(chat, { text, images }) {
    chat.draft = [text, chat.draft].filter(Boolean).join('\n\n');
    chat.images = [...images, ...chat.images];
  }

  /** Attaches files to the draft in order, and says why any were left out. */
  function attach(chat, files) {
    if (!files.length) return;
    if (!chat.attaching) chat.refused = '';
    chat.preparing += files.length;
    const attaching = Promise.resolve(chat.attaching).then(async () => {
      const problems = new Set(chat.refused ? [chat.refused] : []);
      for (const file of files) {
        try {
          if (chat.images.length >= maxImages) throw new Error(tooMany);
          const image = await prepareImage(file);
          chat.images = [...chat.images, image];
        } catch (error) {
          problems.add(error.message);
        }
        chat.preparing -= 1;
        changed();
      }
      chat.refused = [...problems].join(' ');
      if (chat.attaching === attaching) chat.attaching = null;
      changed();
    });
    chat.attaching = attaching;
    changed();
  }

  /** Another tab's turn cannot take a message: it might end first, and lose it. */
  const canSend = (chat) => !chat.running || chat.session;

  function submit(chat, isFresh = false) {
    const text = chat.draft.trim();
    const { images, attaching } = chat;
    if (!(text || images.length || attaching) || !canSend(chat)) return;
    if (attaching) return void attaching.then(() => chat.refused || submit(chat));
    // Another device may have added images, and each needs a number of its own.
    const isStale = images.length && chat.id && !chat.running && !isFresh;
    const loading = chat.loading ?? (isStale ? load(chat) : null);
    if (loading) return void loading.then(() => submit(chat, true));
    chat.refused = images.length > maxImages ? tooMany : '';
    if (chat.refused) return changed();
    const known = [...chat.entries, ...chat.live, ...chat.steered];
    const message = { text, images: numberImages(images, known) };
    Object.assign(chat, { draft: '', images: [] });
    if (!chat.running) return void send(chat, message);
    chat.steered.push(message);
    changed();
    const steered = chat.session.then((session) => {
      // session.steer() has this check, but takes only text.
      if (!chat.sending) throw new Error('The turn has ended.');
      const words = writeMessage(message);
      return api.steerConversation(session.id, words, contentOf(words, message.images));
    });
    steered.catch(async () => {
      // The turn ended first, so send this as the next one unless the user adds to it.
      chat.steered = chat.steered.filter((item) => item !== message);
      putBack(chat, message);
      changed();
      const { draft, images: waiting } = chat;
      await chat.turn;
      const isAlone = draft === text && waiting.length === message.images.length;
      if (isAlone && chat.draft === draft && chat.images === waiting) submit(chat);
    });
  }

  function show(chat) {
    current = chat;
    ui.view = 'chat';
    if (ui.open) chat.unread = false;
    remember();
    changed();
  }

  async function openChat(id) {
    const chat = chats.get(id) ?? newChat(id);
    chats.set(id, chat);
    show(chat);
    if (chat.running || chat.loading) return;
    chat.error = '';
    await load(chat);
    // The saved chat shows which agents ended while nobody was watching.
    for (const agent of openAgents(chat.entries)) void watch(chat, agent);
  }

  // --- Agents ---

  /** Resolves when a chat's current run ends, including one that just has. */
  async function follow(id) {
    const abort = new AbortController();
    const ended = new Promise((resolve, reject) => {
      api
        .streamConversation(id, {
          level: 'lifecycle',
          signal: abort.signal,
          onEvent({ kind, error, cancelled }) {
            // A failed run sends an error instead of done.
            if (kind === 'error') resolve({ status: 'failed', result: error });
            if (kind === 'done') resolve(cancelled ? { status: 'stopped' } : {});
          },
        })
        .then(() => resolve({}), reject);
    });
    ended.catch(() => {}); // It also rejects when nobody waits for it.
    try {
      const { isRunning } = await api.getConversation(id);
      const outcome = isRunning ? await ended : {};
      const saved = await api.getConversation(id);
      const status = cutShort(transcript(saved)) ? 'stopped' : 'finished';
      return { status, result: lastReply(saved), ...outcome };
    } finally {
      abort.abort();
    }
  }

  /** Tells Jeeves how an agent's current run ends. */
  async function watch(chat, { id, title }) {
    chat.updates.delete(id); // A new run replaces an earlier outcome.
    if (chat.watched.has(id)) return;
    chat.watched.add(id);
    changed();
    const outcome = await follow(id).catch(({ status }) => status === 404 && { status: 'deleted' });
    chat.watched.delete(id);
    // Without an outcome, the agent stays open in the saved chat for the next time it loads.
    if (!outcome) return changed();
    chat.updates.set(id, { id, title, ...outcome });
    const deliver = () => tell(chat);
    // A second tab waits its turn, then finds that Jeeves already knows. Only secure pages
    // have locks, but reports from this tab must still take turns.
    chat.telling =
      navigator.locks?.request('jeeves.' + chat.id, deliver) ?? chat.telling.then(deliver);
  }

  /** Passes on what Jeeves has not heard, once the chat is free. */
  async function tell(chat) {
    if (!chat.updates.size) return;
    do {
      while (chat.running) await chat.turn;
      await load(chat);
    } while (chat.running);
    const open = new Set(openAgents([...chat.entries, ...chat.live]).map(({ id }) => id));
    const updates = [...chat.updates.values()].filter(({ id }) => open.has(id));
    chat.updates.clear();
    if (updates.length) await send(chat, { text: writeUpdates(updates), images: [] });
  }

  /** Sends a message and resolves once the daemon accepts it, without waiting for the reply. */
  const begin = (session, message, images) =>
    new Promise((resolve, reject) => {
      session
        .send(message, { content: contentOf(message, images), onEvent: resolve })
        .then(resolve, reject)
        .finally(() => session.close());
    });

  /** Finds images in this chat by number, for an agent. */
  async function findImages(chat, numbers = []) {
    try {
      return pickImages(numbers, [...chat.entries, ...chat.live]);
    } catch {
      // The user may have attached one on another device since this one last read the chat.
      const saved = transcript(await api.getConversation(chat.id));
      return pickImages(numbers, [...saved, ...chat.live]);
    }
  }

  // --- What Jeeves can do on this page ---

  function answer(yes) {
    const { confirm } = ui;
    ui.confirm = null;
    confirm?.resolve(yes);
    changed();
  }

  // One question at a time: the model can call several tools at once.
  let asking = Promise.resolve();
  function confirm(chat, signal, question) {
    asking = asking.then(
      () =>
        new Promise((resolve) => {
          if (signal.aborted) return resolve(false);
          const mine = { ...question, chat, resolve };
          signal.addEventListener('abort', () => ui.confirm === mine && answer(false));
          Object.assign(ui, { open: true, confirm: mine });
          show(chat);
        })
    );
    return asking;
  }

  /** Works through chats in order, so one failure does not hide what happened to the rest. */
  async function each(list, act) {
    const results = [];
    for (const chat of list) {
      const { id } = chat;
      const title = titleOf(chat);
      try {
        results.push({ id, title, ...(await act(chat)) });
      } catch (error) {
        results.push({ id, title, error: error.message });
      }
    }
    return { results };
  }

  async function describe(list) {
    const names = new Map((await api.getProjects()).map(({ id, name }) => [id, name]));
    return list.map((chat) => ({
      id: chat.id,
      title: titleOf(chat),
      status: chat.isRunning ? 'running' : 'idle',
      project: names.get(chat.projectId),
      folder: chat.cwd,
      updated: chat.updatedAt,
      yours: metadataOf(chat)['jeeves.role'] ? true : undefined,
    }));
  }

  const optional = z.string().optional();
  const chatId = z
    .string()
    .regex(/^[\w-]+$/)
    .describe('The exact chat ID');
  const chatIds = z.array(chatId).min(1).max(25);
  const projectId = z.string().min(1).describe('The exact project ID');
  const projectName = z.string().min(1).max(80);
  const imageNumbers = z
    .array(z.number().int())
    .max(maxImages)
    .optional()
    .describe('Images from this chat to send too, by number: [3] sends [Image 3]');
  const projectSettings = {
    folder: optional.describe('An existing absolute path on the runner'),
    runner_id: optional,
    profile: optional.describe('The model profile for new chats'),
  };

  const butler = (chat) =>
    defineExtension((ext) => {
      ext.on('agent.init', () => ({
        systemPrompt: { replace: writePrompt(new Date(), look.name) },
      }));
      addTools(ext, chat);
    });

  function addTools(ext, chat) {
    const tool = (name, description, inputSchema, execute) =>
      ext.registerTool({
        name: 'jeeves_' + name,
        description,
        inputSchema: z.object(inputSchema),
        timeoutInSec: 300, // Some wait for the user's answer.
        async execute(input, { signal }) {
          const value = await execute(input, signal);
          return { content: JSON.stringify(value, null, 1), structuredContent: value };
        },
      });
    const getOther = (id) => {
      if (id === chat.id) throw new Error('That is this chat.');
      return api.getConversation(id);
    };
    const declined = { status: 'The user declined, so nothing changed.' };

    tool(
      'page',
      "See the user's page: the chat they are viewing, its project and folder, their open tabs and their local time.",
      {},
      async () => {
        const tabs = page.data.tabs.filter(({ draft }) => !draft);
        let viewing = 'A new chat with no messages yet';
        if (tabs.some(({ id }) => id === page.data.activeId)) {
          const saved = await api.getConversation(page.data.activeId);
          const [about] = await describe([saved]);
          viewing = { ...about, projectId: saved.projectId };
        }
        return {
          viewing,
          tabs: tabs.map(({ id, title, status }) => ({ id, title, status })),
          localTime: new Date().toString(),
        };
      }
    );

    tool(
      'chats',
      'List or search the user\'s chats and agents, newest first. "yours" marks your own chats with them.',
      {
        search: optional.describe('Words to find in chats'),
        project_id: optional,
        running_only: z.boolean().optional(),
        limit: z.number().int().min(1).max(50).default(20),
      },
      async ({ search, project_id: projectId, running_only: runningOnly, limit }) => {
        const { conversations, hasMore, searchPending } = await api.getConversations({
          searchTerm: search,
          projectId,
          sortBy: 'updated',
          sortOrder: 'desc',
          limit: 100,
        });
        const found = conversations.filter(
          ({ id, isRunning }) => id !== chat.id && (!runningOnly || isRunning)
        );
        return {
          chats: await describe(found.slice(0, limit)),
          more: hasMore || found.length > limit,
          stillIndexing: searchPending,
        };
      }
    );

    tool(
      'read_chat',
      "Read a chat's status and its latest messages.",
      { id: chatId, last: z.number().int().min(1).max(30).default(6) },
      async ({ id, last }) => {
        const saved = await api.getConversation(id);
        const [about] = await describe([saved]);
        const messages = (saved.messages ?? [])
          .map(({ role, content }) => ({ role, text: clip(textOf(content), 4000) }))
          .filter(({ text }) => text)
          .slice(-last);
        return { ...about, messages };
      }
    );

    tool(
      'projects',
      'List projects with their settings, the runners (machines) where agents can work, and model profiles. "yours" marks the project for your own chats with the user.',
      {},
      async () => {
        const [own, projects, { runners }, { profiles }] = await Promise.all([
          service.call('project.get').catch(() => ({})),
          api.getProjects(),
          api.getRunners(),
          api.getChatSettings(),
        ]);
        return {
          projects: projects.map(({ id, name, cwd, runnerId, profile, conversationCount }) => ({
            id,
            name,
            folder: cwd,
            runnerId,
            profile,
            chats: conversationCount,
            yours: id === own.id || undefined,
          })),
          profiles: profiles.filter(({ hidden }) => !hidden).map(({ name }) => name),
          runners: runners.map(({ id, displayName, host, workspace, connected }) => ({
            id,
            name: displayName || host?.hostname,
            folder: workspace?.path,
            connected,
          })),
        };
      }
    );

    tool(
      'start_agent',
      'Start an agent in its own chat. Its result arrives later as an [Agent update]. Choose a project, or a folder, or neither for the default workspace.',
      {
        title: z.string().min(1).max(80).describe('A short name for the work'),
        task: z
          .string()
          .min(1)
          .describe('Complete instructions; the agent sees only this and the images'),
        images: imageNumbers,
        project_id: optional,
        folder: optional.describe('An absolute path on the runner'),
        runner_id: optional.describe('Only without a project'),
      },
      async ({ title, task, images, project_id: projectId, folder: cwd, runner_id: runnerId }) => {
        const pictures = await findImages(chat, images);
        const running = [...chats.values()].flatMap(({ watched }) => [...watched]);
        if (running.length >= maxAgents)
          throw new Error(maxAgents + ' agents are already running. Wait for one to finish.');
        const metadata = { 'jeeves.title': title.replace(/\s+/g, ' '), 'jeeves.chat': chat.id };
        const runner = projectId ? undefined : runnerId; // The project has its own.
        const session = await client.createSession({ projectId, cwd, runner, metadata });
        await begin(session, task, pictures);
        void watch(chat, { id: session.id, title });
        return { id: session.id, title, status: 'running', images };
      }
    );

    tool(
      'message_agent',
      'Send a message to another chat, whether it is working or idle. The outcome arrives later as an [Agent update].',
      { id: chatId, message: z.string().min(1), images: imageNumbers },
      async ({ id, message, images }) => {
        const pictures = await findImages(chat, images);
        const saved = await getOther(id);
        if (metadataOf(saved)['jeeves.role']) throw new Error('That is with you, not an agent.');
        if (saved.isRunning) await api.steerConversation(id, message, contentOf(message, pictures));
        else await begin(await client.createSession({ resume: id }), message, pictures);
        const title = titleOf(saved);
        void watch(chat, { id, title });
        return { id, title, status: 'running', images };
      }
    );

    tool(
      'watch_chat',
      'Follow a running chat and receive an [Agent update] when it finishes.',
      { id: chatId },
      async ({ id }) => {
        const saved = await getOther(id);
        if (!saved.isRunning)
          return { id, status: 'idle', lastReply: clip(lastReply(saved), 4000) };
        const title = titleOf(saved);
        void watch(chat, { id, title });
        return { id, title, status: 'running' };
      }
    );

    tool(
      'stop_agent',
      'Stop a running chat. The user confirms unless you started it. The chat and its history remain.',
      { id: chatId },
      async ({ id }, signal) => {
        const saved = await getOther(id);
        if (!saved.isRunning) return { id, status: 'idle' };
        const question = { question: 'Stop “' + titleOf(saved) + '”?', action: 'Stop it' };
        if (!metadataOf(saved)['jeeves.chat'] && !(await confirm(chat, signal, question)))
          return declined;
        const { stopped } = await api.stopConversation(id);
        return { id, stopped };
      }
    );

    tool(
      'open_chat',
      "Show a chat on the user's page. Use it only when they ask to see one.",
      { id: chatId },
      async ({ id }) => {
        await api.getConversation(id);
        page.actions.select(id);
        return { opened: id };
      }
    );

    tool(
      'delete_chats',
      'Delete chats for good, after the panel shows the user their titles and they confirm. Stop running chats first.',
      { ids: chatIds },
      async ({ ids }, signal) => {
        const saved = await Promise.all([...new Set(ids)].map(getOther));
        if (saved.some(({ isRunning }) => isRunning))
          throw new Error('Stop the running ones first.');
        const question = {
          question: saved.length === 1 ? 'Delete this chat?' : 'Delete these chats?',
          items: saved.map(titleOf),
          note: 'This cannot be undone.',
          action: 'Delete',
        };
        if (!(await confirm(chat, signal, question))) return declined;
        return each(saved, async ({ id }) => {
          await api.deleteConversation(id);
          chats.delete(id);
          if (page.data.tabs.some((tab) => tab.id === id)) page.actions.close(id);
          return { deleted: true };
        });
      }
    );

    // The host's client can do these, but the v1 plugin contract doesn't promise them.
    const methods = ['createProject', 'updateProject', 'deleteProject', 'setConversationProject'];
    if (methods.some((name) => typeof api[name] !== 'function')) return;

    tool(
      'create_project',
      'Create a project for related chats. Agents started in it work in its folder.',
      { name: projectName, ...projectSettings },
      ({ name, folder: cwd, runner_id: runnerId, profile }) =>
        api.createProject({ name, cwd, runnerId, profile })
    );

    tool(
      'update_project',
      'Rename a project or change its settings. Omitted settings stay the same, and existing chats keep their own.',
      { id: projectId, name: projectName.optional(), ...projectSettings },
      async ({ id, name, folder: cwd, runner_id: runnerId, profile }) => ({
        before: await api.getProject(id),
        after: await api.updateProject(id, { name, cwd, runnerId, profile }),
      })
    );

    const kept = 'Its chats are kept. Its settings, data and panels are deleted for good.';
    tool(
      'delete_project',
      'Delete a project, after the user confirms in the panel. ' + kept,
      { id: projectId },
      async ({ id }, signal) => {
        const { name } = await api.getProject(id);
        const question = 'Delete the project “' + name + '”?';
        if (!(await confirm(chat, signal, { question, note: kept, action: 'Delete' })))
          return declined;
        await api.deleteProject(id);
        return { id, deleted: true };
      }
    );

    tool(
      'move_chats',
      'Move chats into a project, or out of any project. Returns where each one was, so that you can move it back.',
      { ids: chatIds, project_id: projectId.nullable().describe('null for no project') },
      async ({ ids, project_id: to }) =>
        each(
          await Promise.all(ids.map((id) => api.getConversation(id))),
          async ({ id, projectId: from = null }) => {
            await api.setConversationProject(id, to);
            return { from, to };
          }
        )
    );
  }

  // The daemon fixes this list for the life of each chat.
  const allowedTools = [...readOnlyTools];
  addTools({ registerTool: ({ name }) => allowedTools.push(name) });

  // --- The panel ---

  function toggle(open = !ui.open) {
    ui.open = open;
    if (open) refresh();
    // Another tab may have continued this chat since it was last shown.
    if (open && current.id) void openChat(current.id);
    else changed();
  }

  const { AddImages, Attached, Icon, Portrait, Transcript } = createTranscript(
    React,
    look,
    (id) => {
      page.actions.select(id);
      // The panel covers the chat on a small screen.
      if (window.matchMedia('(max-width: 767px)').matches) toggle(false);
    }
  );

  const speech = createVoice({ React, Icon, voice, changed, converse });

  const IconButton = ({ label, icon, className = '', ...props }) => (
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

  // One that ends with a space needs the user to finish it.
  const suggestions = [
    'What’s running right now?',
    'Catch me up on today’s chats',
    'Find the chat where ',
    'Start an agent to ',
  ];

  const Welcome = ({ suggest }) => (
    <div className="jeeves-welcome">
      <Portrait />
      <p>I can set agents to work, keep your projects in order and recall past chats.</p>
      {suggestions.map((text) => (
        <button type="button" key={text} onClick={() => suggest(text)}>
          {text.replace(/ $/, '…')}
        </button>
      ))}
    </div>
  );

  function Confirm({ question, items = [], note, action }) {
    const cancel = useRef(null);
    useEffect(() => cancel.current.focus(), []);
    return (
      <div className="jeeves-confirm" role="alertdialog" aria-label={question}>
        <strong>{question}</strong>
        <ul>
          {items.map((item, index) => (
            <li key={index}>{item}</li>
          ))}
        </ul>
        <p>{note}</p>
        <button type="button" className="is-danger" onClick={() => answer(true)}>
          {action}
        </button>
        <button type="button" ref={cancel} onClick={() => answer(false)}>
          Cancel
        </button>
      </div>
    );
  }

  function Conversation({ chat }) {
    const input = useRef(null);
    const scroller = useRef(null);
    const pinned = useRef(true);
    const { draft, error, loading, running } = chat;
    const waiting = chat.steered.map((message) => ({ role: 'user', ...message, pending: true }));
    const entries = [...chat.entries, ...chat.live, ...waiting];
    const idle = !running && !loading && !error;
    useEffect(() => {
      pinned.current = true;
      input.current.focus();
    }, [chat]);
    function fitDraft() {
      const box = input.current;
      box.style.height = 'auto';
      box.style.height = Math.min(box.scrollHeight, 180) + 'px';
    }
    useLayoutEffect(fitDraft, [draft]);
    // Follow new text unless the user has scrolled up to read.
    function followBottom() {
      if (pinned.current) scroller.current.scrollTop = scroller.current.scrollHeight;
    }
    useLayoutEffect(followBottom);
    useLayoutEffect(() => {
      // The frame can resize without rendering the transcript again.
      const observer = new ResizeObserver(() => {
        fitDraft();
        followBottom();
      });
      observer.observe(scroller.current);
      return () => observer.disconnect();
    }, []);
    function edit(text) {
      chat.draft = text;
      changed();
    }
    function add(files) {
      attach(chat, files);
      input.current.focus();
    }
    function remove(image) {
      Object.assign(chat, { images: chat.images.filter((item) => item !== image), refused: '' });
      input.current.focus();
      changed();
    }
    function post(event) {
      event.preventDefault();
      pinned.current = true;
      submit(chat);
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
          <Transcript entries={entries} asking={ui.confirm?.chat === chat} />
          {idle && !entries.length && (
            <Welcome
              suggest={(text) => {
                edit(text);
                if (text.endsWith(' ')) input.current.focus();
                else submit(chat);
              }}
            />
          )}
          {loading && !entries.length && <p className="jeeves-note">Loading…</p>}
          {idle && cutShort(entries) && (
            <p className="jeeves-note">This reply was cut short. Ask again to continue.</p>
          )}
          {error && (
            <p className="jeeves-note is-error" role="alert">
              {error}
            </p>
          )}
        </div>
        {ui.confirm?.chat === chat && <Confirm key={ui.confirm.question} {...ui.confirm} />}
        {/* The main composer's classes, so that the two match. */}
        <form
          className={'jeeves-composer composer-surface' + (ui.dragging ? ' is-drag-active' : '')}
          onSubmit={post}
        >
          <Attached
            images={chat.images}
            preparing={chat.preparing}
            refused={chat.refused}
            remove={remove}
          />
          <speech.VoiceButtons chat={chat} input={input} />
          <AddImages add={add} />
          <textarea
            ref={input}
            className="composer-editor"
            rows={1}
            value={draft}
            aria-label={'Message ' + look.name}
            placeholder={running ? 'Add something...' : 'Ask ' + look.name + '...'}
            onChange={(event) => edit(event.target.value)}
            onPaste={(event) => {
              const files = pastedImages(event);
              if (!files.length) return;
              event.preventDefault();
              add(files);
            }}
            onKeyDown={(event) => {
              if (event.key === 'Enter' && event.shiftKey && !event.nativeEvent.isComposing)
                post(event);
            }}
          />
          {running && (
            <button
              type="button"
              className="composer-action-icon-button composer-action-icon-button-stop"
              aria-label={'Stop ' + look.name}
              title={'Stop ' + look.name}
              onClick={() => (chat.abort ? chat.abort.abort() : api.stopConversation(chat.id))}
            >
              <Icon name="stop" />
            </button>
          )}
          <button
            type="submit"
            className="composer-action-icon-button composer-action-icon-button-submit"
            aria-label={'Send to ' + look.name}
            title={'Send to ' + look.name + ' (Shift+Enter)'}
            disabled={!(draft.trim() || chat.images.length || chat.attaching) || !canSend(chat)}
          >
            <Icon name="send" />
          </button>
        </form>
      </>
    );
  }

  function History() {
    const [limit, setLimit] = useState(100);
    const [{ found, more, note }, setList] = useState({ found: [], note: 'Loading…' });
    useEffect(() => {
      api.getConversations({ sortBy: 'updated', sortOrder: 'desc', limit }).then(
        ({ conversations, hasMore }) =>
          setList({
            found: conversations.filter((chat) => metadataOf(chat)['jeeves.role']),
            more: hasMore,
          }),
        (error) => setList({ found: [], note: error.message })
      );
    }, [limit]);
    return (
      <div className="jeeves-scroll jeeves-history">
        {found.map((chat) => (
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
        <p className="jeeves-note">
          {note ?? (found.length ? '' : 'No recent chats with ' + look.name + '.')}
        </p>
        {more && (
          <button type="button" className="is-more" onClick={() => setLimit(limit + 200)}>
            Look further back
          </button>
        )}
      </div>
    );
  }

  function Look() {
    const input = useRef(null);
    useEffect(() => input.current.focus(), []);
    return (
      <div className="jeeves-scroll jeeves-look">
        <label>
          Name
          <input
            ref={input}
            value={look.chosen?.name ?? ''}
            placeholder="Jeeves"
            maxLength={maxName}
            autoComplete="off"
            onChange={(event) => choose({ name: event.target.value })}
          />
        </label>
        <fieldset>
          <legend>Avatar</legend>
          {avatars.map(({ id, label, src }) => (
            <input
              key={id}
              type="radio"
              name="jeeves-avatar"
              aria-label={label}
              title={label}
              style={{ backgroundImage: 'url(' + src + ')' }}
              checked={id === look.avatar.id}
              onChange={() => choose({ avatar: id })}
            />
          ))}
        </fieldset>
        {speech.hasCalls() && (
          <p className="jeeves-note">The avatar also sets the voice in new calls.</p>
        )}
        {look.error && (
          <p className="jeeves-note is-error" role="alert">
            {look.error}
          </p>
        )}
      </div>
    );
  }

  const titles = { history: 'Earlier chats', look: 'Name and avatar' };

  /** Takes files dropped anywhere on a chat, so that a near miss does not leave the page. */
  function dropTarget(chat) {
    function drag(dragging) {
      if (ui.dragging === dragging) return;
      ui.dragging = dragging;
      changed();
    }
    const withFiles = (act) => (event) => {
      if (!event.dataTransfer.types.includes('Files')) return;
      event.preventDefault();
      act(event);
    };
    return {
      onDragOver: withFiles(() => drag(true)),
      onDragLeave({ currentTarget, relatedTarget }) {
        if (!currentTarget.contains(relatedTarget)) drag(false);
      },
      onDrop: withFiles(({ currentTarget, dataTransfer }) => {
        drag(false);
        attach(chat, [...dataTransfer.files]);
        currentTarget.querySelector('textarea').focus();
      }),
    };
  }

  const desktop = window.matchMedia('(min-width: 768px)');
  const edges = { e: 'right', w: 'left', n: 'top', s: 'bottom' };
  const corners = ['ne', 'nw', 'se', 'sw'];
  let layout = stored('layout');
  let dockWidth = stored('dockWidth');
  let floating = stored('floating') === true;

  // Keep the transcript out of the render path while the frame moves.
  function Frame({ children }) {
    const panel = useRef(null);
    const drag = useRef(null);
    function visibleBox() {
      if (!desktop.matches) return null;
      if (floating) return fitBox(layout, window);
      return fitDock(dockWidth, panel.current?.parentElement.clientWidth ?? window.innerWidth);
    }
    const [box, setBox] = useState(visibleBox);
    const docked = box && !floating;
    const movable = box && floating;

    // The sidebar and workspace can change the available width without a window resize.
    useLayoutEffect(() => {
      const main = panel.current.parentElement;
      const observer = new ResizeObserver(cancel);
      observer.observe(main, { box: 'border-box' });
      cancel();
      return () => observer.disconnect();
    }, []);
    useLayoutEffect(() => {
      if (!docked || box.overlay) return;
      const main = panel.current.parentElement;
      main.style.setProperty('--jeeves-width', box.width + 'px');
      return () => main.style.removeProperty('--jeeves-width');
    }, [docked, box]);

    function cancel() {
      const start = drag.current;
      drag.current = null;
      if (start?.target.hasPointerCapture(start.pointerId))
        start.target.releasePointerCapture(start.pointerId);
      setBox(visibleBox());
    }
    useLayoutEffect(() => {
      window.addEventListener('resize', cancel);
      window.addEventListener('blur', cancel);
      return () => {
        window.removeEventListener('resize', cancel);
        window.removeEventListener('blur', cancel);
      };
    }, []);

    function save(next) {
      if (docked) {
        dockWidth = next.width;
        store('dockWidth', dockWidth);
      } else {
        layout = next;
        store('layout', layout);
      }
      setBox(visibleBox());
    }

    function adjust(start, edge, dx, dy) {
      if (docked) return fitDock(start.width - dx, panel.current.parentElement.clientWidth);
      return adjustBox(start, edge, dx, dy, window);
    }

    function handle(edge) {
      if (!box) return {};
      return {
        onPointerDown(event) {
          if (event.button !== 0 || drag.current || event.target.closest('button')) return;
          event.preventDefault();
          const { currentTarget: target, pointerId, clientX, clientY } = event;
          panel.current.focus({ preventScroll: true });
          target.setPointerCapture(pointerId);
          drag.current = { pointerId, target, clientX, clientY, box };
        },
        onPointerMove(event) {
          const start = drag.current;
          if (event.pointerId !== start?.pointerId) return;
          const dx = event.clientX - start.clientX;
          const dy = event.clientY - start.clientY;
          start.next = adjust(start.box, edge, dx, dy);
          setBox(start.next);
        },
        onPointerUp(event) {
          const start = drag.current;
          if (event.pointerId !== start?.pointerId) return;
          drag.current = null;
          if (start.next) save(start.next);
        },
        onLostPointerCapture(event) {
          if (event.pointerId === drag.current?.pointerId) cancel();
        },
      };
    }

    function move(event) {
      if (event.target !== event.currentTarget || drag.current) return;
      const { key } = event;
      const dx = key === 'ArrowRight' ? 10 : key === 'ArrowLeft' ? -10 : 0;
      const dy = key === 'ArrowDown' ? 10 : key === 'ArrowUp' ? -10 : 0;
      if (!dx && !dy && key !== 'Home') return;
      event.preventDefault();
      save(key === 'Home' ? null : adjustBox(box, 'move', dx, dy, window));
    }

    function separator(edge) {
      const { vertical, min, max, value } = docked
        ? { vertical: true, min: box.min, max: box.max, value: box.width }
        : edgeRange(box, edge, window);
      function resize(event) {
        if (drag.current) return;
        const { key } = event;
        const sign = edge === 'w' || edge === 'n' ? -1 : 1;
        let delta;
        if (key === 'Home') delta = sign * (min - value);
        else if (key === 'End') delta = sign * (max - value);
        else if (key === (vertical ? 'ArrowRight' : 'ArrowDown')) delta = 10;
        else if (key === (vertical ? 'ArrowLeft' : 'ArrowUp')) delta = -10;
        else return;
        event.preventDefault();
        save(adjust(box, edge, delta, delta));
      }
      return (
        <hr
          key={edge}
          className={'jeeves-resize ' + edge}
          tabIndex={0}
          aria-label={docked ? 'Resize chat panel' : 'Resize chat from ' + edges[edge]}
          aria-orientation={vertical ? 'vertical' : 'horizontal'}
          aria-valuemin={min}
          aria-valuemax={max}
          aria-valuenow={value}
          aria-valuetext={value + ' pixels'}
          onKeyDown={resize}
          {...handle(edge)}
        />
      );
    }

    const title = titles[ui.view];
    const working = current.watched.size;
    const unread = [...chats.values()].some((chat) => chat.unread && chat !== current);

    function view(name) {
      ui.view = name;
      changed();
    }
    return (
      <section
        ref={panel}
        tabIndex={-1}
        className={'jeeves-panel' + (docked ? ' is-docked' : '')}
        style={docked ? { width: box.width } : box}
        aria-label={look.name}
        data-voice-shortcuts=""
        {...(title ? {} : dropTarget(current))}
        onKeyDown={(event) => {
          if (!title) speech.onKeyDown(event, current);
          if (event.key !== 'Escape' || event.nativeEvent.isComposing) return;
          event.stopPropagation();
          if (drag.current) cancel();
          else if (ui.confirm) answer(false);
          else if (title) view('chat');
          else toggle(false);
        }}
      >
        <fieldset
          className="jeeves-header"
          tabIndex={movable ? 0 : undefined}
          aria-label={movable ? 'Move chat with arrow keys. Home resets the layout.' : undefined}
          onKeyDown={movable ? move : undefined}
          {...(movable ? handle('move') : {})}
        >
          {title && <IconButton label="Back to chat" icon="back" onClick={() => view('chat')} />}
          <h2>
            {title ?? (
              <button type="button" title="Change name and avatar" onClick={() => view('look')}>
                <Portrait />
                <span>{look.name}</span>
                <Icon name="chevron" size={13} />
              </button>
            )}
            {!title && working > 0 && (
              <small>{working === 1 ? '1 agent working' : working + ' agents working'}</small>
            )}
          </h2>
          {!title && (
            <IconButton
              label={'Earlier chats' + (unread ? ', with a new reply' : '')}
              icon="clock"
              className={unread ? 'is-unread' : ''}
              onClick={() => view('history')}
            />
          )}
          <IconButton
            label={'New chat with ' + look.name}
            icon="plus"
            onClick={() => show(newChat())}
          />
          {box && (
            <IconButton
              label={docked ? 'Float chat' : 'Dock chat on the right'}
              icon={docked ? 'float' : 'dock'}
              onClick={() => {
                floating = !floating;
                store('floating', floating);
                cancel();
              }}
            />
          )}
          <IconButton label={'Close ' + look.name} icon="close" onClick={() => toggle(false)} />
        </fieldset>
        {children}
        {docked && separator('w')}
        {movable && Object.keys(edges).map(separator)}
        {movable &&
          corners.map((corner) => (
            <div
              key={corner}
              className={'jeeves-resize ' + corner}
              tabIndex={-1}
              {...handle(corner)}
            />
          ))}
      </section>
    );
  }

  function Panel() {
    useEffect(() => speech.open(), []);
    return (
      <Frame>
        <speech.CallBar chat={current} show={show} />
        {ui.view === 'history' ? (
          <History />
        ) : ui.view === 'look' ? (
          <Look />
        ) : (
          <Conversation chat={current} />
        )}
      </Frame>
    );
  }

  function onKeyDown(event) {
    const wanted = isMac ? event.metaKey && !event.ctrlKey : event.ctrlKey && !event.metaKey;
    if (!wanted || event.shiftKey || event.altKey || event.key.toLowerCase() !== 'j') return;
    // Ctrl+J is a newline in a shell.
    if (!isMac && event.target.closest?.('.workspace-terminal-host')) return;
    event.preventDefault();
    event.stopPropagation();
    if (!event.repeat) toggle();
  }

  replace('conversation.tabs', function Jeeves({ BuiltIn, data, actions }) {
    useSyncExternalStore(subscribe, () => version);
    page = { data, actions };
    const launcher = useRef(null);
    const wasOpen = useRef(false);
    useEffect(() => {
      refresh();
      const id = stored('chat');
      if (id && !chats.size) void openChat(id);
      window.addEventListener('keydown', onKeyDown, true);
      return () => window.removeEventListener('keydown', onKeyDown, true);
    }, []);
    useEffect(() => {
      if (wasOpen.current && !ui.open) launcher.current.focus();
      wasOpen.current = ui.open;
    }, [ui.open]);
    const known = [current, ...chats.values()];
    const unread = known.some((chat) => chat.unread);
    const busy = known.some((chat) => chat.running || chat.watched.size);
    return (
      <>
        <style>{css}</style>
        <BuiltIn />
        <button
          type="button"
          ref={launcher}
          className="jeeves-launcher"
          aria-expanded={ui.open}
          aria-label={look.name + (unread ? ' has replied' : '')}
          title={look.name + ' (' + shortcut + ')'}
          onClick={() => toggle()}
        >
          <Portrait />
          {(unread || busy) && <span className={unread ? '' : 'is-busy'} />}
        </button>
        {ui.open && <Panel />}
      </>
    );
  });
}
