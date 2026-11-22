// Frontend-only browser regression: current production build, real browser
// storage/channels, deterministic HTTP fixtures. No deployed service is used.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const http = require('node:http');
const path = require('node:path');
const { chromium } = require(process.env.CLIENT_CACHE_PLAYWRIGHT_MODULE || 'playwright');

const output = path.resolve(process.argv[2] || 'artifacts/frontend-cache-browser');
const webRoot = path.resolve(process.env.FRONTEND_CACHE_WEB_ROOT || 'web/build');
fs.mkdirSync(output, { recursive: true, mode: 0o700 });
const state = { core: 'core-initial', ai: 'ai-independent', folders: new Map(), files: new Map(), revisions: new Map(), tree: 1n, aiRevision: 1n, receipts: new Map(), signatures: 0, expiry: null, deleted: new Set() };
const traffic = []; const results = []; const errors = []; let failureMessage; let runtime;
const folder = (id, name, parent, owner = 'a') => { state.folders.set(id, { id, name, parent_id: parent, type: 'folder', version: 1, owner }); state.revisions.set(id, 9007199254740993n); };
const file = (id, name, parent, owner = 'a', mime = 'text/plain') => {
  const value = { id, name, folder_id: parent, owner, type: 'file', version: 1, object_id: `object-${id}`, content_generation: '1', size_bytes: 4, mime_type: mime };
  state.files.set(id, value); return value;
};
folder('root-a', '/', null); folder('parent-a', '父目录', 'root-a'); folder('leaf-a', '子目录', 'parent-a'); folder('target-a', '移动目标', 'root-a');
folder('root-b', '/', null, 'b'); file('private-b', '仅乙账号可见.txt', 'root-b', 'b');
for (let n = 0; n < 52; n += 1) file(`row-${n}`, `row-${String(n).padStart(2, '0')}.txt`, 'root-a');
file('leaf-text', '子目录文档.txt', 'leaf-a'); file('image', '缩略图.png', 'leaf-a', 'a', 'image/png');
const bump = id => { state.revisions.set(id, state.revisions.get(id) + 1n); return state.revisions.get(id).toString(); };
const user = id => ({ id, username: id === 'a' ? '缓存甲' : '缓存乙' });
const scope = (type, id, revision) => ({ type, resource_id: id, revision: String(revision) });
const json = (res, status, body, headers = {}) => { res.writeHead(status, { 'Content-Type': 'application/json', 'Cache-Control': 'no-store', ...headers }); res.end(status === 304 ? undefined : JSON.stringify(body)); };
const failure = (res, code, status = 404) => json(res, status, { error: { code } });
const cached = (req, res, owner, type, id, revision, body, discriminator = '') => {
  const epoch = type === 'ai' ? state.ai : state.core;
  const etag = `W/"${owner}-${type}-${id}-${epoch}-${revision}-${discriminator}"`;
  const headers = { ETag: etag, 'X-Cache-Protocol': '1', 'X-Cache-Epoch': epoch, 'X-Scope-Revision': String(revision), 'X-Cache-Valid-Until': new Date(Date.now() + 10000).toISOString() };
  const match = req.headers['if-none-match'] === etag && (!req.headers['x-min-scope-revision'] || req.headers['x-cache-epoch'] !== epoch || BigInt(req.headers['x-min-scope-revision']) <= BigInt(revision));
  json(res, match ? 304 : 200, body, headers);
};
const commit = (req, res, owner, result, scopes) => {
  const key = req.headers['idempotency-key'];
  const receipt = { operation_id: `operation-${state.receipts.size + 1}`, epoch: state.core, result, affected_scopes: scopes };
  state.receipts.set(`${owner}:${key}`, receipt); json(res, 200, receipt);
};
const server = http.createServer(async (req, res) => {
  const url = new URL(req.url, 'http://localhost'); const pathname = url.pathname;
  const owner = /fixture-user=([ab])/.exec(req.headers.cookie || '')?.[1];
  res.on('finish', () => { if (pathname.startsWith('/api/')) traffic.push({ path: req.url, method: req.method, status: res.statusCode, conditional: Boolean(req.headers['if-none-match']), minimum: req.headers['x-min-scope-revision'] || null }); });
  try {
    if (!pathname.startsWith('/api/')) {
      if (pathname === '/fixture-thumbnail') {
        res.writeHead(200, { 'Content-Type': 'image/png' }); res.end(Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+a0GkAAAAASUVORK5CYII=', 'base64')); return;
      }
      let target = path.resolve(webRoot, `.${pathname}`);
      if (!target.startsWith(`${webRoot}/`)) target = path.join(webRoot, 'index.html');
      if (!fs.existsSync(target) || !fs.statSync(target).isFile()) target = path.join(webRoot, 'index.html');
      res.writeHead(200, { 'Content-Type': ({ '.js': 'text/javascript', '.css': 'text/css', '.json': 'application/json', '.svg': 'image/svg+xml', '.png': 'image/png' })[path.extname(target)] || 'text/html', 'Cache-Control': 'no-store' });
      fs.createReadStream(target).pipe(res); return;
    }
    const chunks = []; for await (const part of req) chunks.push(part);
    const body = chunks.length ? JSON.parse(Buffer.concat(chunks)) : {};
    if (pathname === '/api/v1/auth/login') { json(res, 200, { user: user('b'), access_token: 'fixture-b' }, { 'Set-Cookie': 'fixture-user=b; Path=/; SameSite=Lax' }); return; }
    if (pathname === '/api/v1/auth/logout') { json(res, 200, {}, { 'Set-Cookie': 'fixture-user=; Path=/; Max-Age=0' }); return; }
    if (!owner) { failure(res, 'auth.unauthorized', 401); return; }
    if (pathname === '/api/v1/auth/refresh') { json(res, 200, { user: user(owner), access_token: `fixture-${owner}` }); return; }
    if (pathname.startsWith('/api/v1/operations/')) { const receipt = state.receipts.get(`${owner}:${decodeURIComponent(pathname.split('/').pop())}`); receipt ? json(res, 200, receipt) : failure(res, 'mutation.not_found'); return; }
    if (req.method !== 'GET' && state.receipts.has(`${owner}:${req.headers['idempotency-key']}`)) { json(res, 200, state.receipts.get(`${owner}:${req.headers['idempotency-key']}`)); return; }
    if (pathname === '/api/v1/folders/root') { cached(req, res, owner, 'tree', owner, state.tree, state.folders.get(`root-${owner}`), 'root'); return; }
    const breadcrumb = /^\/api\/v1\/folders\/([^/]+)\/breadcrumb$/.exec(pathname);
    if (breadcrumb) {
      const items = []; let current = state.folders.get(breadcrumb[1]);
      if (!current || current.owner !== owner || state.deleted.has(current.id)) { failure(res, 'drive.not_found'); return; }
      while (current) { items.unshift(current); current = state.folders.get(current.parent_id); }
      cached(req, res, owner, 'tree', owner, state.tree, { items }, breadcrumb[1]); return;
    }
    const children = /^\/api\/v1\/folders\/([^/]+)\/children$/.exec(pathname);
    if (children) {
      const id = children[1]; const current = state.folders.get(id);
      if (!current || current.owner !== owner || state.deleted.has(id)) { failure(res, 'drive.not_found'); return; }
      const revision = state.revisions.get(id); const limit = Number(url.searchParams.get('limit') || 50);
      const cursor = url.searchParams.get('cursor') || ''; const prefix = `${id}:${state.core}:${revision}:`;
      if (cursor && !cursor.startsWith(prefix)) { failure(res, 'drive.cursor_stale', 409); return; }
      const offset = cursor ? Number(cursor.slice(prefix.length)) : 0;
      const all = [...state.folders.values()].filter(value => value.parent_id === id && !state.deleted.has(value.id)).sort((a, b) => a.name.localeCompare(b.name))
        .concat([...state.files.values()].filter(value => value.folder_id === id && value.owner === owner).sort((a, b) => a.name.localeCompare(b.name)));
      const hasMore = offset + limit < all.length;
      cached(req, res, owner, 'directory', id, revision, { items: all.slice(offset, offset + limit), snapshot: { epoch: state.core, children_revision: String(revision) }, page: { has_more: hasMore, next_cursor: hasMore ? `${prefix}${offset + limit}` : '' } }, `${limit}-${offset}`); return;
    }
    if (pathname === '/api/v1/folders' && req.method === 'POST') {
      const id = `created-${state.folders.size}`; folder(id, body.name, body.parent_id, owner); state.tree += 1n;
      commit(req, res, owner, state.folders.get(id), [scope('directory', body.parent_id, bump(body.parent_id)), scope('tree', owner, state.tree)]); return;
    }
    if (pathname === '/api/v1/uploads' && req.method === 'GET') { json(res, 200, { items: [] }); return; }
    if (pathname === '/api/v1/uploads' && req.method === 'POST') { const created = file(`uploaded-${state.files.size}`, body.filename, body.folder_id, owner, body.mime_type); bump(body.folder_id); json(res, 200, { mode: 'instant', file: created }); return; }
    if (pathname === '/api/v1/files/ai-statuses') { json(res, 200, { items: body.file_ids.map(id => ({ file_id: id, status: 'indexed' })) }); return; }
    if (pathname === '/api/v1/files/media-descriptors') {
      json(res, 200, { items: body.items.map(item => {
        const signed = item.acquire_url_if_needed && !item.has_bytes && !item.has_valid_url;
        if (signed) state.signatures += 1;
        return { entry_id: item.entry_id, identity: 'thumbnail-v1', state: 'changed', ...(signed ? { url: '/fixture-thumbnail', expires_at: new Date(Date.now() + 60000).toISOString() } : {}) };
      }) }); return;
    }
    const overview = /^\/api\/v1\/files\/([^/]+)\/ai$/.exec(pathname);
    if (overview) { const current = state.files.get(overview[1]); if (!current || current.owner !== owner) { failure(res, 'drive.not_found'); return; } cached(req, res, owner, 'ai', current.id, state.aiRevision, { status: 'indexed', summary: '浏览器验证摘要', tags: ['缓存'], language: 'zh' }, current.version); return; }
    if (pathname === '/api/v1/ai/files') { json(res, 200, { items: [...state.files.values()].filter(value => value.owner === owner && value.mime_type === 'text/plain' && (!url.searchParams.get('folder_id') || value.folder_id === url.searchParams.get('folder_id')) && value.name.includes(url.searchParams.get('q') || '')), page: {} }); return; }
    if (pathname === '/api/v1/shares') {
      const expired = state.expiry && Date.now() >= state.expiry; const status = url.searchParams.get('status');
      const items = state.expiry && ((status === 'active' && !expired) || (status === 'expired' && expired)) ? [{ id: 'share', file_name: '到期文档.txt', mime_type: 'text/plain', version: 1, status: expired ? 'expired' : 'active', expires_at: new Date(state.expiry).toISOString() }] : [];
      cached(req, res, owner, 'shares', owner, '1', { items, page: {}, snapshot: { temporal_revision: expired ? 'expired' : 'active', next_boundary_at: !expired && state.expiry ? new Date(state.expiry).toISOString() : null } }, `${status}-${expired}`); return;
    }
    failure(res, 'route.not_found');
  } catch (error) { errors.push(`fixture: ${error.message}`); if (!res.headersSent) failure(res, 'internal.error', 500); else res.end(); }
});
const until = async (predicate, label) => {
  const deadline = Date.now() + 15000;
  while (Date.now() < deadline) { if (await predicate()) return; await new Promise(resolve => setTimeout(resolve, 50)); }
  throw new Error(`Timed out: ${label}`);
};
const check = async (name, run) => { await run(); results.push({ name, passed: true }); process.stdout.write(`PASS ${name}\n`); };
const records = (page, store = 'records') => page.evaluate(name => new Promise((resolve, reject) => {
  const request = indexedDB.open('bx-client-read-cache', 1); request.onerror = () => reject(request.error);
  request.onsuccess = () => { const db = request.result; const tx = db.transaction(name); const read = tx.objectStore(name).getAll(); read.onsuccess = () => { resolve(read.result); db.close(); }; read.onerror = () => { reject(read.error); db.close(); }; };
}), store);
const focus = page => page.evaluate(() => window.dispatchEvent(new Event('focus')));
const createFolder = async (page, name) => {
  await page.getByRole('button', { name: /新建目录/ }).click();
  await page.getByLabel('目录名称').fill(name);
  await page.getByRole('dialog').getByRole('button', { name: /^创\s*建$/ }).click();
  await page.getByRole('row', { name: `进入目录 ${name}` }).waitFor();
};

(async () => {
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
  const origin = `http://127.0.0.1:${server.address().port}`;
  let browser; let context;
  try {
    browser = await chromium.launch({ headless: true, ...(process.env.CLIENT_CACHE_CHROMIUM ? { executablePath: process.env.CLIENT_CACHE_CHROMIUM } : {}) });
    runtime = { node: process.version, chromium: browser.version(), main: JSON.parse(fs.readFileSync(path.join(webRoot, 'asset-manifest.json'))).files['main.js'] };
    context = await browser.newContext({ viewport: { width: 1440, height: 1000 }, reducedMotion: 'reduce' });
    await context.addCookies([{ name: 'fixture-user', value: 'a', url: origin }]);
    context.on('page', page => { page.setDefaultTimeout(15000); page.on('pageerror', error => errors.push(error.message)); });
    const page = await context.newPage(); await page.goto(`${origin}/drive`);
    await check('pagination and unchanged first-page validation retain all 54 unique rows', async () => {
      await page.getByRole('button', { name: '加载更多' }).click();
      await page.getByText('row-51.txt', { exact: true }).waitFor();
      const offset = traffic.length; await focus(page);
      await until(async () => traffic.slice(offset).some(row => row.status === 304 && row.path.includes('/children')), 'warm 304');
      assert.equal(await page.locator('tbody tr[data-row-key]').count(), 54);
      assert.equal(new Set(await page.locator('tbody tr[data-row-key]').evaluateAll(rows => rows.map(row => row.dataset.rowKey))).size, 54);
    });
    await check('reload reuses real IndexedDB bodies and both saved pages receive 304', async () => {
      const offset = traffic.length; await page.reload();
      await page.getByRole('button', { name: '加载更多' }).click(); await page.getByText('row-51.txt', { exact: true }).waitFor();
      await until(async () => traffic.slice(offset).filter(row => row.status === 304 && row.path.includes('/children')).length >= 2, 'persisted page validators');
      assert((await records(page)).some(row => Object.keys(row.pages).length === 2));
    });
    const peer = await context.newPage(); await peer.goto(`${origin}/drive`); await peer.getByText('row-00.txt', { exact: true }).waitFor();
    await check('real BroadcastChannel folder mutations synchronize the other tab', async () => {
      await createFolder(peer, '跨标签同步目录'); await page.bringToFront();
      await page.getByRole('row', { name: '进入目录 跨标签同步目录' }).waitFor();
    });
    await check('tree-only parent changes update a descendant path with unchanged children revision', async () => {
      await page.goto(`${origin}/drive?folder=leaf-a`); await page.getByRole('button', { name: /父目录/ }).waitFor();
      const previous = state.revisions.get('leaf-a'); state.folders.get('parent-a').name = '父目录已改名'; state.tree += 1n;
      await peer.evaluate(message => { const channel = new BroadcastChannel('bx-read-cache-v1'); channel.postMessage(message); channel.close(); }, { userId: 'a', epoch: state.core, operationId: 'tree-change', affectedScopes: [scope('tree', 'a', state.tree)] });
      await page.getByRole('button', { name: /父目录已改名/ }).waitFor(); assert.equal(state.revisions.get('leaf-a'), previous);
    });
    await check('core rotation and independent AI validators converge in the open view', async () => {
      await page.getByText('子目录文档.txt', { exact: true }).click(); await page.getByText('浏览器验证摘要', { exact: true }).waitFor();
      state.core = 'core-rotated'; const offset = traffic.length; await focus(page);
      await until(async () => traffic.slice(offset).some(row => row.path.endsWith('/ai') && row.status === 304), 'independent AI 304');
      await page.getByRole('row', { name: '查看 AI 摘要 子目录文档.txt' }).waitFor();
      await page.getByRole('button', { name: 'Close', exact: true }).click();
      await until(async () => (await records(page)).some(row => row.epoch === state.core && row.base.includes('directory:leaf-a')), 'new core epoch persisted');
    });
    await check('CacheStorage restores thumbnail bytes on reload without a fresh signature', async () => {
      await until(async () => await page.locator('tbody img[src^="blob:"]').count() === 1, 'thumbnail blob');
      const signatures = state.signatures; await page.reload();
      await until(async () => await page.locator('tbody img[src^="blob:"]').count() === 1, 'restored thumbnail blob');
      assert.equal(state.signatures, signatures);
      assert((await page.evaluate(() => caches.keys())).includes('bx-thumbnails-v1-a'));
    });
    await check('offline confirmation retains saved rows and online recovery confirms a new revision', async () => {
      await context.setOffline(true); await focus(page);
      await page.getByText('显示上次保存的目录内容，联网后重新确认').waitFor();
      assert(await page.getByText('子目录文档.txt', { exact: true }).isVisible());
      file('online-file', '恢复联网后新增.txt', 'leaf-a'); bump('leaf-a');
      await context.setOffline(false); await page.evaluate(() => window.dispatchEvent(new Event('online')));
      await page.getByText('恢复联网后新增.txt', { exact: true }).waitFor();
    });
    await check('404 revokes visible directory data and its durable cached page', async () => {
      state.deleted.add('leaf-a'); await focus(page);
      await until(async () => await page.getByText('子目录文档.txt', { exact: true }).count() === 0, 'denied rows removed');
      await until(async () => !(await records(page)).some(row => row.base.includes('directory:leaf-a')), 'denied IDB record removed');
    });
    await page.goto(`${origin}/drive`); await page.getByText('row-00.txt', { exact: true }).waitFor();
    await check('a committed mutation with a lost response is confirmed with one business write', async () => {
      await peer.route('**/api/v1/folders', async route => { await route.fetch(); await route.abort('failed'); }, { times: 1 });
      await createFolder(peer, '响应丢失后确认目录');
      assert.equal([...state.folders.values()].filter(value => value.name === '响应丢失后确认目录').length, 1);
      await page.getByRole('row', { name: '进入目录 响应丢失后确认目录' }).waitFor();
    });
    await check('pending mutation evidence survives reload and is confirmed without another POST', async () => {
      await peer.route('**/api/v1/folders', async route => { await route.fetch(); await route.abort('failed'); }, { times: 1 });
      await peer.route('**/api/v1/operations/**', route => route.fulfill({ status: 503, contentType: 'application/json', body: '{"error":{"code":"internal.error"}}' }), { times: 1 });
      await peer.getByRole('button', { name: /新建目录/ }).click(); await peer.getByLabel('目录名称').fill('重载后确认目录');
      await peer.getByRole('dialog').getByRole('button', { name: /^创\s*建$/ }).click();
      await peer.getByText('操作结果确认中，请勿重复提交', { exact: true }).waitFor();
      assert.equal((await records(peer, 'mutations')).length, 1);
      const writes = traffic.filter(row => row.path === '/api/v1/folders' && row.method === 'POST').length;
      await peer.reload(); await peer.getByRole('row', { name: '进入目录 重载后确认目录' }).waitFor();
      await until(async () => (await records(peer, 'mutations')).length === 0, 'pending receipt confirmed');
      assert.equal(traffic.filter(row => row.path === '/api/v1/folders' && row.method === 'POST').length, writes);
    });
    await check('instant-upload completion invalidates the other tab immediately', async () => {
      await peer.locator('input[type=file]').setInputFiles({ name: '00-跨标签秒传.txt', mimeType: 'text/plain', buffer: Buffer.from('fixture-upload') });
      await page.bringToFront(); await page.getByText('00-跨标签秒传.txt', { exact: true }).waitFor();
    });
    await check('an open move destination picker follows tree changes from the other tab', async () => {
      await page.getByRole('row').filter({ hasText: 'row-00.txt' }).hover();
      await page.getByRole('button', { name: '更多操作 row-00.txt' }).click(); await page.getByText('移动到', { exact: true }).click();
      await page.getByRole('dialog').getByText('移动目标', { exact: true }).waitFor();
      await peer.goto(`${origin}/drive`); await createFolder(peer, '移动弹窗同步目录');
      await page.bringToFront(); await page.getByRole('dialog').getByText('移动弹窗同步目录', { exact: true }).waitFor();
      await page.getByRole('dialog').getByRole('button', { name: /^取\s*消$/ }).click();
    });
    await check('an open ask picker refreshes its cached membership after another tab uploads', async () => {
      await page.goto(`${origin}/ask`); await page.getByRole('button', { name: '选择文件', exact: true }).click();
      await page.getByRole('checkbox', { name: /跨标签秒传.txt/ }).waitFor();
      await peer.locator('input[type=file]').setInputFiles({ name: '问答列表新文档.txt', mimeType: 'text/plain', buffer: Buffer.from('another-upload') });
      await page.bringToFront(); await page.getByRole('checkbox', { name: /问答列表新文档.txt/ }).waitFor();
      await page.getByRole('dialog').getByRole('button', { name: /^取\s*消$/ }).click();
    });
    await check('share expiration invalidates temporal cache content without a business revision change', async () => {
      state.expiry = Date.now() + 2500; await page.goto(`${origin}/shares`);
      await page.getByText('到期文档.txt', { exact: true }).waitFor(); await page.getByText('暂无有效分享', { exact: true }).waitFor();
      await page.getByRole('tab', { name: '分享过期' }).click(); await page.getByText('到期文档.txt', { exact: true }).waitFor();
    });
    await check('cross-tab logout fences IndexedDB and CacheStorage before the next account is shown', async () => {
      await page.getByRole('button', { name: '打开账户菜单' }).click(); await page.getByText('退出登录', { exact: true }).click();
      await until(async () => new URL(page.url()).pathname === '/login' && new URL(peer.url()).pathname === '/login', 'cross-tab logout');
      await until(async () => (await records(page)).every(row => row.userId !== 'a'), 'account records removed');
      await until(async () => !(await page.evaluate(() => caches.keys())).includes('bx-thumbnails-v1-a'), 'account blobs removed');
      await context.addCookies([{ name: 'fixture-user', value: 'b', url: origin }]); await page.goto(`${origin}/drive`);
      await page.getByText('仅乙账号可见.txt', { exact: true }).waitFor(); assert.equal(await page.getByText('row-00.txt', { exact: true }).count(), 0);
    });
    assert.deepEqual(errors, []);
  } catch (error) {
    failureMessage = error.message;
    for (const [index, page] of (context?.pages() || []).entries()) {
      await page.screenshot({ path: path.join(output, `failure-${index}.png`) }).catch(() => {});
      fs.writeFileSync(path.join(output, `failure-${index}.txt`), await page.locator('body').innerText().catch(() => 'page closed'));
    }
    throw error;
  } finally {
    fs.writeFileSync(path.join(output, 'results.json'), JSON.stringify({ kind: 'frontend with deterministic HTTP fixtures', runtime, results, errors, failure: failureMessage, traffic }, null, 2));
    await context?.close(); await browser?.close(); await new Promise(resolve => server.close(resolve));
  }
})().catch(error => { process.stderr.write(`${error.stack}\n`); process.exitCode = 1; });
