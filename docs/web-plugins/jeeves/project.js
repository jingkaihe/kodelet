/** Keeps the user's chats with Jeeves in one project. The service remembers its ID and name. */
export function keepProject(api, service) {
  /** Finds the project, and gives it Jeeves's new name unless the user has renamed it. */
  async function find(name) {
    const { id, name: given } = await service.call('project.get');
    if (!id) return {};
    try {
      const project = await api.getProject(id);
      if (name !== given && project.name === given) {
        await api.updateProject(id, { name });
        await service.call('project.set', { id, name });
      }
      return { id };
    } catch (error) {
      if (error.status !== 404) throw error;
      return { deleted: id };
    }
  }

  async function findOrCreate(name) {
    const { id, deleted } = await find(name);
    if (id) return id;
    const created = await api.createProject({ name });
    const kept = await service.call('project.set', { id: created.id, name, replaces: deleted });
    if (kept.id !== created.id) await api.deleteProject(created.id); // Another tab was first.
    return kept.id;
  }

  return { find, findOrCreate };
}
