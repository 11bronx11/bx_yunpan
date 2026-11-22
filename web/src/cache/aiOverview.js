import { readResource } from './repository';
export const aiOverview = (id, { signal } = {}) => readResource({ type: 'ai', resource: id, path: `/api/v1/files/${id}/ai`, signal });
