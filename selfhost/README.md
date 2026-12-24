# Chạy Kor trên máy của bạn

Bản fork của [omelas-tech/kor](https://github.com/omelas-tech/kor) (Apache 2.0).
Kor vẫn là bản alpha, hãy sao lưu và thử kỹ trước khi dùng thật.

## Chạy
    cp .env.example .env                                   # rồi điền
    docker compose up -d --build                           # Kor + PostgreSQL + trang quản trị
    docker compose --profile functions up -d --build       # thêm Cloud Functions

| File thêm vào | Dùng khi |
|---|---|
| `docker-compose.web.yml` | Web/app gọi vào qua HTTPS (cần tên miền) |
| `docker-compose.sa.yml` | Functions cần gọi Auth hoặc Storage của Google |

Dùng nhiều file thì thêm lần lượt: `-f docker-compose.yml -f docker-compose.web.yml ...`.

Trang quản trị: http://localhost:8081, user `admin`. Chỉ mở trên máy chạy Docker
(máy ở xa: `ssh -L 8081:127.0.0.1:8081 user@may-chu`). Đừng mở ra internet.

## Cloud Functions
| Loại | Chạy ở |
|---|---|
| `onDocument*`, `onSchedule` | service `triggers` |
| `onRequest`, `onCall` | service `https`, đường dẫn `/<tên hàm>` |
| Auth, Storage, Pub/Sub trigger | chưa hỗ trợ |

Web gọi callable: `getFunctions(app, "https://<API_DOMAIN>")`.
Firestore: `initializeFirestore(app, { host: "<FIRESTORE_DOMAIN>", ssl: true }, "<database>")`.
Nếu web có Content-Security-Policy, thêm hai tên miền này vào `connect-src`.

## Chép dữ liệu từ Firestore
`kor import` và `kor verify` nhận `-database <tên>` nếu dự án dùng database đặt tên riêng.

## Giới hạn
- Đăng nhập vẫn qua Firebase Auth. Storage vẫn ở Google.
- Mỗi bộ Kor phục vụ một project và một file rules.
- Code functions đọc Firestore thì đọc từ Kor, mọi database. Nếu còn cần đọc
  Firestore thật của Google thì phải sửa code (xem chế độ `--hybrid` trong `docs/functions.md`).

## Đã thử tới đâu
Trang quản trị và host functions đã thử với emulator Firestore của Google.
Code Go được CI của repo kiểm. Bộ Docker Compose chưa chạy thật lần nào.
