// Keeps each user's choices on the server, so that they apply on every device.
import { defineService, runService, sqlite, z } from 'kodelet/service';
import { maxName } from './core.js';

const look = z.strictObject({
  name: z.string().max(maxName).optional(),
  avatar: z.string().max(32).optional(),
});
const db = await sqlite();
const service = defineService();
service.method('look.get', z.strictObject({}), (_, ctx) => db.scope(ctx).user.get('look') ?? {});
service.method('look.set', look, (input, ctx) => {
  db.scope(ctx).user.set('look', input);
  return input;
});

try {
  await runService(service);
} finally {
  db.close();
}
