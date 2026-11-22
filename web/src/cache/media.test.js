import { api, conditionalApi } from '../services/api';
import { endCacheSession, startCacheSession } from './session';
import { capability, invalidateMedia, rememberNodes, thumbnail } from './media';

jest.mock('../services/api', () => ({ api: jest.fn(), conditionalApi: jest.fn() }));
const pause = () => new Promise(resolve => setTimeout(resolve, 25));
const file = { id: 'image', type: 'file', object_id: 'object', content_generation: '1', name: 'one.png', node_version: '1' };
const descriptor = (identity = 'v1', url = '/thumbnail') => ({ entry_id: 'image', state: 'changed', identity, url, expires_at: new Date(Date.now() + 60000).toISOString() });
beforeEach(() => {
  startCacheSession(`media-${Math.random()}`); api.mockReset(); conditionalApi.mockReset();
  URL.createObjectURL = jest.fn(() => 'blob:thumbnail'); URL.revokeObjectURL = jest.fn();
  global.fetch = jest.fn().mockResolvedValue({ ok: true, blob: async () => new Blob(['bytes']) });
  rememberNodes([file]);
});
afterEach(() => endCacheSession());

test('M01 M03 M05 cached bytes survive URL expiry and new variants replace and release URLs', async () => {
  api.mockResolvedValueOnce({ items: [descriptor()] });
  const first = await thumbnail('image'); first.release();
  api.mockResolvedValueOnce({ items: [{ ...descriptor('v1'), url: undefined, state: 'unchanged' }] });
  const reused = await thumbnail('image'); reused.release();
  expect(JSON.parse(api.mock.calls[1][1].body).items[0].has_bytes).toBe(true);
  expect(fetch).toHaveBeenCalledTimes(1);
  api.mockResolvedValueOnce({ items: [descriptor('v2', '/new-variant')] });
  const changed = await thumbnail('image'); changed.release(); changed.release();
  expect(fetch).toHaveBeenCalledTimes(2);
  expect(fetch.mock.calls[1][0]).toBe('/new-variant');
  expect(URL.revokeObjectURL).toHaveBeenCalledTimes(3);
});

test.each([
  ['<Error><Code>AccessDenied</Code></Error>', 1, 1],
  ['<Error><Code>RequestExpired</Code></Error>', 2, 2],
])('M02 bounded retry respects actual storage expiry: %s', async (text, batches, downloads) => {
  api.mockResolvedValue({ items: [descriptor()] });
  fetch.mockResolvedValue({ ok: false, status: 403, text: async () => text });
  await expect(thumbnail('image')).rejects.toHaveProperty('status', 403);
  expect(api).toHaveBeenCalledTimes(batches); expect(fetch).toHaveBeenCalledTimes(downloads);
});

test('M07 leaving the viewport before batching sends no request', async () => {
  const controller = new AbortController(); const pending = thumbnail('image', { signal: controller.signal });
  controller.abort(); await expect(pending).rejects.toHaveProperty('name', 'AbortError');
  await pause(); expect(api).not.toHaveBeenCalled(); expect(fetch).not.toHaveBeenCalled();
});

test('M08 M09 signatures are requested on demand and a late renamed-file signature is rejected', async () => {
  conditionalApi.mockResolvedValueOnce({ body: { url: '/download-one', expires_at: new Date(Date.now() + 60000).toISOString() }, headers: { get: () => null } });
  await pause(); expect(conditionalApi).not.toHaveBeenCalled();
  await expect(capability('image', 'download')).resolves.toHaveProperty('url', '/download-one');
  await capability('image', 'download'); expect(conditionalApi).toHaveBeenCalledTimes(1);
  let finish;
  conditionalApi.mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
  const old = capability('image', 'preview');
  invalidateMedia([{ type: 'file', resource_id: 'image' }]); rememberNodes([{ ...file, name: 'two.png', node_version: '2' }]);
  finish({ body: { url: '/stale', expires_at: new Date(Date.now() + 60000).toISOString() }, headers: { get: () => null } });
  await expect(old).rejects.toHaveProperty('name', 'AbortError');
  conditionalApi.mockResolvedValueOnce({ body: { url: '/download-two', expires_at: new Date(Date.now() + 60000).toISOString() }, headers: { get: () => null } });
  await expect(capability('image', 'download')).resolves.toHaveProperty('url', '/download-two');
  expect(conditionalApi).toHaveBeenCalledTimes(3);
});

test('M05 a cold descriptor discovers persisted bytes before requesting a signature', async () => {
  const previous = window.caches;
  Object.defineProperty(window, 'caches', { configurable: true, value: { open: async () => ({ match: async () => ({ blob: async () => new Blob(['persisted']) }) }), delete: jest.fn() } });
  api.mockResolvedValueOnce({ items: [{ ...descriptor(), url: undefined }] });
  try {
    const image = await thumbnail('image'); image.release();
    expect(JSON.parse(api.mock.calls[0][1].body).items[0].acquire_url_if_needed).toBe(false);
    expect(api).toHaveBeenCalledTimes(1); expect(fetch).not.toHaveBeenCalled();
  } finally { Object.defineProperty(window, 'caches', { configurable: true, value: previous }); }
});

test('M06 cold byte misses share a bounded signature follow-up batch', async () => {
  api.mockImplementation((_, options) => {
    const { items } = JSON.parse(options.body);
    return Promise.resolve({ items: items.map(item => ({ ...descriptor(item.entry_id), entry_id: item.entry_id, url: item.acquire_url_if_needed ? `/${item.entry_id}` : undefined })) });
  });
  const images = await Promise.all([thumbnail('image'), thumbnail('second')]); images.forEach(image => image.release());
  expect(api).toHaveBeenCalledTimes(2);
  expect(JSON.parse(api.mock.calls[0][1].body).items).toHaveLength(2);
  expect(JSON.parse(api.mock.calls[1][1].body).items).toHaveLength(2);
  expect(fetch).toHaveBeenCalledTimes(2);
});

test('a thumbnail requested after a file mutation does not join the obsolete descriptor request', async () => {
  let finish;
  api.mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }))
    .mockResolvedValue({ items: [descriptor('current', '/current')] });
  const old = thumbnail('image').catch(error => error);
  while (!finish) await pause();
  invalidateMedia([{ type: 'file', resource_id: 'image' }]);
  const fresh = thumbnail('image').catch(error => error);
  finish({ items: [descriptor('obsolete', '/obsolete')] });
  expect(await old).toHaveProperty('name', 'AbortError');
  const held = await fresh;
  expect(held).toHaveProperty('url', 'blob:thumbnail'); held.release?.();
  expect(fetch).toHaveBeenCalledTimes(1);
  expect(fetch.mock.calls[0][0]).toBe('/current');
});
