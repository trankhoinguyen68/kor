const http = require('node:http');
const fs = require('node:fs');
const path = require('node:path');
const crypto = require('node:crypto');
const { initializeApp } = require('firebase-admin/app');
const { getFirestore, FieldPath, FieldValue } = require('firebase-admin/firestore');
const { encode, decode } = require('./codec');

const { PROJECT_ID, ADMIN_PASSWORD, FIRESTORE_EMULATOR_HOST, FIRESTORE_DATABASE } = process.env;
const PORT = Number(process.env.PORT || 8081);
const PAGE = 50;

// Không cho chạy nếu thiếu cấu hình, tránh lỡ tay nối vào Firestore thật.
if (!FIRESTORE_EMULATOR_HOST) throw new Error('Thiếu FIRESTORE_EMULATOR_HOST (địa chỉ kord)');
if (!PROJECT_ID) throw new Error('Thiếu PROJECT_ID');
if (!ADMIN_PASSWORD || ADMIN_PASSWORD.length < 8) throw new Error('ADMIN_PASSWORD phải từ 8 ký tự');

const app = initializeApp({ projectId: PROJECT_ID });
const db = getFirestore(app, FIRESTORE_DATABASE || '(default)');
db.settings({ useBigInt: true });

const sha = (s) => crypto.createHash('sha256').update(s).digest();
const expected = sha('Basic ' + Buffer.from(`admin:${ADMIN_PASSWORD}`).toString('base64'));
const page = fs.readFileSync(path.join(__dirname, 'public', 'index.html'));

class HttpError extends Error {
  constructor(status, message) { super(message); this.status = status; }
}

// kind: 'col' có số đoạn lẻ, 'doc' có số đoạn chẵn
function checkPath(p, kind) {
  const parts = (p || '').split('/');
  const parity = kind === 'col' ? 1 : 0;
  if (!p || parts.length % 2 !== parity || parts.some((s) => !s || s === '.' || s === '..')) {
    throw new HttpError(400, `Đường dẫn ${kind === 'col' ? 'collection' : 'document'} không hợp lệ: ${p}`);
  }
  return p;
}

async function readBody(req) {
  const chunks = [];
  let size = 0;
  for await (const c of req) {
    size += c.length;
    if (size > 16 * 1024 * 1024) throw new HttpError(413, 'Dữ liệu quá lớn');
    chunks.push(c);
  }
  try {
    return JSON.parse(Buffer.concat(chunks).toString('utf8'));
  } catch {
    throw new HttpError(400, 'JSON không hợp lệ');
  }
}

function toData(raw) {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) throw new HttpError(400, 'Document phải là một object {...}');
  try {
    return decode(raw, db);
  } catch (e) {
    throw new HttpError(400, e.message);
  }
}

const version = (snap) => `${snap.updateTime.seconds}.${snap.updateTime.nanoseconds}`;

async function api(req, url) {
  const q = url.searchParams;
  const route = `${req.method} ${url.pathname}`;

  if (route === 'GET /api/collections') {
    const parent = q.get('doc');
    const cols = parent ? await db.doc(checkPath(parent, 'doc')).listCollections() : await db.listCollections();
    return { collections: cols.map((c) => c.id) };
  }
  if (route === 'GET /api/docs') {
    let query = db.collection(checkPath(q.get('col'), 'col')).orderBy(FieldPath.documentId()).select().limit(PAGE + 1);
    if (q.get('after')) query = query.startAfter(q.get('after'));
    const snap = await query.get();
    return { ids: snap.docs.slice(0, PAGE).map((d) => d.id), more: snap.size > PAGE };
  }
  if (route === 'GET /api/doc') {
    const snap = await db.doc(checkPath(q.get('path'), 'doc')).get();
    if (!snap.exists) return { exists: false };
    return { exists: true, data: encode(snap.data()), version: version(snap) };
  }
  if (route === 'POST /api/doc') {
    const col = db.collection(checkPath(q.get('col'), 'col'));
    const body = await readBody(req);
    const ref = body.id ? db.doc(checkPath(`${col.path}/${body.id}`, 'doc')) : col.doc();
    await ref.create(toData(body.data));
    return { path: ref.path };
  }
  if (route === 'PUT /api/doc') {
    const ref = db.doc(checkPath(q.get('path'), 'doc'));
    const body = await readBody(req);
    const next = toData(body.data);
    const snap = await ref.get();
    if (!snap.exists || version(snap) !== body.version) {
      throw new HttpError(409, 'Document đã bị chỗ khác thay đổi, bấm mở lại rồi sửa');
    }
    // Chỉ ghi field có thay đổi, field không đụng tới giữ nguyên kiểu.
    const before = encode(snap.data());
    const changes = [];
    for (const k of Object.keys(next)) {
      const same = Object.hasOwn(before, k) && JSON.stringify(before[k]) === JSON.stringify(body.data[k]);
      if (!same) changes.push(new FieldPath(k), next[k]);
    }
    for (const k of Object.keys(before)) {
      if (!Object.hasOwn(next, k)) changes.push(new FieldPath(k), FieldValue.delete());
    }
    if (changes.length) await ref.update(...changes, { lastUpdateTime: snap.updateTime });
    return { path: ref.path };
  }
  if (route === 'DELETE /api/doc') {
    await db.doc(checkPath(q.get('path'), 'doc')).delete();
    return {};
  }
  throw new HttpError(404, 'Không có API này');
}

http.createServer(async (req, res) => {
  const send = (status, body, type = 'application/json; charset=utf-8', extra = {}) => {
    res.writeHead(status, {
      'content-type': type,
      'cache-control': 'no-store',
      'x-content-type-options': 'nosniff',
      'x-frame-options': 'DENY',
      ...extra,
    });
    res.end(body);
  };
  if (req.url === '/health') return send(200, 'ok', 'text/plain');
  if (!crypto.timingSafeEqual(sha(req.headers.authorization || ''), expected)) {
    return send(401, 'Cần đăng nhập', 'text/plain; charset=utf-8', { 'www-authenticate': 'Basic realm="kor-admin"' });
  }
  try {
    const url = new URL(req.url, 'http://x');
    if (req.method === 'GET' && url.pathname === '/') return send(200, page, 'text/html; charset=utf-8');
    // Chặn trang web lạ mượn phiên đăng nhập để ghi/xoá dữ liệu (CSRF).
    if (req.method !== 'GET' && req.headers['x-kor-admin'] !== '1') throw new HttpError(403, 'Thiếu header x-kor-admin');
    send(200, JSON.stringify(await api(req, url)));
  } catch (e) {
    if (!e.status) console.error(e);
    send(e.status || 500, JSON.stringify({ error: e.message }));
  }
}).listen(PORT, () => console.log(`Trang quản trị chạy ở cổng ${PORT}`));
