'use strict';

const assert = require('node:assert');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { createRequire } = require('node:module');
const { test } = require('node:test');
const { loadModule } = require('../lib/load');

test('loads CommonJS, and ES modules that use top-level await', async (t) => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'kor-load-'));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  fs.writeFileSync(path.join(dir, 'a.js'), 'exports.a = 1;');
  fs.writeFileSync(path.join(dir, 'dep.mjs'), 'export const b = await Promise.resolve(2);');
  fs.writeFileSync(path.join(dir, 'b.mjs'), "export { b } from './dep.mjs';");
  const req = createRequire(path.join(dir, 'package.json'));
  assert.strictEqual((await loadModule(req, path.join(dir, 'a.js'))).a, 1);
  assert.strictEqual((await loadModule(req, path.join(dir, 'b.mjs'))).b, 2);
});
