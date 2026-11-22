import { conditionalApi } from '../services/api';
import { directories } from './directories';
import { invalidate } from './repository';
import { cacheSession, endCacheSession, startCacheSession } from './session';

jest.mock('../services/api', () => ({ conditionalApi: jest.fn(), api: jest.fn() }));
const tick = () => new Promise(resolve => setTimeout(resolve, 0));
const response = rev => ({ status: 200, body: { items: [{ id: `revision-${rev}` }], page: {} }, headers: { get: key => ({ 'X-Cache-Epoch': 'epoch', 'X-Scope-Revision': rev, ETag: `W/"${rev}"` }[key]) } });
beforeEach(() => { conditionalApi.mockReset(); startCacheSession('directory-revalidation-account'); });
afterEach(() => endCacheSession());

test('a write during the initial directory read retries the superseded snapshot without a mounted subscriber', async () => {
  let finish;
  conditionalApi.mockImplementationOnce(() => new Promise(resolve => { finish = resolve; })).mockResolvedValueOnce(response('2'));
  const pending = directories.children('folder').catch(error => error);
  while (!finish) await tick();
  invalidate('directory', 'folder', '2'); finish(response('1'));
  expect(await pending).toHaveProperty('items.0.id', 'revision-2');
  expect(conditionalApi).toHaveBeenCalledTimes(2);
});

test('caller cancellation never starts a replacement directory read', async () => {
  let finish; const controller = new AbortController();
  conditionalApi.mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
  const pending = directories.children('folder', { signal: controller.signal }).catch(error => error);
  while (!finish) await tick();
  controller.abort(); finish(response('1'));
  expect(await pending).toHaveProperty('name', 'AbortError'); expect(conditionalApi).toHaveBeenCalledTimes(1);
});

test('a changed account never retries a directory read using the next account', async () => {
  let finish;
  conditionalApi.mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
  const pending = directories.children('folder').catch(error => error);
  while (!finish) await tick();
  const previous = cacheSession.generation; endCacheSession(); startCacheSession('next-account'); finish(response('1'));
  expect(await pending).toHaveProperty('name', 'AbortError'); expect(cacheSession.generation).toBeGreaterThan(previous);
  expect(conditionalApi).toHaveBeenCalledTimes(1);
});

test('continuous invalidation has a bounded retry budget and reports a recoverable error', async () => {
  conditionalApi.mockImplementation(async () => { invalidate('directory', 'folder', '2'); return response('1'); });
  await expect(directories.children('folder')).rejects.toHaveProperty('code', 'client.cache_changed');
  expect(conditionalApi).toHaveBeenCalledTimes(3);
});
