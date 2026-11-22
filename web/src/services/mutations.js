import { api, clientError } from './api';
import { cacheSession, onCacheReset } from '../cache/session';
import { storage } from '../cache/database';
import { broadcastMutation } from '../cache/repository';

export const mutationKey = () => window.crypto?.randomUUID?.() || `mutation-${Date.now()}-${Math.random().toString(16).slice(2)}`;
const pendingMemory = new Map();
const fingerprints = new Map();
export const mutationMetrics = { get unknown() { return pendingMemory.size; } };
onCacheReset(reason => { if (reason === 'session') { pendingMemory.clear(); fingerprints.clear(); } });
const pendingRecords = async (userId, valid) => {
  const saved = await storage.pending(userId);
  return valid() ? [...new Map([...saved, ...pendingMemory.values()].map(record => [record.key, record])).values()] : [];
};
const savePending = async (userId, record, remove, fence, valid) => {
  if (!valid()) return;
  if (remove) { pendingMemory.delete(record.key); fingerprints.delete(record.key); } else pendingMemory.set(record.key, record);
  await storage.pending(userId, record, remove, fence, valid);
};
const finish = (response, userId) => {
  if (!response?.operation_id) return response;
  broadcastMutation({ userId, epoch: response.epoch, operationId: response.operation_id, affectedScopes: response.affected_scopes });
  return response.result;
};
export const confirmMutations = async () => {
  const { userId, generation } = cacheSession;
  if (!userId) return [];
  const valid = () => userId === cacheSession.userId && generation === cacheSession.generation;
  const fence = cacheSession.fence || await storage.start(userId);
  const pending = await pendingRecords(userId, valid);
  if (!valid()) return [];
  return Promise.all(pending.map(async record => {
    try {
      const result = await api(`/api/v1/operations/${encodeURIComponent(record.key)}`, { cache: 'no-store' });
      if (generation !== cacheSession.generation) return record;
      finish(result, userId); await savePending(userId, record, true, fence, valid);
      return { ...record, status: 'committed', operationId: result.operation_id };
    } catch (error) { return { ...record, status: error.status === 410 ? 'expired' : 'confirming' }; }
  }));
};
export const mutate = async (path, options = {}, key = mutationKey()) => {
  const { userId, generation } = cacheSession;
  // Compatibility for isolated services/tests without an authenticated cache
  // session. Authenticated product flows always use the receipt protocol.
  if (!userId) return api(path, options);
  const valid = () => userId === cacheSession.userId && generation === cacheSession.generation;
  const fence = cacheSession.fence || await storage.start(userId);
  if (!valid()) throw new DOMException('Session ended', 'AbortError');
  cacheSession.fence = fence;
  const fingerprint = `${options.method || 'POST'} ${path} ${options.headers?.['If-Match'] || ''} ${options.body || ''}`;
  const encoded = new TextEncoder().encode(fingerprint);
  const digest = window.crypto?.subtle ? Array.from(new Uint8Array(await window.crypto.subtle.digest('SHA-256', encoded))).map(value => value.toString(16).padStart(2, '0')).join('') : null;
  const pending = await pendingRecords(userId, valid);
  if (!valid()) throw new DOMException('Session ended', 'AbortError');
  const prior = pending.find(record => digest ? record.fingerprint === digest : fingerprints.get(record.key) === fingerprint);
  if (prior) key = prior.key;
  const record = { key, fingerprint: digest, action: `${options.method || 'POST'} ${path}`, createdAt: prior?.createdAt || Date.now(), status: 'submitting' };
  fingerprints.set(key, fingerprint);
  await savePending(userId, record, false, fence, valid);
  const request = { ...options, cache: 'no-store', headers: { ...options.headers, 'X-Client-Cache-Protocol': '1', 'Idempotency-Key': key } };
  const send = (target, config) => {
    if (!valid()) throw new DOMException('Session ended', 'AbortError');
    return api(target, config);
  };
  try {
    let result;
    try { result = await send(path, request); }
    catch (error) {
      if (error.status && error.status < 500 && error.status !== 408) throw error;
      if (!valid()) throw new DOMException('Session ended', 'AbortError');
      record.status = 'confirming'; await savePending(userId, record, false, fence, valid);
      try { result = await send(`/api/v1/operations/${encodeURIComponent(key)}`, { cache: 'no-store' }); }
      catch (confirmation) {
        if (confirmation.status !== 404) throw confirmation;
        // Not observed is not rejection: one bounded retry uses the SAME Key.
        result = await send(path, request);
      }
    }
    if (!valid()) throw new DOMException('Session ended', 'AbortError');
    const value = finish(result, userId);
    await savePending(userId, record, true, fence, valid);
    if (!valid()) throw new DOMException('Session ended', 'AbortError');
    return value;
  } catch (error) {
    if (valid() && error.status && error.status < 500 && error.status !== 408 && error.status !== 410) {
      await savePending(userId, record, true, fence, valid);
      throw error;
    }
    if (valid()) { record.status = 'confirming'; await savePending(userId, record, false, fence, valid); }
    if (error.name === 'AbortError') throw error;
    const pending = clientError('client.mutation_pending', '服务失败');
    pending.idempotencyKey = key; pending.pending = true; throw pending;
  }
};
