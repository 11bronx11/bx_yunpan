// CLIENT_CACHE_PLAYWRIGHT_MODULE=<installed playwright> node this-file <output>
// output/browser-fixture.json: {base, username, password, token, root, userId}.
// Uses only a dedicated localhost test account. Credentials never enter reports.
const fs = require('node:fs/promises');
const path = require('node:path');
const crypto = require('node:crypto');
const assert = require('node:assert/strict');
const { chromium } = require(process.env.CLIENT_CACHE_PLAYWRIGHT_MODULE || 'playwright');

async function main() {
  const output = path.resolve(process.argv[2]);
  const fixture = JSON.parse(await fs.readFile(path.join(output, 'browser-fixture.json')));
  assert.equal(new URL(fixture.base).hostname, '127.0.0.1');
  const report = { started: new Date().toISOString(), checks: [], pageErrors: [], reads: [] };
  const save = () => fs.writeFile(path.join(output, 'browser-results.json'), JSON.stringify(report, null, 2));
  const pass = async (name, evidence) => { report.checks.push({ name, evidence }); await save(); console.log('PASS ' + name); };
  const browser = await chromium.launch({ headless: true, ...(process.env.CLIENT_CACHE_CHROMIUM ? { executablePath: process.env.CLIENT_CACHE_CHROMIUM } : {}) });
  const context = await browser.newContext({ viewport: { width: 1100, height: 900 }, reducedMotion: 'reduce', acceptDownloads: true });
  context.on('page', page => {
    page.setDefaultTimeout(20000);
    page.on('pageerror', error => report.pageErrors.push(error.message));
    page.on('response', response => {
      const url = new URL(response.url());
      if (/\/api\/v1\/(folders|shares|files)/.test(url.pathname) && response.request().method() === 'GET') {
        const headers = response.headers();
        report.reads.push({ tab: context.pages().indexOf(page), path: url.pathname, status: response.status(), revision: headers['x-scope-revision'], epoch: headers['x-cache-epoch'], conditional: Boolean(response.request().headers()['if-none-match']) });
      }
    });
  });
  const api = async (route, method = 'GET', body, headers = {}) => {
    const response = await context.request.fetch(fixture.base + route, { method, headers: { Authorization: 'Bearer ' + fixture.token, 'X-Client-Cache-Protocol': '1', 'Idempotency-Key': crypto.randomUUID(), ...headers }, ...(body ? { data: body } : {}) });
    assert(response.ok(), `${method} ${route.split('?')[0]}: ${response.status()} ${await response.text()}`);
    return response.status() === 204 ? null : response.json();
  };
  const create = async (parent, name) => (await api('/api/v1/folders', 'POST', { parent_id: parent, name })).result;
  const createUI = async (page, name) => {
    await page.getByRole('button', { name: /新建目录/ }).click();
    await page.getByRole('textbox', { name: '目录名称' }).fill(name);
    const response = page.waitForResponse(r => new URL(r.url()).pathname === '/api/v1/folders' && r.request().method() === 'POST');
    await page.getByRole('dialog').getByRole('button', { name: /创\s*建/ }).click();
    const result = await (await response).json();
    await page.getByRole('row', { name: '进入目录 ' + name, exact: true }).waitFor();
    return result.result;
  };
  const record = (page, scope) => page.evaluate(async scope => {
    const db = await new Promise((resolve, reject) => { const r = indexedDB.open('bx-client-read-cache'); r.onsuccess = () => resolve(r.result); r.onerror = () => reject(r.error); });
    return new Promise(resolve => { const r = db.transaction('records').objectStore('records').getAll(); r.onsuccess = () => { db.close(); resolve(r.result.filter(row => row.base.split('|')[2] === scope).map(row => ({ epoch: row.epoch, revision: row.revision, pages: Object.keys(row.pages), complete: row.complete, ids: Object.values(row.pages).flatMap(page => (page.body.items || []).map(item => item.id)) }))); }; });
  }, scope);
  const a = await context.newPage();
  try {
    await a.goto(fixture.base + '/login');
    await a.getByPlaceholder('用户名', { exact: true }).fill(fixture.username);
    await a.getByPlaceholder('密码', { exact: true }).fill(fixture.password);
    const signedIn = a.waitForResponse(r => new URL(r.url()).pathname === '/api/v1/auth/login');
    await a.locator('button[type=submit]').click();
    fixture.token = (await (await signedIn).json()).access_token;
    await a.waitForURL('**/drive**');
    const spaceName = 'cache-e2e-' + crypto.randomBytes(3).toString('hex');
    const space = await createUI(a, spaceName);
    fixture.space = space.id;
    await a.goto(fixture.base + '/drive?folder=' + space.id);
    const b = await context.newPage();
    await b.goto(fixture.base + '/drive?folder=' + space.id);
    await b.getByRole('button', { name: new RegExp(spaceName) }).waitFor();
    const child = await createUI(a, 'broadcast-child');
    await b.getByRole('row', { name: '进入目录 broadcast-child', exact: true }).waitFor();
    await pass('two tabs converge after a committed directory mutation', { directory: space.id, child: child.id });

    const before = report.reads.length;
    await b.reload({ waitUntil: 'networkidle' });
    await b.getByRole('row', { name: '进入目录 broadcast-child', exact: true }).waitFor();
    const persisted = await record(b, 'directory:' + space.id);
    assert(persisted.length && report.reads.slice(before).some(read => read.status === 304));
    await pass('reload restores IndexedDB bodies and receives conditional 304', persisted);

    await a.route('**/api/v1/folders/**', route => route.abort('internetdisconnected'));
    await a.evaluate(() => window.dispatchEvent(new Event('focus')));
    await a.getByText('显示上次保存的目录内容，联网后重新确认', { exact: true }).waitFor();
    await a.getByRole('row', { name: '进入目录 broadcast-child', exact: true }).waitFor();
    await a.unroute('**/api/v1/folders/**');
    await a.evaluate(() => window.dispatchEvent(new Event('online')));
    await a.getByText('显示上次保存的目录内容，联网后重新确认', { exact: true }).waitFor({ state: 'hidden' });
    await pass('offline confirmation retains saved rows and online recovery revalidates');

    let dropped = false;
    await a.route('**/api/v1/folders', async route => {
      if (route.request().method() === 'POST' && !dropped) {
        dropped = true; const response = await route.fetch(); assert.equal(response.status(), 201); await route.abort('failed');
      } else await route.continue();
    });
    await a.getByRole('button', { name: /新建目录/ }).click();
    await a.getByRole('textbox', { name: '目录名称' }).fill('response-lost');
    await a.getByRole('dialog').getByRole('button', { name: /创\s*建/ }).click();
    await a.getByRole('row', { name: '进入目录 response-lost', exact: true }).waitFor();
    await b.getByRole('row', { name: '进入目录 response-lost', exact: true }).waitFor();
    await a.unroute('**/api/v1/folders');
    const rows = await api(`/api/v1/folders/${space.id}/children?limit=100`);
    assert.equal(rows.items.filter(item => item.name === 'response-lost').length, 1);
    await pass('lost mutation response recovers the same operation without duplicate effects');

    const pagination = await create(space.id, 'pagination');
    for (let i = 0; i < 55; i++) await create(pagination.id, 'page-' + String(i).padStart(3, '0'));
    await a.goto(fixture.base + '/drive?folder=' + pagination.id);
    await a.getByRole('button', { name: '加载更多', exact: true }).click();
    await a.getByRole('row', { name: '进入目录 page-054', exact: true }).waitFor();
    const manifests = await record(a, 'directory:' + pagination.id);
    assert.equal(manifests[0].ids.length, 55); assert.equal(new Set(manifests[0].ids).size, 55); assert(manifests[0].complete);
    await a.evaluate(() => window.dispatchEvent(new Event('focus')));
    await a.getByRole('row', { name: '进入目录 page-054', exact: true }).waitFor();
    await a.reload({ waitUntil: 'networkidle' });
    await a.getByRole('button', { name: '加载更多', exact: true }).waitFor();
    await create(pagination.id, 'page-999-new');
    const cursorFailure = a.waitForResponse(r => /\/children\?/.test(r.url()) && r.status() === 409);
    await a.getByRole('button', { name: '加载更多', exact: true }).click();
    await cursorFailure;
    await a.getByRole('row', { name: '进入目录 page-000', exact: true }).waitFor();
    await a.getByRole('row', { name: '进入目录 page-054', exact: true }).waitFor({ state: 'hidden' });
    await pass('pagination persists one manifest and restarts after a stale cursor', { uniqueItems: 55, initialPages: manifests[0].pages.length });

    await a.goto(fixture.base + '/drive?folder=' + space.id);
    const textName = 'cache-proof-' + crypto.randomBytes(3).toString('hex') + '.txt';
    const text = Buffer.from('缓存验证文档。内容身份与摘要独立发布。测试口令 CACHE-E2E-' + crypto.randomUUID());
    const uploads = [];
    a.on('response', async response => {
      if (/\/api\/v1\/uploads\/[a-f0-9-]+$/.test(new URL(response.url()).pathname) && response.request().method() === 'GET') {
        try { const value = await response.json(); if (value.status === 'completed') uploads.push(value); } catch { /* Navigation can cancel polling. */ }
      }
    });
    await a.locator('input[type=file]').setInputFiles({ name: textName, mimeType: 'text/plain', buffer: text });
    await a.waitForURL('**/transfers');
    await a.getByText(/^(已完成|秒传完成)$/).first().waitFor({ timeout: 150000 });
    await a.goto(fixture.base + '/drive?folder=' + space.id);
    await a.getByText(textName, { exact: true }).waitFor();
    const contents = await api(`/api/v1/folders/${space.id}/children?limit=100`);
    const file = contents.items.find(item => item.name === textName); assert(file);
    fixture.textFile = file.id;
    await pass('real browser upload publishes the final file and directory revision', { file: file.id, completedSessions: uploads.map(value => ({ id: value.id, revision: value.completed_directory_revision, epoch: value.completed_cache_epoch })) });

    let overview;
    for (let attempt = 0; attempt < 100; attempt++) {
      overview = await api('/api/v1/files/' + file.id + '/ai');
      if (overview.summary && (overview.status === 'indexed' || overview.ai_status === 'indexed')) break;
      await new Promise(resolve => setTimeout(resolve, 300));
    }
    assert(overview.summary, 'fake provider summary was not published');
    for (let attempt = 0; attempt < 2; attempt++) {
      const summaryRead = a.waitForResponse(r => new URL(r.url()).pathname === '/api/v1/files/' + file.id + '/ai');
      summaryRead.catch(() => {});
      await a.getByRole('row').filter({ hasText: textName }).getByText(textName, { exact: true }).click();
      const response = await summaryRead;
      assert.equal(response.status(), attempt === 0 ? 200 : 304);
      await a.getByRole('article', { name: 'AI 概览' }).locator('p').first().waitFor();
      await a.getByRole('dialog').getByRole('button', { name: /Close|关闭/ }).click();
      await a.getByRole('dialog').waitFor({ state: 'hidden' });
    }
    await pass('independent AI overview publishes and reopens with 304 using the fake provider');

    const row = a.getByRole('row').filter({ hasText: textName });
    await row.hover();
    const downloaded = a.waitForEvent('download');
    await row.getByRole('button', { name: '下载 ' + textName, exact: true }).click();
    const download = await downloaded; const target = path.join(output, 'download-proof.txt'); await download.saveAs(target);
    assert.equal(crypto.createHash('sha256').update(await fs.readFile(target)).digest('hex'), crypto.createHash('sha256').update(text).digest('hex'));
    await pass('download capability returns the uploaded bytes');

    const imageName = 'cache-image-' + crypto.randomBytes(3).toString('hex') + '.png';
    // PNG decoders ignore trailing bytes; unique bytes keep a rerun from
    // hitting the drive's existing-content guard for this test account.
    const image = Buffer.concat([Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAIAAAACCAYAAABytg0kAAAAEUlEQVR4nGM49p/hPwgzwBgAZEoLES1YbPUAAAAASUVORK5CYII=', 'base64'), crypto.randomBytes(32)]);
    await a.locator('input[type=file]').setInputFiles({ name: imageName, mimeType: 'image/png', buffer: image });
    await a.waitForURL('**/transfers');
    await a.getByText(/^(已完成|秒传完成)$/).first().waitFor({ timeout: 150000 });
    await a.goto(fixture.base + '/drive?folder=' + space.id);
    const imageRow = a.getByRole('row', { name: '预览图片 ' + imageName, exact: true });
    await imageRow.waitFor();
    await imageRow.locator('img[src^="blob:"]').waitFor({ timeout: 60000 });
    const cacheBytes = await a.evaluate(async () => { const names = await caches.keys(); let count = 0; for (const name of names.filter(value => value.startsWith('bx-thumbnails-'))) count += (await (await caches.open(name)).keys()).length; return count; });
    assert(cacheBytes > 0);
    await a.reload({ waitUntil: 'networkidle' });
    await a.getByRole('row', { name: '预览图片 ' + imageName, exact: true }).locator('img[src^="blob:"]').waitFor();
    await pass('thumbnail bytes survive reload in CacheStorage', { cacheEntries: cacheBytes });

    const share = await api('/api/v1/shares', 'POST', { file_id: file.id, expires_at: new Date(Date.now() + 7000).toISOString() });
    await a.goto(fixture.base + '/shares');
    await a.getByRole('row').filter({ hasText: textName }).waitFor();
    await a.getByRole('row').filter({ hasText: textName }).waitFor({ state: 'hidden', timeout: 20000 });
    await a.getByRole('tab', { name: '分享过期', exact: true }).click();
    await a.getByRole('row').filter({ hasText: textName }).waitFor();
    await pass('natural share expiry refreshes active and expired lists without a business write', { share: share.result.id });

    await b.goto(fixture.base + '/drive?folder=' + child.id);
    await b.getByRole('button', { name: /broadcast-child/ }).waitFor();
    await api('/api/v1/folders/' + child.id, 'DELETE', null, { 'If-Match': String(child.version) });
    await b.evaluate(() => window.dispatchEvent(new Event('focus')));
    await b.getByText('文件或目录不存在，可能已被删除', { exact: true }).waitFor();
    const deleted = await record(b, 'directory:' + child.id); assert.equal(deleted.length, 0);
    await pass('authoritative deletion clears persisted directory data');

    await a.getByRole('button', { name: '打开账户菜单', exact: true }).click();
    await a.getByRole('menuitem', { name: /退出登录/ }).click();
    await a.waitForURL('**/login'); await b.waitForURL('**/login');
    const remaining = await a.evaluate(async () => { const db = await new Promise(resolve => { const r = indexedDB.open('bx-client-read-cache'); r.onsuccess = () => resolve(r.result); }); return new Promise(resolve => { const r = db.transaction('records').objectStore('records').count(); r.onsuccess = () => { db.close(); resolve(r.result); }; }); });
    assert.equal(remaining, 0);
    await pass('logout propagates across tabs and removes account bodies', { remainingBodies: remaining });
    const another = await api('/api/v1/auth/register', 'POST', { username: 'cache-other-' + crypto.randomBytes(6).toString('hex'), password: crypto.randomUUID() + '!23' });
    await a.goto(fixture.base + '/drive');
    await a.getByText('这个目录还是空的', { exact: true }).waitFor();
    assert.equal(await a.getByText(spaceName, { exact: true }).count(), 0);
    const accountIds = await a.evaluate(async () => {
      const db = await new Promise(resolve => { const r = indexedDB.open('bx-client-read-cache'); r.onsuccess = () => resolve(r.result); });
      return new Promise(resolve => { const r = db.transaction('records').objectStore('records').getAll(); r.onsuccess = () => { db.close(); resolve([...new Set(r.result.map(row => row.userId))]); }; });
    });
    assert(accountIds.every(id => id === another.user.id));
    await pass('switching accounts cannot reuse the previous account directory bodies', { accountBodyOwners: accountIds.length });
    assert.deepEqual(report.pageErrors, []);
    report.status = 'PASS';
    const privateFixture = path.join(output, 'browser-fixture.json'); await fs.writeFile(privateFixture, JSON.stringify(fixture)); await fs.chmod(privateFixture, 0o600);
  } catch (error) {
    report.status = 'FAIL'; report.error = error.stack; process.exitCode = 1;
    report.pages = [];
    for (const [index, page] of context.pages().entries()) {
      report.pages.push({ index, url: page.url(), text: await page.locator('body').innerText().catch(() => '') });
      await page.screenshot({ path: path.join(output, `browser-failure-${index}.png`) }).catch(() => {});
    }
    console.error(error.message);
  } finally {
    await save(); await browser.close();
  }
}
main().catch(error => { console.error(error.message); process.exitCode = 1; });
