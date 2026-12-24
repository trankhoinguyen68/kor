// Đổi kiểu dữ liệu Firestore <-> JSON để sửa bằng tay mà không mất kiểu.
// Firestore cấm tên field dạng __xxx__ nên các thẻ dưới đây không đụng dữ liệu thật.
const { Timestamp, GeoPoint, DocumentReference, FieldValue } = require('firebase-admin/firestore');

function encode(v) {
  if (typeof v === 'bigint') {
    return Number.isSafeInteger(Number(v)) ? Number(v) : { __int__: String(v) };
  }
  if (typeof v === 'number') {
    if (Object.is(v, -0)) return { __double__: '-0' };
    return Number.isFinite(v) ? v : { __double__: String(v) };
  }
  if (v === null || typeof v !== 'object') return v;
  if (v instanceof Timestamp) {
    const base = new Date(v.seconds * 1000).toISOString().slice(0, 19);
    return { __time__: `${base}.${String(v.nanoseconds).padStart(9, '0')}Z` };
  }
  if (v instanceof GeoPoint) return { __geo__: [v.latitude, v.longitude] };
  if (v instanceof DocumentReference) return { __ref__: v.path };
  if (Buffer.isBuffer(v)) return { __bytes__: v.toString('base64') };
  if (Array.isArray(v)) return v.map(encode);
  if (v.constructor && v.constructor.name === 'VectorValue') return { __vector__: v.toArray() };
  return Object.fromEntries(Object.entries(v).map(([k, x]) => [k, encode(x)]));
}

function parseTime(s) {
  const m = /^(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d)(?:\.(\d{1,9}))?(Z|[+-]\d\d:\d\d)$/.exec(s);
  const ms = m && Date.parse(m[1] + m[3]);
  if (!m || Number.isNaN(ms)) throw new Error(`Thời gian sai định dạng: ${s}`);
  return new Timestamp(ms / 1000, Number((m[2] || '').padEnd(9, '0')));
}

function decode(v, db) {
  if (v === null || typeof v !== 'object') return v;
  if (Array.isArray(v)) return v.map((x) => decode(x, db));
  const keys = Object.keys(v);
  if (keys.length === 1) {
    const x = v[keys[0]];
    switch (keys[0]) {
      case '__int__': return BigInt(x);
      case '__double__': return Number(x);
      case '__time__': return parseTime(x);
      case '__geo__': return new GeoPoint(x[0], x[1]);
      case '__ref__': return db.doc(x);
      case '__bytes__': return Buffer.from(x, 'base64');
      case '__vector__': return FieldValue.vector(x);
    }
  }
  return Object.fromEntries(keys.map((k) => [k, decode(v[k], db)]));
}

module.exports = { encode, decode };
