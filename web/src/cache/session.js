import { storage } from './database';

export const cacheSession = { userId: null, generation: 0, epoch: null, epochs: { core: null, ai: null }, fence: null, ready: Promise.resolve(null) };
const resets = new Set();
export const onCacheReset = fn => { resets.add(fn); return () => resets.delete(fn); };
export const endCacheSession = () => {
  const user = cacheSession.userId;
  cacheSession.generation += 1;
  cacheSession.userId = null; cacheSession.epoch = null; cacheSession.epochs = { core: null, ai: null }; cacheSession.fence = null; cacheSession.ready = Promise.resolve(null);
  resets.forEach(fn => fn('session', undefined, undefined, user));
  if (user) void storage.end(user);
};
export const startCacheSession = userId => {
  if (userId === cacheSession.userId) return;
  if (cacheSession.userId) endCacheSession();
  cacheSession.generation += 1; cacheSession.userId = userId; cacheSession.epoch = null; cacheSession.epochs = { core: null, ai: null }; cacheSession.fence = null;
  const generation = cacheSession.generation;
  cacheSession.ready = storage.start(userId).then(fence => {
    if (generation === cacheSession.generation && userId === cacheSession.userId) cacheSession.fence = fence;
    return fence;
  });
};
export const acceptEpoch = (epoch, keep, domain = 'core') => {
  if (!epoch || epoch === cacheSession.epochs[domain]) return;
  const changed = Boolean(cacheSession.epochs[domain]);
  cacheSession.epochs[domain] = epoch;
  if (domain === 'core') cacheSession.epoch = epoch;
  if (changed) resets.forEach(fn => fn('epoch', keep, domain));
};
