# Chạy Kor trên máy của bạn

[![selfhost](https://github.com/trankhoinguyen68/kor/actions/workflows/selfhost.yml/badge.svg)](https://github.com/trankhoinguyen68/kor/actions/workflows/selfhost.yml)

Bộ này thay **Firestore** và **Cloud Functions** bằng máy của bạn, giữ nguyên SDK Firebase.
Đây là fork của [omelas-tech/kor](https://github.com/omelas-tech/kor) (Apache 2.0). Kor còn là
bản alpha: **sao lưu đều, thử kỹ trước khi dùng thật.**

- [Gồm những gì](#gồm-những-gì) · [Chạy thử](#chạy-thử-5-phút) · [Cấu hình](#cấu-hình-env)
- [Đưa một dự án vào](#đưa-một-dự-án-vào) · [Hai ứng dụng chung một project](#hai-ứng-dụng-chung-một-project) · [Nhiều dự án](#nhiều-dự-án-trên-một-máy)
- [Ngày chuyển thật](#ngày-chuyển-thật) · [Quay về Google](#quay-về-google) · [Máy nhiều RAM](#máy-nhiều-ram)
- [Vận hành](#vận-hành) · [Sao lưu](#sao-lưu) · [Báo khi hỏng](#báo-khi-hỏng) · [Lỗi hay gặp](#lỗi-hay-gặp) · [Đã kiểm tới đâu](#đã-kiểm-tới-đâu)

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
| `backup` | Sao lưu mỗi ngày, có thử khôi phục | luôn |
| `monitor` | Canh các service, hỏng thì báo Telegram | luôn |
| `triggers` | `onDocument*`, `onSchedule` | profile `functions` |
| `api` | `onRequest`, `onCall` | profile `functions` |
| `caddy` | HTTPS cho web/app bên ngoài | thêm `docker-compose.web.yml` |
| `web` | Trang web tĩnh, thay Firebase Hosting | thêm `docker-compose.site.yml` |
| `triggers2`, `api2` | Thư mục functions thứ hai | thêm `docker-compose.app2.yml` |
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

## Cài thật bằng hỏi–đáp

```bash
selfhost/setup.sh
```

Nó hỏi vài câu (project, rules, functions, tên miền, Cloudflare Tunnel, RAM), tự sinh mật khẩu rồi viết `.env`.
Chạy lại lúc nào cũng được, Enter để giữ giá trị cũ. Xong thì `docker compose up -d --build`, rồi khám:

```bash
selfhost/check.sh
```

Nó xem service nào chết, có cổng nào lộ ra ngoài, `.env` có lọt vào git, rules có chỗ nào cho ai cũng ghi, tên miền
có tới được và có chặn người lạ, và có bản sao lưu trong ngày không. Không sửa gì. Muốn hiểu hay tự sửa từng dòng thì
xem bảng dưới.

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
| `CLIENT_RATE` | | Mỗi địa chỉ IP được gọi Firestore bao nhiêu lần một giây. Mặc định `200` (dồn được gấp 5 lần), `0` = không giới hạn. Cả văn phòng ra chung một IP thì tính chung |
| `BACKUP_*`, `RCLONE_*` | nên đặt | Xem [Sao lưu](#sao-lưu) |
| `TELEGRAM_TOKEN`, `TELEGRAM_CHAT`, `ALERT_URL`, `HEARTBEAT_URL`, `MONITOR_URLS` | nên đặt | Xem [Báo khi hỏng](#báo-khi-hỏng) |
| `PG_*`, `KORD_MEMORY`, `KORD_GOMEMLIMIT`, `KORD_CONNECTIONS` | | Xem [Máy nhiều RAM](#máy-nhiều-ram) |
| `WEB_DOMAINS`, `WEB_DIR`, ... | khi phục vụ web | Xem [bước 6](#6-phục-vụ-luôn-trang-web-không-bắt-buộc) |
| `FUNCTIONS_DIR_2` | khi có app thứ hai | Xem [Hai ứng dụng](#hai-ứng-dụng-chung-một-project) |
| `TZ` | | Múi giờ của sao lưu và cảnh báo. Mặc định `Asia/Ho_Chi_Minh` |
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
`docker compose restart kord`).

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

Không có index thì query vẫn đúng, chỉ chậm khi dữ liệu lớn. File của Firebase chỉ ghi index ghép nhiều field;
index một field (như `orderBy("createdAt")`) Firestore tự có. Ở đây `kord` tự dựng: query nào ba lần phải đọc cả
một bảng lớn (từ 5.000 document) thì có index sau đó, nhật ký ghi `index ready`. Tắt bằng `KORD_AUTO_INDEX=0`.

```bash
firebase firestore:indexes --project <project> > firestore.indexes.json
docker compose run --rm -v "${PWD}/firestore.indexes.json:/indexes.json:ro" --entrypoint kor kord index apply -file /indexes.json -all
docker compose run --rm --entrypoint kor kord index backfill
```

Database đặt tên riêng thì thêm `--database <tên>` vào lệnh `firebase`.

File đó cũng ghi **TTL** (tự xoá document hết hạn theo một field). TTL không tự có, phải nạp một lần:

```bash
docker compose run --rm -v "${PWD}/firestore.indexes.json:/indexes.json:ro" --entrypoint kor kord ttl apply -file /indexes.json
```

Kor xoá document hết hạn vài phút một lần. Trigger `onDocumentDeleted` có chạy, như trên Firestore.

### 3. Chép dữ liệu

Tải khoá service account (Firebase Console → Project settings → Service accounts), lưu ở
`secrets/sa.json` (thư mục này đã bị Git bỏ qua). Linux: `chmod 644 secrets/sa.json`.

Chép **cả database**, gồm mọi subcollection:

```bash
docker compose up -d --build kord
docker compose run --rm -v "${PWD}/secrets/sa.json:/sa.json:ro" --entrypoint kor kord import -all -kor kord:6565 -creds /sa.json -project <project>
```

Rồi kiểm lại, thay `import` thành `verify` (mong đợi `missing=0 mismatch=0 extra=0 times=0`).

- Database đặt tên riêng: thêm `-database <tên>`, và chạy riêng cho từng database.
- `<project>` phải trùng `PROJECT_ID`. Kiểu dữ liệu và `createTime`/`updateTime` được giữ nguyên.
- Lệnh in số document theo từng collection, hãy so với Firebase Console.
- Chạy lại lúc nào cũng được: document đã giống thì bỏ qua, chỉ ghi cái khác. Đứt giữa chừng thì lệnh in
  sẵn `-resume-after <đường/dẫn>` để chạy tiếp mà khỏi đọc lại từ đầu.
- Thêm `-prune` để **xoá ở Kor** những document Google không có (đã bị xoá sau lần chép trước). Đừng dùng khi
  app đã ghi vào Kor: dữ liệu mới sẽ mất. `-dry-run` chỉ xem, không ghi.
- **Chép trong lúc app đang ghi sẽ sót thay đổi**: lần chuyển thật phải ngừng ghi, xem
  [Ngày chuyển thật](#ngày-chuyển-thật).
- Mỗi document tốn một lượt đọc Firestore (tính tiền), `verify` tốn thêm một lượt nữa.

Chỉ chép một collection (không gồm subcollection): bỏ `-all`, thêm `-collection users`.
Muốn quay về Firestore: xem [Quay về Google](#quay-về-google).

> **Đừng dùng `kor mirror` để chạy song song Google và Kor với dữ liệu thật.** Lúc bật lần đầu nó chép đè
> Firestore lên Kor, và hai bên cùng sửa một document thì một bản mất. Hãy chuyển dứt một lần.

### 4. Cloud Functions

```ini
FUNCTIONS_DIR=../du-an/functions
```

Thư mục cần có `package.json` (trường `main`, kèm `firebase-functions` và `firebase-admin`).
TypeScript được build bằng `npm run build` (thư mục functions được build một mình:
bước `prebuild` cần file ở ngoài thì bị bỏ qua, có in dòng cảnh báo `!!!`). Code không phải sửa.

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
- **Hàm không thấy mình đang ở "emulator":** biến `FIRESTORE_EMULATOR_HOST` chỉ SDK dùng, code đọc
  `process.env` không thấy. Biến `K_SERVICE` của Cloud Run thì không có; code dựa vào nó để biết đang chạy thật
  thì đặt biến tương ứng của bạn trong `<FUNCTIONS_DIR>/.env`.
- **Giới hạn theo từng hàm:** `timeoutSeconds` (mặc định 60 giây như Google), `maxInstances` × `concurrency` được
  giữ đúng. Hàm quá giờ trả 504, lịch hẹn quá giờ tính là hỏng và không chặn lượt sau. Khác Google: code quá giờ
  không bị ngắt giữa chừng. Body tối đa 32 MB.
- **Lịch hẹn:** máy tắt dưới 1 giờ thì lượt bị lỡ được chạy bù một lần; lượt đang chạy mà bị ngắt thì chạy lại một lần.
- **Địa chỉ hàm:** `/<tên hàm>`. Hàm gom nhóm `exports.api = { ping }` là `/api-ping`.
- **Chỉ có `onCall`/`onRequest`:** service `triggers` sẽ khởi động lại liên tục. Thêm `--scale triggers=0` vào lệnh `up`.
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
  (hàm cần bật CORS, cookie thành khác site), hoặc chuyển cả web về máy này như bước 6.
- `kord` khởi động lại (cập nhật, đổi cấu hình): request đang tới được giữ tối đa 15 giây, web tự nối lại.

### 6. Phục vụ luôn trang web (không bắt buộc)

Thay cho Firebase Hosting. Dùng đúng phần `hosting` trong `firebase.json` của dự án: `headers`, `redirects`,
`cleanUrls`, `rewrites`, cả rewrite tới function. Build web như thường (`npm run build`), rồi:

```ini
WEB_DOMAINS=example.com, www.example.com
WEB_DIR=../du-an
# WEB_PUBLIC=dist       # thư mục build trong WEB_DIR
# WEB_SITE=ten-site     # khi "hosting" là một danh sách
# WEB2_DOMAINS=app2.example.com    # web thứ hai, nếu có (kèm WEB2_DIR, WEB2_PUBLIC, WEB2_SITE)
```

Thêm `docker-compose.site.yml` vào `COMPOSE_FILE`. Nhiều tên miền thì cách nhau bằng dấu phẩy **và dấu cách**.

- Tên miền web phải nằm trong `WEB_ORIGINS`, và trong Firebase Console → Authentication → Settings →
  **Authorized domains**, không thì đăng nhập Google bị từ chối.
- Build lại web xong: `docker compose restart web`.

### Không mở cổng được: dùng Cloudflare Tunnel

Máy tự nối ra Cloudflare, nên không cần mở cổng 80/443, không cần IP tĩnh. Tên miền phải đang do
Cloudflare quản lý.

> **Chỉ dùng cho web.** SDK Android, iOS và Flutter (bản điện thoại) nói gRPC, thứ mà Cloudflare Tunnel
> [chưa hỗ trợ](https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/use-cases/grpc/)
> cho tên miền công khai. Có app điện thoại đọc thẳng Firestore thì dùng cách mở cổng ở trên.

1. Vào [Cloudflare](https://dash.cloudflare.com) → **Networking → Tunnels → Create a tunnel**, đặt tên.
   Màn hình sau hiện một lệnh cài đặt: **đừng chạy**, chép nguyên lệnh đó.
2. Chạy `selfhost/setup.sh`, chọn Cloudflare Tunnel rồi dán vào. Hoặc tự điền `.env` (token là chuỗi dài bắt đầu bằng
   `eyJ`; các dòng ở bước 5 vẫn cần):

   ```ini
   TUNNEL_TOKEN=eyJ...
   COMPOSE_FILE=docker-compose.yml:docker-compose.web.yml:docker-compose.tunnel.yml
   ```

   Có dùng `docker-compose.sa.yml` thì thêm vào cuối dòng. `COMPOSE_PATH_SEPARATOR=:` vẫn giữ.
3. Chạy `docker compose up -d --build`, đợi trang Cloudflare báo tunnel đã kết nối.
4. Mở tunnel đó, tab **Routes → Add route → Published application**, thêm hai dòng:

   | Tên miền | Service URL |
   |---|---|
   | `db.example.com` (đúng `FIRESTORE_DOMAIN`) | `http://caddy:80` |
   | `api.example.com` (đúng `API_DOMAIN`) | `http://caddy:80` |

   Có dùng `docker-compose.site.yml` thì thêm mỗi tên miền trong `WEB_DOMAINS` một dòng, cũng `http://caddy:80`.
5. Thử: mở `https://api.example.com/<tên hàm onRequest>`. Code web sửa y như ở trên.

- `cloudflared` chỉ nhìn thấy `caddy`, nên không lỡ tay mở `kord:6565` hay trang quản trị ra internet được.
  Đừng cho nó vào thêm mạng khác: cổng 6565 không có xác thực.
- Chứng chỉ miễn phí của Cloudflare chỉ phủ một cấp: `db.example.com` được, `db.app.example.com` thì không.
- Hàm chạy quá 125 giây mà chưa trả lời thì Cloudflare cắt (lỗi 524).
- Đừng bật Cloudflare Access hay thử thách chống bot cho hai tên miền này, web sẽ không gọi được.
- Lộ token thì vào trang tunnel đổi token mới ngay.

## Hai ứng dụng chung một project

Hai web/app dùng chung một project Firebase (chung dữ liệu, chung rules) thì chạy trên **một** bộ Kor:

```ini
FUNCTIONS_DIR=../app-1/functions
FUNCTIONS_DIR_2=../app-2/functions
```

Thêm `docker-compose.app2.yml` vào `COMPOSE_FILE`. Mỗi bên có `.env` riêng, tiến trình riêng, một bên sập không kéo
bên kia. Hàm của cả hai gọi ở cùng `API_DOMAIN`; tên hàm không được trùng. Khoá `SERVICE_ACCOUNT_FILE` dùng chung.

`RULES_FILE` chỉ có một: phải là bản đủ cho cả hai app. Trên Firebase cũng vậy, bản deploy sau cùng là bản có hiệu lực.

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

### Sao lưu

Service `backup` chạy sẵn: mỗi ngày một bản lúc 3 giờ sáng vào `./backups`, **nạp thử** vào một database tạm và
đếm lại số document, giữ 14 ngày. Hỏng thì báo và một giờ sau thử lại.

```ini
BACKUP_AT=03:00
BACKUP_KEEP_DAYS=14
BACKUP_DIR=./backups
# Bản thứ hai ở ổ khác hay NAS (thư mục đã mount):
BACKUP_COPY_DIR=/mnt/nas/kor
# và/hoặc trên mạng, bằng rclone (Google Drive, S3, ...): thư mục chứa rclone.conf, và nơi chép tới
RCLONE_DIR=./secrets/rclone
RCLONE_REMOTE=gdrive:kor-backup
```

> Bản sao lưu nằm cùng máy thì **mất máy là mất luôn**. Đặt ít nhất một trong hai cách chép ra ngoài. Bản sao lưu
> chứa toàn bộ dữ liệu, không mã hoá: chép lên mạng thì dùng remote kiểu `crypt` của rclone.

**NAS (TrueNAS, Synology...).** Chia sẻ một thư mục qua NFS cho riêng IP máy này, cho phép `root` ghi (TrueNAS:
Maproot User = `root`), và bật snapshot bên NAS để máy này có bị phá thì bản sao lưu vẫn còn. Trên máy chạy Kor:

```bash
sudo apt install -y nfs-common && sudo mkdir -p /mnt/nas && sudo chattr +i /mnt/nas
```

```bash
echo '10.10.10.2:/mnt/tank/kor-backup /mnt/nas nfs4 _netdev,nofail,soft,timeo=100 0 0' | sudo tee -a /etc/fstab
```

```bash
sudo systemctl daemon-reload && sudo mount /mnt/nas && sudo mkdir -p /mnt/nas/kor
```

`chattr +i` để lúc NAS chưa gắn được thì service `backup` không chạy, thay vì lặng lẽ ghi vào ổ của máy này. Cho Docker
đợi NAS lúc khởi động máy (NAS hỏng thì Kor vẫn chạy):

```bash
sudo mkdir -p /etc/systemd/system/docker.service.d && printf '[Unit]\nAfter=mnt-nas.mount\n' | sudo tee /etc/systemd/system/docker.service.d/nas.conf
```

**Đừng để dữ liệu của PostgreSQL (`kor-pgdata`) trên NAS**: chậm, và NAS khởi động lại là Kor đứng theo.

Tạo `rclone.conf`: `docker compose run --rm backup rclone config`, làm theo hướng dẫn trên màn hình
(`RCLONE_DIR` phải đặt trước).

| Việc | Lệnh |
|---|---|
| Làm ngay một bản (trước khi cập nhật) | `docker compose exec backup backup now` |
| Xem các bản | `docker compose exec backup backup list` |

Thử khôi phục cần chỗ trống bằng dữ liệu thật trên ổ của PostgreSQL. Không đủ thì `BACKUP_TEST=0`.

**Khôi phục.** Dữ liệu hiện tại không bị xoá mà được đổi tên, lệnh in ra tên đó:

```bash
docker compose stop kord admin api triggers
docker compose exec backup backup restore kor-20260101-030000.dump
docker compose up -d
```

**Khôi phục sang máy khác:** chép repo, `.env`, `secrets/` và file `.dump` (vào `backups/`) sang, rồi **trước khi** bật
phần còn lại:

```bash
docker compose up -d --build --wait postgres backup
docker compose exec backup backup restore kor-20260101-030000.dump
docker compose up -d --build
```

Trigger không chạy lại trên dữ liệu cũ. Sự kiện chưa xử lý xong lúc sao lưu thì không được chạy bù.

### Báo khi hỏng

Service `monitor` xem mỗi phút: `kord`, PostgreSQL, `api`, `triggers`, trang quản trị, ổ đĩa đầy (85%), 30 giờ chưa có
bản sao lưu, hàm nền bị lỗi. Hỏng 3 phút liền thì báo, hết thì báo lại.

```ini
# Telegram: tạo bot với @BotFather, nhắn cho nó một câu, lấy chat id ở https://api.telegram.org/bot<TOKEN>/getUpdates
TELEGRAM_TOKEN=123456:ABC...
TELEGRAM_CHAT=123456789
# hoặc một địa chỉ nhận POST, ví dụ ntfy
# ALERT_URL=https://ntfy.sh/ten-kenh-kho-doan
# Địa chỉ công khai cần thử thêm (bắt được cả lỗi tên miền, tunnel), cách nhau bằng dấu cách
MONITOR_URLS=https://api.example.com/__health
# Máy chết hẳn thì không tự báo được: healthchecks.io (miễn phí) báo bạn khi không còn nhận được tín hiệu
HEARTBEAT_URL=https://hc-ping.com/...
```

Thử ngay: `docker compose stop kord`, đợi 4 phút có tin, rồi `docker compose start kord`.

### Máy nhiều RAM

Mặc định đủ chạy trên máy 4 GB. Ví dụ dành **32 GB** cho cả bộ:

```ini
PG_SHARED_BUFFERS=10GB
PG_CACHE=20GB
PG_WORK_MEM=32MB
PG_MAINTENANCE_MEM=1GB
PG_MAX_WAL=8GB
PG_SHM=2g
KORD_CONNECTIONS=40
KORD_GOMEMLIMIT=6GiB
KORD_MEMORY=8g
```

`PG_CACHE` chỉ là ước lượng cho PostgreSQL biết, không chiếm RAM. Đổi xong thì `docker compose up -d`. Ổ SSD đáng
tiền hơn RAM: mỗi lần ghi phải chờ ổ đĩa.

### Cập nhật

Sao lưu trước (`backup now`), rồi `git pull` và `docker compose up -d --build`. `kord` tự nâng cấp cấu trúc dữ liệu
lúc khởi động; **bản cũ không mở được dữ liệu đã nâng cấp**, muốn lùi thì phải khôi phục từ bản sao lưu.

**Lấy bản Kor mới của tác giả:**

```bash
git remote add upstream https://github.com/omelas-tech/kor.git
git fetch upstream
git merge upstream/main
```

## Ngày chuyển thật

Làm thử trọn vẹn một lần trước, với bản chép của dữ liệu thật, trên đúng máy sẽ dùng.

**Trước đó vài ngày**
1. Rules, index (bước 2, gồm TTL), functions, tên miền, sao lưu, cảnh báo: chạy đủ.
2. `import -all` lần đầu (lâu nhất), rồi `verify -all`.
3. Mở web bản trỏ sang Kor bằng tài khoản thật của từng vai trò, đi qua mọi màn hình có danh sách.

**Trong giờ chuyển** (chọn lúc vắng)
1. Ngừng ghi ở Google: tắt web cũ hoặc deploy rules `allow write: if false`; xoá hoặc tắt các hàm và lịch hẹn
   trên Google; tạm ngừng webhook từ bên ngoài (ngân hàng, vận chuyển...).
2. `docker compose stop triggers` (và `triggers2`), để lịch hẹn không chạy trên dữ liệu chép dở.
3. `import -all -prune` (xoá luôn dữ liệu bạn ghi lúc thử), rồi `verify -all`. **Chỉ đi tiếp khi cả bốn số bằng 0.**
4. Có trigger thì cho nó bỏ qua dữ liệu vừa chép: `docker compose run --rm triggers rm -f /state/state.json`
   (và `triggers2`). Rồi `docker compose exec backup backup now`, `docker compose up -d`.
5. Đưa web mới lên, đổi địa chỉ webhook sang `API_DOMAIN`, thử một vòng nghiệp vụ thật.

**Sau đó:** giữ nguyên dữ liệu ở Google vài tuần, và để rules bên đó chặn ghi, kẻo máy nào còn mở web cũ ghi nhầm chỗ.
Công cụ nào đọc thẳng Firestore của Google (Apps Script, BigQuery...) thì từ lúc này đọc dữ liệu cũ.

## Quay về Google

Ngừng ghi ở Kor (`docker compose stop caddy triggers`), xem trước rồi chép ngược lại:

```bash
docker compose run --rm -v "${PWD}/secrets/sa.json:/sa.json:ro" --entrypoint kor kord export -all -prune -dry-run -kor kord:6565 -creds /sa.json -project <project>
```

Đúng ý thì bỏ `-dry-run`. Chỉ document khác nhau mới được ghi. `-prune` xoá ở Google những document đã bị xoá ở Kor.

- Document được ghi lại mang `updateTime` mới (Google không cho đặt); document không đổi thì giữ nguyên.
- Document lớn hơn 1 MiB không chép được, lệnh liệt kê từng cái.
- Bật lại functions ở Google **sau khi** chép xong, kẻo trigger chạy trên dữ liệu chép về.

## Lỗi hay gặp

| Thấy | Nguyên nhân và cách xử lý |
|---|---|
| `dat PROJECT_ID trong .env` | Chưa điền `.env` |
| Trang quản trị trống | Sai `PROJECT_ID` hoặc `FIRESTORE_DATABASE` |
| `port is already allocated` | Đổi `KOR_PORT`, `ADMIN_PORT`, `API_PORT` |
| `no servable functions selected` | Không có trigger hay lịch hẹn: đừng chạy `triggers` |
| Trigger không chạy ngay sau khi khởi động | Đợi vài giây. Ghi trước lúc đăng ký xong không kích hoạt |
| `permission-denied` ở web | Chưa đặt `RULES_FILE`, hoặc Kor chặn chặt hơn (xem bước 1, gồm `RULES_LIST_ABSENT_FIELDS`) |
| `429` hoặc `resource-exhausted` ở web | Quá nhiều request từ một IP: tăng `CLIENT_RATE` |
| Hàm trả `504` | Quá `timeoutSeconds` của hàm (mặc định 60 giây) |
| Hàm trả `429` | Vượt `maxInstances` × `concurrency` hàm khai |
| Web trả `421` | Tên miền không có trong `WEB_DOMAINS` |
| Cloudflare báo 502 | Service URL phải là `http://caddy:80` |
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
database, index, sao lưu tự động và khôi phục (cả sang một PostgreSQL mới), app thứ hai, trang web theo
`firebase.json`, `kord` khởi động lại giữa chừng, cảnh báo, và cấu hình Cloudflare Tunnel với một proxy
đóng vai Cloudflare.

Đã chạy thử thêm (một lần, không nằm trong CI) với một ứng dụng thật có sẵn: hơn 150 test viết cho
emulator Firestore cho kết quả **giống hệt** emulator 1.22.0 từng test một (bật
`RULES_LIST_ABSENT_FIELDS=1`), và trên trình duyệt thì đăng nhập, bán hàng qua Cloud Function, xem dữ
liệu đổi realtime đều chạy (đăng nhập qua emulator Auth).

### Chạy tải

Đo một lần, không nằm trong CI. Máy 4 nhân, 16 GB RAM, chạy chung cả PostgreSQL, `kord` và chương trình tạo tải;
330.000 document giả, rules thật của một ứng dụng, dữ liệu nằm gọn trong RAM, không qua mạng hay HTTPS:

| Thử | Kết quả |
|---|---|
| 1.000 người, mỗi người khoảng 2 giây một thao tác (85% đọc, 15% ghi) | 95% thao tác dưới 25 ms |
| 200 luồng gửi liên tục không nghỉ | khoảng 1.150 thao tác/giây, 95% dưới 350 ms |
| 100 luồng bán hàng cùng giành một bộ đếm | khoảng 400 đơn/giây, số không trùng, kho không lệch |
| 1.000 màn hình realtime cùng mở, ghi 20 đơn/giây | thấy đơn mới sau 0,17 giây (95% dưới 0,31), không sót |
| Dồn 5.000 document có trigger | chạy đủ 5.000 trong 7,6 giây |
| Giết ngang `kord` rồi PostgreSQL khi đang ghi | không mất document nào đã báo ghi xong |

## Transaction khác Firestore chỗ nào

- Tài liệu vừa gây tranh chấp thì các transaction sau **xếp hàng** để đọc nó (tối đa vài giây mỗi
  lượt), thay vì cùng đọc rồi cùng hỏng. Hàng đợi nằm trong bộ nhớ một `kord`.
- Đọc trong transaction mà dữ liệu đã đọc trước đó vừa bị đổi thì transaction bị huỷ ngay (SDK tự
  chạy lại).
- Một `kord` chỉ phục vụ web/app của **một** project; project khác cần thêm một `kord`.

**Chưa có:** `sum()`/`average()`; tiến trình riêng cho từng hàm (mọi hàm `onRequest`/`onCall` của một app
chung một tiến trình, một hàm sập thì cả nhóm khởi động lại).

**Chưa kiểm:** đăng nhập thật bằng Firebase Auth với bộ này, service account, `kor import` từ
Firestore thật (mới thử với emulator), tên miền thật, tunnel Cloudflare thật, máy Windows/Mac, tải nặng.
