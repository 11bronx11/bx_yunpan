import { indexedDB, IDBKeyRange } from 'fake-indexeddb';
import { conditionalApi } from '../services/api';
import { storage } from './database';
import { acceptEpoch, cacheSession, endCacheSession, startCacheSession } from './session';
import { applyMutation, invalidate, peekResource, readResource, subscribeScope } from './repository';

jest.mock('../services/api', () => ({ conditionalApi: jest.fn(), api: jest.fn() }));
global.indexedDB = indexedDB;
global.IDBKeyRange = IDBKeyRange;
global.structuredClone = value => JSON.parse(JSON.stringify(value));
const pause = () => new Promise(resolve => setTimeout(resolve, 0));
const response = (rev = '1', status = 200, epoch = 'core-epoch', body = { items: [{ id: 'first' }], page: { has_more: false } }) => ({
  status, body, headers: { get: name => ({ 'X-Cache-Epoch': epoch, 'X-Scope-Revision': rev, ETag: `W/"${epoch}-${rev}"` }[name] || null) },
});
const request = signal => ({ type: 'directory', resource: 'folder', query: 'name_asc:50', path: '/children', signal });
let account = 0;
beforeEach(async () => {
  conditionalApi.mockReset(); startCacheSession(`cache-user-${account += 1}`);
  cacheSession.fence = await storage.start(cacheSession.userId);
});
afterEach(async () => { const user = cacheSession.userId; endCacheSession(); if (user) await storage.end(user); });
test('F01 one subscriber leaving does not cancel the shared request', async () => {
  let resolve; conditionalApi.mockImplementation(() => new Promise(done => { resolve = done; }));
  const first = new AbortController(); const second = new AbortController();
  const a = readResource(request(first.signal)); const b = readResource(request(second.signal));
  while (!resolve) await pause();
  first.abort(); await expect(a).rejects.toHaveProperty('name', 'AbortError');
  expect(conditionalApi).toHaveBeenCalledTimes(1);
  expect(conditionalApi.mock.calls[0][1].signal.aborted).toBe(false);
  resolve(response()); await expect(b).resolves.toHaveProperty('items.0.id', 'first');
});
test('F02 late 304 after a committed write is discarded and the lower bound is sent', async () => {
  conditionalApi.mockResolvedValueOnce(response()); await readResource(request());
  let resolve; conditionalApi.mockImplementationOnce(() => new Promise(done => { resolve = done; }));
  const old = readResource(request()); while (!resolve) await pause();
  invalidate('directory', 'folder', '9007199254740993'); resolve(response('1', 304));
  await expect(old).rejects.toHaveProperty('name', 'AbortError');
  conditionalApi.mockResolvedValueOnce(response('9007199254740993', 200, 'core-epoch', { items: [{ id: 'new' }], page: { has_more: false } }));
  await expect(readResource(request())).resolves.toHaveProperty('items.0.id', 'new');
  const headers = conditionalApi.mock.calls[2][1].headers;
  expect(headers['X-Min-Scope-Revision']).toBe('9007199254740993');
  expect(headers['If-None-Match']).toBeUndefined();
});
test('F05 queued persistent writes cannot cross a logout storage fence', async () => {
  const { userId, fence } = cacheSession;
  const ended = storage.end(userId);
  const record = { userId, key: 'late', base: 'late', epoch: 'core-epoch', pages: {}, touched: Date.now() };
  const write = storage.write(record, fence, () => true);
  await ended; await expect(write).resolves.toBe(false);
  await expect(storage.read('late')).resolves.toBeNull();
});
test('F03 a late old page cannot replace a newer first-page manifest', async () => {
  conditionalApi.mockResolvedValueOnce(response('1', 200, 'core-epoch', { items: [{ id: 'old' }], page: { has_more: true, next_cursor: 'next' } }));
  await readResource(request());
  let first; let next;
  conditionalApi.mockImplementationOnce(() => new Promise(resolve => { first = resolve; }));
  conditionalApi.mockImplementationOnce(() => new Promise(resolve => { next = resolve; }));
  const fresh = readResource(request()); const oldPage = readResource({ ...request(), page: 'next', path: '/children?cursor=next' });
  while (!first || !next) await pause();
  first(response('2', 200, 'core-epoch', { items: [{ id: 'new' }], page: { has_more: false } }));
  await fresh;
  next(response('1', 200, 'core-epoch', { items: [{ id: 'old-page' }], page: { has_more: false } }));
  await expect(oldPage).rejects.toHaveProperty('name', 'AbortError');
  const stored = await storage.read(`1|${cacheSession.userId}|directory:folder|name_asc:50`, 'core-epoch');
  expect(stored.revision).toBe('2'); expect(stored.pages.next).toBeUndefined();
});
test('F05 a prior account response never enters the next account', async () => {
  let resolve; conditionalApi.mockImplementationOnce(() => new Promise(done => { resolve = done; }));
  const old = readResource(request()); while (!resolve) await pause();
  endCacheSession(); startCacheSession('another-account'); resolve(response());
  await expect(old).rejects.toHaveProperty('name', 'AbortError');
  expect(cacheSession.userId).toBe('another-account');
});
test('I03 AI and core epochs are independent', async () => {
  conditionalApi.mockResolvedValueOnce(response()); await readResource(request());
  conditionalApi.mockResolvedValueOnce(response('4', 200, 'ai-epoch', { summary: 'ok' }));
  await expect(readResource({ type: 'ai', resource: 'file', path: '/ai' })).resolves.toHaveProperty('summary', 'ok');
  expect(cacheSession.epochs).toEqual({ core: 'core-epoch', ai: 'ai-epoch' });
  conditionalApi.mockResolvedValueOnce(response('1', 304));
  await expect(readResource(request())).resolves.toHaveProperty('items.0.id', 'first');
  expect(conditionalApi.mock.calls[2][1].headers['If-None-Match']).toBe('W/"core-epoch-1"');
});

test('F04 an evicted body receiving 304 recovers once with an unconditional read', async () => {
  conditionalApi.mockResolvedValueOnce(response()); await readResource(request());
  let finish;
  conditionalApi.mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
  const pending = readResource(request()); while (!finish) await pause();
  conditionalApi.mockResolvedValueOnce(response('1', 200, 'core-epoch', { value: 'x'.repeat(3 * 1024 * 1024) }));
  await readResource({ ...request(), resource: 'large', path: '/large' });
  conditionalApi.mockResolvedValueOnce(response('1', 200, 'core-epoch', { items: [{ id: 'recovered' }] }));
  finish(response('1', 304));
  await expect(pending).resolves.toHaveProperty('items.0.id', 'recovered');
  expect(conditionalApi).toHaveBeenCalledTimes(4);
  expect(conditionalApi.mock.calls[3][1].headers['If-None-Match']).toBeUndefined();
});

test('F06 unavailable IndexedDB and quota failures retain usable memory reads', async () => {
  const old = window.indexedDB;
  Object.defineProperty(window, 'indexedDB', { configurable: true, value: undefined });
  try {
    conditionalApi.mockResolvedValueOnce(response());
    await expect(readResource(request())).resolves.toHaveProperty('items.0.id', 'first');
    conditionalApi.mockResolvedValueOnce(response('1', 304));
    await expect(readResource(request())).resolves.toHaveProperty('items.0.id', 'first');
  } finally { Object.defineProperty(window, 'indexedDB', { configurable: true, value: old }); }
  const write = jest.spyOn(storage, 'write').mockResolvedValueOnce(false);
  try {
    conditionalApi.mockResolvedValueOnce(response('2'));
    await expect(readResource(request())).resolves.toHaveProperty('items.0.id', 'first');
    expect(write).toHaveBeenCalled();
  } finally { write.mockRestore(); }
});


test('F07 duplicate notifications preserve the floor without aborting a new read', async () => {
  conditionalApi.mockResolvedValueOnce(response()); await readResource(request());
  const notice = { userId: cacheSession.userId, epoch: 'core-epoch', operationId: 'once', affectedScopes: [{ type: 'directory', resource_id: 'folder', revision: '3' }] };
  applyMutation(notice);
  let finish; conditionalApi.mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
  const pending = readResource(request()); while (!finish) await pause();
  applyMutation(notice);
  expect(conditionalApi.mock.calls[1][1].signal.aborted).toBe(false);
  expect(conditionalApi.mock.calls[1][1].headers['X-Min-Scope-Revision']).toBe('3');
  finish(response('3')); await expect(pending).resolves.toHaveProperty('items.0.id', 'first');
});

test('D05 legacy upload completion without a revision forces an unconditional snapshot', async () => {
  conditionalApi.mockResolvedValueOnce(response()); await readResource(request());
  invalidate('directory', 'folder');
  conditionalApi.mockResolvedValueOnce(response('2'));
  await readResource(request());
  expect(conditionalApi.mock.calls[1][1].headers['If-None-Match']).toBeUndefined();
  conditionalApi.mockResolvedValueOnce(response('2', 304)); await readResource(request());
  expect(conditionalApi.mock.calls[2][1].headers['If-None-Match']).toBe('W/"core-epoch-2"');
});

test('concurrent cold reads cannot replace an epoch already established by another response', async () => {
  let first; let late;
  conditionalApi.mockImplementationOnce(() => new Promise(resolve => { first = resolve; }));
  conditionalApi.mockImplementationOnce(() => new Promise(resolve => { late = resolve; }));
  const current = readResource(request());
  const old = readResource({ ...request(), resource: 'other-folder', path: '/other' });
  const rejected = old.then(() => null, error => error);
  while (!first || !late) await pause();
  first(response('2', 200, 'current-epoch')); await current;
  late(response('99', 200, 'retired-epoch')); expect(await rejected).toHaveProperty('name', 'AbortError');
  expect(cacheSession.epoch).toBe('current-epoch');
  expect(peekResource('directory', 'folder', 'name_asc:50')).toHaveProperty('items.0.id', 'first');
});

test('a late denial from an invalidated read cannot evict a newer confirmed body', async () => {
  conditionalApi.mockResolvedValueOnce(response()); await readResource(request());
  let deny;
  conditionalApi.mockImplementationOnce(() => new Promise((_, reject) => { deny = reject; }));
  const old = readResource(request());
  const rejected = old.then(() => null, error => error);
  while (!deny) await pause();
  invalidate('directory', 'folder', '2');
  conditionalApi.mockResolvedValueOnce(response('2', 200, 'core-epoch', { items: [{ id: 'confirmed' }] }));
  await readResource(request());
  deny(Object.assign(new Error('old snapshot denied'), { status: 404 })); expect(await rejected).toHaveProperty('name', 'AbortError');
  expect(peekResource('directory', 'folder', 'name_asc:50')).toHaveProperty('items.0.id', 'confirmed');
  expect((await storage.read(`1|${cacheSession.userId}|directory:folder|name_asc:50`, 'core-epoch')).revision).toBe('2');
});

test('a changed temporal share snapshot starts a new persisted pagination manifest', async () => {
  const shares = { type: 'shares', resource: cacheSession.userId, query: 'active:10', path: '/shares' };
  conditionalApi.mockResolvedValueOnce(response('1', 200, 'core-epoch', { items: [{ id: 'first' }], page: { has_more: true, next_cursor: 'next' }, snapshot: { temporal_revision: 'before-expiry' } }));
  await readResource(shares);
  conditionalApi.mockResolvedValueOnce(response('1', 200, 'core-epoch', { items: [{ id: 'second' }], page: { has_more: false }, snapshot: { temporal_revision: 'before-expiry' } }));
  await readResource({ ...shares, page: 'next', path: '/shares?cursor=next' });
  conditionalApi.mockResolvedValueOnce(response('1', 200, 'core-epoch', { items: [], page: { has_more: false }, snapshot: { temporal_revision: 'after-expiry' } }));
  await readResource(shares);
  const stored = await storage.read(`1|${cacheSession.userId}|shares:${cacheSession.userId}|active:10`, 'core-epoch');
  expect(stored.pages.next).toBeUndefined();
  expect(stored.pages[''].body.items).toEqual([]);
});

test('one mutation establishes directory and tree barriers before a subscriber reloads both', async () => {
  conditionalApi.mockResolvedValue(response());
  await readResource(request());
  const tree = { type: 'tree', resource: cacheSession.userId, query: 'breadcrumb:folder', path: '/breadcrumb' };
  await readResource(tree);
  conditionalApi.mockResolvedValue(response('2'));
  let reloaded;
  const unsubscribe = subscribeScope('directory', 'folder', () => {
    reloaded = Promise.all([readResource(request()), readResource(tree)]).then(() => 'confirmed', error => error.name);
  });
  try {
    applyMutation({ userId: cacheSession.userId, epoch: 'core-epoch', operationId: 'batch-notice', affectedScopes: [
      { type: 'directory', resource_id: 'folder', revision: '2' },
      { type: 'tree', resource_id: cacheSession.userId, revision: '2' },
    ] });
    expect(await reloaded).toBe('confirmed');
  } finally { unsubscribe(); }
});

test('core epoch rotation preserves an independent AI request and cached representation', async () => {
  conditionalApi.mockResolvedValueOnce(response()); await readResource(request());
  const ai = { type: 'ai', resource: 'file', path: '/ai' };
  conditionalApi.mockResolvedValueOnce(response('4', 200, 'ai-epoch', { summary: 'retained' }));
  await readResource(ai);
  let finish;
  conditionalApi.mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
  const pending = readResource(ai).catch(error => error);
  while (!finish) await pause();
  acceptEpoch('new-core-epoch');
  expect(conditionalApi.mock.calls[2][1].signal.aborted).toBe(false);
  finish(response('4', 304, 'ai-epoch'));
  expect(await pending).toHaveProperty('summary', 'retained');
});

test('a write receipt from another epoch forces revalidation without importing its numeric floor', async () => {
  conditionalApi.mockResolvedValueOnce(response()); await readResource(request());
  const changed = jest.fn(); const unsubscribe = subscribeScope('directory', 'folder', changed);
  try {
    applyMutation({ userId: cacheSession.userId, epoch: 'rotated-epoch', operationId: 'rotated-write', affectedScopes: [{ type: 'directory', resource_id: 'folder', revision: '99' }] });
    expect(changed).toHaveBeenCalledTimes(1);
    conditionalApi.mockResolvedValueOnce(response('2', 200, 'rotated-epoch'));
    await readResource(request());
    expect(conditionalApi.mock.calls[1][1].headers['If-None-Match']).toBeUndefined();
    expect(conditionalApi.mock.calls[1][1].headers['X-Min-Scope-Revision']).toBeUndefined();
    expect(cacheSession.epoch).toBe('rotated-epoch');
  } finally { unsubscribe(); }
});

test.each(['known', 'unknown'])('stored bodies invalidated by a %s revision are not shown again', async kind => {
  conditionalApi.mockResolvedValueOnce(response()); await readResource(request());
  invalidate('directory', 'folder', kind === 'known' ? '2' : '');
  const onStored = jest.fn();
  conditionalApi.mockResolvedValueOnce(response('2', 200, 'core-epoch', { items: [{ id: 'new' }] }));
  await readResource({ ...request(), onStored });
  expect(onStored).not.toHaveBeenCalled();
});

test('AI invalidation persists its floor under the AI epoch', async () => {
  conditionalApi.mockResolvedValueOnce(response()); await readResource(request());
  conditionalApi.mockResolvedValueOnce(response('4', 200, 'ai-epoch', { summary: 'old' }));
  await readResource({ type: 'ai', resource: 'file', path: '/ai' });
  invalidate('ai', 'file', '5');
  // Queue a transaction behind saveMinimum rather than relying on a timer.
  await storage.start(cacheSession.userId);
  expect(await storage.minimum(cacheSession.userId, 'ai-epoch', 'ai:file', cacheSession.fence)).toBe('5');
});

test('cold reads wait for the account fence before reading durable mutation floors', async () => {
  const user = `cold-${cacheSession.userId}`;
  const fence = await storage.start(user);
  const base = `1|${user}|directory:folder|name_asc:50`;
  const record = { userId: user, domain: 'core', key: `${base}|core-epoch`, base, epoch: 'core-epoch', revision: '1', pages: { '': { body: { items: [{ id: 'old' }] }, etag: 'old-etag' } }, touched: Date.now(), bytes: 100 };
  await storage.write(record, fence, () => true);
  await storage.saveMinimum(user, 'core-epoch', 'directory:folder', '2', fence, () => true);
  let finish;
  const delayed = jest.spyOn(storage, 'start').mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
  startCacheSession(user);
  const stored = jest.fn();
  conditionalApi.mockResolvedValueOnce(response('2'));
  const pending = readResource({ ...request(), onStored: stored });
  try {
    await pause(); expect(conditionalApi).not.toHaveBeenCalled();
    finish(fence);
    await pending;
    expect(stored).not.toHaveBeenCalled();
    expect(conditionalApi.mock.calls[0][1].headers['X-Min-Scope-Revision']).toBe('2');
    expect(conditionalApi.mock.calls[0][1].headers['If-None-Match']).toBeUndefined();
  } finally { finish(fence); await pending.catch(() => {}); delayed.mockRestore(); }
});

test('a peer mutation arriving during session startup persists its floor after the fence is ready', async () => {
  const user = `startup-${cacheSession.userId}`; const fence = await storage.start(user);
  let finish;
  const delayed = jest.spyOn(storage, 'start').mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
  try {
    startCacheSession(user);
    applyMutation({ userId: user, epoch: 'core-epoch', operationId: 'early-peer-write', affectedScopes: [{ type: 'directory', resource_id: 'folder', revision: '5' }] });
    finish(fence); await cacheSession.ready; await storage.start(user);
    expect(await storage.minimum(user, 'core-epoch', 'directory:folder', fence)).toBe('5');
  } finally { finish(fence); delayed.mockRestore(); }
});

test('an already canceled read sends no request and creates no abandoned shared rejection', async () => {
  const controller = new AbortController(); controller.abort();
  await expect(readResource(request(controller.signal))).rejects.toHaveProperty('name', 'AbortError');
  await pause(); expect(conditionalApi).not.toHaveBeenCalled();
});
