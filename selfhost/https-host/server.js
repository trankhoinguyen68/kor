'use strict';
// Phục vụ các hàm onRequest / onCall của một thư mục functions Firebase,
// phần mà kor-functions không chạy. Code functions không phải sửa.
//
//   node server.js <thư mục functions>      (biến PROJECT_ID bắt buộc)
//
// Hàm "abc" nằm ở /abc, hàm gom nhóm { api: { abc } } nằm ở /api-abc.

const http = require('node:http');
const path = require('node:path');
const { createRequire } = require('node:module');
const express = require('express');
const discoverPath = process.env.KOR_DISCOVER || '../../functions/lib/discover';
const { discover } = require(discoverPath);
const libDir = path.dirname(require.resolve(discoverPath));
const { loadModule } = require(path.join(libDir, 'load'));
const { firebaseConfig, hideEmulatorHost } = require(path.join(libDir, 'env'));

const SERVABLE = new Set(['https', 'callable', 'v1:https', 'v1:callable']);

function setDefaultEnv(project) {
  process.env.GCLOUD_PROJECT ||= project;
  process.env.GOOGLE_CLOUD_PROJECT ||= project;
  process.env.FIREBASE_CONFIG ||= firebaseConfig(project);
  process.env.FUNCTIONS_CONTROL_API ||= 'false';
}

function load(source) {
  const req = createRequire(path.join(source, 'package.json'));
  if (!hideEmulatorHost(req)) console.warn('Bản SDK Firestore lạ: hàm vẫn thấy biến FIRESTORE_EMULATOR_HOST');
  return loadModule(req, path.resolve(source, req('./package.json').main || 'index.js'));
}

// Như Cloud Functions: hàm khai maxInstances thì chỉ chạy cùng lúc ngần ấy ×
// concurrency request, số còn lại chờ một chút rồi nhận 429.
const QUEUE_MS = 10_000;
function gate({ maxInstances, concurrency = 80 }, waitMs) {
  const max = maxInstances ? maxInstances * concurrency : Infinity;
  const waiting = [];
  let running = 0;
  const leave = () => {
    running--;
    const next = waiting.shift();
    if (next) next();
  };
  const enter = () => new Promise((resolve) => {
    const go = () => { clearTimeout(timer); running++; resolve(leave); };
    const timer = running >= max && setTimeout(() => {
      waiting.splice(waiting.indexOf(go), 1);
      resolve(null);
    }, waitMs);
    if (timer) waiting.push(go);
    else go();
  });
  return enter;
}

// Chuyển nguyên request sang bộ hàm khác (ứng dụng thứ hai dùng chung tên miền).
function forward(target, req, res, next) {
  const out = http.request(new URL(req.url, target), { method: req.method, headers: req.headers }, (r) => {
    res.writeHead(r.statusCode, r.headers);
    r.pipe(res);
    r.on('error', () => res.destroy());
  });
  out.on('error', (e) => (res.headersSent ? res.destroy() : next(Object.assign(e, { status: 502 }))));
  res.on('close', () => out.destroy());
  req.pipe(out);
}

function createApp(functions, { limit = '32mb', fallback = '', queueMs = QUEUE_MS } = {}) {
  const app = express();
  app.disable('x-powered-by');
  // Như Cloud Functions: req.ip là người gọi, không phải reverse proxy đứng trước.
  // TRUST_PROXY = số lớp proxy (mặc định 1, là Caddy).
  app.set('trust proxy', Number(process.env.TRUST_PROXY ?? 1));
  app.get('/__health', (_req, res) => res.send('ok'));
  if (fallback) {
    const mine = new Set(functions.map((f) => f.name));
    app.use((req, res, next) => {
      if (mine.has(req.path.split('/')[1])) next();
      else forward(fallback, req, res, next);
    });
  }
  // Giống Cloud Functions: req.body đã phân tích sẵn, req.rawBody là bytes gốc.
  const verify = (req, _res, buf) => { req.rawBody = buf; };
  app.use(express.json({ limit, verify, type: ['application/json', 'application/*+json'] }));
  app.use(express.urlencoded({ extended: true, limit, verify }));
  app.use(express.text({ limit, verify, type: 'text/*' }));
  app.use(express.raw({ limit, verify, type: () => true }));
  for (const { name, fn, timeoutSeconds = 60, ...limits } of functions) {
    const enter = gate(limits, queueMs);
    // Lỗi trong một hàm chỉ làm hỏng request đó, không làm sập server.
    app.use(`/${name}`, async (req, res, next) => {
      const leave = await enter();
      if (!leave) return res.status(429).send('Quá nhiều request cùng lúc');
      if (res.destroyed) return leave();
      // Quá timeoutSeconds: trả 504 như Cloud Functions. Code của hàm không bị
      // ngắt giữa chừng được, nhưng không còn giữ chỗ của request khác.
      const timer = setTimeout(() => {
        console.error(`${name}: quá ${timeoutSeconds}s`);
        if (res.headersSent) res.destroy();
        else res.status(504).send('Hàm chạy quá lâu');
      }, timeoutSeconds * 1000);
      res.on('close', () => { clearTimeout(timer); leave(); });
      // Trên Cloud Functions, đường dẫn hàm thấy không có tên hàm ở đầu.
      req.originalUrl = req.url;
      req.baseUrl = '';
      return Promise.resolve().then(() => fn(req, res)).catch(next);
    });
  }
  app.use((_req, res) => res.status(404).send('Không có hàm này'));
  app.use((err, _req, res, _next) => {
    console.error(err);
    if (!res.headersSent) res.status(err.status || 500).send('Lỗi server');
  });
  return app;
}

async function main() {
  const source = path.resolve(process.argv[2] || '.');
  const project = process.env.PROJECT_ID;
  if (!project) throw new Error('Thiếu PROJECT_ID');
  setDefaultEnv(project);
  const all = discover(await load(source));
  const served = all.filter((f) => f.type === 'unsupported' && SERVABLE.has(f.kind));
  for (const f of all) {
    if (served.includes(f)) console.log(`✓ /${f.name}  (${f.kind})`);
    else console.log(`- ${f.name}: không phục vụ ở đây (${f.type === 'unsupported' ? f.kind : f.type})`);
  }
  const port = Number(process.env.PORT || 8080);
  const server = createApp(served, { fallback: process.env.API_FALLBACK_URL }).listen(port, () => console.log(`HTTPS functions ở cổng ${port}`));
  // Caddy giữ kết nối rảnh tới 2 phút; đóng trước nó thì có request rơi vào kết nối vừa đóng.
  server.keepAliveTimeout = 620_000;
  for (const sig of ['SIGTERM', 'SIGINT']) {
    process.on(sig, () => {
      server.close(() => process.exit(0));
      setTimeout(() => process.exit(0), 50_000).unref();
    });
  }
}

if (require.main === module) main().catch((e) => { console.error(e); process.exit(1); });
module.exports = { createApp, load, setDefaultEnv, SERVABLE };
