'use strict';
const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const http = require('node:http');
const os = require('node:os');
const path = require('node:path');
const { createServer, parseRange } = require('./server');

const listen = (t, server) => new Promise((resolve) => {
  server.listen(0, '127.0.0.1', () => resolve(server.address().port));
  t.after(() => { server.closeAllConnections(); server.close(); });
});
const ask = (port, host, url, headers = {}, method = 'GET', body) => new Promise((resolve, reject) => {
  const req = http.request({ port, host: '127.0.0.1', path: url, method, headers: { host, ...headers } }, (res) => {
    const chunks = [];
    res.on('data', (c) => chunks.push(c));
    res.on('end', () => resolve({ status: res.statusCode, headers: res.headers, body: Buffer.concat(chunks).toString() }));
  });
  req.on('error', reject);
  req.end(body);
});
function site(t, hosting, files) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'korweb-'));
  t.after(() => fs.rmSync(dir, { recursive: true }));
  fs.writeFileSync(path.join(dir, 'firebase.json'), JSON.stringify({ hosting }));
  for (const [name, text] of Object.entries(files)) {
    fs.mkdirSync(path.dirname(path.join(dir, name)), { recursive: true });
    fs.writeFileSync(path.join(dir, name), text);
  }
  return dir;
}

test('phục vụ như Firebase Hosting', async (t) => {
  const apiPort = await listen(t, http.createServer((req, res) => {
    let body = '';
    req.on('data', (c) => { body += c; });
    req.on('end', () => res.writeHead(201, { 'content-type': 'application/json' }).end(JSON.stringify(
      { url: req.url, method: req.method, body, host: req.headers['x-forwarded-host'], xff: req.headers['x-forwarded-for'] })));
  }));
  const a = site(t, {
    public: 'dist', cleanUrls: true,
    headers: [
      { source: '**', headers: [{ key: 'Cache-Control', value: 'no-cache' }, { key: 'X-Frame-Options', value: 'DENY' }] },
      { source: '/assets/**', headers: [{ key: 'Cache-Control', value: 'max-age=9' }] },
    ],
    redirects: [{ source: '/cu', destination: '/moi', type: 302 }],
    rewrites: [
      { source: '/sitemap.xml', function: 'sitemap' },
      { source: '/p/**', function: { functionId: 'share', region: 'x' } },
      { regex: '^/([^./]+(/[^./]+)*)?/?$', destination: '/index.html' },
    ],
  }, {
    'public/index.html': 'trang chủ', 'public/gioi-thieu.html': 'giới thiệu', 'public/assets/a.js': 'x'.repeat(5000),
    'public/v.mp4': '0123456789', 'public/.env': 'bí mật', '.env': 'bí mật', 'public/404.html': 'lạc đường',
  });
  const b = site(t, [{ site: 'khac', public: 'x' }, { site: 'hai', public: 'dist' }], { 'public/index.html': 'web hai' });
  const port = await listen(t, createServer(
    [{ domains: ['a.test', 'www.a.test'], dir: a }, { domains: ['b.test'], dir: b, name: 'hai' }], { api: `http://127.0.0.1:${apiPort}` }));
  const get = (url, headers) => ask(port, 'a.test', url, headers);

  let r = await get('/');
  assert.deepStrictEqual([r.status, r.body, r.headers['x-frame-options'], r.headers['cache-control']], [200, 'trang chủ', 'DENY', 'no-cache']);
  assert.strictEqual((await get('/don-hang/12')).body, 'trang chủ');
  assert.strictEqual((await get('/gioi-thieu')).body, 'giới thiệu');
  assert.strictEqual((await ask(port, 'WWW.a.test:443', '/')).body, 'trang chủ');
  assert.strictEqual((await ask(port, 'b.test', '/')).body, 'web hai');
  assert.strictEqual((await ask(port, 'la.test', '/')).status, 421);
  r = await get('/cu');
  assert.deepStrictEqual([r.status, r.headers.location], [302, '/moi']);
  r = await get('/assets/a.js', { 'accept-encoding': 'gzip' });
  assert.deepStrictEqual([r.headers['cache-control'], r.headers['content-encoding']], ['max-age=9', 'gzip']);
  r = await get('/assets/thieu.js');
  assert.deepStrictEqual([r.status, r.body, r.headers['cache-control']], [404, 'lạc đường', 'no-store']);
  for (const p of ['/.env', '/../.env', '/%2e%2e/.env', '/%2eenv', '/..%2f.env', '/assets/../../.env']) {
    r = await get(p);
    assert.ok(r.status >= 400 && !r.body.includes('bí mật'), `${p}: ${r.status} ${r.body}`);
  }
  assert.strictEqual((await get('/%')).status, 400);

  r = await get('/sitemap.xml?x=1');
  assert.deepStrictEqual([r.status, JSON.parse(r.body)], [201, { url: '/sitemap/sitemap.xml?x=1', method: 'GET', body: '', host: 'a.test' }]);
  r = await ask(port, 'a.test', '/p/sp1', { 'x-forwarded-for': '203.0.113.7' }, 'POST', 'chào');
  assert.deepStrictEqual(JSON.parse(r.body), { url: '/share/p/sp1', method: 'POST', body: 'chào', host: 'a.test', xff: '203.0.113.7' });

  r = await get('/v.mp4', { range: 'bytes=2-4' });
  assert.deepStrictEqual([r.status, r.body, r.headers['content-range'], r.headers['content-length']], [206, '234', 'bytes 2-4/10', '3']);
  assert.strictEqual((await get('/v.mp4')).body, '0123456789');

  r = await get('/v.mp4');
  assert.strictEqual((await get('/v.mp4', { range: 'bytes=2-4', 'if-range': r.headers.etag })).status, 206);
  assert.strictEqual((await get('/v.mp4', { range: 'bytes=2-4', 'if-range': '"khac"' })).body, '0123456789');
  r = await get('/assets/a.js', { 'accept-encoding': 'gzip' });
  r = await get('/assets/a.js', { 'accept-encoding': 'gzip', 'if-none-match': r.headers.etag });
  assert.deepStrictEqual([r.status, r.body, r.headers['cache-control']], [304, '', 'max-age=9']);

  // Đưa bản cũ hơn lên lại: trình duyệt phải nhận được nó.
  r = await get('/');
  const old = { 'if-none-match': r.headers.etag, 'if-modified-since': r.headers['last-modified'] };
  assert.strictEqual((await get('/', old)).status, 304);
  fs.writeFileSync(path.join(a, 'public/index.html'), 'bản cũ');
  fs.utimesSync(path.join(a, 'public/index.html'), 1, 1);
  r = await get('/', old);
  assert.deepStrictEqual([r.status, r.body], [200, 'bản cũ']);
});

test('đoạn của file', () => {
  assert.deepStrictEqual(parseRange('bytes=0-1', 10), { start: 0, end: 1, size: 10 });
  assert.deepStrictEqual(parseRange('bytes=5-', 10), { start: 5, end: 9, size: 10 });
  assert.deepStrictEqual(parseRange('bytes=-3', 10), { start: 7, end: 9, size: 10 });
  assert.deepStrictEqual(parseRange('bytes=5-99', 10), { start: 5, end: 9, size: 10 });
  for (const bad of ['bytes=10-', 'bytes=-', 'bytes=0-1,3-4', undefined]) assert.strictEqual(parseRange(bad, 10), null);
});
