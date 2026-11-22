import { api, clientError } from './api';
import { storage } from '../cache/database';
import { endCacheSession, startCacheSession } from '../cache/session';
import { confirmMutations, mutate, mutationMetrics } from './mutations';

jest.mock('./api', () => ({ api: jest.fn(), clientError: (code, message) => Object.assign(new Error(message), { code }) }));
jest.mock('../cache/database', () => ({ storage: { start: jest.fn(async () => null), end: jest.fn(async () => {}), pending: jest.fn(async () => []) } }));
jest.mock('../cache/repository', () => ({ broadcastMutation: jest.fn() }));
beforeEach(() => { storage.start.mockResolvedValue(null); storage.end.mockResolvedValue(undefined); storage.pending.mockResolvedValue([]); startCacheSession(`mutation-${Math.random()}`); api.mockReset(); global.TextEncoder = require('util').TextEncoder; });
afterEach(() => endCacheSession());
const success = { operation_id: 'operation', result: { id: 'created' }, epoch: 'epoch', affected_scopes: [] };

test('A02 an uncertain response is confirmed without executing a new write', async () => {
  api.mockRejectedValueOnce(new Error('network')).mockResolvedValueOnce(success);
  await expect(mutate('/folders', { method: 'POST', body: '{"name":"one"}' }, 'fixed')).resolves.toEqual({ id: 'created' });
  expect(api).toHaveBeenCalledTimes(2);
  expect(api.mock.calls[0][1].headers['Idempotency-Key']).toBe('fixed');
  expect(api.mock.calls[1][0]).toBe('/api/v1/operations/fixed');
  expect(mutationMetrics.unknown).toBe(0);
});

test('F06 unknown writes keep their original Key with unavailable IndexedDB', async () => {
  api.mockRejectedValue(new Error('offline'));
  const options = { method: 'POST', body: '{"name":"one"}' };
  await expect(mutate('/folders', options, 'original')).rejects.toMatchObject({ pending: true, message: '服务失败' });
  expect(mutationMetrics.unknown).toBe(1);
  api.mockResolvedValueOnce(success);
  await expect(mutate('/folders', options, 'new-key-must-not-run')).resolves.toEqual({ id: 'created' });
  expect(api.mock.calls[2][1].headers['Idempotency-Key']).toBe('original');
  expect(mutationMetrics.unknown).toBe(0);
});

test('A05 expired confirmation retains the barrier instead of preparing a new write', async () => {
  api.mockRejectedValue(new Error('offline'));
  await expect(mutate('/folders', { body: '{}' }, 'expired')).rejects.toHaveProperty('pending', true);
  api.mockRejectedValueOnce(Object.assign(clientError('expired', 'expired'), { status: 410 }));
  await expect(confirmMutations()).resolves.toEqual([expect.objectContaining({ key: 'expired', status: 'expired' })]);
  expect(mutationMetrics.unknown).toBe(1);
  expect(storage.pending).toHaveBeenCalled();
});

test('switching accounts while reading pending writes prevents the old mutation from being sent', async () => {
  let finish;
  storage.pending.mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
  api.mockResolvedValue(success);
  const pending = mutate('/folders', { method: 'POST', body: '{"name":"old-user"}' }, 'old-key').catch(error => error);
  while (!finish) await Promise.resolve();
  endCacheSession(); startCacheSession('new-mutation-account');
  finish([]);
  expect(await pending).toHaveProperty('name', 'AbortError');
  expect(api).not.toHaveBeenCalled();
  expect(mutationMetrics.unknown).toBe(0);
});

test('switching accounts during pending-write recovery sends no confirmation under the new account', async () => {
  let finish;
  storage.pending.mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
  api.mockResolvedValue(success);
  const pending = confirmMutations();
  while (!finish) await Promise.resolve();
  endCacheSession(); startCacheSession('new-confirmation-account');
  finish([{ key: 'old-key' }]);
  await pending;
  expect(api).not.toHaveBeenCalled();
});

test('switching accounts while saving a confirmed write rejects its late result', async () => {
  let finishSave;
  storage.pending.mockImplementation((userId, record, remove) => remove
    ? new Promise(resolve => { finishSave = resolve; })
    : Promise.resolve([]));
  api.mockResolvedValue(success);
  const pending = mutate('/folders', { method: 'POST', body: '{"name":"old-user"}' }, 'late-result').catch(error => error);
  while (!finishSave) await Promise.resolve();
  endCacheSession(); startCacheSession('new-account-after-write');
  finishSave([]);
  expect(await pending).toHaveProperty('name', 'AbortError');
});
