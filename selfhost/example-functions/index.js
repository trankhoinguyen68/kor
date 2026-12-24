// Ví dụ để thử. Thay bằng thư mục functions của dự án qua biến FUNCTIONS_DIR.
const { initializeApp } = require('firebase-admin/app');
const { getFirestore, FieldValue } = require('firebase-admin/firestore');
const { onRequest, onCall, HttpsError } = require('firebase-functions/v2/https');
const { onDocumentCreated } = require('firebase-functions/v2/firestore');
const { onSchedule } = require('firebase-functions/v2/scheduler');

initializeApp();
const db = getFirestore();

exports.hello = onRequest({ cors: true }, async (req, res) => {
  res.json({ url: req.originalUrl, path: req.path, q: req.query.q ?? null, body: req.body ?? null, raw: req.rawBody?.length ?? 0, ip: req.ip });
});

exports.addNote = onCall(async (request) => {
  const text = request.data?.text;
  if (typeof text !== 'string' || !text) throw new HttpsError('invalid-argument', 'Thiếu text');
  const ref = await db.collection('notes').add({ text, at: FieldValue.serverTimestamp() });
  return { id: ref.id };
});

exports.whoAmI = onCall((request) => {
  if (!request.auth) throw new HttpsError('unauthenticated', 'Chưa đăng nhập');
  return { uid: request.auth.uid };
});

exports.group = {
  ping: onRequest((req, res) => res.send('pong')),
  boom: onRequest(async () => { throw new Error('thử lỗi'); }),
};

exports.onNote = onDocumentCreated('notes/{id}', (event) =>
  event.data.ref.update({ length: event.data.get('text').length }));

exports.nightly = onSchedule('every day 02:00', () => console.log('nightly'));
