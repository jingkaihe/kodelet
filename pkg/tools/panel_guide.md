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

If ready_made lists a panel that fits what the user asked for, publish it with panel_apply instead of writing one.

Writing it:

- Redraw everything from the callback, and keep no other copy of the items.
- Put item text on the page with textContent, never innerHTML: anyone in the project can write it.
- Handle an empty collection, missing fields, long text, and a width from 320 to 2000 pixels.
- Use the theme, which follows the user's: var(--kodelet-background), --kodelet-surface, --kodelet-text, --kodelet-muted, --kodelet-accent, --kodelet-line and --kodelet-font. The page already uses the background, text and font.
- Label buttons and inputs, and keep them usable with a keyboard. Use sentence case.
- Put everything in the one file. To load a library, list its host in sites, pin its exact version, and add an integrity hash and crossorigin="anonymous". The user must approve each site, so prefer plain HTML, CSS and JavaScript for simple panels.
- These do not work: eval, alert, confirm, prompt, new windows, full screen, localStorage, cookies, and loading other files from Kodelet. A form's submit event works after preventDefault.
- A panel cannot keep a secret. Fetch private data yourself and save it as items.

Steps: write the file, try it with panel_check, look at the screenshot in both narrow and wide layouts, fix what is wrong, then publish it with panel_apply. In code mode, check and publish in separate scripts, because you see the screenshot only when a script ends.
