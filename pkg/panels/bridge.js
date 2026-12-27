// The API that Kodelet adds to every panel, before the panel's own code. It
// talks to the page around the panel over one private port. The page checks
// everything again, so nothing here is a security boundary. Its counterparts are
// panelHost.ts in the Web UI and check.html for panel_check.
(() => {
  "use strict";
  const MAX_CALLS = 32;
  const isObject = (value) => value !== null && typeof value === "object" && !Array.isArray(value);

  /** Applies a JSON Merge Patch: null removes a field, and lists are replaced. */
  const merge = (target, patch) => {
    if (!isObject(patch)) return patch;
    const result = isObject(target) ? { ...target } : {};
    for (const [field, value] of Object.entries(patch)) {
      if (value === null) delete result[field];
      else result[field] = merge(result[field], value);
    }
    return result;
  };

  /** Joins two patches into one that has the effect of both. */
  const join = (first, second) => {
    if (!isObject(first) || !isObject(second)) return second;
    const result = { ...first };
    for (const [field, value] of Object.entries(second)) result[field] = join(first[field], value);
    return result;
  };

  let port;
  let lastCall = 0;
  let connected;
  const linkedItem = new Promise((resolve) => {
    connected = resolve;
  });
  const answers = new Map();
  const queue = [];
  const notes = [];

  const sendNext = () => {
    while (port && queue.length > 0 && answers.size < MAX_CALLS) {
      const { message, resolve, reject } = queue.shift();
      lastCall += 1;
      answers.set(lastCall, { resolve, reject });
      port.postMessage({ ...message, call: lastCall });
    }
  };

  const call = (op, values) =>
    new Promise((resolve, reject) => {
      queue.push({ message: structuredClone({ op, ...values }), resolve, reject });
      sendNext();
    });

  const note = (op, values) => {
    if (port) port.postMessage({ op, ...values });
    else if (notes.length < 20) notes.push({ op, ...values });
  };

  // Problems reach the agent that wrote the panel.
  const report = (message) => note("error", { message: String(message).slice(0, 1000) });
  addEventListener(
    "error",
    (event) => {
      if (event.target !== window) {
        const address = event.target?.src || event.target?.href;
        if (address) report(`Could not load ${address}`);
        return;
      }
      // Count from the start of the panel's file, which this script precedes.
      const line = event.lineno - BRIDGE_LINES;
      const place = line > 0 ? ` (line ${line})` : "";
      report(`${event.message}${place}`);
    },
    true
  );
  addEventListener("unhandledrejection", (event) => {
    // The panel already shows the current state after a refused change.
    if (event.reason?.name === "ConflictError") event.preventDefault();
    else report(event.reason?.message ?? event.reason);
  });
  addEventListener("securitypolicyviolation", (event) => {
    note("blocked", { address: event.blockedURI, directive: event.effectiveDirective });
  });

  /**
   * One collection as the panel sees it: the saved items, with changes that are
   * not saved yet on top.
   */
  class Collection {
    constructor(name) {
      this.name = name;
      this.saved = new Map();
      this.edits = new Map();
      this.watchers = new Set();
      this.loaded = false;
    }

    current() {
      const items = [];
      for (const item of this.saved.values()) {
        const edit = this.edits.get(item.id);
        if (edit?.deleted) continue;
        items.push(edit ? { ...item, data: edit.patches.reduce(merge, item.data) } : item);
      }
      for (const [id, edit] of this.edits) {
        if (this.saved.has(id) || edit.deleted) continue;
        items.push({ collection: this.name, id, version: 0, data: edit.patches.reduce(merge, {}) });
      }
      return structuredClone(items);
    }

    draw(watchers = this.watchers) {
      if (!this.loaded) return;
      for (const watcher of watchers) {
        try {
          watcher(this.current());
        } catch (error) {
          reportError(error);
        }
      }
    }

    load(items) {
      this.saved = new Map(items.map((item) => [item.id, { collection: this.name, ...item }]));
      this.loaded = true;
      this.draw();
    }

    edit(id) {
      if (!this.edits.has(id)) this.edits.set(id, { patches: [], deleted: false, work: null });
      return this.edits.get(id);
    }

    /** Shows a change at once, and saves one request at a time for each item. */
    async change(id, version, patch) {
      const edit = this.edit(id);
      // Changes made while a request is on its way go together in the next one.
      if (edit.patches.length > 1) edit.patches[1] = join(edit.patches[1], patch);
      else edit.patches.push(structuredClone(patch));
      this.draw();
      while (edit.work) await edit.work.catch(() => {});
      if (edit.failure) throw edit.failure;
      if (edit.patches.length === 0) return edit.result;
      return this.run(id, edit, async () => {
        const current = this.saved.get(id);
        const saved = await call("change", {
          collection: this.name,
          id,
          version: current ? current.version : version,
          data: edit.patches[0],
        });
        const known = this.saved.get(id);
        if (!known || known.version < saved.version) {
          const data = merge(known?.data ?? {}, edit.patches[0]);
          this.saved.set(id, { collection: this.name, ...known, id, version: saved.version, data });
        }
        edit.patches.shift();
        edit.result = structuredClone(this.saved.get(id));
        return edit.result;
      });
    }

    async remove(id, version) {
      const edit = this.edit(id);
      edit.deleted = true;
      this.draw();
      while (edit.work) await edit.work.catch(() => {});
      if (edit.failure) throw edit.failure;
      return this.run(id, edit, async () => {
        const current = this.saved.get(id);
        await call("delete", {
          collection: this.name,
          id,
          version: current ? current.version : version,
        });
        this.saved.delete(id);
      });
    }

    async run(id, edit, work) {
      edit.work = work();
      try {
        return await edit.work;
      } catch (error) {
        // Show what is saved instead of a change that was refused, and of any
        // that waited for it.
        edit.failure = error;
        edit.patches.length = 0;
        edit.deleted = false;
        throw error;
      } finally {
        edit.work = null;
        if (edit.patches.length === 0) this.edits.delete(id);
        this.draw();
      }
    }
  }

  const collections = new Map();
  const collection = (name) => {
    if (typeof name !== "string") throw new TypeError("name a collection, such as \"tasks\"");
    if (!collections.has(name)) collections.set(name, new Collection(name));
    return collections.get(name);
  };
  const owner = (item) => {
    if (!item?.collection || !item.id) throw new TypeError("pass an item that watch returned");
    return collection(item.collection);
  };
  const newID = () =>
    Array.from(crypto.getRandomValues(new Uint8Array(10)), (byte) => "0123456789abcdefghjkmnpqrstvwxyz"[byte % 32]).join("");

  const items = Object.freeze({
    /** Calls back with every item now and after each change. Returns a function that stops. */
    watch(name, callback) {
      const watched = collection(name);
      const first = watched.watchers.size === 0;
      watched.watchers.add(callback);
      if (first && !watched.loaded) {
        call("watch", { collection: name }).catch((error) => {
          watched.load([]);
          report(error.message);
        });
      }
      queueMicrotask(() => watched.draw([callback]));
      return () => watched.watchers.delete(callback);
    },
    create: (name, data) => collection(name).change(newID(), undefined, data ?? {}),
    update: (item, changes) => owner(item).change(item.id, item.version, changes),
    delete: (item) => owner(item).remove(item.id, item.version),
  });

  const applyTheme = ({ scheme, ...colors }) => {
    const { style } = document.documentElement;
    style.colorScheme = scheme;
    for (const [name, value] of Object.entries(colors)) style.setProperty(`--kodelet-${name}`, value);
  };

  const receive = ({ data: message }) => {
    if (message.event === "items") collection(message.collection).load(message.items);
    else if (message.event === "theme") applyTheme(message.theme);
    else {
      const answer = answers.get(message.call);
      if (!answer) return;
      answers.delete(message.call);
      if (message.error) {
        answer.reject(Object.assign(new Error(message.error), { name: message.name ?? "Error" }));
      } else {
        answer.resolve(message.result);
      }
      sendNext();
    }
  };

  const connect = (event) => {
    if (event.source !== parent || event.data?.kodelet !== "connect" || !event.ports[0]) return;
    removeEventListener("message", connect);
    port = event.ports[0];
    port.onmessage = receive;
    connected(event.data.item ?? null);
    applyTheme(event.data.theme);
    for (const waiting of notes.splice(0)) port.postMessage(waiting);
    sendNext();
  };
  addEventListener("message", connect);

  Object.defineProperty(window, "kodelet", {
    value: Object.freeze({
      items,
      /** Asks the user to confirm, then opens the address in a new tab. */
      openLink: (url) => call("openLink", { url: String(url) }),
      /** Resolves to the ID of the item that a link to this panel names, or null. */
      linkedItem: () => linkedItem,
    }),
  });
  parent.postMessage({ kodelet: "ready" }, "*");
})();
