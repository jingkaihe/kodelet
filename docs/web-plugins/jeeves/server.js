// Keeps each user's choices and project on the server, so that they apply on every device.
import { defineService, runService, sqlite, z } from 'kodelet/service';
import { maxName } from './core.js';

const look = z.strictObject({
  name: z.string().max(maxName).optional(),
  avatar: z.string().max(32).optional(),
});
const project = z.strictObject({
  id: z.string().max(100),
  name: z.string().max(maxName),
  replaces: z.string().max(100).optional(),
});
const db = await sqlite();
const service = defineService();
service.method('look.get', z.strictObject({}), (_, ctx) => db.scope(ctx).user.get('look') ?? {});
service.method('look.set', look, (input, ctx) => {
  db.scope(ctx).user.set('look', input);
  return input;
});
service.method('project.get', z.strictObject({}), (_, ctx) => {
  return db.scope(ctx).user.get('project') ?? {};
});
// Two tabs can each create a project. This keeps the first, and tells both which that was.
service.method('project.set', project, ({ id, name, replaces }, ctx) => {
  const { user } = db.scope(ctx);
  const kept = user.get('project');
  if (kept && kept.id !== id && kept.id !== replaces) return kept;
  user.set('project', { id, name });
  return { id, name };
});

try {
  await runService(service);
} finally {
  db.close();
}
