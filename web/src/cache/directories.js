import { readWithRevalidation, subscribeScope } from './repository';
import { cacheSession } from './session';
import { rememberNodes } from './media';

export const directories = {
  root: ({ signal, onStored } = {}) => readWithRevalidation({ type: 'tree', resource: cacheSession.userId, query: 'root', path: '/api/v1/folders/root', signal, onStored }),
  breadcrumb: (id, { signal, onStored } = {}) => readWithRevalidation({ type: 'tree', resource: cacheSession.userId, query: `breadcrumb:${id}`, path: `/api/v1/folders/${id}/breadcrumb`, signal, onStored }),
  children: (id, { cursor = '', limit = 50, sort = 'name_asc', signal, onStored } = {}) => {
    const params = new URLSearchParams({ limit: String(limit), sort });
    if (cursor) params.set('cursor', cursor);
    return readWithRevalidation({ type: 'directory', resource: id, query: `${sort}:${limit}`, page: cursor, path: `/api/v1/folders/${id}/children?${params}`, signal, onStored }).then(body => { rememberNodes(body.items); return body; });
  },
  subscribe: (id, listener) => subscribeScope('directory', id, listener),
};
