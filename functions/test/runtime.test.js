'use strict';
const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { Runtime } = require('../lib/runtime');

const minute = (iso) => Math.floor(Date.parse(iso) / 60000);

function runtime(t, functions, state) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'korfn-'));
  t.after(() => fs.rmSync(dir, { recursive: true }));
  const stateFile = path.join(dir, 'state.json');
  if (state) fs.writeFileSync(stateFile, JSON.stringify(state));
  const rt = new Runtime({ feedUrl: 'http://127.0.0.1:1', stateFile, project: 'p', functions, triggers: false, log() {} });
  rt.state.lastFired ||= {};
  rt.state.inflight ||= {};
  return { rt, saved: () => JSON.parse(fs.readFileSync(stateFile, 'utf8')) };
}
const job = (name, schedule, fn, extra) => ({ name, type: 'schedule', schedule, timeZone: 'UTC', retryCount: 0, fn, ...extra });

test('a hung job fails at its timeout and frees its next slot', async (t) => {
  let runs = 0;
  const { rt } = runtime(t, [job('hung', '* * * * *', () => { runs++; return new Promise(() => {}); }, { timeoutSeconds: 0.05 })]);
  rt.tick(new Date('2026-01-01T00:00:10Z'));
  rt.tick(new Date('2026-01-01T00:01:10Z')); // still running: skipped
  await Promise.all(rt.active);
  assert.strictEqual(rt.metrics.failures, 1);
  rt.tick(new Date('2026-01-01T00:02:10Z'));
  await Promise.all(rt.active);
  assert.strictEqual(runs, 2);
});

test('a hung trigger fails at its timeout', async (t) => {
  const { rt } = runtime(t, []);
  await rt.invoke({ name: 'x', fn: () => new Promise(() => {}), timeoutSeconds: 0.05 }, { document: 'a/b' });
  assert.strictEqual(rt.metrics.failures, 1);
});

test('slots missed while stopped run once; older ones and repeats do not', async (t) => {
  const ran = [];
  const jobs = [
    job('nightly', '0 1 * * *', (q, s) => { ran.push('nightly'); s.end(); }),
    job('often', 'every 5 minutes', (q, s) => { ran.push('often'); s.end(); }),
    job('old', '0 22 * * *', (q, s) => { ran.push('old'); s.end(); }),
  ];
  const { rt, saved } = runtime(t, jobs, { lastTick: minute('2026-01-01T21:00:00Z') });
  rt.tick(new Date('2026-01-02T01:12:30Z'));
  rt.tick(new Date('2026-01-02T01:12:40Z'));
  await Promise.all(rt.active);
  assert.deepStrictEqual(ran, ['nightly', 'often']);
  assert.deepStrictEqual(saved().inflight, {});
  const fresh = runtime(t, jobs);
  fresh.rt.tick(new Date('2026-01-02T01:12:30Z'));
  assert.strictEqual(fresh.rt.active.size, 0, 'a new install has missed nothing');
});

test('an interrupted run starts again once, and a stop waits for it', async (t) => {
  let done = 0;
  let begun;
  const started = new Promise((r) => { begun = r; });
  const { rt, saved } = runtime(t,
    [job('import', '0 0 30 2 *', (q, s) => { begun(); setTimeout(() => { done++; s.end(); }, 100); })],
    { inflight: { import: '2026-01-01T00:00:00.000Z', gone: '2026-01-01T00:00:00.000Z' } });
  const running = rt.start();
  await started;
  assert.deepStrictEqual(saved().inflight, {});
  rt.stop();
  await running;
  assert.strictEqual(done, 1);
});
