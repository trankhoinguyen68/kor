#!/usr/bin/env bash
# Hỏi vài câu rồi viết .env, kể cả Cloudflare Tunnel. Chạy lại lúc nào cũng được: Enter để giữ giá trị cũ, gõ - để xoá.
#   selfhost/setup.sh
set -euo pipefail
cd "$(dirname "$0")/.."
ENV=${ENV_FILE:-.env}
umask 077

get() { [ ! -f "$ENV" ] || sed -n "s/^$1=//p" "$ENV" | tail -n 1; }
# Đổi dòng KEY=... (kể cả dòng mẫu "# KEY=..."), không có thì thêm vào cuối.
put() {
  KEY=$1 VAL=$2 awk '
    BEGIN { k = ENVIRON["KEY"]; v = ENVIRON["VAL"] }
    !done && (index($0, k "=") == 1 || index($0, "# " k "=") == 1) { print k "=" v; done = 1; next }
    index($0, k "=") == 1 { next }
    { print }
    END { if (!done) print k "=" v }' "$ENV" > "$ENV.tmp"
  mv "$ENV.tmp" "$ENV"
}
# ask KEY "câu hỏi" [mặc định] [regex phải khớp] [nhắc khi sai]
ask() {
  local cur ans
  cur=$(get "$1"); cur=${cur:-${3:-}}
  while :; do
    printf '%s%s: ' "$2" "${cur:+ [$cur]}" >&2
    IFS= read -r ans || { echo; echo "Dừng giữa chừng, .env chưa đổi." >&2; exit 1; }
    if [ "$ans" = - ]; then ans=; else ans=${ans:-$cur}; fi
    [ -z "${4:-}" ] || [[ $ans =~ $4 ]] || { echo "  ${5:-Không hợp lệ}" >&2; continue; }
    ANS=$ans; return
  done
}
domain='^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$'
random() { LC_ALL=C tr -dc 'A-Za-z0-9' < <(head -c 4096 /dev/urandom) | head -c 28; }
path_ok() { [ -e "$1" ] || echo "  Chú ý: chưa thấy $1" >&2; }

REAL=$ENV
# Làm trên bản nháp, xong hết mới thay .env.
ENV=$(mktemp "$REAL.XXXXXX")
trap 'rm -f "$ENV" "$ENV.tmp"' EXIT
if [ -f "$REAL" ]; then cp "$REAL" "$ENV"; else cp .env.example "$ENV"; fi

echo "Enter để giữ giá trị trong [ngoặc], gõ - để xoá." >&2
example=$(get PROJECT_ID)
[ "$example" != id-project-firebase ] || put PROJECT_ID ""
ask PROJECT_ID "Project ID của Firebase" "" '^[a-z][a-z0-9-]{4,}$' "Ví dụ: my-app-12345"
put PROJECT_ID "$ANS"
made=
for k in ADMIN_PASSWORD POSTGRES_PASSWORD; do
  [ -n "$(get $k)" ] || { put $k "$(random)"; made=1; }
done

ask RULES_FILE "File firestore.rules (trống = khoá hết)"; put RULES_FILE "$ANS"; [ -z "$ANS" ] || path_ok "$ANS"
ask FUNCTIONS_DIR "Thư mục functions (trống = hàm ví dụ)"; put FUNCTIONS_DIR "$ANS"; [ -z "$ANS" ] || path_ok "$ANS"
ask FUNCTIONS_DIR_2 "Thư mục functions của app thứ hai (trống = không có)"; put FUNCTIONS_DIR_2 "$ANS"; app2=$ANS
ask SERVICE_ACCOUNT_FILE "File khoá service account, cần khi hàm dùng Auth/Storage (trống = không)"; put SERVICE_ACCOUNT_FILE "$ANS"; sa=$ANS

files=docker-compose.yml
echo
echo "Web gọi vào bằng cách nào?"
echo "  1) Cloudflare Tunnel: không mở cổng, không cần IP tĩnh"
echo "  2) Mở cổng 80 và 443 trên máy này"
echo "  3) Chưa cần, chỉ chạy trong máy"
case "$(get COMPOSE_FILE)" in *tunnel*) d=1 ;; *web*) d=2 ;; "") d=1 ;; *) d=3 ;; esac
ask _ "Chọn" "$d" '^[123]$' "Gõ 1, 2 hoặc 3"; how=$ANS
if [ "$how" != 3 ]; then
  files=$files:docker-compose.web.yml
  ask FIRESTORE_DOMAIN "Tên miền cho dữ liệu, ví dụ db.example.com" "" "$domain" "Chỉ tên miền, không có https://"; put FIRESTORE_DOMAIN "$ANS"; db=$ANS
  ask API_DOMAIN "Tên miền cho functions, ví dụ api.example.com" "" "$domain" "Chỉ tên miền, không có https://"; put API_DOMAIN "$ANS"; api=$ANS
  [ "$db" != "$api" ] || { echo "Hai tên miền phải khác nhau." >&2; exit 1; }
  ask WEB_ORIGINS "Địa chỉ trang web, cách nhau bằng dấu phẩy, ví dụ https://example.com" "" \
    '^https?://[^/, ]+(,https?://[^/, ]+)*$' "Phải có https://, không có dấu / cuối, không có khoảng trắng"; put WEB_ORIGINS "$ANS"
  ask WEB_DOMAINS "Phục vụ luôn trang web trên máy này? Gõ tên miền của web (trống = web nằm chỗ khác)"; put WEB_DOMAINS "$ANS"; webs=$ANS
  if [ -n "$webs" ]; then
    files=$files:docker-compose.site.yml
    ask WEB_DIR "Thư mục dự án web (chỗ có firebase.json)" "" . "Cần điền"; put WEB_DIR "$ANS"; path_ok "$ANS/firebase.json"
  fi
  if [ "$how" = 1 ]; then
    files=$files:docker-compose.tunnel.yml
    echo
    echo "Tạo tunnel: https://dash.cloudflare.com -> Networking -> Tunnels -> Create a tunnel."
    echo "Nó hiện một lệnh cài đặt. Đừng chạy, chép nguyên lệnh đó dán vào đây."
    while :; do
      old=$(get TUNNEL_TOKEN)
      printf 'Token%s: ' "${old:+ [giữ token cũ]}"
      IFS= read -r ans || exit 1
      [[ $ans =~ eyJ[A-Za-z0-9+/=_-]{40,} ]] && { put TUNNEL_TOKEN "${BASH_REMATCH[0]}"; break; }
      [ -z "$ans" ] && [ -n "$old" ] && break
      echo "  Không thấy chuỗi dài bắt đầu bằng eyJ"
    done
  fi
fi
[ -z "$sa" ] || files=$files:docker-compose.sa.yml
[ -z "$app2" ] || files=$files:docker-compose.app2.yml
put COMPOSE_PATH_SEPARATOR :
put COMPOSE_PROFILES functions
put COMPOSE_FILE "$files"

echo
ask BACKUP_COPY_DIR "Chép bản sao lưu sang thư mục của NAS hoặc ổ khác (trống = không)"; put BACKUP_COPY_DIR "$ANS"; [ -z "$ANS" ] || path_ok "$ANS"
[ -n "$(get PG_SHARED_BUFFERS)" ] && mem=giữ || mem=4
ask _ "Bao nhiêu GB RAM cho cả bộ? Gõ 4, 16 hoặc 32" "$mem" '^(4|16|32|giữ)$' "Gõ 4, 16 hoặc 32"
setmem() { for kv in "$@"; do put "${kv%%=*}" "${kv#*=}"; done; }
case $ANS in
  4) setmem PG_SHARED_BUFFERS=256MB PG_CACHE=1GB PG_WORK_MEM=8MB PG_MAINTENANCE_MEM=128MB PG_MAX_WAL=2GB PG_SHM=256m KORD_CONNECTIONS=20 KORD_GOMEMLIMIT= KORD_MEMORY=0 ;;
  16) setmem PG_SHARED_BUFFERS=4GB PG_CACHE=9GB PG_WORK_MEM=16MB PG_MAINTENANCE_MEM=512MB PG_MAX_WAL=4GB PG_SHM=1g KORD_CONNECTIONS=30 KORD_GOMEMLIMIT=3GiB KORD_MEMORY=4g ;;
  32) setmem PG_SHARED_BUFFERS=10GB PG_CACHE=20GB PG_WORK_MEM=32MB PG_MAINTENANCE_MEM=1GB PG_MAX_WAL=8GB PG_SHM=2g KORD_CONNECTIONS=40 KORD_GOMEMLIMIT=6GiB KORD_MEMORY=8g ;;
esac

if [ -f "$REAL" ]; then cp "$REAL" "$REAL.bak"; chmod 600 "$REAL.bak"; fi
chmod 600 "$ENV"
mv "$ENV" "$REAL"
echo
echo "Đã viết $REAL (chỉ mình bạn đọc được)${made:+. Mật khẩu trang quản trị nằm ở dòng ADMIN_PASSWORD}."
if [ "$how" = 1 ]; then
  echo
  echo "Trên Cloudflare, mở tunnel đó -> Routes -> Add route -> Published application, thêm:"
  IFS=', ' read -ra all <<< "$db,$api,$webs"
  for x in "${all[@]}"; do [ -z "$x" ] || printf '    %-32s ->  http://caddy:80\n' "$x"; done
elif [ "$how" = 2 ]; then
  echo "Trỏ DNS của các tên miền về IP máy này, mở cổng 80 và 443."
fi
echo
echo "Chạy:       docker compose up -d --build"
echo "Kiểm tra:   selfhost/check.sh"
