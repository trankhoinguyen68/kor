# Một image cho cả hai: trigger/lịch hẹn (kor-functions) và onCall/onRequest.
# "userfns" là thư mục functions của dự án, khai báo trong docker-compose.yml.
# Tầng tạm: file bí mật chép vào đây không nằm lại trong image cuối.
FROM node:22-alpine AS userfns-build
WORKDIR /app/user
COPY --from=userfns . .
# Cài lại trong container, rồi build nếu là TypeScript.
RUN rm -rf node_modules .env .env.* .secret.local \
 && if [ -f package-lock.json ]; then npm ci; else npm install; fi \
 && (npm run build --if-present || { \
      echo '!!! npm run build hỏng. Thử lại, bỏ qua bước prebuild/postbuild (hay gặp khi nó cần file ngoài thư mục functions).'; \
      npm run build --if-present --ignore-scripts; }) \
 && npm prune --omit=dev

FROM node:22-alpine
WORKDIR /app/user
COPY --from=userfns-build /app/user .
COPY functions/package*.json /app/kor/
COPY functions/bin /app/kor/bin
COPY functions/lib /app/kor/lib
COPY selfhost/https-host/package*.json selfhost/https-host/server.js /app/https-host/
RUN cd /app/https-host && npm ci --omit=dev && mkdir /state && chown node /state
ENV KOR_DISCOVER=/app/kor/lib/discover
USER node
