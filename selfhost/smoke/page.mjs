// Web SDK Firebase nguyên bản, chạy trong trình duyệt, gọi vào bộ Docker qua Caddy.
import { initializeApp } from 'firebase/app';
import { initializeFirestore, collection, doc, onSnapshot, setDoc } from 'firebase/firestore';
import { getFunctions, httpsCallable } from 'firebase/functions';

const within = (promise, what) => Promise.race([
  promise,
  new Promise((_, reject) => setTimeout(() => reject(new Error(`quá giờ: ${what}`)), 30000)),
]);

window.smoke = async () => {
  const app = initializeApp({ projectId: 'demo-kor', apiKey: 'x', appId: 'x' });
  const db = initializeFirestore(app, { host: 'localhost', ssl: true });
  const named = initializeFirestore(app, { host: 'localhost', ssl: true }, 'appdb');
  const api = getFunctions(app, 'https://api.localhost');

  // callable -> Kor -> trigger -> realtime quay về trình duyệt
  const seen = new Promise((resolve, reject) => {
    onSnapshot(collection(db, 'notes'), (snap) => {
      if (snap.docs.some((d) => d.data().text === 'hello' && d.data().length === 5)) resolve();
    }, reject);
  });
  const added = await within(httpsCallable(api, 'addNote')({ text: 'hello' }), 'gọi addNote');
  if (!added.data.id) throw new Error('addNote không trả id');
  await within(seen, 'trigger onNote + onSnapshot');

  await within(setDoc(doc(named, 'public', 'from-web'), { ok: true }), 'ghi vào database appdb');

  const denied = await within(setDoc(doc(db, 'private', 'x'), { a: 1 }), 'rules từ chối')
    .then(() => 'ghi được', (e) => e.code);
  if (denied !== 'permission-denied') throw new Error(`rules phải chặn, lại ra: ${denied}`);
  return 'ok';
};
