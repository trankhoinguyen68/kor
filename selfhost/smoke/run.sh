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
mkdir -p "$W/backups" "$W/copy" "$W/site/dist/assets"
echo '<h1>trang chủ</h1>' > "$W/site/dist/index.html"
echo '1' > "$W/site/dist/assets/a.js"
cat > "$W/site/firebase.json" <<'JSON'
{ "hosting": { "public": "dist", "headers": [{ "source": "**", "headers": [{ "key": "X-Frame-Options", "value": "DENY" }] }],
  "rewrites": [{ "source": "/api/**", "function": "hello" }, { "source": "**", "destination": "/index.html" }] } }
JSON
# ứng dụng thứ hai: thư mục functions riêng, có prebuild hỏng như khi nó cần file ở ngoài
cp -r selfhost/example-functions "$W/fn2"
rm -rf "$W/fn2/node_modules"
cat > "$W/fn2/index.js" <<'JS'
const { initializeApp } = require('firebase-admin/app');
const { getFirestore } = require('firebase-admin/firestore');
const { onRequest } = require('firebase-functions/v2/https');
const { onSchedule } = require('firebase-functions/v2/scheduler');
initializeApp();
exports.second = onRequest(async (req, res) => {
  const doc = getFirestore().doc('second/x');
  await doc.set({ ok: true });
  res.json({ ok: (await doc.get()).get('ok'), ip: req.ip, emulator: process.env.FIRESTORE_EMULATOR_HOST ?? null, own: process.env.CUA_RIENG ?? null });
});
exports.tick = onSchedule('every day 02:00', () => {});
JS
echo 'CUA_RIENG=2' > "$W/fn2/.env"
node -e 'const f = process.argv[1], p = JSON.parse(require("fs").readFileSync(f)); p.scripts = { ...p.scripts, prebuild: "node ../khong-co.js", build: "node -v" }; require("fs").writeFileSync(f, JSON.stringify(p))' "$W/fn2/package.json"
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
BACKUP_DIR=$W/backups
BACKUP_COPY_DIR=$W/copy
FUNCTIONS_DIR_2=$W/fn2
WEB_DOMAINS=web.localhost
WEB_DIR=$W/site
ENV
dc() { docker compose -p korsmoke --env-file "$W/env" -f docker-compose.yml -f docker-compose.web.yml -f docker-compose.site.yml -f docker-compose.app2.yml --profile functions "$@"; }
finish() {
  code=$?
  [ $code -eq 0 ] || dc logs --tail 60
  docker rm -f korsmoke-cf korsmoke-alert korsmoke-monitor >/dev/null 2>&1 || true
  dc down -v >/dev/null 2>&1 || true
  # bản sao lưu là của root
  docker run --rm -v "$W:/w" caddy:2-alpine sh -c 'rm -rf /w/backups /w/copy' >/dev/null 2>&1 || true
  rm -rf "$W"
  exit $code
}
trap finish EXIT
step() { echo "== $*"; }
admin() { curl -sS --fail -u admin:smoke-test-pass -H 'x-kor-admin: 1' "$@"; }

step "setup.sh: hỏi đáp ra .env đúng, chạy lại không đổi"
printf '%s\n' 'SAI TEN' demo-kor '' '' '' '' 1 https://db.example.com db.example.com api.example.com https://example.com/ https://example.com \
  example.com "$W/site" 'dán nhầm' "sudo cloudflared service install eyJ$(printf 'a%.0s' $(seq 60))" '' 32 | ENV_FILE="$W/setup.env" selfhost/setup.sh >/dev/null 2>&1
docker compose --env-file "$W/setup.env" config --services | sort | tr '\n' ' ' | grep -q 'admin api backup caddy cloudflared kord monitor postgres triggers web'
test "$(stat -c %a "$W/setup.env")" = 600
cp "$W/setup.env" "$W/setup.old"
printf '\n%.0s' $(seq 30) | ENV_FILE="$W/setup.env" selfhost/setup.sh >/dev/null 2>&1
cmp "$W/setup.env" "$W/setup.old"
check() { CHECK_CURL=-k selfhost/check.sh -p korsmoke --env-file "$W/env" -f docker-compose.yml -f docker-compose.web.yml -f docker-compose.site.yml -f docker-compose.app2.yml --profile functions; }

step "build và chạy"
# Máy CI đôi khi có thứ khác giữ cổng 443 một lúc: ghi lại là ai, đợi rồi thử thêm đúng một lần.
if ! dc up -d --build 2>&1 | tee "$W/up.log"; then
  grep -q 'address already in use' "$W/up.log" || exit 1
  echo "cổng đang bị giữ:"
  sudo -n ss -tanp '( sport = :80 or sport = :443 )' || true
  sleep 20
  dc up -d
fi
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
node -e 'const ip = JSON.parse(require("fs").readFileSync(process.argv[1])).ip.replace("::ffff:", ""); console.log("req.ip =", ip, "| caddy =", process.argv[2]); if (ip === "6.6.6.6" || process.argv[2].split(" ").includes(ip)) process.exit(1)' \
  "$W/ip.json" "$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}} {{end}}' "$(dc ps -q caddy)")"

step "ứng dụng thứ hai, cùng tên miền API; hàm không thấy biến emulator"
curl -sk --fail --resolve api.localhost:443:127.0.0.1 https://api.localhost/second > "$W/second.json"
cat "$W/second.json"; echo
grep -q '"ok":true,.*"emulator":null,"own":"2"' "$W/second.json"

step "trang web theo firebase.json"
web() { curl -sk --fail --resolve web.localhost:443:127.0.0.1 "$@"; }
web -D "$W/h" https://web.localhost/don-hang/1 | grep -q 'trang chủ'
grep -qi '^x-frame-options: DENY' "$W/h"
web https://web.localhost/assets/a.js | grep -qx 1
web 'https://web.localhost/api/x?q=1' | grep -q '"path":"/api/x","q":"1"'

step "mạng: caddy không với tới PostgreSQL"
if dc exec -T caddy nc -w 2 -z postgres 5432 2>/dev/null; then echo "caddy vào được postgres"; exit 1; fi
dc exec -T caddy nc -w 2 -z kord 6567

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

step "sao lưu tự động: bản đầu tiên có ngay, có chép sang nơi thứ hai"
notes 'await notes.doc("cu").set({ text: "abc" }); await triggered("cu");'
for i in $(seq 1 60); do dc exec -T backup test -s /backups/last-ok && break; sleep 2; done
dc exec -T backup backup now
dc exec -T backup sh -c 'ls /copy' | grep -q '^kor-.*\.dump$'
B=$(dc exec -T backup sh -c 'ls /backups | grep dump$ | tail -n 1')

step "check.sh: bộ này không có gì hỏng"
check

step "khôi phục"
admin -X DELETE 'http://127.0.0.1:8081/api/doc?path=things/d1' >/dev/null
if dc exec -T backup backup restore "$B" 2>"$W/err"; then echo "khôi phục khi kord còn chạy"; exit 1; fi
grep -q 'kết nối' "$W/err"
dc stop kord triggers triggers2 api api2 admin
dc exec -T backup backup restore "$B"
dc start kord triggers triggers2 api api2 admin
for i in $(seq 1 30); do admin 'http://127.0.0.1:8081/api/doc?path=things/d1' 2>/dev/null | grep -q '"v":1' && break; sleep 2; done
admin 'http://127.0.0.1:8081/api/doc?path=things/d1' | grep -q '"v":1'

step "khôi phục sang máy mới: trigger không chạy lại, và vẫn chạy cho dữ liệu mới"
dc down -v
dc up -d --wait postgres backup
dc exec -T backup backup restore "$B"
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
tunnel up -d kord caddy api api2 web triggers
if docker port "$(tunnel ps -q caddy)" | grep -E '^(80|443)/'; then echo "vẫn còn mở cổng 80/443"; exit 1; fi
cat > "$W/cf.Caddyfile" <<'CF'
localhost, api.localhost, web.localhost {
	tls internal
	reverse_proxy caddy:80 {
		header_up CF-Connecting-IP 203.0.113.9
	}
}
CF
docker run -d --name korsmoke-cf --network korsmoke_tunnel -p 443:443 -v "$W/cf.Caddyfile:/etc/caddy/Caddyfile:ro" caddy:2-alpine >/dev/null
hello() { curl -sk --fail --resolve api.localhost:443:127.0.0.1 -H 'X-Forwarded-For: 6.6.6.6' -H 'CF-Connecting-IP: 6.6.6.6' https://api.localhost/hello; }
for i in $(seq 1 30); do hello >/dev/null && break; sleep 2; done
hello | grep -q '"ip":"203.0.113.9"'
curl -sk --fail --resolve api.localhost:443:127.0.0.1 https://api.localhost/second | grep -q '"ip":"203.0.113.9"'
web https://web.localhost/ | grep -q 'trang chủ'
sleep 5
node selfhost/smoke/browser.cjs "$W/b.js"

step "kord khởi động lại: request chờ nó lên, trình duyệt chạy tiếp"
tunnel stop kord
(sleep 3; tunnel start kord) &
code=$(curl -sk -o /dev/null -w '%{http_code}' --resolve localhost:443:127.0.0.1 -H 'Origin: https://example.test' -H 'content-type: application/json' \
  -d '{}' 'https://localhost/v1/projects/demo-kor/databases/(default)/documents:beginTransaction')
wait
test "$code" = 200
node selfhost/smoke/browser.cjs "$W/b.js"

step "canh chừng: kord tắt thì báo, chạy lại thì báo đã ổn"
cat > "$W/alert.js" <<'JS'
require("http").createServer((q, s) => { let b = ""; q.on("data", (c) => b += c); q.on("end", () => { console.log(b); s.end(); }); }).listen(9000);
JS
docker run -d --name korsmoke-alert --network korsmoke_app -v "$W/alert.js:/a.js:ro" node:22-alpine node /a.js >/dev/null
dc run -d --name korsmoke-monitor -e MONITOR_EVERY=1 -e ALERT_URL=http://korsmoke-alert:9000 monitor >/dev/null
told() { for i in $(seq 1 60); do docker logs korsmoke-alert 2>&1 | grep -q "$1" && return; sleep 1; done; docker logs korsmoke-monitor; return 1; }
sleep 5
dc stop kord
told 'HỎNG: Kor'
if check >"$W/check"; then echo "check.sh không thấy kord tắt"; exit 1; fi
grep -q 'HỎNG  kord' "$W/check"
dc start kord
told 'Đã ổn lại: Kor'
docker logs korsmoke-alert

step "TẤT CẢ ĐỀU QUA"
