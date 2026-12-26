#!/bin/sh
# Cài và build thư mục functions của dự án, ở /app/user (xem functions.Dockerfile).
set -e
rm -rf node_modules .env .env.* .secret.local
if [ -f package-lock.json ]; then npm ci; else npm install; fi

# Thư mục functions được build một mình, không có phần còn lại của dự án. Hai
# chuyện hay gặp vì thế: prebuild cần file ở ngoài, và tsc kêu thiếu thư viện chỉ
# dùng cho file test (nó vẫn sinh code như thường).
touch /tmp/before
main=$(node -p "require('./package.json').main || 'index.js'")
npm run build --if-present || {
  echo '!!! npm run build hỏng. Thử lại, bỏ qua prebuild/postbuild.'
  npm run build --if-present --ignore-scripts || {
    [ "$main" -nt /tmp/before ] || exit 1
    echo "!!! Build còn báo lỗi nhưng đã sinh ra $main: dùng bản đó. Hãy xem lại lỗi ở trên."
  }
}
npm prune --omit=dev
