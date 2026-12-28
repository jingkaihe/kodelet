// Orbit owns this schema and its database. Kodelet only forwards authenticated calls.
import {
  conflict,
  defineService,
  runService,
  sqlite,
  z,
  type ServiceContext,
} from 'kodelet/service';
import faces from './portraits.json';

const bot = z.strictObject({
  name: z
    .string()
    .trim()
    .min(1)
    .max(24)
    .regex(/^[^\r\n]+$/),
  role: z
    .string()
    .trim()
    .min(1)
    .max(36)
    .regex(/^[^\r\n]+$/),
  instructions: z.string().trim().min(1).max(2048),
  face: z.enum(Object.keys(faces)),
});
const presets = ['Nova', 'Pip', 'Miso'];
const bots = z
  .array(bot)
  .max(50)
  .refine((items) => {
    const names = new Set<string>();
    for (const { name } of items) {
      const key = name.toLowerCase();
      if (names.has(key) || presets.some((p) => p.toLowerCase() === key && p !== name))
        return false;
      names.add(key);
    }
    return true;
  });
const clips = z
  .array(z.strictObject({ id: z.string().max(128), text: z.string().min(1) }))
  .max(100);
const version = z.number().int().nonnegative();
const shelf = z.strictObject({ version, bots, clips });
const change = z.union([z.strictObject({ version, bots }), z.strictObject({ version, clips })]);

const db = await sqlite();
const service = defineService();
function read(ctx: ServiceContext) {
  return db.scope(ctx).user.get('shelf', shelf) ?? { version: 0, bots: [], clips: [] };
}

service.method('shelf.get', z.strictObject({}), (_, ctx) => read(ctx));
// The daemon serializes calls to our single process. No await between read and write.
service.method('shelf.update', change, (input, ctx) => {
  const current = read(ctx);
  if (input.version !== current.version) {
    throw conflict('Orbit changed in another window. Reload before saving.');
  }
  const next = { ...current, ...input, version: current.version + 1 };
  // Leave headroom for the RPC envelope in both directions.
  if (Buffer.byteLength(JSON.stringify(next)) > 512 * 1024) {
    throw conflict('Your library is full. Remove a saved reply or shorten the instructions.');
  }
  db.scope(ctx).user.set('shelf', next);
  return next;
});

try {
  await runService(service);
} finally {
  db.close();
}
