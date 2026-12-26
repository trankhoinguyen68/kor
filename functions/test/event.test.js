'use strict';

const assert = require('node:assert');
const { test } = require('node:test');
const { buildEvent, parseName } = require('../lib/runtime');

test('names the document in source when a side is missing', () => {
  const name = 'projects/p/databases/(default)/documents/posts/p1';
  const doc = { name, fields: {} };
  const source = (before, after) =>
    buildEvent({ eventType: 't' }, { xid: 1, seq: 0, at: '2026-01-01T00:00:00Z' }, parseName(name), before, after).source;
  assert.strictEqual(source(null, doc), name);
  assert.strictEqual(source(doc, null), name);
  assert.strictEqual(source(doc, doc), '//firestore.googleapis.com/projects/p/databases/(default)');
});
