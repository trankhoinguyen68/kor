# Dùng chung cho backup.sh và monitor.sh: . /app/notify.sh
log() { echo "$(date '+%F %T') $*"; }

# Báo ra điện thoại: Telegram, và/hoặc một địa chỉ nhận POST (ntfy, Discord qua cầu nối...).
notify() {
  log "BÁO: $1"
  if [ -n "${TELEGRAM_TOKEN:-}" ] && [ -n "${TELEGRAM_CHAT:-}" ]; then
    # Địa chỉ có token: đưa qua stdin để không hiện trong danh sách tiến trình.
    printf 'url = "%s/bot%s/sendMessage"\n' "${TELEGRAM_API:-https://api.telegram.org}" "$TELEGRAM_TOKEN" |
      curl -sS --fail -m 20 -o /dev/null -K - --data-urlencode "chat_id=$TELEGRAM_CHAT" --data-urlencode "text=[Kor ${PROJECT_ID:-}] $1" || log "không gửi được Telegram"
  fi
  if [ -n "${ALERT_URL:-}" ]; then
    curl -sS --fail -m 20 -o /dev/null -H 'content-type: text/plain; charset=utf-8' --data-binary "[Kor ${PROJECT_ID:-}] $1" "$ALERT_URL" || log "không gửi được ALERT_URL"
  fi
}
