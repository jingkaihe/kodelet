import { readFileSync } from 'node:fs';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { sampleProjectPanels } from '../../stories/fixtures';
import type { ProjectItem } from '../../types';
import { PanelHost, type PanelQuestion, type PanelTheme } from './panelHost';

/** The bridge's API, as a panel's own code sees it. */
interface Kodelet {
  items: {
    watch: (collection: string, callback: (items: Item[]) => void) => () => void;
    create: (collection: string, data: Record<string, unknown>) => Promise<Item>;
    update: (item: Item, changes: Record<string, unknown>) => Promise<Item>;
    delete: (item: Item) => Promise<void>;
  };
  openLink: (url: string) => Promise<void>;
  linkedItem: () => Promise<string | null>;
}
type Item = ProjectItem & { collection: string; data: Record<string, unknown> };

const theme = { scheme: 'dark', background: '#222', text: '#eee' } as PanelTheme;
const bridgeSource = readFileSync('../../panels/bridge.js', 'utf8');
const last = <Value>(values: Value[]): Value | undefined => values[values.length - 1];
const flush = () => new Promise((resolve) => setTimeout(resolve, 5));

/** Delivers a message like a browser does, which says what window sent it. */
const deliver = (target: EventTarget, data: unknown, source: unknown, ports: unknown[] = []) => {
  const event = new Event('message');
  Object.assign(event, { data: structuredClone(data), ports });
  Object.defineProperty(event, 'source', { value: source });
  target.dispatchEvent(event);
};

const conflict = () => Object.assign(new Error('item pay changed'), { status: 409 });

describe('PanelHost with the real bridge', () => {
  let saved: Map<string, ProjectItem>;
  let version: number;
  let clock: number;
  const api = {
    getPanelItems: vi.fn(),
    applyPanelItem: vi.fn(),
    deletePanelItem: vi.fn(),
    reportPanelError: vi.fn(),
  };
  const ask = vi.fn<(question: PanelQuestion) => Promise<boolean>>();
  const on = { onReady: vi.fn(), onDeleted: vi.fn(), onReplaced: vi.fn() };
  let host: PanelHost;
  let frame: HTMLIFrameElement;
  let panelWindow: EventTarget & { kodelet: Kodelet };
  let panelDocument: Document;

  /** Runs the bridge as the sandboxed page would. */
  const startPanel = () => {
    const page = { postMessage: (data: unknown) => deliver(window, data, panelWindow) };
    Object.assign(panelWindow, {
      postMessage: (data: unknown, _origin: string, ports: unknown[]) =>
        deliver(panelWindow, data, page, ports),
    });
    const reportError = (error: Error) => {
      panelWindow.dispatchEvent(
        Object.assign(new Event('error'), { message: error.message, lineno: 0 })
      );
    };
    new Function(
      'window',
      'parent',
      'addEventListener',
      'removeEventListener',
      'document',
      'reportError',
      bridgeSource.replace('BRIDGE_LINES', '0')
    )(
      panelWindow,
      page,
      panelWindow.addEventListener.bind(panelWindow),
      panelWindow.removeEventListener.bind(panelWindow),
      panelDocument,
      reportError
    );
    return panelWindow.kodelet;
  };

  const watchTasks = async (kodelet: Kodelet) => {
    const seen: Item[][] = [];
    kodelet.items.watch('tasks', (items) => seen.push(items));
    await flush();
    const titles = () => (last(seen) ?? []).map((item) => item.data.title);
    return { seen, titles, latest: () => last(seen) ?? [] };
  };

  beforeEach(() => {
    vi.resetAllMocks();
    version = 10;
    clock = 0;
    vi.spyOn(Date, 'now').mockImplementation(() => clock);
    saved = new Map([
      ['pay', { id: 'pay', version: 3, data: { title: 'Pay', size: { w: 1, h: 2 } } }],
      ['test', { id: 'test', version: 4, data: { title: 'Test' } }],
    ]);
    api.getPanelItems.mockImplementation(async () => structuredClone([...saved.values()]));
    api.applyPanelItem.mockImplementation(async (_panel, _collection, item) => {
      if (saved.get(item.id)?.version !== item.version) throw conflict();
      version += 1;
      const data = { ...saved.get(item.id)?.data, ...item.data };
      saved.set(item.id, { id: item.id, version, data });
      return version;
    });
    api.deletePanelItem.mockImplementation(async (_panel, item) => {
      if (saved.get(item.id)?.version !== item.version) throw conflict();
      saved.delete(item.id);
    });
    api.reportPanelError.mockResolvedValue(undefined);
    ask.mockResolvedValue(true);

    panelWindow = new EventTarget() as typeof panelWindow;
    panelDocument = document.implementation.createHTMLDocument('panel');
    frame = document.createElement('iframe');
    Object.defineProperty(frame, 'contentWindow', { value: panelWindow });
    host = new PanelHost({
      panel: sampleProjectPanels[0],
      frame,
      api,
      theme,
      standalone: true,
      item: 'pay',
      ask,
      ...on,
    });
  });

  afterEach(() => {
    host.close();
    vi.restoreAllMocks();
  });

  it('connects once and supplies the theme, the linked item and the items', async () => {
    const kodelet = startPanel();
    const { seen } = await watchTasks(kodelet);

    expect(on.onReady).toHaveBeenCalledOnce();
    expect(await kodelet.linkedItem()).toBe('pay');
    const { style } = panelDocument.documentElement;
    expect(panelDocument.documentElement.hasAttribute('data-kodelet-standalone')).toBe(true);
    expect(style.getPropertyValue('--kodelet-background')).toBe('#222');
    expect(seen).toHaveLength(1);
    expect(seen[0][0]).toEqual({ ...saved.get('pay'), collection: 'tasks' });

    host.setTheme({ ...theme, background: '#fff' });
    saved.set('new', { id: 'new', version: 11, data: { title: 'From an agent' } });
    host.refresh(['other']);
    host.refresh(['tasks']);
    await flush();
    expect(style.getPropertyValue('--kodelet-background')).toBe('#fff');
    expect(last(seen)).toHaveLength(3);
    expect(api.getPanelItems.mock.calls).toEqual([
      ['board-id', 'tasks'],
      ['board-id', 'tasks'],
    ]);
  });

  it('shows changes at once and saves rapid ones together, in order', async () => {
    const kodelet = startPanel();
    const { latest, titles } = await watchTasks(kodelet);
    const [pay] = latest();
    let release = () => {};
    const save = api.applyPanelItem.getMockImplementation();
    api.applyPanelItem.mockImplementationOnce(async (...request) => {
      await new Promise<void>((resolve) => {
        release = resolve;
      });
      return save?.(...request);
    });

    const changes = [
      kodelet.items.update(pay, { x: 1, size: { w: 5 } }),
      kodelet.items.update(pay, { x: 2, size: { h: null } }),
      kodelet.items.update(pay, { x: 3 }),
    ];
    expect(latest()[0].data).toEqual({ title: 'Pay', size: { w: 5 }, x: 3 });
    await flush();
    release();
    await Promise.all(changes);
    expect(api.applyPanelItem.mock.calls.map(([, , item]) => item)).toEqual([
      { id: 'pay', version: 3, data: { x: 1, size: { w: 5 } } },
      { id: 'pay', version: 11, data: { x: 3, size: { h: null } } },
    ]);

    const created = kodelet.items.create('tasks', { title: 'New' });
    expect(titles()).toEqual(['Pay', 'Test', 'New']);
    expect(await created).toMatchObject({ collection: 'tasks', version: 13 });
  });

  it('shows what is saved when a change is refused', async () => {
    const kodelet = startPanel();
    const { latest, titles } = await watchTasks(kodelet);
    const [pay, test] = latest();
    saved.set('pay', { id: 'pay', version: 9, data: { title: 'Changed by an agent' } });

    const first = kodelet.items.update(pay, { title: 'Mine' });
    const waiting = kodelet.items.update(pay, { title: 'Mine too' });
    expect(titles()).toEqual(['Mine too', 'Test']);
    await expect(first).rejects.toMatchObject({
      name: 'ConflictError',
      message: 'item pay changed',
    });
    await expect(waiting).rejects.toMatchObject({ name: 'ConflictError' });
    expect(titles()).toEqual(['Changed by an agent', 'Test']);
    expect(api.applyPanelItem).toHaveBeenCalledOnce();

    // The next change starts from what the panel now shows.
    await kodelet.items.update(latest()[0], { title: 'Agreed' });
    expect(titles()).toEqual(['Agreed', 'Test']);

    api.deletePanelItem.mockRejectedValueOnce(conflict());
    const refused = kodelet.items.delete(test);
    expect(titles()).toEqual(['Agreed']);
    await expect(refused).rejects.toMatchObject({ name: 'ConflictError' });
    expect(titles()).toEqual(['Agreed', 'Test']);
    expect(on.onDeleted).not.toHaveBeenCalled();
  });

  it('reports a deletion so that it can be undone, and asks before many', async () => {
    for (let index = 0; index < 12; index += 1) {
      saved.set(`t${index}`, { id: `t${index}`, version: 1, data: { title: `${index}` } });
    }
    const kodelet = startPanel();
    const { latest } = await watchTasks(kodelet);
    const items = latest();
    for (const item of items.slice(0, 10)) await kodelet.items.delete(item);
    expect(on.onDeleted).toHaveBeenNthCalledWith(1, { collection: 'tasks', id: 'pay', version: 3 });
    expect(ask).not.toHaveBeenCalled();

    ask.mockResolvedValueOnce(false);
    await expect(kodelet.items.delete(items[10])).rejects.toThrow('did not allow');
    expect(ask).toHaveBeenLastCalledWith({ kind: 'deletes' });
    expect(on.onDeleted).toHaveBeenCalledTimes(10);
    await kodelet.items.delete(items[11]);
    expect(ask).toHaveBeenCalledTimes(2);
    clock += 10_000;
    await kodelet.items.delete(items[12]);
    expect(ask).toHaveBeenCalledTimes(2);
  });

  it('pauses a panel that saves in a loop', async () => {
    const kodelet = startPanel();
    const { latest } = await watchTasks(kodelet);
    for (let x = 0; x < 120; x += 1) await kodelet.items.update(latest()[0], { x });
    expect(ask).not.toHaveBeenCalled();
    ask.mockResolvedValueOnce(false);
    await expect(kodelet.items.update(latest()[0], { x: 120 })).rejects.toThrow('did not allow');
    expect(ask).toHaveBeenCalledExactlyOnceWith({ kind: 'changes' });
    expect(api.applyPanelItem).toHaveBeenCalledTimes(120);
  });

  it('opens only web addresses, and only when the user agrees', async () => {
    const open = vi.spyOn(window, 'open').mockReturnValue(null);
    const kodelet = startPanel();
    await kodelet.openLink('https://example.com/docs');
    expect(ask).toHaveBeenCalledWith({ kind: 'link', url: 'https://example.com/docs' });
    expect(open).toHaveBeenCalledExactlyOnceWith(
      'https://example.com/docs',
      '_blank',
      'noopener,noreferrer'
    );
    ask.mockResolvedValue(false);
    await expect(kodelet.openLink('https://example.com/other')).rejects.toThrow('not opened');
    for (const url of ['javascript:alert(1)', '/api/projects', 'file:///etc/passwd']) {
      await expect(kodelet.openLink(url)).rejects.toThrow('only web addresses');
    }
    expect(open).toHaveBeenCalledOnce();
    open.mockRestore();
  });

  it('tells the agent about problems, but not without limit', async () => {
    startPanel();
    const fail = (message: string) =>
      panelWindow.dispatchEvent(Object.assign(new Event('error'), { message, lineno: 7 }));
    Object.defineProperty(Event.prototype, 'target', {
      configurable: true,
      get: () => panelWindow,
    });
    try {
      fail('draw is not defined');
      const reason = Object.assign(new Error('refused'), { name: 'ConflictError' });
      panelWindow.dispatchEvent(Object.assign(new Event('unhandledrejection'), { reason }));
      await flush();
      expect(api.reportPanelError.mock.calls).toEqual([
        ['board-id', 3, 'draw is not defined (line 7)'],
      ]);
      for (let index = 0; index < 50; index += 1) fail(`error ${index}`);
      await flush();
      expect(api.reportPanelError).toHaveBeenCalledTimes(20);
    } finally {
      delete (Event.prototype as { target?: unknown }).target;
    }
  });

  describe('against a hostile panel', () => {
    /** Connects without the bridge and talks to the page directly. */
    const connect = async () => {
      let port: MessagePort | undefined;
      Object.assign(panelWindow, {
        postMessage: (_data: unknown, _origin: string, [sent]: MessagePort[]) => {
          port = sent;
        },
      });
      deliver(window, { kodelet: 'ready' }, panelWindow);
      const answers: Record<string, unknown>[] = [];
      if (!port) throw new Error('not connected');
      port.onmessage = ({ data }) => answers.push(data);
      const send = async (message: unknown) => {
        port?.postMessage(message);
        await flush();
        return last(answers);
      };
      return { port, answers, send };
    };

    it('performs only what it knows, with well-formed values', async () => {
      const { send } = await connect();
      const refusals: [Record<string, unknown>, string][] = [
        [{ op: 'fetch', url: '/api/conversations' }, 'not something a panel can do'],
        [{ op: 'constructor' }, 'not something a panel can do'],
        [{ op: 'define', collection: 'tasks' }, 'not something a panel can do'],
        [{ op: 'watch' }, 'collection is missing'],
        [{ op: 'watch', collection: { toString: 1 } }, 'collection is missing'],
        [{ op: 'change', collection: 'tasks', id: 'a', data: [1] }, 'data must be an object'],
        [{ op: 'change', collection: 'tasks', id: 'a', version: '1', data: {} }, 'version must be'],
        [
          { op: 'change', collection: 'tasks', id: 'a', data: { x: 'x'.repeat(70_000) } },
          'too large',
        ],
        [{ op: 'delete', collection: 'tasks', id: 'pay' }, 'not saved yet'],
      ];
      for (const [message, reason] of refusals) {
        expect(await send({ call: 1, ...message })).toEqual({
          call: 1,
          error: expect.stringContaining(reason),
        });
      }
      for (const message of [null, 'text', 7]) await send(message);
      expect(api.applyPanelItem).not.toHaveBeenCalled();
      expect(api.deletePanelItem).not.toHaveBeenCalled();
    });

    it('allows a limited number of unanswered requests', async () => {
      const { port, answers } = await connect();
      api.getPanelItems.mockReturnValue(new Promise(() => {}));
      for (let call = 1; call <= 40; call += 1) {
        port.postMessage({ call, op: 'watch', collection: 'tasks' });
      }
      await flush();
      expect(answers.filter((answer) => answer.error === 'too many requests at once')).toHaveLength(
        8
      );
    });

    it('ignores other windows and disconnects a frame that loads another page', async () => {
      deliver(window, { kodelet: 'ready' }, window);
      expect(on.onReady).not.toHaveBeenCalled();
      const { send } = await connect();
      frame.dispatchEvent(new Event('load'));
      expect(on.onReplaced).not.toHaveBeenCalled();

      frame.dispatchEvent(new Event('load'));
      expect(on.onReplaced).toHaveBeenCalledOnce();
      await send({ call: 1, op: 'watch', collection: 'tasks' });
      expect(api.getPanelItems).not.toHaveBeenCalled();
      deliver(window, { kodelet: 'ready' }, panelWindow);
      expect(on.onReady).toHaveBeenCalledOnce();
    });

    it('disconnects when a second document in the frame says it is ready', async () => {
      await connect();
      deliver(window, { kodelet: 'ready' }, panelWindow);
      expect(on.onReplaced).toHaveBeenCalledOnce();
    });
  });
});
