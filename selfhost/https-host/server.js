'use strict';
// Phục vụ các hàm onRequest / onCall của một thư mục functions Firebase,
// phần mà kor-functions không chạy. Code functions không phải sửa.
//
//   node server.js <thư mục functions>      (biến PROJECT_ID bắt buộc)
//
// Hàm "abc" nằm ở /abc, hàm gom nhóm { api: { abc } } nằm ở /api-abc.

const path = require('node:path');
const { createRequire } = require('node:module');
const express = require('express');
const discoverPath = process.env.KOR_DISCOVER || '../../functions/lib/discover';
const { discover } = require(discoverPath);
const libDir = path.dirname(require.resolve(discoverPath));
const { loadModule } = require(path.join(libDir, 'load'));
const { firebaseConfig } = require(path.join(libDir, 'env'));

const SERVABLE = new Set(['https', 'callable', 'v1:https', 'v1:callable']);

function setDefaultEnv(project) {
  process.env.GCLOUD_PROJECT ||= project;
  process.env.GOOGLE_CLOUD_PROJECT ||= project;
  process.env.FIREBASE_CONFIG ||= firebaseConfig(project);
  process.env.FUNCTIONS_CONTROL_API ||= 'false';
}

function load(source) {
  const req = createRequire(path.join(source, 'package.json'));
  return loadModule(req, path.resolve(source, req('./package.json').main || 'index.js'));
}

function createApp(functions, { limit = '10mb' } = {}) {
  const app = express();
  app.disable('x-powered-by');
  // Như Cloud Functions: req.ip là người gọi, không phải reverse proxy đứng trước.
  // TRUST_PROXY = số lớp proxy (mặc định 1, là Caddy).
  app.set('trust proxy', Number(process.env.TRUST_PROXY ?? 1));
  // Giống Cloud Functions: req.body đã phân tích sẵn, req.rawBody là bytes gốc.
  const verify = (req, _res, buf) => { req.rawBody = buf; };
  app.use(express.json({ limit, verify, type: ['application/json', 'application/*+json'] }));
  app.use(express.urlencoded({ extended: true, limit, verify }));
  app.use(express.text({ limit, verify, type: 'text/*' }));
  app.use(express.raw({ limit, verify, type: () => true }));
  app.get('/__health', (_req, res) => res.send('ok'));
  for (const { name, fn } of functions) {
    // Lỗi trong một hàm chỉ làm hỏng request đó, không làm sập server.
    app.use(`/${name}`, (req, res, next) => {
      // Trên Cloud Functions, đường dẫn hàm thấy không có tên hàm ở đầu.
      req.originalUrl = req.url;
      req.baseUrl = '';
      Promise.resolve().then(() => fn(req, res)).catch(next);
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
  const server = createApp(served).listen(port, () => console.log(`HTTPS functions ở cổng ${port}`));
  for (const sig of ['SIGTERM', 'SIGINT']) process.on(sig, () => server.close(() => process.exit(0)));
}

if (require.main === module) main().catch((e) => { console.error(e); process.exit(1); });
module.exports = { createApp, load, setDefaultEnv, SERVABLE };
