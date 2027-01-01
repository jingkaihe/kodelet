import type apiService from '../../services/api';
import type { ProjectPanel } from '../../types';

/**
 * The page's side of pkg/panels/bridge.js. Never trust what a panel sends: it can
 * only do what is listed here, and only in its own project.
 */

const MAX_UNANSWERED = 32;
const MAX_ITEM_BYTES = 64 * 1024;
const MAX_ERRORS = 20;

/** How much a panel can do within a time before the user is asked. */
const LIMITS = {
  // A panel that saves in a loop is paused.
  changes: { count: 120, windowMs: 60_000 },
  // Deleting many items may be a mistake.
  deletes: { count: 10, windowMs: 10_000 },
};

/** Colors and font for a panel, which its bridge sets as --kodelet-* variables. */
export type PanelTheme = Record<
  'scheme' | 'background' | 'surface' | 'text' | 'muted' | 'accent' | 'line' | 'font',
  string
>;

/** Something only the user can allow. Answering false refuses the panel's request. */
export type PanelQuestion =
  | { kind: 'link'; url: string }
  | { kind: 'deletes' }
  | { kind: 'changes' };

export interface DeletedPanelItem {
  collection: string;
  id: string;
  /** The version that undo brings back. */
  version: number;
}

export interface PanelHostOptions {
  panel: ProjectPanel;
  frame: HTMLIFrameElement;
  api: Pick<
    typeof apiService,
    'getPanelItems' | 'applyPanelItem' | 'deletePanelItem' | 'reportPanelError'
  >;
  theme: PanelTheme;
  /** Full-page panels can use more space than panels alongside chat. */
  standalone?: boolean;
  /** The item that the page's address names. */
  item?: string;
  ask: (question: PanelQuestion) => Promise<boolean>;
  onReady: () => void;
  onDeleted: (item: DeletedPanelItem) => void;
  /** The frame loaded something else, so the panel was disconnected. */
  onReplaced: () => void;
}

type Values = Record<string, unknown>;

class Refusal extends Error {}

const text = (values: Values, field: string, limit = 200): string => {
  const value = values[field];
  if (typeof value !== 'string' || !value || value.length > limit) {
    throw new Refusal(`${field} is missing or too long`);
  }
  return value;
};

const versionOf = (values: Values): number | undefined => {
  const { version } = values;
  if (version === undefined) return undefined;
  if (!Number.isSafeInteger(version)) throw new Refusal('version must be a number');
  // The bridge shows an item that is still being created as version 0.
  return (version as number) || undefined;
};

const webAddress = (value: string): URL => {
  try {
    const url = new URL(value);
    if (url.protocol === 'https:' || url.protocol === 'http:') return url;
  } catch {
    // Not an absolute address.
  }
  throw new Refusal('only web addresses can be opened');
};

export class PanelHost {
  private port: MessagePort | null = null;
  private loads = 0;
  private closed = false;
  private unanswered = 0;
  private reported = 0;
  private readonly watched = new Map<string, { loading: boolean; stale: boolean }>();
  private readonly recent: Record<keyof typeof LIMITS, number[]> = { changes: [], deletes: [] };
  /** Questions and what waits for them are answered in order. */
  private turn: Promise<unknown> = Promise.resolve();

  constructor(private readonly options: PanelHostOptions) {
    window.addEventListener('message', this.connect);
    options.frame.addEventListener('load', this.loaded);
  }

  close() {
    this.closed = true;
    window.removeEventListener('message', this.connect);
    this.options.frame.removeEventListener('load', this.loaded);
    this.port?.close();
    this.port = null;
  }

  setTheme(theme: PanelTheme) {
    this.port?.postMessage({ event: 'theme', theme });
  }

  /** Loads collections again that the panel shows: those named, or all of them. */
  refresh(collections?: string[]) {
    for (const name of collections ?? this.watched.keys()) {
      if (this.watched.has(name)) void this.load(name).catch(() => {});
    }
  }

  private readonly connect = (event: MessageEvent) => {
    const { frame, theme, item, standalone } = this.options;
    if (event.source !== frame.contentWindow || event.data?.kodelet !== 'ready') return;
    if (this.port) {
      this.replaced();
      return;
    }
    const channel = new MessageChannel();
    this.port = channel.port1;
    this.port.onmessage = ({ data }) => void this.receive(data);
    // The panel has an opaque origin, so no narrower target is possible. Only
    // this window receives the port.
    frame.contentWindow?.postMessage({ kodelet: 'connect', theme, item, standalone }, '*', [
      channel.port2,
    ]);
    this.options.onReady();
  };

  private readonly loaded = () => {
    this.loads += 1;
    if (this.loads > 1) this.replaced();
  };

  private replaced() {
    if (this.closed) return;
    this.close();
    this.options.onReplaced();
  }

  private async receive(message: unknown) {
    if (typeof message !== 'object' || message === null) return;
    const { call, op, ...values } = message as Values;
    if (call === undefined) {
      this.note(op, values);
      return;
    }
    const answer: Values = { call };
    this.unanswered += 1;
    try {
      if (this.unanswered > MAX_UNANSWERED) throw new Refusal('too many requests at once');
      answer.result = await this.perform(op, values);
    } catch (error) {
      const failure = error as Error & { status?: number };
      answer.error = failure.message;
      if (failure.status === 409) {
        // Show what is saved before the panel hears that its change was refused.
        answer.name = 'ConflictError';
        await this.load(String(values.collection)).catch(() => {});
      }
    }
    this.unanswered -= 1;
    this.port?.postMessage(answer);
  }

  private async perform(op: unknown, values: Values): Promise<unknown> {
    const { api, ask, panel, onDeleted } = this.options;
    switch (op) {
      case 'watch':
        return this.watch(text(values, 'collection'));
      case 'change': {
        const collection = text(values, 'collection');
        const id = text(values, 'id');
        const version = versionOf(values);
        const { data } = values;
        if (typeof data !== 'object' || data === null || Array.isArray(data)) {
          throw new Refusal('data must be an object');
        }
        if (JSON.stringify(data).length > MAX_ITEM_BYTES)
          throw new Refusal('the item is too large');
        await this.allow('changes');
        return {
          version: await api.applyPanelItem(panel.id, collection, {
            id,
            version,
            data: data as Record<string, unknown>,
          }),
        };
      }
      case 'delete': {
        const version = versionOf(values);
        if (!version) throw new Refusal('the item is not saved yet');
        const item = { collection: text(values, 'collection'), id: text(values, 'id'), version };
        await this.allow('changes');
        await this.allow('deletes');
        await api.deletePanelItem(panel.id, item);
        onDeleted(item);
        return undefined;
      }
      case 'openLink': {
        const url = webAddress(text(values, 'url', 2000));
        const allowed = await this.inTurn(() => ask({ kind: 'link', url: url.href }));
        if (!allowed) throw new Refusal('not opened');
        window.open(url.href, '_blank', 'noopener,noreferrer');
        return undefined;
      }
      default:
        throw new Refusal('this is not something a panel can do');
    }
  }

  /** Remembers a problem for the agent that wrote the panel. */
  private note(op: unknown, values: Values) {
    const { api, panel } = this.options;
    if (this.reported >= MAX_ERRORS || (op !== 'error' && op !== 'blocked')) return;
    this.reported += 1;
    const message =
      op === 'error'
        ? String(values.message)
        : `Blocked by the sandbox: ${values.address} (${values.directive})`;
    void api.reportPanelError(panel.id, panel.version, message.slice(0, 1000)).catch(() => {});
  }

  private async watch(collection: string) {
    if (!this.watched.has(collection) && this.watched.size >= 20) {
      throw new Refusal('too many collections');
    }
    this.watched.set(collection, { loading: false, stale: false });
    await this.load(collection);
  }

  /** Sends a collection's items, and again if it changed meanwhile. */
  private async load(collection: string) {
    const state = this.watched.get(collection);
    if (!state) return;
    state.stale = true;
    if (state.loading) return;
    state.loading = true;
    try {
      while (state.stale) {
        state.stale = false;
        const items = await this.options.api.getPanelItems(this.options.panel.id, collection);
        this.port?.postMessage({ event: 'items', collection, items });
      }
    } finally {
      state.loading = false;
    }
  }

  private inTurn<Result>(work: () => Promise<Result>): Promise<Result> {
    const result = this.turn.then(work);
    this.turn = result.catch(() => {});
    return result;
  }

  /** Counts something the panel does, and asks the user once it is a lot. */
  private allow(kind: keyof typeof LIMITS): Promise<void> {
    const { count, windowMs } = LIMITS[kind];
    return this.inTurn(async () => {
      const now = Date.now();
      this.recent[kind] = this.recent[kind].filter((time) => now - time < windowMs);
      if (this.recent[kind].length >= count) {
        if (!(await this.options.ask({ kind }))) throw new Refusal('the user did not allow this');
        this.recent[kind] = [];
      }
      this.recent[kind].push(Date.now());
    });
  }
}
