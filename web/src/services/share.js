import { api } from './api';
import { shares } from '../cache/shares';
import { cacheSession } from '../cache/session';
import { mutate } from './mutations';

export const createImportIdempotencyKey = () => window.crypto?.randomUUID?.() || `${Date.now()}-${Math.random().toString(16).slice(2)}`;

export const listShares = ({ status = 'active', cursor = '', limit = 10, signal } = {}) => {
  if (cacheSession.userId) return shares.list({ status, cursor, limit, signal });
  const params = new URLSearchParams({ status, limit: String(limit) });
  if (cursor) params.set('cursor', cursor);
  return api(`/api/v1/shares?${params}`, { signal });
};
export const getShare = shareId => cacheSession.userId ? shares.get(shareId) : api(`/api/v1/shares/${shareId}`);
export const updateShare = (shareId, version, expiresAt) => mutate(`/api/v1/shares/${shareId}`, { method: 'PATCH', body: JSON.stringify({ version, expires_at: expiresAt }) });
export const createShare = (fileId, expiresAt = null) => mutate('/api/v1/shares', { method: 'POST', body: JSON.stringify({ file_id: fileId, expires_at: expiresAt }) });
export const revokeShare = (shareId, version) => mutate(`/api/v1/shares/${shareId}`, { method: 'DELETE', headers: { 'If-Match': String(version) } });
export const resolveShare = (shareKey, { signal } = {}) => api('/api/v1/public/shares/resolve', { method: 'POST', body: JSON.stringify({ share_key: shareKey }), signal }, false);
export const getSharedContent = token => api('/api/v1/public/shares/content', { headers: { 'X-Share-Token': token } }, false);
export const importShare = (shareId, folderId, token, idempotencyKey = createImportIdempotencyKey()) => mutate(`/api/v1/shares/${shareId}/import`, { method: 'POST', headers: { 'Idempotency-Key': idempotencyKey, 'X-Share-Token': token }, body: JSON.stringify({ target_folder_id: folderId }) }, idempotencyKey);
