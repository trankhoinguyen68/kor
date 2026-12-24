'use strict';
// Cần: npm install trong selfhost/example-functions và selfhost/https-host,
// một Firestore ở FIRESTORE_EMULATOR_HOST, và PROJECT_ID.
const test = require('node:test');
const assert = require('node:assert');
const path = require('node:path');
const { createRequire } = require('node:module');
const { createApp, load, setDefaultEnv, SERVABLE } = require('./server');
const { discover } = require('../../functions/lib/discover');

const source = path.resolve(__dirname, '../example-functions');
const req = createRequire(path.join(source, 'package.json'));

test('onRequest và onCall chạy được ngoài Cloud Functions', async (t) => {
  assert.ok(process.env.FIRESTORE_EMULATOR_HOST, 'cần FIRESTORE_EMULATOR_HOST');
  setDefaultEnv(process.env.PROJECT_ID);
  const all = discover(await load(source));
  const served = all.filter((f) => f.type === 'unsupported' && SERVABLE.has(f.kind));
  assert.deepStrictEqual(served.map((f) => f.name).sort(), ['addNote', 'group-boom', 'group-ping', 'hello', 'whoAmI']);

  const server = createApp(served).listen(0);
  t.after(async () => {
    server.close();
    await req('firebase-admin/firestore').getFirestore().terminate();
  });
  const base = `http://127.0.0.1:${server.address().port}`;

  const hello = await (await fetch(`${base}/hello/a/b?q=1`, {
    method: 'POST', headers: { 'content-type': 'application/json' }, body: '{"x":1}',
  })).json();
  const { ip: direct, ...rest } = hello;
  assert.deepStrictEqual(rest, { url: '/a/b?q=1', path: '/a/b', q: '1', body: { x: 1 }, raw: 7 });
  assert.match(direct, /127\.0\.0\.1$/);
  // Sau một lớp proxy, req.ip là địa chỉ proxy đó ghi vào, không phải cái người gọi tự khai.
  const behind = await (await fetch(`${base}/hello`, { headers: { 'x-forwarded-for': '6.6.6.6, 203.0.113.7' } })).json();
  assert.strictEqual(behind.ip, '203.0.113.7');
  assert.strictEqual(await (await fetch(`${base}/group-ping`)).text(), 'pong');
  t.mock.method(console, 'error', () => {});
  assert.strictEqual((await fetch(`${base}/group-boom`)).status, 500);
  assert.strictEqual((await fetch(`${base}/group-ping`)).status, 200);
  assert.strictEqual((await fetch(`${base}/onNote`)).status, 404);

  const preflight = await fetch(`${base}/addNote`, {
    method: 'OPTIONS', headers: { origin: 'https://example.com', 'access-control-request-method': 'POST' },
  });
  assert.strictEqual(preflight.status, 204);

  const call = async (name, data, headers = {}) => {
    const r = await fetch(`${base}/${name}`, {
      method: 'POST', headers: { 'content-type': 'application/json', ...headers }, body: JSON.stringify({ data }),
    });
    return { status: r.status, ...(await r.json()) };
  };
  const added = await call('addNote', { text: 'chào' });
  assert.strictEqual(added.status, 200);
  const note = await req('firebase-admin/firestore').getFirestore().doc(`notes/${added.result.id}`).get();
  assert.strictEqual(note.get('text'), 'chào');
  assert.strictEqual((await call('addNote', {})).error.status, 'INVALID_ARGUMENT');
  assert.strictEqual((await call('whoAmI', null)).status, 401);

  // Token tự chế không chữ ký phải bị từ chối.
  const b64 = (o) => Buffer.from(JSON.stringify(o)).toString('base64url');
  const fake = `${b64({ alg: 'none' })}.${b64({ sub: 'admin', aud: process.env.PROJECT_ID })}.`;
  assert.strictEqual((await call('whoAmI', null, { authorization: `Bearer ${fake}` })).status, 401);
});
