'use strict';

const assert = require('node:assert');
const { test } = require('node:test');
const { firebaseConfig } = require('../lib/env');

test('the Firebase config carries the default bucket and database when set', () => {
  assert.deepStrictEqual(JSON.parse(firebaseConfig('p', {})), { projectId: 'p' });
  assert.deepStrictEqual(JSON.parse(firebaseConfig('p', { STORAGE_BUCKET: 'b', DATABASE_URL: 'https://d' })),
    { projectId: 'p', storageBucket: 'b', databaseURL: 'https://d' });
});
