import { api, conditionalApi } from '../services/api';
import { cacheSession, onCacheReset } from './session';

const nodes = new Map();
const nodeEpochs = new Map();
const descriptions = new Map();
const capabilities = new Map();
const blobs = new Map();
const objectURLs = new Map();
const requests = new Map();
const waiting = new Map();
let timer;
export const mediaMetrics = { batches: 0, signatures: 0, blobHits: 0, downloads: 0, resigns: 0, failures: 0 };
const abort = () => new DOMException('Media request canceled', 'AbortError');
const identity = file => `${file?.id}:${file?.object_id}:${file?.content_generation}:${file?.name}:${file?.node_version || file?.version}`;
const name = user => `bx-thumbnails-v1-${user}`;
const blobKey = (user, id, version) => new URL(`/__bx_thumbnails/${encodeURIComponent(user)}/${encodeURIComponent(cacheSession.epoch || 'unconfirmed')}/${encodeURIComponent(id)}/${encodeURIComponent(version)}`, window.location.origin).href;
const cacheFor = user => window.caches?.open(name(user)).catch(() => null) || Promise.resolve(null);
export const rememberNodes = items => (items || []).forEach(file => { if (file.type === 'file') nodes.set(file.id, file); });
export const invalidateMedia = scopes => (scopes || []).forEach(scope => {
  if (scope.type !== 'file') return;
  nodeEpochs.set(scope.resource_id, (nodeEpochs.get(scope.resource_id) || 0) + 1);
  const pending = waiting.get(scope.resource_id);
  if (pending) { pending.controller.abort(); pending.reject(abort()); waiting.delete(scope.resource_id); }
  nodes.delete(scope.resource_id); descriptions.delete(scope.resource_id);
  capabilities.forEach((_, key) => { if (key.startsWith(`${scope.resource_id}:`)) capabilities.delete(key); });
});
const getBlob = async (user, id, version) => {
  const key = blobKey(user, id, version);
  if (blobs.has(key)) { const blob = blobs.get(key); blobs.delete(key); blobs.set(key, blob); return blob; }
  try { const cache = await cacheFor(user); const response = await cache?.match(key); return response ? await response.blob() : null; } catch { return null; }
};
const saveBlob = async (user, id, version, blob, valid) => {
  if (!valid() || blob.size > 2 * 1024 * 1024) return;
  const key = blobKey(user, id, version); blobs.set(key, blob);
  let total = 0;
  [...blobs.entries()].reverse().forEach(([k, b]) => { total += b.size; if (total > 16 * 1024 * 1024) blobs.delete(k); });
  try {
    const cache = await cacheFor(user); if (!cache || !valid()) return;
    await cache.put(key, new Response(blob, { headers: { 'X-BX-Bytes': String(blob.size), 'X-BX-Stored': String(Date.now()) } }));
    // CacheStorage has no atomic fence. If logout interleaves with put, delete
    // the exact old write afterwards; account-specific cache names isolate it.
    if (!valid()) { await cache.delete(key); return; }
    const responses = await cache.matchAll(); const keys = await cache.keys();
    let bytes = responses.reduce((sum, response) => sum + Number(response.headers.get('X-BX-Bytes') || 0), 0);
    for (let i = 0; i < keys.length && (keys.length - i > 500 || bytes > 64 * 1024 * 1024); i += 1) {
      bytes -= Number(responses[i]?.headers.get('X-BX-Bytes') || 0); await cache.delete(keys[i]);
    }
  } catch { /* CacheStorage quota/private-mode failure keeps memory working. */ }
};
const hold = (key, blob) => {
  let current = objectURLs.get(key);
  if (!current) { current = { url: URL.createObjectURL(blob), refs: 0 }; objectURLs.set(key, current); }
  current.refs += 1; let released = false;
  return { url: current.url, release: () => { if (released) return; released = true; current.refs -= 1; if (!current.refs && objectURLs.get(key) === current) { URL.revokeObjectURL(current.url); objectURLs.delete(key); } } };
};
const usable = value => value && performance.now() < value.deadline;
const rememberURL = (key, result, serverDate) => {
  const remaining = Date.parse(result.expires_at) - (Date.parse(serverDate || '') || Date.now());
  const margin = Math.min(Math.max(3000, remaining * 0.1), remaining / 2);
  const value = { ...result, deadline: performance.now() + Math.max(0, remaining - margin) };
  capabilities.set(key, value); return value;
};
export const capability = (id, purpose, { signal } = {}) => {
  if (signal?.aborted) return Promise.reject(abort());
  const file = nodes.get(id); const key = `${id}:${purpose}:${identity(file)}`;
  if (file && usable(capabilities.get(key))) return Promise.resolve(capabilities.get(key));
  let shared = requests.get(key);
  if (!shared || shared.controller.signal.aborted) {
    const generation = cacheSession.generation; const epoch = cacheSession.epoch; const dirty = nodeEpochs.get(id) || 0;
    shared = { controller: new AbortController(), waiters: new Set() };
    shared.promise = conditionalApi(`/api/v1/files/${id}/${purpose === 'download' ? 'download-url' : 'preview'}`, { signal: shared.controller.signal }).then(response => {
      if (shared.controller.signal.aborted || generation !== cacheSession.generation || epoch !== cacheSession.epoch || dirty !== (nodeEpochs.get(id) || 0) || identity(nodes.get(id)) !== identity(file)) throw abort();
      return rememberURL(key, response.body, response.headers.get('Date'));
    }).finally(() => { if (requests.get(key) === shared) requests.delete(key); });
    requests.set(key, shared);
  }
  return new Promise((resolve, reject) => {
    const waiter = {}; shared.waiters.add(waiter);
    const remove = () => { shared.waiters.delete(waiter); signal?.removeEventListener('abort', cancel); };
    const cancel = () => { remove(); reject(abort()); if (!shared.waiters.size) shared.controller.abort(); };
    signal?.addEventListener('abort', cancel, { once: true });
    shared.promise.then(value => { remove(); if (signal?.aborted) reject(abort()); else resolve(value); }, error => { remove(); reject(error); });
  });
};
const descriptorBatch = async items => {
  mediaMetrics.batches += 1;
  const response = await api('/api/v1/files/media-descriptors', { method: 'POST', cache: 'no-store', headers: { 'X-Client-Cache-Protocol': '1' }, body: JSON.stringify({ items }) });
  mediaMetrics.signatures += response.items.filter(item => item.url).length;
  return response;
};
const downloadBlob = async (value, signal) => {
  mediaMetrics.downloads += 1;
  const response = await fetch(value.url, { signal });
  if (!response.ok) {
    const text = response.status === 403 ? await response.text() : '';
    const error = new Error('缩略图暂不可用'); error.status = response.status;
    error.expired = response.status === 403 && (/<Code>(ExpiredToken|RequestExpired)<\/Code>/.test(text) || /<Message>Request has expired<\/Message>/.test(text));
    throw error;
  }
  return response.blob();
};
const flush = async () => {
  timer = null;
  const batch = [...waiting.entries()].filter(([, entry]) => entry.waiters.size && !entry.started).slice(0, 100);
  if (!batch.length) return;
  const user = cacheSession.userId; const generation = cacheSession.generation; const epoch = cacheSession.epoch;
  const valid = () => user === cacheSession.userId && generation === cacheSession.generation && epoch === cacheSession.epoch;
  batch.forEach(([, entry]) => { entry.started = true; });
  const hints = await Promise.all(batch.map(async ([id]) => {
    const known = descriptions.get(id); const blob = known ? await getBlob(user, id, known.identity) : null;
    return { entry_id: id, variant: 'thumbnail-v1', cached_identity: known?.identity || '', has_bytes: Boolean(blob), has_valid_url: usable(capabilities.get(`${id}:thumbnail:${known?.identity}`)), acquire_url_if_needed: Boolean(known) };
  }));
  try {
    const demand = hints.filter(hint => waiting.get(hint.entry_id)?.waiters.size);
    if (!demand.length || !valid()) throw abort();
    const response = await descriptorBatch(demand);
    if (!valid()) throw abort();
    const prepared = await Promise.all(batch.map(async ([id, entry]) => {
      const nodeValid = () => valid() && entry.dirty === (nodeEpochs.get(id) || 0) && entry.waiters.size;
      if (!nodeValid()) return { id, entry, nodeValid, error: abort() };
      const description = response.items.find(item => item.entry_id === id);
      if (!description || ['not_found', 'forbidden', 'unavailable'].includes(description.state)) return { id, entry, nodeValid, error: new Error('缩略图暂不可用') };
      descriptions.set(id, description);
      const blob = ['not_ready', 'unsupported'].includes(description.state) ? null : await getBlob(user, id, description.identity);
      const key = `${id}:thumbnail:${description.identity}`;
      const url = description.url ? rememberURL(key, description) : capabilities.get(key);
      return { id, entry, nodeValid, description, blob, key, url };
    }));
    // After an identity-only cold check, consult CacheStorage before asking for
    // any capability. All actual misses share one bounded follow-up batch.
    const needs = prepared.filter(item => !item.error && item.nodeValid() && !['not_ready', 'unsupported'].includes(item.description.state) && !item.blob && !usable(item.url));
    if (needs.length) {
      const missing = await descriptorBatch(needs.map(item => ({ entry_id: item.id, variant: 'thumbnail-v1', cached_identity: item.description.identity, has_bytes: false, has_valid_url: false, acquire_url_if_needed: true })));
      if (!valid()) throw abort();
      needs.forEach(item => {
        const updated = missing.items.find(value => value.entry_id === item.id);
        if (!updated?.url || updated.identity !== item.description.identity) item.error = new Error('缩略图版本已变化');
        else item.url = rememberURL(item.key, updated);
      });
    }
    await Promise.all(prepared.map(async item => {
      const { id, entry, nodeValid, description, key } = item;
      try {
        if (item.error) throw item.error;
        if (!nodeValid()) throw abort();
        if (['not_ready', 'unsupported'].includes(description.state)) { entry.resolve(null); return; }
        let { blob, url } = item;
        if (blob) mediaMetrics.blobHits += 1;
        if (!blob) {
          try { blob = await downloadBlob(url, entry.controller.signal); }
          catch (error) {
            if (!error.expired || !nodeValid()) throw error;
            mediaMetrics.resigns += 1;
            const refreshed = await descriptorBatch([{ entry_id: id, variant: 'thumbnail-v1', cached_identity: description.identity, has_bytes: false, has_valid_url: false, acquire_url_if_needed: true }]);
            const updated = refreshed.items[0]; if (!updated?.url || updated.identity !== description.identity) throw error;
            blob = await downloadBlob(rememberURL(key, updated), entry.controller.signal);
          }
          await saveBlob(user, id, description.identity, blob, nodeValid);
        }
        if (!nodeValid()) throw abort();
        entry.resolve({ key: blobKey(user, id, description.identity), blob });
      } catch (error) { if (error.name !== 'AbortError') mediaMetrics.failures += 1; entry.reject(error); }
      finally { if (waiting.get(id) === entry) waiting.delete(id); }
    }));
  } catch (error) { batch.forEach(([id, entry]) => { entry.reject(error); if (waiting.get(id) === entry) waiting.delete(id); }); }
  if ([...waiting.values()].some(entry => !entry.started)) timer = setTimeout(flush, 16);
};
export const thumbnail = (id, { signal } = {}) => {
  let entry = waiting.get(id);
  if (!entry || entry.controller.signal.aborted) {
    entry = { waiters: new Set(), controller: new AbortController(), dirty: nodeEpochs.get(id) || 0 };
    entry.promise = new Promise((resolve, reject) => { entry.resolve = resolve; entry.reject = reject; });
    waiting.set(id, entry);
  }
  if (!timer) timer = setTimeout(flush, 16);
  return new Promise((resolve, reject) => {
    const waiter = {}; entry.waiters.add(waiter);
    const remove = () => { entry.waiters.delete(waiter); signal?.removeEventListener('abort', cancel); };
    const cancel = () => { remove(); reject(abort()); if (!entry.waiters.size) { entry.controller.abort(); if (!entry.started) { waiting.delete(id); entry.resolve(null); } } };
    if (signal?.aborted) { cancel(); return; }
    signal?.addEventListener('abort', cancel, { once: true });
    entry.promise.then(value => { remove(); if (signal?.aborted) reject(abort()); else resolve(value ? hold(value.key, value.blob) : null); }, error => { remove(); reject(error); });
  });
};
onCacheReset((reason, keep, domain, userId) => {
  if (reason === 'epoch' && domain === 'ai') return;
  if (reason === 'epoch') {
    waiting.forEach(entry => { entry.controller.abort(); entry.reject(abort()); }); waiting.clear();
    requests.forEach(request => request.controller.abort()); requests.clear();
    descriptions.clear(); capabilities.clear(); nodes.clear();
    objectURLs.forEach(value => URL.revokeObjectURL(value.url)); objectURLs.clear(); return;
  }
  const users = new Set([...blobs.keys()].map(key => decodeURIComponent(new URL(key).pathname.split('/')[2])));
  if (userId) users.add(userId);
  waiting.forEach(entry => { entry.controller.abort(); entry.reject(abort()); }); waiting.clear();
  objectURLs.forEach(value => URL.revokeObjectURL(value.url)); objectURLs.clear();
  nodes.clear(); nodeEpochs.clear(); descriptions.clear(); capabilities.clear(); blobs.clear(); requests.forEach(request => request.controller.abort()); requests.clear();
  users.forEach(user => { void window.caches?.delete(name(user)); });
});
