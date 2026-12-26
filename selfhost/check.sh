#!/usr/bin/env bash
# Khám bộ đang chạy: service, cổng lộ ra ngoài, quyền file, rules, tên miền, sao lưu. Không sửa gì.
#   selfhost/check.sh [tham số của docker compose, như -p, -f, --env-file]
set -uo pipefail
cd "$(dirname "$0")/.."
bad=0 warn=0
ok() { echo "  OK    $*"; }
no() { echo "  HỎNG  $*"; bad=$((bad + 1)); }
hm() { echo "  CHÚ Ý $*"; warn=$((warn + 1)); }
args=("$@")
dc() { docker compose ${args[@]+"${args[@]}"} "$@"; }
all=$(dc config --environment 2>&1) || { echo "Cấu hình sai:"; dc config -q; exit 1; }
var() { sed -n "s/^$1=//p" <<< "$all" | tail -n 1; }
services=$(dc config --services)
has() { grep -qx "$1" <<< "$services"; }
# Tên miền -> mã HTTP; 000 là không tới được.
code() { curl -s -o /dev/null -m 15 -w '%{http_code}' ${CHECK_CURL:-} "$@"; }

echo "Service"
for s in $services; do
  id=$(dc ps -q "$s" 2>/dev/null)
  [ -n "$id" ] || { no "$s không chạy: docker compose up -d"; continue; }
  read -r state health < <(docker inspect -f '{{.State.Status}} {{if .State.Health}}{{.State.Health.Status}}{{end}}' "$id")
  if [ "$state" = running ] && [ "${health:-healthy}" = healthy ]; then ok "$s"; else no "$s: $state ${health:-}. Xem: docker compose logs $s"; fi
done

echo "Bảo mật"
while read -r s port; do
  [ -n "$port" ] || continue
  case "$s $port" in
    "caddy "*:80 | "caddy "*:443) ;;
    *" 127.0.0.1:"* | *" [::1]:"* | *" ::1:"*) ;;
    *) no "$s mở cổng $port ra ngoài máy này" ; open=1 ;;
  esac
done < <(for s in $services; do
  id=$(dc ps -q "$s" 2>/dev/null); [ -z "$id" ] || docker port "$id" | sed "s/.* -> /$s /"; done)
[ -n "${open:-}" ] || ok "không có cổng nào lộ ra ngoài (trừ 80/443 của caddy nếu dùng)"
for k in ADMIN_PASSWORD POSTGRES_PASSWORD; do
  v=$(var $k); if [ ${#v} -ge 12 ]; then ok "$k đủ dài"; else hm "$k ngắn hơn 12 ký tự"; fi
done
for f in .env "$(var SERVICE_ACCOUNT_FILE)"; do
  [ -f "$f" ] || continue
  m=$(stat -c %a "$f" 2>/dev/null || stat -f %Lp "$f")
  # Khoá service account phải để container (uid 1000) đọc được, nên có khi cần 644.
  if [ "$f" = .env ] && [ "${m: -1}" != 0 ]; then hm "ai trên máy cũng đọc được .env: chmod 600 .env"; fi
  if git ls-files --error-unmatch "$f" >/dev/null 2>&1; then no "$f đang nằm trong git: git rm --cached $f, rồi đổi các mật khẩu và khoá trong đó"; else ok "$f không nằm trong git"; fi
done
rules=$(var RULES_FILE); rules=${rules:-selfhost/firestore.rules}
if has caddy; then
  if [ ! -f "$rules" ]; then no "không thấy file rules $rules"
  elif sed 's://.*::' "$rules" | tr -s ' \t\n' ' ' | grep -Eq 'allow [a-z, ]*(write|create|update|delete)[a-z, ]*(: ?if true ?)?;'; then
    hm "$rules có chỗ cho AI CŨNG GHI được (if true)"
  else ok "rules không có chỗ nào cho ai cũng ghi"; fi
fi

if has caddy; then
  echo "Từ ngoài vào"
  db=$(var FIRESTORE_DOMAIN) api=$(var API_DOMAIN) pid=$(var PROJECT_ID)
  # Người lạ hỏi một collection không ai có: kord phải trả lời, và phải từ chối.
  c=$(code -X POST -H 'Content-Type: application/json' -d '{"structuredQuery":{"from":[{"collectionId":"kor_kham_benh"}],"limit":1}}' \
    "https://$db/v1/projects/$pid/databases/(default)/documents:runQuery")
  case $c in
    401 | 403) ok "https://$db chạy, người chưa đăng nhập bị từ chối" ;;
    200) no "https://$db cho người lạ đọc collection bất kỳ: xem lại rules" ;;
    000) no "không tới được https://$db (DNS, tunnel hay chứng chỉ)" ;;
    530) no "https://$db: Cloudflare không thấy tunnel, xem TUNNEL_TOKEN" ;;
    502 | 503 | 504) no "https://$db trả lỗi $c: caddy hoặc kord chưa chạy, hoặc route không phải http://caddy:80" ;;
    *) no "https://$db trả lỗi $c: xem route của tên miền này" ;;
  esac
  c=$(code "https://$api/__health")
  case $c in
    200) ok "https://$api chạy" ;;
    000) no "không tới được https://$api (DNS, tunnel hay chứng chỉ)" ;;
    530) no "https://$api: Cloudflare không thấy tunnel, xem TUNNEL_TOKEN" ;;
    *) no "https://$api trả lỗi $c" ;;
  esac
  if has web; then
    IFS=', ' read -ra names <<< "$(var WEB_DOMAINS),$(var WEB2_DOMAINS)"
    for w in "${names[@]}"; do
      [ -n "$w" ] || continue
      c=$(code "https://$w/"); if [ "$c" = 200 ]; then ok "https://$w chạy"; else no "https://$w trả $c"; fi
    done
  fi
fi

echo "Sao lưu"
last=$(dc exec -T backup cat /backups/last-ok 2>/dev/null)
if [ -z "$last" ]; then hm "chưa có bản nào: docker compose exec backup backup now"
elif [ $(($(date +%s) - last)) -gt 100000 ]; then no "bản gần nhất đã hơn một ngày: docker compose logs backup"
else ok "có bản trong ngày"; fi
if [ -z "$(var BACKUP_COPY_DIR)$(var RCLONE_REMOTE)" ]; then hm "chỉ có trên máy này: đặt BACKUP_COPY_DIR hoặc RCLONE_REMOTE"
elif [ -n "$(var BACKUP_COPY_DIR)" ]; then
  if dc exec -T backup sh -c 'ls /copy/kor-*.dump' >/dev/null 2>&1; then ok "có bản ở $(var BACKUP_COPY_DIR)"
  else hm "chưa có bản nào ở $(var BACKUP_COPY_DIR)"; fi
fi
[ -n "$(var TELEGRAM_TOKEN)$(var ALERT_URL)" ] || hm "hỏng sẽ không ai báo: đặt TELEGRAM_TOKEN và TELEGRAM_CHAT"

echo
if [ $bad -gt 0 ]; then echo "$bad chỗ hỏng, $warn chỗ nên xem lại."; exit 1; fi
echo "Không có gì hỏng${warn:+, $warn chỗ nên xem lại}."
