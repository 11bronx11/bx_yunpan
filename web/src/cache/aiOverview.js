import { readWithRevalidation } from './repository';
export const aiOverview = (id, { signal } = {}) => readWithRevalidation({ type: 'ai', resource: id, path: `/api/v1/files/${id}/ai`, signal });
