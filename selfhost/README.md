# Chạy Kor trên máy của bạn

[![selfhost](https://github.com/trankhoinguyen68/kor/actions/workflows/selfhost.yml/badge.svg)](https://github.com/trankhoinguyen68/kor/actions/workflows/selfhost.yml)

Bộ này thay **Firestore** và **Cloud Functions** bằng máy của bạn, giữ nguyên SDK Firebase.
Đây là fork của [omelas-tech/kor](https://github.com/omelas-tech/kor) (Apache 2.0). Kor còn là
bản alpha: **sao lưu đều, thử kỹ trước khi dùng thật.**

- [Gồm những gì](#gồm-những-gì) · [Chạy thử](#chạy-thử-5-phút) · [Cấu hình](#cấu-hình-env)
- [Đưa một dự án vào](#đưa-một-dự-án-vào) · [Nhiều dự án](#nhiều-dự-án-trên-một-máy)
- [Vận hành](#vận-hành) · [Lỗi hay gặp](#lỗi-hay-gặp) · [Đã kiểm tới đâu](#đã-kiểm-tới-đâu)

## Gồm những gì

```
 web / app ──HTTPS──> caddy ──┬──> kord (Firestore) ──> postgres
   (SDK Firebase)             └──> api (onCall, onRequest) ──┘
                        triggers (onDocument*, onSchedule) <── kord
 bạn ──http://localhost:8081──> admin (xem, sửa dữ liệu)
```

| Service | Làm gì | Khi nào chạy |
|---|---|---|
| `postgres` | Lưu toàn bộ dữ liệu | luôn |
| `kord` | Server nói giao thức Firestore | luôn |
| `admin` | Trang quản trị | luôn |
| `triggers` | `onDocument*`, `onSchedule` | profile `functions` |
| `api` | `onRequest`, `onCall` | profile `functions` |
| `caddy` | HTTPS cho web/app bên ngoài | thêm `docker-compose.web.yml` |
| `cloudflared` | Ra internet qua Cloudflare, không mở cổng | thêm `docker-compose.tunnel.yml` |

**Vẫn nằm ở Google:** Firebase Auth (đăng nhập), Storage, FCM.
**Không chạy được:** trigger của Auth, Storage, Pub/Sub, task queue; trigger Firestore kiểu v1;
trigger có ký tự đại diện ở tên collection (`{col}/{id}`).

## Cần có

- Docker kèm **Compose 2.24 trở lên** (`docker compose version`). Windows/Mac dùng Docker Desktop.
- Để web gọi vào: hai tên miền (hoặc tên miền phụ) trỏ về máy, mở được cổng 80 và 443.
  Không mở cổng được thì dùng [Cloudflare Tunnel](#không-mở-cổng-được-dùng-cloudflare-tunnel).

## Chạy thử (5 phút)

```bash
git clone https://github.com/trankhoinguyen68/kor.git
cd kor
cp .env.example .env
```

Mở `.env`, điền 3 dòng:

```ini
PROJECT_ID=demo-kor
ADMIN_PASSWORD=mat-khau-it-nhat-8-ky-tu
POSTGRES_PASSWORD=chiDungChuVaSo123
```

Chạy kèm functions ví dụ (`selfhost/example-functions`). Lần đầu build mất vài phút:

```bash
docker compose --profile functions up -d --build
```

- Trang quản trị: http://localhost:8081 (user `admin`)
- `onRequest` ví dụ: http://localhost:8080/hello
- Gọi `addNote`, rồi mở collection `notes` ở trang quản trị: trigger `onNote` tự thêm field `length`.

```bash
curl -X POST http://localhost:8080/addNote -H "Content-Type: application/json" -d '{"data":{"text":"xin chao"}}'
```

Trên PowerShell dùng `curl.exe` thay cho `curl`.

## Cấu hình (`.env`)

| Biến | Bắt buộc | Ý nghĩa |
|---|---|---|
| `PROJECT_ID` | có | Project ID Firebase của dự án |
| `ADMIN_PASSWORD` | có | Mật khẩu trang quản trị, từ 8 ký tự |
| `POSTGRES_PASSWORD` | có | Chỉ chữ và số. **Chỉ có tác dụng ở lần chạy đầu** |
| `FIRESTORE_DATABASE` | | Database trang quản trị mở. Trống = `(default)` |
| `FUNCTIONS_DIR` | | Thư mục functions của dự án |
| `SERVICE_ACCOUNT_FILE` | | Khoá service account (cho `docker-compose.sa.yml`) |
| `STORAGE_BUCKET`, `DATABASE_URL` | khi hàm dùng | Bucket Storage và Realtime Database mặc định (vẫn ở Google) |
| `TRUST_PROXY` | | Số lớp reverse proxy trước hàm. Mặc định 1 (Caddy) |
| `FIRESTORE_DOMAIN`, `API_DOMAIN` | khi mở web | Hai tên miền |
| `WEB_ORIGINS` | khi mở web | Địa chỉ web được gọi vào, cách nhau bằng dấu phẩy, không có `/` cuối |
| `TUNNEL_TOKEN` | khi dùng Cloudflare Tunnel | Token của tunnel. Giữ kín như mật khẩu |
| `RULES_FILE` | | File `firestore.rules`. Mặc định khoá hết |
| `RULES_LIST_ABSENT_FIELDS` | | `1` để query danh sách được chấp nhận như emulator Firestore (xem bước 1) |
| `CHANGELOG_RETENTION` | | Giữ nhật ký thay đổi bao lâu. Mặc định `168h` (7 ngày), tối thiểu `1h`, `0` = giữ mãi. `triggers` tắt lâu hơn mức này sẽ sót sự kiện |
| `KOR_PORT`, `ADMIN_PORT`, `API_PORT` | | Đổi cổng trên máy (6565, 8081, 8080) |

**Gõ lệnh ngắn hơn:** thêm vào `.env` rồi chỉ cần `docker compose up -d --build`:

```ini
COMPOSE_PROFILES=functions
COMPOSE_PATH_SEPARATOR=:
COMPOSE_FILE=docker-compose.yml:docker-compose.web.yml:docker-compose.sa.yml
```

Bỏ file nào không dùng. Phần dưới giả sử bạn đã đặt như vậy.

## Đưa một dự án vào

Làm theo thứ tự. **Chép dữ liệu (bước 3) trước khi bật functions lần đầu**, để trigger không
chạy trên dữ liệu cũ.

### 1. Rules

Lấy `firestore.rules` của dự án (Firebase Console → Firestore → Rules), đặt `RULES_FILE` trỏ tới nó.
Sửa file thì Kor tự nạp lại sau khoảng 5 giây (không thấy đổi thì
`docker compose restart kord caddy`).

- Một bộ Kor dùng **một** file rules cho mọi database của project.
- Kor có thể **chặn chặt hơn** Firestore với query lọc theo khoảng (`<`, `>`) mà rules cũng kiểm
  field đó. Thử kỹ các màn hình có danh sách. Chi tiết: [docs/security.md](../docs/security.md).
- Rules kiểu `allow list: if !resource.data.keys().hasAny(['giaVon'])` (cấm theo field, query không
  lọc field đó): mặc định Kor **từ chối**, emulator Firestore thì cho qua. Đặt
  `RULES_LIST_ABSENT_FIELDS=1` để Kor cho qua, với điều kiện **mọi tài liệu trả về đều đạt rule**
  (emulator trả cả tài liệu có field cấm). Đổi lại, người gọi có thể suy ra từ việc bị từ chối rằng
  kết quả có tài liệu bị cấm, và lọc theo khoảng để dò giá trị của nó. Chỉ bật khi collection đó
  không chứa tài liệu có field cấm. `count()` vẫn bị chặn như cũ.

### 2. Index (cho nhanh, không bắt buộc)

Không có index thì query vẫn đúng, chỉ chậm khi dữ liệu lớn.

```bash
firebase firestore:indexes --project <project> > firestore.indexes.json
docker compose run --rm -v "${PWD}/firestore.indexes.json:/indexes.json:ro" --entrypoint kor kord index apply -file /indexes.json -all
docker compose run --rm --entrypoint kor kord index backfill
```

Database đặt tên riêng thì thêm `--database <tên>` vào lệnh `firebase`.

### 3. Chép dữ liệu

Tải khoá service account (Firebase Console → Project settings → Service accounts), lưu ở
`secrets/sa.json` (thư mục này đã bị Git bỏ qua). Linux: `chmod 644 secrets/sa.json`.

Chép **cả database**, gồm mọi subcollection:

```bash
docker compose up -d --build kord
docker compose run --rm -v "${PWD}/secrets/sa.json:/sa.json:ro" --entrypoint kor kord import -all -kor kord:6565 -creds /sa.json -project <project>
```

Rồi kiểm lại, thay `import` thành `verify` (mong đợi `missing=0 mismatch=0`).

- Database đặt tên riêng: thêm `-database <tên>`, và chạy riêng cho từng database.
- `<project>` phải trùng `PROJECT_ID`. Kiểu dữ liệu được giữ nguyên; `createTime`/`updateTime`
  của document thì thành thời điểm chép.
- Lệnh in số document theo từng collection, hãy so với Firebase Console.
- Đứt giữa chừng: chạy lại là được (ghi đè). Database lớn thì dùng `-resume-after <đường/dẫn>`
  với đường dẫn document cuối cùng đã xong, để khỏi tốn lượt đọc lại.
- **Chép trong lúc app đang ghi sẽ sót thay đổi.** Lần chuyển thật nên tạm ngừng ghi. Document
  đã bị xoá ở Google sau lần chép trước **không** được xoá theo ở Kor.
- Mỗi document tốn một lượt đọc Firestore (tính tiền), `verify` tốn thêm một lượt nữa.

Chỉ chép một collection (không gồm subcollection): bỏ `-all`, thêm `-collection users`.
Muốn quay về Firestore: xem `kor export` trong [docs/cli.md](../docs/cli.md) (cũng theo từng collection).

### 4. Cloud Functions

```ini
FUNCTIONS_DIR=../du-an/functions
```

Thư mục cần có `package.json` (trường `main`, kèm `firebase-functions` và `firebase-admin`).
TypeScript được build bằng `npm run build`. Code không phải sửa.

- **Biến môi trường và secret** (`defineString`, `defineSecret`): ghi vào `<FUNCTIONS_DIR>/.env`.
  Chỉ file `.env` được đọc, không đọc `.env.<project>` hay `.secret.local`.
- **Gọi Auth, Storage, FCM của Google:** đặt `SERVICE_ACCOUNT_FILE` và dùng `docker-compose.sa.yml`.
- **Bucket Storage mặc định:** không được tự đặt. Truyền tên bucket trong code, hoặc thêm vào `.env`:
  `FIREBASE_CONFIG={"projectId":"...","storageBucket":"..."}`
- **`getStorage().bucket()`, `getDatabase()` không truyền tên:** đặt `STORAGE_BUCKET`, `DATABASE_URL`
  trong `.env` (lấy từ cấu hình web của dự án).
- **Transaction:** đọc bằng `get`, query và `count()` đều được, như trên Firestore. Khác một điểm:
  Kor không khoá lúc đọc mà kiểm lại lúc commit. Nhiều người giành đúng một chỗ thì transaction
  tự chạy lại, quá số lần thử (mặc định 5) thì báo `ABORTED`.
- **IP người gọi** (`rawRequest.ip`): là IP thật khi đi qua Caddy. Docker Desktop (Windows, Mac) có thể
  che IP gốc, lúc đó mọi người dùng chung một IP: nếu hàm của bạn chặn theo IP, hãy chạy trên Linux.
- **Địa chỉ hàm:** `/<tên hàm>`. Hàm gom nhóm `exports.api = { ping }` là `/api-ping`.
- **Chỉ có `onCall`/`onRequest`:** service `triggers` sẽ khởi động lại liên tục. Chạy `docker compose up -d --build kord admin api`.
- **Sửa code xong:** `docker compose up -d --build` lại.

Xem nhật ký: `docker compose logs -f api triggers`

Sau khi chạy ở đây, **xoá hàm đó trên Google** (`firebase functions:delete <tên>`), kẻo lịch hẹn chạy hai nơi.

### 5. Cho web/app gọi vào

Trỏ hai tên miền về máy, mở cổng 80 và 443, rồi:

```ini
FIRESTORE_DOMAIN=db.example.com
API_DOMAIN=api.example.com
WEB_ORIGINS=https://example.com
RULES_FILE=../du-an/firestore.rules
```

Caddy tự xin chứng chỉ HTTPS. Sửa trong code web:

```js
import { initializeFirestore } from "firebase/firestore";
import { getFunctions, httpsCallable } from "firebase/functions";

// thay cho getFirestore(app); bỏ tham số cuối nếu dùng (default)
const db = initializeFirestore(app, { host: "db.example.com", ssl: true }, "<database>");

// thay cho getFunctions(app, "asia-southeast1")
const functions = getFunctions(app, "https://api.example.com");
```

`getAuth(app)` giữ nguyên. Đừng gọi `connectFirestoreEmulator`.

- Web có **Content-Security-Policy** thì thêm hai tên miền vào `connect-src`.
- Android/iOS/Flutter: đặt `host` của Firestore, xem [docs/security.md](../docs/security.md).
- Web vẫn để ở Firebase Hosting được, chỉ phần dữ liệu và functions về máy bạn. Riêng `rewrites`
  tới function (kiểu `/api/**`) không trỏ sang server ngoài được: web phải gọi thẳng `API_DOMAIN`
  (hàm cần bật CORS, cookie thành khác site), hoặc chuyển cả web về chạy sau Caddy.

### Không mở cổng được: dùng Cloudflare Tunnel

Máy tự nối ra Cloudflare, nên không cần mở cổng 80/443, không cần IP tĩnh. Tên miền phải đang do
Cloudflare quản lý.

> **Chỉ dùng cho web.** SDK Android, iOS và Flutter (bản điện thoại) nói gRPC, thứ mà Cloudflare Tunnel
> [chưa hỗ trợ](https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/use-cases/grpc/)
> cho tên miền công khai. Có app điện thoại đọc thẳng Firestore thì dùng cách mở cổng ở trên.

1. Vào [Cloudflare](https://dash.cloudflare.com) → **Networking → Tunnels → Create a tunnel**, đặt tên.
   Màn hình sau hiện một lệnh cài đặt: **đừng chạy**, chỉ chép chuỗi dài bắt đầu bằng `eyJ`. Đó là token.
2. Điền `.env` (bốn dòng ở bước 5 vẫn cần):

   ```ini
   TUNNEL_TOKEN=eyJ...
   COMPOSE_FILE=docker-compose.yml:docker-compose.web.yml:docker-compose.tunnel.yml
   ```

   Có dùng `docker-compose.sa.yml` thì thêm vào cuối dòng. `COMPOSE_PATH_SEPARATOR=:` vẫn giữ.
3. Chạy `docker compose up -d --build`, đợi trang Cloudflare báo tunnel đã kết nối.
4. Mở tunnel đó, tab **Routes → Add route → Published application**, thêm hai dòng:

   | Tên miền | Service URL |
   |---|---|
   | `db.example.com` (đúng `FIRESTORE_DOMAIN`) | `http://kord:80` |
   | `api.example.com` (đúng `API_DOMAIN`) | `http://kord:80` |

5. Thử: mở `https://api.example.com/<tên hàm onRequest>`. Code web sửa y như ở trên.

- **Đừng** thêm route nào tới `kord:6565`, `kord:6566` hay `admin:8081`: hai cổng đầu không có xác thực, ai
  vào cũng đọc và xoá được hết dữ liệu.
- Chứng chỉ miễn phí của Cloudflare chỉ phủ một cấp: `db.example.com` được, `db.app.example.com` thì không.
- Hàm chạy quá 125 giây mà chưa trả lời thì Cloudflare cắt (lỗi 524).
- Đừng bật Cloudflare Access hay thử thách chống bot cho hai tên miền này, web sẽ không gọi được.
- Lộ token thì vào trang tunnel đổi token mới ngay.

## Nhiều dự án trên một máy

Mỗi dự án một thư mục riêng. Compose đặt tên theo thư mục nên dữ liệu không lẫn nhau.

```bash
git clone https://github.com/trankhoinguyen68/kor.git kor-duan-b
```

Trong `.env` của dự án thứ hai, đổi cổng: `KOR_PORT=6575`, `ADMIN_PORT=8091`, `API_PORT=8090`.

Cổng 80/443 chỉ một bộ giữ được. Muốn mở web cho nhiều dự án trên cùng một máy thì dùng
[Cloudflare Tunnel](#không-mở-cổng-được-dùng-cloudflare-tunnel), mỗi dự án một tunnel riêng.

## Vận hành

| Việc | Lệnh |
|---|---|
| Xem trạng thái | `docker compose ps` |
| Xem nhật ký | `docker compose logs -f kord` |
| Số liệu dữ liệu | `docker compose run --rm --entrypoint kor kord stats` |
| Tắt (giữ dữ liệu) | `docker compose down` |
| **Xoá sạch dữ liệu** | `docker compose down -v` |

**Sao lưu** (nên đặt lịch, và chép file ra máy khác):

```bash
docker compose exec -T postgres pg_dump -U kor --clean --if-exists -f /tmp/backup.sql kor
docker compose cp postgres:/tmp/backup.sql backup.sql
```

**Khôi phục** (ghi đè dữ liệu hiện tại):

```bash
docker compose stop kord admin api triggers
docker compose cp backup.sql postgres:/tmp/restore.sql
docker compose exec -T postgres psql -U kor -d kor -v ON_ERROR_STOP=1 -f /tmp/restore.sql
docker compose start kord admin api triggers
```

Bỏ tên service nào bạn không chạy. Có dùng Caddy thì thêm `caddy` vào cả hai lệnh `stop` và `start`.

**Khôi phục sang máy khác:** chép repo, `.env`, `secrets/` và `backup.sql` sang, bật riêng PostgreSQL rồi
nạp dữ liệu **trước khi** bật phần còn lại:

```bash
docker compose up -d --wait postgres
docker compose cp backup.sql postgres:/tmp/restore.sql
docker compose exec -T postgres psql -U kor -d kor -v ON_ERROR_STOP=1 -f /tmp/restore.sql
docker compose up -d --build
```

Trigger không chạy lại trên dữ liệu cũ. Sự kiện chưa xử lý xong lúc sao lưu thì không được chạy bù.

**Lấy bản Kor mới của tác giả:**

```bash
git remote add upstream https://github.com/omelas-tech/kor.git
git fetch upstream
git merge upstream/main
```

## Lỗi hay gặp

| Thấy | Nguyên nhân và cách xử lý |
|---|---|
| `dat PROJECT_ID trong .env` | Chưa điền `.env` |
| Trang quản trị trống | Sai `PROJECT_ID` hoặc `FIRESTORE_DATABASE` |
| `port is already allocated` | Đổi `KOR_PORT`, `ADMIN_PORT`, `API_PORT` |
| `no servable functions selected` | Không có trigger hay lịch hẹn: đừng chạy `triggers` |
| Trigger không chạy ngay sau khi khởi động | Đợi vài giây. Ghi trước lúc đăng ký xong không kích hoạt |
| `permission-denied` ở web | Chưa đặt `RULES_FILE`, hoặc Kor chặn chặt hơn (xem bước 1, gồm `RULES_LIST_ABSENT_FIELDS`) |
| Web mất kết nối sau khi `kord` khởi động lại | Caddy dùng chung mạng với `kord`: `docker compose restart caddy` |
| Cloudflare báo 502 | Service URL phải là `http://kord:80`. Vừa khởi động lại `kord` thì `docker compose restart caddy` |
| Cloudflare báo 1033 | Tunnel chưa nối: `docker compose logs cloudflared`, xem lại `TUNNEL_TOKEN` |
| Lỗi CORS | `WEB_ORIGINS` phải đúng địa chỉ web, gồm cả `https://` |
| Không có chứng chỉ HTTPS | Tên miền chưa trỏ đúng, hoặc cổng 80/443 bị chặn: `docker compose logs caddy` |
| Đổi `POSTGRES_PASSWORD` xong không kết nối được | Mật khẩu cũ vẫn nằm trong dữ liệu. Đặt lại như cũ |

## Bảo mật

- Cổng của Kor (6565) **không có xác thực**. Compose chỉ mở nó trên `127.0.0.1`, đừng mở rộng.
- Trang quản trị không có HTTPS, chỉ mở trên máy chạy Docker. Ở xa thì đi qua SSH:
  `ssh -L 8081:127.0.0.1:8081 user@may-chu`
- Đừng commit `.env`, `secrets/`, dữ liệu hay rules của dự án vào repo này (repo đang public).

## Đã kiểm tới đâu

GitHub Actions dựng cả bộ và chạy [`smoke/run.sh`](smoke/run.sh) mỗi lần push:
trang quản trị (database đặt tên riêng), `onRequest`, `onCall`, trigger, realtime trên trình duyệt
qua HTTPS, rules chặn đúng, IP người gọi, query trong transaction, `recursiveDelete`, lệnh chép cả
database, index, sao lưu và khôi phục (cả sang một PostgreSQL mới),
và cấu hình Cloudflare Tunnel với một proxy đóng vai Cloudflare.

Đã chạy thử thêm (một lần, không nằm trong CI) với một ứng dụng thật có sẵn: hơn 150 test viết cho
emulator Firestore cho kết quả **giống hệt** emulator 1.22.0 từng test một (bật
`RULES_LIST_ABSENT_FIELDS=1`), và trên trình duyệt thì đăng nhập, bán hàng qua Cloud Function, xem dữ
liệu đổi realtime đều chạy (đăng nhập qua emulator Auth).

## Transaction khác Firestore chỗ nào

- Tài liệu vừa gây tranh chấp thì các transaction sau **xếp hàng** để đọc nó (tối đa vài giây mỗi
  lượt), thay vì cùng đọc rồi cùng hỏng. Hàng đợi nằm trong bộ nhớ một `kord`.
- Đọc trong transaction mà dữ liệu đã đọc trước đó vừa bị đổi thì transaction bị huỷ ngay (SDK tự
  chạy lại).
- Một `kord` chỉ phục vụ web/app của **một** project; project khác cần thêm một `kord`.

**Chưa có:** `sum()`/`average()`; giới hạn thời gian chạy và số lượt song song theo từng hàm (mọi
hàm `onRequest`/`onCall` chung một tiến trình, một hàm sập thì cả nhóm khởi động lại).

**Chưa kiểm:** đăng nhập thật bằng Firebase Auth với bộ này, service account, `kor import` từ
Firestore thật (mới thử với emulator), tên miền thật, tunnel Cloudflare thật, máy Windows/Mac, tải nặng.
