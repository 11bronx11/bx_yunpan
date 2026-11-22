import { conditionalApi } from '../services/api';
import { storage } from './database';
import { acceptEpoch, cacheSession, endCacheSession, onCacheReset } from './session';
import { compare, maximum, revision, scopeKey } from './revisions';
import { invalidateMedia } from './media';

const entries = new Map();
const barriers = new Map();
const listeners = new Map();
const inflight = new Map();
const seenOperations = new Set();
const abortError = () => new DOMException('Cache request superseded', 'AbortError');
export const cacheMetrics = { memory: 0, indexedDB: 0, responses200: 0, responses304: 0, late: 0, storageFallback: 0, evictions: 0 };
const notify = scope => listeners.get(scope)?.forEach(fn => fn());
const barrier = scope => {
  if (!barriers.has(scope)) barriers.set(scope, { minimum: '', generation: 0, force: false });
  return barriers.get(scope);
};
onCacheReset((reason, keep, domain) => {
  if (reason === 'epoch' && domain === 'ai') {
    inflight.forEach((request, key) => { if (request.domain === 'ai' && request.controller !== keep) { request.controller.abort(); inflight.delete(key); } });
    entries.forEach((entry, key) => { if (entry.domain === 'ai') entries.delete(key); });
    barriers.forEach((_, key) => { if (key.startsWith('ai:')) barriers.delete(key); });
    return;
  }
  inflight.forEach(request => { if (request.controller !== keep) request.controller.abort(); }); inflight.clear();
  entries.clear(); barriers.clear(); seenOperations.clear();
  if (reason === 'epoch') listeners.forEach(set => set.forEach(fn => fn()));
  else listeners.clear();
});
export const subscribeScope = (type, resource, fn) => {
  const scope = scopeKey(type, resource);
  if (!listeners.has(scope)) listeners.set(scope, new Set());
  listeners.get(scope).add(fn);
  return () => { const set = listeners.get(scope); set?.delete(fn); if (!set?.size) listeners.delete(scope); };
};
const markInvalid = (type, resource, minimum = '') => {
  const scope = scopeKey(type, resource); const b = barrier(scope);
  if (minimum && !revision(minimum)) return;
  b.minimum = maximum(b.minimum, minimum); b.generation += 1; if (!minimum) b.force = true;
  const { userId, fence, epoch, generation } = cacheSession;
  if (!minimum && userId) void storage.removeScope(userId, scope, fence, () => cacheSession.userId === userId && cacheSession.generation === generation);
  if (minimum && userId && epoch) void storage.saveMinimum(userId, epoch, scope, b.minimum, fence, () => cacheSession.userId === userId && cacheSession.generation === generation);
  inflight.forEach(request => { if (request.scope === scope) request.controller.abort(); });
  return scope;
};
export const invalidate = (type, resource, minimum = '') => { const scope = markInvalid(type, resource, minimum); if (scope) notify(scope); };
export const applyMutation = message => {
  if (!cacheSession.userId || message.userId !== cacheSession.userId) return;
  if (cacheSession.epoch && message.epoch !== cacheSession.epoch) return;
  acceptEpoch(message.epoch);
  if (message.operationId && seenOperations.has(message.operationId)) return;
  if (message.operationId) { seenOperations.add(message.operationId); if (seenOperations.size > 1000) seenOperations.delete(seenOperations.values().next().value); }
  invalidateMedia(message.affectedScopes);
  // A subscriber may immediately load both children and breadcrumb. Establish
  // every barrier first so a later scope in this bundle cannot abort that load.
  const affected = new Set((message.affectedScopes || []).map(s => markInvalid(s.type, s.resource_id, s.revision)).filter(Boolean));
  affected.forEach(notify);
};
let channel;
if (typeof BroadcastChannel !== 'undefined') {
  channel = new BroadcastChannel('bx-read-cache-v1');
  channel.onmessage = ({ data }) => { if (data?.kind === 'logout' && data.userId === cacheSession.userId) endFromPeer(); else applyMutation(data || {}); };
}
const endFromPeer = () => endCacheSession();
export const broadcastMutation = message => { applyMutation(message); channel?.postMessage(message); };
export const broadcastLogout = userId => channel?.postMessage({ kind: 'logout', userId });
const trim = () => {
  let bytes = 0; let pages = 0;
  [...entries.values()].sort((a, b) => b.touched - a.touched).forEach(entry => {
    bytes += entry.bytes || 0; pages += Object.keys(entry.pages).length;
    if (bytes > 5 * 1024 * 1024 || pages > 80) { entries.delete(entry.base); cacheMetrics.evictions += 1; }
  });
};
const join = (shared, signal, onStored) => new Promise((resolve, reject) => {
  const subscriber = { onStored }; shared.subscribers.add(subscriber);
  if (shared.stored && !signal?.aborted) onStored?.(shared.stored);
  const remove = () => { shared.subscribers.delete(subscriber); signal?.removeEventListener('abort', cancel); };
  const cancel = () => { remove(); reject(abortError()); if (!shared.subscribers.size) shared.controller.abort(); };
  if (signal?.aborted) { cancel(); return; }
  signal?.addEventListener('abort', cancel, { once: true });
  shared.promise.then(value => { remove(); if (signal?.aborted) reject(abortError()); else resolve(value); }, error => { remove(); reject(error); });
});

export const readResource = ({ type, resource, query = '', page = '', path, signal, onStored }) => {
  const domain = type === 'ai' ? 'ai' : 'core';
  const epochNow = () => cacheSession.epochs[domain];
  const scope = scopeKey(type, resource);
  const base = `1|${cacheSession.userId}|${scope}|${query}`;
  const requestKey = `${base}|${page}`;
  let shared = inflight.get(requestKey);
  if (shared?.controller.signal.aborted) shared = null;
  if (!shared) {
    shared = { controller: new AbortController(), subscribers: new Set(), scope, domain };
    const captured = { userId: cacheSession.userId, generation: cacheSession.generation, dirty: barrier(scope).generation };
    const valid = epoch => cacheSession.userId === captured.userId && cacheSession.generation === captured.generation
      && barrier(scope).generation === captured.dirty && (!epoch || epochNow() === epoch) && !shared.controller.signal.aborted;
    shared.promise = (async () => {
      let entry = entries.get(base);
      if (entry) cacheMetrics.memory += 1;
      if (!entry) { entry = await storage.read(base, epochNow()); if (entry) cacheMetrics.indexedDB += 1; }
      if (!valid()) throw abortError();
      if (entry && (!epochNow() || entry.epoch === epochNow())) { acceptEpoch(entry.epoch, undefined, domain); entries.set(base, entry); }
      else entry = null;
      const persistedMinimum = await storage.minimum(captured.userId, epochNow(), scope, cacheSession.fence);
      if (!valid()) throw abortError();
      const b = barrier(scope); b.minimum = maximum(b.minimum, persistedMinimum);
      entry = entries.get(base) || entry;
      const cached = entry?.pages[page];
      if (cached?.body) { shared.stored = cached.body; shared.subscribers.forEach(subscriber => subscriber.onStored?.(cached.body)); }
      const epoch = epochNow();
      const headers = { 'X-Client-Cache-Protocol': '1' };
      if (epoch) headers['X-Cache-Epoch'] = epoch;
      const minimum = barrier(scope).minimum;
      if (minimum) headers['X-Min-Scope-Revision'] = minimum;
      if (!barrier(scope).force && cached?.body && cached.etag && (!minimum || compare(entry.revision, minimum) >= 0)) headers['If-None-Match'] = cached.etag;
      let response = await conditionalApi(path, { headers, signal: shared.controller.signal });
      if (!valid(epoch)) { cacheMetrics.late += 1; throw abortError(); }
      if (response.status === 304 && (!cached?.body || !entries.get(base)?.pages[page]?.body)) {
        delete headers['If-None-Match'];
        response = await conditionalApi(path, { headers, signal: shared.controller.signal });
        if (response.status === 304) throw new Error('缓存内容缺失，请重新打开目录');
      }
      if (!valid(epoch)) { cacheMetrics.late += 1; throw abortError(); }
      const responseEpoch = response.headers.get('X-Cache-Epoch');
      const currentRevision = response.headers.get('X-Scope-Revision');
      if ((!responseEpoch || !revision(currentRevision)) && type === 'ai' && response.status === 200) return response.body;
      if (!responseEpoch || !revision(currentRevision)) throw new Error('服务端缓存协议尚未就绪');
      // A concurrent cold read may already have established this domain's
      // epoch. A request sent without an epoch cannot replace that decision.
      if (!epoch && epochNow() && epochNow() !== responseEpoch) throw abortError();
      if (responseEpoch === epoch && minimum && compare(currentRevision, minimum) < 0) throw abortError();
      const changedEpoch = epoch && responseEpoch !== epoch;
      if (changedEpoch) {
        // A changed epoch clears old numeric barriers. The triggering body is
        // accepted only after all other requests have been invalidated.
        acceptEpoch(responseEpoch, shared.controller, domain);
        captured.dirty = barrier(scope).generation;
        if (!valid(responseEpoch)) throw abortError();
        entry = null;
      } else acceptEpoch(responseEpoch, undefined, domain);
      const latest = entries.get(base);
      if (latest?.epoch === responseEpoch && compare(latest.revision, currentRevision) > 0) { cacheMetrics.late += 1; throw abortError(); }
      if (latest?.epoch === responseEpoch) entry = latest;
      const now = Date.now();
      const body = response.status === 304 ? cached.body : response.body;
      const temporal = body?.snapshot?.temporal_revision || '';
      const sameSnapshot = entry && entry.epoch === responseEpoch && entry.revision === currentRevision && (entry.temporal || '') === temporal;
      if (page && entry && !sameSnapshot) throw Object.assign(new Error('目录已变化'), { code: type === 'shares' ? 'share.cursor_stale' : 'drive.cursor_stale' });
      const next = sameSnapshot ? { ...entry, pages: { ...entry.pages } }
        : { base, domain, key: `${base}|${responseEpoch}`, userId: captured.userId, epoch: responseEpoch, revision: currentRevision, temporal, pages: {}, complete: false };
      next.pages[page] = { body, etag: response.headers.get('ETag'), lastValidatedAt: now, validUntil: response.headers.get('X-Cache-Valid-Until') };
      let anchor = ''; const visited = new Set(); next.complete = false;
      while (next.pages[anchor] && !visited.has(anchor)) {
        visited.add(anchor); const p = next.pages[anchor].body?.page;
        if (!p?.has_more) { next.complete = true; break; }
        anchor = p.next_cursor;
      }
      next.touched = now; next.bytes = JSON.stringify(next).length * 2;
      if (!valid(responseEpoch)) throw abortError();
      entries.set(base, next); barrier(scope).force = false; trim();
      cacheMetrics[response.status === 304 ? 'responses304' : 'responses200'] += 1;
      const saved = await storage.write(next, cacheSession.fence, () => valid(responseEpoch) && entries.get(base)?.revision === currentRevision && entries.get(base)?.epoch === responseEpoch);
      if (!saved) cacheMetrics.storageFallback += 1;
      if (!valid(responseEpoch)) throw abortError();
      return body;
    })().catch(error => {
      if (!valid()) throw abortError();
      if ((error.status === 403 || error.status === 404) && cacheSession.generation === captured.generation) { entries.delete(base); void storage.remove(captured.userId, base, cacheSession.fence, () => cacheSession.generation === captured.generation); }
      throw error;
    }).finally(() => { if (inflight.get(requestKey) === shared) inflight.delete(requestKey); });
    inflight.set(requestKey, shared);
  }
  return join(shared, signal, onStored);
};

export const peekResource = (type, resource, query = '', page = '') => entries.get(`1|${cacheSession.userId}|${scopeKey(type, resource)}|${query}`)?.pages[page]?.body;
