'use strict';

const assert = require('node:assert');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { createRequire } = require('node:module');
const { test } = require('node:test');
const { firebaseConfig } = require('../lib/env');

test('the Firebase config carries the default bucket and database when set', () => {
  assert.deepStrictEqual(JSON.parse(firebaseConfig('p', {})), { projectId: 'p' });
  assert.deepStrictEqual(JSON.parse(firebaseConfig('p', { STORAGE_BUCKET: 'b', DATABASE_URL: 'https://d' })),
    { projectId: 'p', storageBucket: 'b', databaseURL: 'https://d' });
});

test('the emulator variable is there for the SDK and hidden from the code', (t) => {
  const { hideEmulatorHost } = require('../lib/env');
  const env = { FIRESTORE_EMULATOR_HOST: 'kord:6565' };
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'korenv-'));
  t.after(() => fs.rmSync(dir, { recursive: true }));
  const mod = (name, src) => {
    fs.mkdirSync(path.join(dir, 'node_modules', name), { recursive: true });
    fs.writeFileSync(path.join(dir, 'node_modules', name, 'index.js'), src);
  };
  mod('firebase-admin/firestore', '');
  const req = createRequire(path.join(dir, 'index.js'));

  assert.strictEqual(hideEmulatorHost(req, env), false);
  assert.strictEqual(env.FIRESTORE_EMULATOR_HOST, 'kord:6565');

  mod('@google-cloud/firestore', 'exports.Firestore = class { constructor(env) { this.env = env; this.validateAndApplySettings(1); } validateAndApplySettings(n) { this.host = this.env.FIRESTORE_EMULATOR_HOST + n; } }');
  const fresh = createRequire(path.join(dir, 'other.js'));
  assert.strictEqual(hideEmulatorHost(fresh, env), true);
  assert.strictEqual('FIRESTORE_EMULATOR_HOST' in env, false);
  const { Firestore } = fresh('@google-cloud/firestore');
  for (let i = 0; i < 2; i++) assert.strictEqual(new Firestore(env).host, 'kord:65651');
  assert.strictEqual('FIRESTORE_EMULATOR_HOST' in env, false);
  assert.strictEqual(hideEmulatorHost(fresh, {}), true);
});
