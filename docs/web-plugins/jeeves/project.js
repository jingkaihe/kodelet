/**
 * Keeps the user's chats with Jeeves in one project, named after him. The service remembers its ID,
 * so that every tab and device uses the same one. It also remembers the name the project was given,
 * so that one the user has renamed is left alone.
 */
export function keepProject(api, service) {
  /** Finds the project, and renames it if Jeeves has a new name. */
  async function find(name) {
    const { id, name: given } = await service.call('project.get');
    if (!id) return {};
    try {
      const project = await api.getProject(id);
      // If this fails, the next new chat tries again.
      if (name !== given) await rename(project, given, name).catch(() => {});
      return { id };
    } catch (error) {
      if (error.status !== 404) throw error;
      return { deleted: id };
    }
  }

  async function rename({ id, name: current }, given, name) {
    if (current === given) await api.updateProject(id, { name });
    else if (current !== name) return; // The user chose this one.
    await service.call('project.set', { id, name });
  }

  /** Returns the ID of the project for a new chat, and creates the project if there is none. */
  async function findOrCreate(name) {
    const { id, deleted } = await find(name);
    if (id) return id;
    const created = await api.createProject({ name });
    let kept;
    try {
      kept = await service.call('project.set', { id: created.id, name, replaces: deleted });
    } finally {
      // Another tab was first, or the service could not remember this one.
      if (kept?.id !== created.id) await api.deleteProject(created.id).catch(() => {});
    }
    return kept.id;
  }

  return { find, findOrCreate };
}
