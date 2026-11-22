import { indexedDB, IDBKeyRange } from 'fake-indexeddb';
import { storage } from './database';

global.indexedDB = indexedDB;
global.IDBKeyRange = IDBKeyRange;
global.structuredClone = value => JSON.parse(JSON.stringify(value));

let userId;
let fence;
let sequence = 0;
const valid = () => true;
const manifest = (rev, { scope = 'directory:folder', epoch = 'core-epoch', pages = { '': { body: { items: [{ id: `revision-${rev}` }] }, etag: `W/"${rev}"` } } } = {}) => {
  const base = `1|${userId}|${scope}|name_asc:50`;
  return { userId, base, key: `${base}|${epoch}`, epoch, revision: rev, pages, touched: Date.now(), bytes: 100, complete: false };
};

beforeEach(async () => { userId = `storage-race-${sequence += 1}`; fence = await storage.start(userId); });
afterEach(async () => { await storage.end(userId); });

test('a delayed tab cannot overwrite a newer persisted directory manifest', async () => {
  const newer = manifest('9007199254740993');
  const older = manifest('9007199254740992');
  expect(await storage.write(newer, fence, valid)).toBe(true);
  expect(await storage.write(older, fence, valid)).toBe(false);
  expect((await storage.read(newer.base, newer.epoch)).revision).toBe(newer.revision);
});

test('a delayed tab cannot persist a body below the durable mutation floor', async () => {
  const cached = manifest('2');
  await storage.write(cached, fence, valid);
  await storage.saveMinimum(userId, cached.epoch, 'directory:folder', '5', fence, valid);
  expect(await storage.write(manifest('3'), fence, valid)).toBe(false);
  expect((await storage.read(cached.base, cached.epoch)).revision).toBe('2');
  expect(await storage.minimum(userId, cached.epoch, 'directory:folder', fence)).toBe('5');
});

test('saving an AI mutation floor preserves core floors and the reverse', async () => {
  const core = manifest('2');
  const ai = manifest('3', { epoch: 'ai-epoch', scope: 'ai:file' });
  await storage.write(core, fence, valid);
  await storage.write(ai, fence, valid);
  await storage.saveMinimum(userId, core.epoch, 'directory:folder', '5', fence, valid);
  await storage.saveMinimum(userId, ai.epoch, 'ai:file', '7', fence, valid);
  expect(await storage.minimum(userId, core.epoch, 'directory:folder', fence)).toBe('5');
  await storage.saveMinimum(userId, core.epoch, 'directory:folder', '6', fence, valid);
  expect(await storage.minimum(userId, ai.epoch, 'ai:file', fence)).toBe('7');
});

test('a write notice preceding the first persisted body fences a delayed tab', async () => {
  await storage.saveMinimum(userId, 'core-epoch', 'directory:folder', '5', fence, valid);
  expect(await storage.write(manifest('3'), fence, valid)).toBe(false);
  expect(await storage.minimum(userId, 'core-epoch', 'directory:folder', fence)).toBe('5');
  expect(await storage.write(manifest('5'), fence, valid)).toBe(true);
});

test('body eviction and an unrelated notice cannot discard a pending scope floor', async () => {
  const current = manifest('2'); await storage.write(current, fence, valid);
  await storage.saveMinimum(userId, 'core-epoch', 'directory:folder', '5', fence, valid);
  await storage.remove(userId, current.base, fence, valid);
  await storage.saveMinimum(userId, 'core-epoch', 'directory:another', '7', fence, valid);
  expect(await storage.write(manifest('3'), fence, valid)).toBe(false);
});
