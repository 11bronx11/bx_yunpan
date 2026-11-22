import { readResource } from './repository';
import { cacheSession } from './session';
export const shares = {
  list: ({ status = 'active', cursor = '', limit = 10, signal } = {}) => {
    const params = new URLSearchParams({ status, limit: String(limit) });
    if (cursor) params.set('cursor', cursor);
    return readResource({ type: 'shares', resource: cacheSession.userId, query: `${status}:${limit}`, page: cursor, path: `/api/v1/shares?${params}`, signal });
  },
  get: (id, { signal } = {}) => readResource({ type: 'shares', resource: cacheSession.userId, query: `detail:${id}`, path: `/api/v1/shares/${id}`, signal }),
};
