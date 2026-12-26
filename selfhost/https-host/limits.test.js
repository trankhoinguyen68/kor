'use strict';
// Chỉ cần npm install trong selfhost/https-host.
const test = require('node:test');
const assert = require('node:assert');
const { createApp } = require('./server');

const listen = (t, ...args) => new Promise((resolve) => {
  const server = createApp(...args).listen(0, '127.0.0.1', () => resolve(`http://127.0.0.1:${server.address().port}`));
  t.after(() => { server.closeAllConnections(); server.close(); });
});
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

test('hàm treo nhận 504 và nhường chỗ', async (t) => {
  t.mock.method(console, 'error', () => {});
  let calls = 0;
  const base = await listen(t, [{ name: 'treo', timeoutSeconds: 0.1, maxInstances: 1, concurrency: 1,
    fn: (req, res) => { if (++calls > 1) res.send('ok'); } }]);
  const [a, b] = await Promise.all([fetch(`${base}/treo`), sleep(20).then(() => fetch(`${base}/treo`))]);
  assert.deepStrictEqual([a.status, b.status], [504, 200]);
});

test('hàm đang trả dở mà quá giờ thì kết nối bị cắt', async (t) => {
  t.mock.method(console, 'error', () => {});
  const base = await listen(t, [{ name: 'dai', timeoutSeconds: 0.1, fn: (req, res) => res.write('một phần') }]);
  await assert.rejects(async () => (await fetch(`${base}/dai`)).text());
});

test('maxInstances × concurrency: phần dư chờ, chờ lâu quá thì 429', async (t) => {
  let now = 0, most = 0;
  const fn = async (req, res) => { most = Math.max(most, ++now); await sleep(150); now--; res.send('ok'); };
  const base = await listen(t, [{ name: 'it', maxInstances: 2, concurrency: 1, fn }, { name: 'nhieu', concurrency: 1, fn }], { queueMs: 200 });
  const codes = await Promise.all(Array.from({ length: 6 }, async () => (await fetch(`${base}/it`)).status));
  assert.strictEqual(most, 2);
  assert.deepStrictEqual(codes.sort(), [200, 200, 200, 200, 429, 429]);
  most = 0;
  await Promise.all(Array.from({ length: 6 }, () => fetch(`${base}/nhieu`)));
  assert.strictEqual(most, 6);
});

test('hàm lạ được chuyển nguyên vẹn sang bộ hàm thứ hai', async (t) => {
  const second = await listen(t, [{ name: 'b', fn: (req, res) => res.status(201).json({ body: req.body, raw: req.rawBody.length, url: req.originalUrl, ip: req.ip }) }]);
  const base = await listen(t, [{ name: 'a', fn: (req, res) => res.send('a') }], { fallback: second });
  assert.strictEqual(await (await fetch(`${base}/a`)).text(), 'a');
  const r = await fetch(`${base}/b/x?q=1`, { method: 'POST', body: '{"n":1}',
    headers: { 'content-type': 'application/json', 'x-forwarded-for': '6.6.6.6, 203.0.113.7' } });
  assert.strictEqual(r.status, 201);
  assert.deepStrictEqual(await r.json(), { body: { n: 1 }, raw: 7, url: '/x?q=1', ip: '203.0.113.7' });
  assert.strictEqual((await fetch(`${base}/khong-co`)).status, 404);
  const big = await fetch(`${base}/b`, { method: 'POST', body: JSON.stringify({ s: 'x'.repeat(20 << 20) }), headers: { 'content-type': 'application/json' } });
  assert.strictEqual((await big.json()).raw, (20 << 20) + 8);
});
