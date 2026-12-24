#!/usr/bin/env bash
# Dựng cả bộ Docker bằng functions ví dụ rồi gọi thử. Dùng project compose riêng
# (korsmoke) nên không đụng dữ liệu của bộ đang chạy, nhưng dùng chung cổng.
#
#   FIREBASE_NODE_MODULES=/đường/dẫn/node_modules selfhost/smoke/run.sh
#
# node_modules đó cần: firebase esbuild playwright (đã cài Chromium).
set -euo pipefail
: "${FIREBASE_NODE_MODULES:?trỏ tới node_modules có firebase, esbuild, playwright}"
cd "$(dirname "$0")/../.."
W=$(mktemp -d)
cat > "$W/env" <<ENV
PROJECT_ID=demo-kor
FIRESTORE_DATABASE=appdb
ADMIN_PASSWORD=smoke-test-pass
POSTGRES_PASSWORD=smokepg
WEB_ORIGINS=https://example.test
FIRESTORE_DOMAIN=localhost
API_DOMAIN=api.localhost
RULES_FILE=./selfhost/smoke/firestore.rules
ENV
dc() { docker compose -p korsmoke --env-file "$W/env" -f docker-compose.yml -f docker-compose.web.yml --profile functions "$@"; }
finish() {
  code=$?
  [ $code -eq 0 ] || dc logs --tail 60
  dc down -v >/dev/null 2>&1 || true
  rm -rf "$W"
  exit $code
}
trap finish EXIT
step() { echo "== $*"; }
admin() { curl -sS --fail -u admin:smoke-test-pass -H 'x-kor-admin: 1' "$@"; }

step "build và chạy"
dc up -d --build
for i in $(seq 1 60); do admin http://127.0.0.1:8081/api/collections >/dev/null 2>&1 && break; sleep 2; done
for i in $(seq 1 30); do dc logs triggers | grep -q 'kor-functions started' && break; sleep 2; done
sleep 5   # chờ triggers đăng ký collection xong

step "trang quản trị"
test "$(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:8081/)" = 401
admin -d '{"id":"d1","data":{"v":1}}' 'http://127.0.0.1:8081/api/doc?col=things' >/dev/null
admin 'http://127.0.0.1:8081/api/doc?path=things/d1' | grep -q '"v":1'

step "onRequest"
curl -sS --fail http://127.0.0.1:8080/hello | grep -q '"path":"/"'

step "trình duyệt: callable, trigger, realtime, rules"
"$FIREBASE_NODE_MODULES/.bin/esbuild" selfhost/smoke/page.mjs --bundle --format=iife --platform=browser \
  --log-level=warning --outfile="$W/b.js" --resolve-extensions=.mjs,.js --alias:firebase="$FIREBASE_NODE_MODULES/firebase"
node selfhost/smoke/browser.cjs "$W/b.js"
admin 'http://127.0.0.1:8081/api/doc?path=public/from-web' | grep -q '"ok":true'

step "recursiveDelete xoá cả subcollection"
dc exec -T api node -e '
  const { initializeApp } = require("firebase-admin/app");
  const { getFirestore } = require("firebase-admin/firestore");
  initializeApp();
  const db = getFirestore();
  (async () => {
    for (const p of ["users/u1", "users/u1/posts/p1", "users/u1/posts/p1/likes/l1", "keep/k"]) await db.doc(p).set({ x: 1 });
    await db.recursiveDelete(db.doc("users/u1"));
    await db.collection("Coll").doc("Abc").set({ x: 1 });
    await db.recursiveDelete(db.collection("Coll"));
    for (const p of ["users/u1", "users/u1/posts/p1", "users/u1/posts/p1/likes/l1", "Coll/Abc"])
      if ((await db.doc(p).get()).exists) throw new Error("còn sót " + p);
    if (!(await db.doc("keep/k").get()).exists) throw new Error("xoá nhầm keep/k");
  })().then(() => process.exit(0), (e) => { console.error(e); process.exit(1); });
'

step "index"
kor() { dc run --rm -T -v "$PWD/selfhost/smoke/firestore.indexes.json:/indexes.json:ro" --entrypoint kor kord "$@"; }
kor index apply -file /indexes.json -all
kor index backfill
kor index list

step "sao lưu và khôi phục"
dc exec -T postgres pg_dump -U kor --clean --if-exists -f /tmp/backup.sql kor
dc cp postgres:/tmp/backup.sql "$W/backup.sql"
admin -X DELETE 'http://127.0.0.1:8081/api/doc?path=things/d1' >/dev/null
dc stop kord triggers api admin caddy
dc cp "$W/backup.sql" postgres:/tmp/restore.sql
dc exec -T postgres psql -U kor -d kor -q -v ON_ERROR_STOP=1 -f /tmp/restore.sql >/dev/null
dc start kord triggers api admin caddy
for i in $(seq 1 30); do admin 'http://127.0.0.1:8081/api/doc?path=things/d1' 2>/dev/null | grep -q '"v":1' && break; sleep 2; done
admin 'http://127.0.0.1:8081/api/doc?path=things/d1' | grep -q '"v":1'

step "TẤT CẢ ĐỀU QUA"
