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
      <div class="panel-summary"><strong>2</strong> scheduled
        <span class="panel-note">· next on Friday</span>
      </div>
      <form class="panel-toolbar">
        <input aria-label="Release" placeholder="Release name" required>
        <button class="panel-primary">Schedule</button>
      </form>
      <div class="panel-row">Web update <time class="panel-note">Friday</time></div>
    </main>

- Opt in with kodelet-panel for compact controls beside chat, a roomier reading layout on its own page, and keyboard focus in both. Inside it, panel-toolbar wraps controls, panel-primary marks the main button, panel-row aligns content with a fine divider, and panel-note is muted metadata. Override as needed; html[data-kodelet-standalone] selects the full page even on a phone.
- Skip headings by default. Kodelet shows the panel title both beside chat and on its own page. Don't repeat it. Use a short section heading only when it helps distinguish groups of content.
- Lead with the next action, the key value or the selected item. When a live summary helps, use panel-summary with just the value in strong. Put an optional labelled progress element inside it. This gives you quiet metadata beside chat and a prominent value on a standalone page without extra CSS. Never invent a metric or repeat a heading to fill space.
- Beside chat, match the host: small regular text, neutral surfaces, fine separators and compact controls. Keep repeated actions quiet; reserve panel-primary for one main action. Avoid nested cards and decorative badges. Put larger type or extra spacing only under html[data-kodelet-standalone].
- Keep labels in sentence case. Align related values, let the main text take the available space, and use the accent sparingly. On a wide page, use extra width for meaningful comparisons, not stretched rows of short text. On phones, reduce padding before shrinking text or controls.
- For the interface, inherit the font and use var(--kodelet-background), --kodelet-surface, --kodelet-text, --kodelet-muted, --kodelet-accent, --kodelet-line and --kodelet-font. They follow the user's theme. No host stylesheets are available.
- Content can have its own palette. Preserve meaningful colours when restyling, including familiar cues for success, warnings and errors. Distinct hues help readers tell categories apart; a light-to-dark scale can show magnitude. Pair colour with text, shape or symbols so the meaning survives without it.
- Preserve the distinction, not necessarily the area of colour. In lists and grids, prefer a small coloured mark beside a muted label on a neutral surface. Keep values aligned. Larger fills make sense when the region itself carries information, as on a map or diagram.
- If hue has no special meaning, such as for a single series of bars, prefer the theme accent. Check that marks stand out against their tracks or backgrounds in both themes (aim for 3:1 contrast).

Writing it:

- Redraw everything from the callback, and keep no other copy of the items.
- Put item text on the page with textContent, never innerHTML: anyone in the project can write it.
- Handle an empty collection, missing fields, long text, and a width from 320 to 2000 pixels.
- Label buttons and inputs, and keep them usable with a keyboard.
- Put everything in the one file. To load a library, list its host in sites, pin its exact version, and add an integrity hash and crossorigin="anonymous". The user must approve each site, so prefer plain HTML, CSS and JavaScript for simple panels.
- These do not work: eval, alert, confirm, prompt, new windows, full screen, localStorage, cookies, and loading other files from Kodelet. A form's submit event works after preventDefault.
- A panel cannot keep a secret. Fetch private data yourself and save it as items.

Steps: write the file, try it with panel_check (width: 360, dark: true, beside_chat: true for a sample chat alongside it, then wide in light mode). Use item for a deep link, and script to try an interaction. Look at the screenshots, fix what is wrong, then publish it with panel_apply. In code mode, check and publish in separate scripts, because you see the screenshot only when a script ends. For a reusable extension, run kodelet panel source for the example and kodelet panel check --extension on the trusted deliverable, not the user's project.
