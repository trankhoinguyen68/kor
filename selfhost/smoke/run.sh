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
TUNNEL_TOKEN=khong-dung
ENV
dc() { docker compose -p korsmoke --env-file "$W/env" -f docker-compose.yml -f docker-compose.web.yml --profile functions "$@"; }
finish() {
  code=$?
  [ $code -eq 0 ] || dc logs --tail 60
  docker rm -f korsmoke-cf >/dev/null 2>&1 || true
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

step "hàm thấy IP do Caddy ghi, không tin IP người gọi tự khai"
curl -sk --fail --resolve api.localhost:443:127.0.0.1 -H 'X-Forwarded-For: 6.6.6.6' https://api.localhost/hello > "$W/ip.json"
# địa chỉ của kord là địa chỉ Caddy gọi api từ đó
node -e 'const ip = JSON.parse(require("fs").readFileSync(process.argv[1])).ip.replace("::ffff:", ""); console.log("req.ip =", ip, "| caddy =", process.argv[2]); if (ip === "6.6.6.6" || process.argv[2].split(" ").includes(ip)) process.exit(1)' \
  "$W/ip.json" "$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}} {{end}}' "$(dc ps -q kord)")"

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

step "query trong transaction"
dc exec -T api node -e '
  const { initializeApp } = require("firebase-admin/app");
  const { getFirestore } = require("firebase-admin/firestore");
  initializeApp();
  const db = getFirestore(), c = db.collection("seq");
  const next = () => db.runTransaction(async (tx) => {
    const last = await tx.get(c.orderBy("no", "desc").limit(1));
    tx.set(c.doc(), { no: last.empty ? 1 : last.docs[0].get("no") + 1 });
  });
  Promise.all(Array.from({ length: 4 }, next)).then(async () => {
    const nos = (await c.orderBy("no").get()).docs.map((d) => d.get("no")).join();
    if (nos !== "1,2,3,4") throw new Error("trùng số: " + nos);
  }).then(() => process.exit(0), (e) => { console.error(e); process.exit(1); });
'

step "chép cả database (kể cả subcollection)"
dc exec -T api node -e '
  const { initializeApp } = require("firebase-admin/app");
  const { getFirestore } = require("firebase-admin/firestore");
  initializeApp();
  getFirestore().doc("cha/c1/con/d1/chau/g1").set({ x: 1 }).then(() => process.exit(0), () => process.exit(1));
'
# chưa có Firestore thật để làm nguồn: lấy chính kord làm nguồn
dc run --rm -T -e FIRESTORE_EMULATOR_HOST=kord:6565 --entrypoint kor kord import -all -kor kord:6565 -project demo-kor
dc run --rm -T -e FIRESTORE_EMULATOR_HOST=kord:6565 --entrypoint kor kord verify -all -kor kord:6565 -project demo-kor
dc run --rm -T --entrypoint kor kord stats

step "index"
kor() { dc run --rm -T -v "$PWD/selfhost/smoke/firestore.indexes.json:/indexes.json:ro" --entrypoint kor kord "$@"; }
kor index apply -file /indexes.json -all
kor index backfill
kor index list

notes() { dc exec -T api node -e '
  const { initializeApp } = require("firebase-admin/app");
  const { getFirestore, FieldValue } = require("firebase-admin/firestore");
  initializeApp();
  const db = getFirestore(), notes = db.collection("notes");
  const triggered = async (id) => {
    for (let i = 0; i < 60; i++) {
      if ((await notes.doc(id).get()).get("length") === 3) return;
      await new Promise((r) => setTimeout(r, 500));
    }
    throw new Error("trigger không chạy cho notes/" + id);
  };
  (async () => { '"$1"' })().then(() => process.exit(0), (e) => { console.error(e); process.exit(1); });
'; }

step "sao lưu và khôi phục"
notes 'await notes.doc("cu").set({ text: "abc" }); await triggered("cu");'
dc exec -T postgres pg_dump -U kor --clean --if-exists -f /tmp/backup.sql kor
dc cp postgres:/tmp/backup.sql "$W/backup.sql"
admin -X DELETE 'http://127.0.0.1:8081/api/doc?path=things/d1' >/dev/null
dc stop kord triggers api admin caddy
dc cp "$W/backup.sql" postgres:/tmp/restore.sql
dc exec -T postgres psql -U kor -d kor -q -v ON_ERROR_STOP=1 -f /tmp/restore.sql >/dev/null
dc start kord triggers api admin caddy
for i in $(seq 1 30); do admin 'http://127.0.0.1:8081/api/doc?path=things/d1' 2>/dev/null | grep -q '"v":1' && break; sleep 2; done
admin 'http://127.0.0.1:8081/api/doc?path=things/d1' | grep -q '"v":1'

step "khôi phục sang PostgreSQL mới: trigger không chạy lại, và vẫn chạy cho dữ liệu mới"
dc down -v
dc up -d --wait postgres
dc cp "$W/backup.sql" postgres:/tmp/restore.sql
dc exec -T postgres psql -U kor -d kor -q -v ON_ERROR_STOP=1 -f /tmp/restore.sql >/dev/null
dc up -d
for i in $(seq 1 30); do dc logs triggers | grep -q 'kor-functions started' && break; sleep 2; done
sleep 5
# Bỏ dấu vết của trigger ở note cũ, rồi ghi đủ nhiều để số transaction vượt qua
# mọi số trong bản sao lưu: trigger mà chạy lại thì "length" sẽ hiện ra.
notes '
  await notes.doc("cu").update({ length: FieldValue.delete() });
  for (let i = 0; i < 1500; i++) await db.doc("dem/x").set({ i });
  await notes.doc("moi").set({ text: "xyz" });
  await triggered("moi");
  if ((await notes.doc("cu").get()).get("length") !== undefined) throw new Error("trigger chạy lại trên dữ liệu cũ");
'

step "Cloudflare Tunnel: một proxy HTTPS đóng vai Cloudflare và cloudflared"
tunnel() { dc -f docker-compose.tunnel.yml "$@"; }
tunnel up -d kord caddy api triggers
if docker port "$(tunnel ps -q kord)" | grep -E '^(80|443)/'; then echo "vẫn còn mở cổng 80/443"; exit 1; fi
cat > "$W/cf.Caddyfile" <<'CF'
localhost, api.localhost {
	tls internal
	reverse_proxy kord:80 {
		header_up CF-Connecting-IP 203.0.113.9
	}
}
CF
docker run -d --name korsmoke-cf --network korsmoke_default -p 443:443 -v "$W/cf.Caddyfile:/etc/caddy/Caddyfile:ro" caddy:2-alpine >/dev/null
hello() { curl -sk --fail --resolve api.localhost:443:127.0.0.1 -H 'X-Forwarded-For: 6.6.6.6' -H 'CF-Connecting-IP: 6.6.6.6' https://api.localhost/hello; }
for i in $(seq 1 30); do hello >/dev/null && break; sleep 2; done
hello | grep -q '"ip":"203.0.113.9"'
sleep 5
node selfhost/smoke/browser.cjs "$W/b.js"

step "TẤT CẢ ĐỀU QUA"
