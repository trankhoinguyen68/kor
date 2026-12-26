#!/bin/sh
# Mỗi phút xem các service còn chạy không, hỏng thì báo (xem notify.sh).
set -u
. /app/notify.sh
EVERY=${MONITOR_EVERY:-60}
S=/tmp/monitor
mkdir -p "$S"
START=$(date +%s)

# check <tên> <lỗi hoặc rỗng>: hỏng 3 lần liền mới báo, nhắc lại mỗi 6 giờ, và báo khi hết.
check() {
  f="$S/$(echo "$1" | tr -c 'a-zA-Z0-9\n' _)"
  if [ -z "$2" ]; then
    [ ! -f "$f.told" ] || notify "Đã ổn lại: $1"
    rm -f "$f" "$f.told"
    return
  fi
  bad=1
  n=$(($(cat "$f" 2>/dev/null || echo 0) + 1))
  echo "$n" > "$f"
  now=$(date +%s)
  if [ "$n" -ge 3 ] && [ $((now - $(cat "$f.told" 2>/dev/null || echo 0))) -ge 21600 ]; then
    notify "HỎNG: $1: $2"
    echo "$now" > "$f.told"
  fi
}
get() { curl -sS --fail -m 10 -o "${2:-/dev/null}" "$1" 2>&1 | tail -n 1; }

log "canh chừng mỗi ${EVERY}s"
[ -n "${TELEGRAM_TOKEN:-}${ALERT_URL:-}" ] || log "chưa đặt TELEGRAM_TOKEN hay ALERT_URL: chỉ ghi vào nhật ký này"
while :; do
  bad=
  check "Kor và PostgreSQL" "$(get http://kord:6566/healthz)"
  # Các service không bắt buộc: chỉ canh sau khi đã thấy chạy một lần.
  for s in admin:8081/health api:8080/__health api2:8080/__health triggers:9464/healthz triggers2:9464/healthz; do
    name=${s%%:*}
    err=$(get "http://$s")
    if [ -z "$err" ]; then : > "$S/seen-$name"; fi
    if [ -f "$S/seen-$name" ]; then check "$name" "$err"; fi
  done
  for u in ${MONITOR_URLS:-}; do check "$u" "$(get "$u")"; done

  used=$(df -P /backups | awk 'NR==2 { sub("%", "", $5); print $5 }')
  err=; [ "$used" -lt "${DISK_WARN:-85}" ] || err="đã dùng $used%"
  check "Ổ đĩa" "$err"
  last=$(cat /backups/last-ok 2>/dev/null || echo 0)
  err=; [ $(($(date +%s) - last)) -lt 108000 ] || err="hơn 30 giờ chưa có bản sao lưu nào"
  # Vừa bật (mới cài, hay máy tắt mấy hôm) thì chờ bản đầu tiên đã.
  [ $(($(date +%s) - START)) -gt 7200 ] || err=
  check "Sao lưu" "$err"

  # Trigger hay lịch hẹn bị lỗi: không phải cái gì chết, nên báo số lỗi mới, tối đa mỗi giờ một lần.
  for t in triggers triggers2; do
    [ -f "$S/seen-$t" ] || continue
    [ -z "$(get "http://$t:9464/metrics" "$S/metrics")" ] || continue
    n=$(awk '$1 == "kor_functions_failures_total" { print $2 }' "$S/metrics")
    was=$(cat "$S/fail-$t" 2>/dev/null || echo 0)
    [ "$n" -ge "$was" ] || was=0 # vừa khởi động lại
    now=$(date +%s)
    if [ "$n" -gt "$was" ]; then
      [ $((now - $(cat "$S/failed-$t" 2>/dev/null || echo 0))) -ge 3600 ] || continue
      notify "$t: $((n - was)) lần chạy bị lỗi. Xem: docker compose logs $t"
      echo "$now" > "$S/failed-$t"
    fi
    echo "$n" > "$S/fail-$t"
  done

  # Báo cho dịch vụ bên ngoài là máy còn sống; máy chết hẳn thì chính dịch vụ đó báo bạn.
  [ -z "${HEARTBEAT_URL:-}" ] || [ -n "$bad" ] || curl -sS -m 10 -o /dev/null "$HEARTBEAT_URL" || true
  sleep "$EVERY"
done
