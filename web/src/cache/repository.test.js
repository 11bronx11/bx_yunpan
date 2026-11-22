import { indexedDB, IDBKeyRange } from 'fake-indexeddb';
import { conditionalApi } from '../services/api';
import { storage } from './database';
import { cacheSession, endCacheSession, startCacheSession } from './session';
import { applyMutation, invalidate, readResource } from './repository';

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
