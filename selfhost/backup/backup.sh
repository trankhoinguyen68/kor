#!/bin/sh
# Sao lưu PostgreSQL của Kor.
#   backup loop            mỗi ngày một bản lúc BACKUP_AT (mặc định của container)
#   backup now             làm ngay một bản
#   backup list            các bản đang có
#   backup restore <file>  thay dữ liệu hiện tại bằng bản đó (tắt kord, admin, triggers, api trước)
set -eu
umask 077
. /app/notify.sh
DIR=${BACKUP_PATH:-/backups}
DB=kor
export PGHOST="${PGHOST:-postgres}" PGUSER="${PGUSER:-kor}"
sql() { psql -X -q -At -v ON_ERROR_STOP=1 "$@"; }

# Chép ra nơi khác: thư mục /copy (ổ khác, NAS) và remote của rclone (Drive, S3...).
copies() {
  [ -z "${BACKUP_COPY_DIR:-}" ] || echo /copy
  [ -z "${RCLONE_REMOTE:-}" ] || echo "$RCLONE_REMOTE"
}

backup() {
  name="kor-$(date +%Y%m%d-%H%M%S).dump"
  tmp="$DIR/.$name.tmp"
  rm -f "$DIR"/.kor-*.tmp "$DIR"/.kor-*.docs
  docs="$DIR/.$name.docs"
  # Đếm và chép trên cùng một ảnh chụp dữ liệu, để so được chính xác khi thử khôi phục.
  TMP="$tmp" DOCS="$docs" psql -X -q -v ON_ERROR_STOP=1 -d "$DB" >/dev/null <<'SQL'
BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;
SELECT pg_export_snapshot() AS snap \gset
SELECT count(*) AS docs FROM documents \gset
\setenv SNAP :snap
\setenv COUNT :docs
\! pg_dump -Fc -Z zstd:3 --snapshot="$SNAP" -f "$TMP" kor && echo "$COUNT" > "$DOCS"
COMMIT;
SQL
  [ -s "$docs" ] || { rm -f "$tmp"; echo "pg_dump lỗi" >&2; return 1; }
  want=$(cat "$docs"); rm -f "$docs"
  if [ "${BACKUP_TEST:-1}" = 1 ]; then
    load "$tmp" kor_thu
    got=$(sql -d kor_thu -c 'SELECT count(*) FROM documents')
    sql -d postgres -c 'DROP DATABASE kor_thu'
    [ "$got" = "$want" ] || { echo "thử khôi phục ra $got document, đúng ra là $want" >&2; return 1; }
  fi
  mv "$tmp" "$DIR/$name"
  log "xong $name: $want document, $(du -h "$DIR/$name" | cut -f1)"
  find "$DIR" -maxdepth 1 -name 'kor-*.dump' -mtime "+${BACKUP_KEEP_DAYS:-14}" -delete
  for to in $(copies); do
    rclone copy "$DIR/$name" "$to" || { echo "không chép được sang $to" >&2; return 1; }
    rclone delete --min-age "${BACKUP_KEEP_DAYS:-14}d" --include 'kor-*.dump' "$to" || log "không dọn được bản cũ ở $to"
    log "đã chép sang $to"
  done
  date +%s > "$DIR/last-ok"
}

# Nạp file $1 vào database mới tên $2.
load() {
  sql -d postgres -c "DROP DATABASE IF EXISTS $2" -c "CREATE DATABASE $2 TEMPLATE template0"
  pg_restore --exit-on-error --no-owner -j "${BACKUP_JOBS:-4}" -d "$2" "$1"
}

restore() {
  file=$1
  [ -f "$file" ] || file="$DIR/$1"
  [ -f "$file" ] || { echo "không có file $1" >&2; exit 1; }
  using=$(sql -d postgres -c "SELECT count(*) FROM pg_stat_activity WHERE datname = '$DB'")
  [ "$using" = 0 ] || { echo "còn $using kết nối tới dữ liệu: tắt kord, admin, triggers, api trước" >&2; exit 1; }
  log "nạp $(basename "$file")"
  load "$file" kor_moi
  sql -d kor_moi -c 'ANALYZE'
  old="kor_truoc_$(date +%Y%m%d_%H%M%S)"
  # Một lệnh hỏng thì cả hai không có tác dụng.
  sql -d postgres -1 -c "ALTER DATABASE $DB RENAME TO $old" -c "ALTER DATABASE kor_moi RENAME TO $DB"
  log "xong: $(sql -d "$DB" -c 'SELECT count(*) FROM documents') document"
  log "dữ liệu trước đó vẫn còn trong database $old. Không cần nữa thì: psql -d postgres -c 'DROP DATABASE $old'"
}

case "${1:-}" in
  now) backup ;;
  list) ls -lh "$DIR" ;;
  restore) restore "${2:?backup restore <file>}" ;;
  loop)
    log "sao lưu mỗi ngày lúc ${BACKUP_AT:=03:00} (${TZ:-UTC}), giữ ${BACKUP_KEEP_DAYS:-14} ngày"
    while :; do
      last=$(cat "$DIR/last-ok" 2>/dev/null || echo 0)
      now=$(date +%s)
      due=$(date -d "$(date +%F) $BACKUP_AT" +%s)
      [ "$now" -ge "$due" ] || due=$((due - 86400))
      # Chạy riêng một tiến trình: trong "if", sh bỏ qua set -e.
      if [ "$last" -lt "$due" ] && [ "$(sql -d "$DB" -c "SELECT to_regclass('documents')" 2>/dev/null)" = documents ]; then
        if out=$("$0" now 2>&1); then echo "$out"; else
          echo "$out"
          notify "SAO LƯU HỎNG, một giờ nữa thử lại: $(echo "$out" | tail -n 3)"
          sleep 3600
        fi
      fi
      sleep 60
    done ;;
  *) sed -n '2,7p' "$0"; exit 2 ;;
esac
