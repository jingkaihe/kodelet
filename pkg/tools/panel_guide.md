A panel is one HTML file that Kodelet shows beside a chat and on a page of its own. It reads and changes the project's items, so agents and users see each other's changes at once.

Data, through the global kodelet:

    kodelet.items.watch("tasks", (tasks) => draw(tasks));   // now, and after every change by anyone
    await kodelet.items.create("tasks", { title: "Add Apple Pay", status: "open" });
    await kodelet.items.update(task, { status: "done" });   // only what changes; null removes a field
    await kodelet.items.delete(task);
    await kodelet.openLink("https://example.com/docs");     // the user confirms
    const id = await kodelet.linkedItem();                  // the item that a link names, or null

- An item is { collection, id, version, data, updated_by, updated_at }. Its fields are in item.data. Pass items back as you received them.
- A change shows at once and is corrected if it is refused. If a call fails, the panel already shows the saved state, so tell the user only what they need to do.
- Create the collection first with project_data_apply. A panel cannot create collections or change what they mean.
- Panels in a project share its items. Show what exists instead of copying it into another collection.

If templates lists one that fits what the user asked for, publish it with panel_apply instead of writing a panel.

Fit the Web UI (also for templates):

    <main class="kodelet-panel">
      <header class="panel-toolbar">
        <h1>Upcoming releases</h1>
        <span class="panel-note">2 scheduled</span>
      </header>
      <form class="panel-toolbar">
        <input aria-label="Release" placeholder="Release name" required>
        <button class="panel-primary">Schedule</button>
      </form>
      <div class="panel-row">Web update <time class="panel-note">Friday</time></div>
    </main>

- Opt in with kodelet-panel for compact controls beside chat, a roomier reading layout on its own page, and keyboard focus in both. Inside it, panel-toolbar wraps controls, panel-primary marks the main button, panel-row aligns content with a fine divider, and panel-note is muted metadata. Override as needed; html[data-kodelet-standalone] selects the full page even on a phone.
- Design for the content, not the example. On the standalone page give the reader a clear heading, a focal point and breathing room between sections. Bring out useful information visually, e.g. a progress indicator, highlighted summary or selected item's name. Keep related values aligned. Use the theme accent to connect the main action and important state. Use sentence case.
- Beside chat the host already shows the title. Keep the useful hierarchy but avoid repeating it or adding a second frame. Use the whole width on phones: reduce outer padding before shrinking text or controls.
- In custom CSS inherit the font and use var(--kodelet-background), --kodelet-surface, --kodelet-text, --kodelet-muted, --kodelet-accent, --kodelet-line and --kodelet-font. They follow the user's theme. No host stylesheets are available.

Writing it:

- Redraw everything from the callback, and keep no other copy of the items.
- Put item text on the page with textContent, never innerHTML: anyone in the project can write it.
- Handle an empty collection, missing fields, long text, and a width from 320 to 2000 pixels.
- Label buttons and inputs, and keep them usable with a keyboard.
- Put everything in the one file. To load a library, list its host in sites, pin its exact version, and add an integrity hash and crossorigin="anonymous". The user must approve each site, so prefer plain HTML, CSS and JavaScript for simple panels.
- These do not work: eval, alert, confirm, prompt, new windows, full screen, localStorage, cookies, and loading other files from Kodelet. A form's submit event works after preventDefault.
- A panel cannot keep a secret. Fetch private data yourself and save it as items.

Steps: write the file, try it with panel_check (width: 360, dark: true, beside_chat: true for a sample chat alongside it, then wide in light mode). Look at the screenshots, fix what is wrong, then publish it with panel_apply. In code mode, check and publish in separate scripts, because you see the screenshot only when a script ends.
