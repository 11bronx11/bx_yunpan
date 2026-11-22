import { compare, maximum } from './revisions';
// This database belongs only to the read cache. Upload recovery storage is
// deliberately independent. Every late write checks the durable account fence.
let opening;
const serial = new Map();
const enqueue = (user, work) => {
  const next = (serial.get(user) || Promise.resolve()).catch(() => {}).then(work);
  serial.set(user, next);
  return next;
};
const open = () => {
  if (!window.indexedDB) return Promise.resolve(null);
  if (!opening) opening = new Promise(resolve => {
    let request;
    try { request = indexedDB.open('bx-client-read-cache', 1); } catch { resolve(null); return; }
    request.onupgradeneeded = () => {
      const db = request.result;
      const records = db.createObjectStore('records', { keyPath: 'key' });
      records.createIndex('base', 'base');
      records.createIndex('user', 'userId');
      db.createObjectStore('fences', { keyPath: 'userId' });
      const mutations = db.createObjectStore('mutations', { keyPath: 'key' });
      mutations.createIndex('user', 'userId');
    };
    request.onsuccess = () => {
      const db = request.result;
      db.onversionchange = () => { db.close(); opening = null; };
      resolve(db);
    };
    request.onerror = () => { opening = null; resolve(null); };
    request.onblocked = () => { opening = null; resolve(null); };
  });
  return opening;
};
const token = () => window.crypto?.randomUUID?.() || `${Date.now()}:${Math.random()}`;
export const storage = {
  start(userId) {
    return enqueue(userId, async () => {
      try {
        const db = await open();
        if (!db) return null;
        return new Promise(resolve => {
          const tx = db.transaction('fences', 'readwrite');
          const store = tx.objectStore('fences');
          const request = store.get(userId);
          let fence;
          request.onsuccess = () => { fence = request.result?.fence || token(); store.put({ ...request.result, userId, fence }); };
          tx.oncomplete = () => resolve(fence);
          tx.onerror = tx.onabort = () => resolve(null);
        });
      } catch { return null; }
    });
  },
  async minimum(userId, epoch, scope, fence) {
    try {
      const db = await open(); if (!db || !epoch) return '';
      return await new Promise(resolve => {
        const tx = db.transaction('fences'); const request = tx.objectStore('fences').get(userId);
        request.onsuccess = () => resolve(request.result?.fence === fence ? request.result?.minima?.[`${epoch}|${scope}`] || '' : '');
        request.onerror = () => resolve('');
      });
    } catch { return ''; }
  },
  saveMinimum(userId, epoch, scope, revision, fence, valid) {
    if (!fence) return Promise.resolve(false);
    return enqueue(userId, async () => {
      try {
        const db = await open(); if (!db || !valid()) return false;
        return await new Promise(resolve => {
          const tx = db.transaction(['fences', 'records'], 'readwrite');
          const store = tx.objectStore('fences'); const request = store.get(userId);
          request.onsuccess = () => {
            const row = request.result; if (row?.fence !== fence || !valid()) return;
            const cached = tx.objectStore('records').index('user').getAll(userId);
            cached.onsuccess = () => {
              // No persisted body means a later read cannot send an old ETag.
              // Keep floors for every retained scope, independently of page LRU.
              const scopes = new Set(cached.result.map(r => `${r.epoch}|${r.base.split('|')[2]}`));
              const minima = { ...row.minima };
              Object.keys(minima).forEach(key => { if (!scopes.has(key)) delete minima[key]; });
              if (scopes.has(`${epoch}|${scope}`)) minima[`${epoch}|${scope}`] = maximum(minima[`${epoch}|${scope}`], revision);
              store.put({ ...row, minima });
            };
          };
          tx.oncomplete = () => resolve(true); tx.onerror = tx.onabort = () => resolve(false);
        });
      } catch { return false; }
    });
  },
  async read(base, epoch) {
    try {
      const db = await open(); if (!db) return null;
      return await new Promise(resolve => {
        const tx = db.transaction('records');
        const request = tx.objectStore('records').index('base').getAll(base, 8);
        request.onsuccess = () => resolve((request.result || []).filter(r => !epoch || r.epoch === epoch).sort((a, b) => b.touched - a.touched)[0] || null);
        request.onerror = () => resolve(null);
      });
    } catch { return null; }
  },
  remove(userId, base, fence, valid) {
    return enqueue(userId, async () => {
      try {
        const db = await open(); if (!db || !valid()) return;
        await new Promise(resolve => {
          const tx = db.transaction(['fences', 'records'], 'readwrite'); const request = tx.objectStore('fences').get(userId);
          request.onsuccess = () => {
            if (request.result?.fence !== fence || !valid()) return;
            const cursor = tx.objectStore('records').index('base').openCursor(base);
            cursor.onsuccess = () => { const value = cursor.result; if (value) { value.delete(); value.continue(); } };
          };
          tx.oncomplete = tx.onerror = tx.onabort = () => resolve();
        });
      } catch { /* Memory denial has already been applied. */ }
    });
  },
  removeScope(userId, scope, fence, valid) {
    return enqueue(userId, async () => {
      try {
        const db = await open(); if (!db || !valid()) return;
        await new Promise(resolve => {
          const tx = db.transaction(['fences', 'records'], 'readwrite'); const request = tx.objectStore('fences').get(userId);
          request.onsuccess = () => {
            if (request.result?.fence !== fence || !valid()) return;
            const cursor = tx.objectStore('records').index('user').openCursor(userId);
            cursor.onsuccess = () => { const value = cursor.result; if (value) { if (value.value.base.split('|')[2] === scope) value.delete(); value.continue(); } };
          };
          tx.oncomplete = tx.onerror = tx.onabort = () => resolve();
        });
      } catch { /* The active memory barrier already requires an unconditional read. */ }
    });
  },
  write(record, fence, valid) {
    if (!fence) return Promise.resolve(false);
    return enqueue(record.userId, async () => {
      try {
        const db = await open(); if (!db || !valid()) return false;
        return await new Promise(resolve => {
          const tx = db.transaction(['fences', 'records'], 'readwrite');
          const check = tx.objectStore('fences').get(record.userId);
          let accepted = false;
          check.onsuccess = () => {
            if (check.result?.fence !== fence || !valid()) return;
            const minimum = check.result.minima?.[`${record.epoch}|${record.base.split('|')[2]}`];
            if (minimum && compare(record.revision, minimum) < 0) return;
            const previous = tx.objectStore('records').get(record.key);
            previous.onsuccess = () => {
              // Another tab can commit while this tab is awaiting its HTTP
              // response. Compare in the same transaction as the durable fence.
              if (!valid() || (previous.result && compare(record.revision, previous.result.revision) < 0)) return;
              tx.objectStore('records').put(record); accepted = true;
              // Bound persistent JSON independently from memory. Each manifest
              // contains its pages atomically; thumbnail blobs have another cap.
              const all = tx.objectStore('records').index('user').getAll(record.userId);
              all.onsuccess = () => {
                const rows = all.result.sort((a, b) => b.touched - a.touched);
                let bytes = 0;
                rows.forEach((row, index) => { bytes += row.bytes || 0; if (index >= 200 || bytes > 20 * 1024 * 1024) tx.objectStore('records').delete(row.key); });
              };
            };
          };
          tx.oncomplete = () => resolve(accepted);
          tx.onerror = tx.onabort = () => resolve(false);
        });
      } catch { return false; }
    });
  },
  end(userId) {
    return enqueue(userId, async () => {
      try {
        const db = await open(); if (!db) return;
        await new Promise(resolve => {
          const tx = db.transaction(['fences', 'records', 'mutations'], 'readwrite');
          tx.objectStore('fences').put({ userId, fence: token() });
          for (const name of ['records', 'mutations']) {
            const request = tx.objectStore(name).index('user').openCursor(userId);
            request.onsuccess = () => { const cursor = request.result; if (cursor) { cursor.delete(); cursor.continue(); } };
          }
          tx.oncomplete = tx.onerror = tx.onabort = () => resolve();
        });
      } catch { /* Memory isolation has already completed synchronously. */ }
    });
  },
  pending(userId, value, remove = false, fence, valid = () => true) {
    const work = async () => {
      try {
        const db = await open(); if (!db || !valid()) return [];
        return await new Promise(resolve => {
          const tx = db.transaction(['mutations', 'fences'], value ? 'readwrite' : 'readonly');
          const store = tx.objectStore('mutations'); let rows = [];
          const load = () => { const request = store.index('user').getAll(userId); request.onsuccess = () => { rows = request.result || []; }; };
          if (value) {
            const check = tx.objectStore('fences').get(userId);
            check.onsuccess = () => {
              if (check.result?.fence !== fence || !valid()) return;
              if (remove) store.delete(value.key); else store.put({ ...value, userId });
              load();
            };
          } else load();
          tx.oncomplete = () => resolve(rows); tx.onerror = tx.onabort = () => resolve([]);
        });
      } catch { return []; }
    };
    return value ? enqueue(userId, work) : work();

  },
};
