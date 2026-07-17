# telegram-pusher-go

Dịch vụ hàng đợi tin nhắn Telegram viết bằng Go. Nhận tin nhắn qua HTTP, lưu vào SQLite, và gửi tuần tự tới Telegram Bot API, tự động retry khi gặp lỗi rate-limit hoặc lỗi tạm thời.

Đây là bản port từ một service PHP gốc (xem comment trong `handler.go`/`worker.go` để đối chiếu hành vi).

## Tính năng

- Nhận tin nhắn qua một endpoint HTTP duy nhất (`POST /`).
- Hỗ trợ gửi tới nhiều `chat_id` cùng lúc: string, string phân tách bởi dấu phẩy, mảng, hoặc số.
- Hỗ trợ gửi hàng loạt tin nhắn trong một request bằng `{"messages": [...]}`.
- Lập lịch gửi tin nhắn tại một thời điểm cụ thể (`time`, unix timestamp).
- Hàng đợi bền vững bằng SQLite (WAL mode), tin nhắn không mất khi service restart.
- Tự động retry khi gặp lỗi tạm thời hoặc `Too Many Requests` (tôn trọng `retry after` từ Telegram).
- Tự động đánh dấu lỗi toàn bộ các tin nhắn PENDING cùng `bot_token`+`chat_id` khi gặp `Unauthorized` / `chat not found`.
- Escape an toàn các thẻ HTML không hợp lệ để không phá vỡ `parse_mode=HTML`.

## Yêu cầu

- Go 1.22+ (nếu build thủ công)
- Docker & Docker Compose (nếu chạy bằng container)

## Cấu hình

Biến môi trường (xem `.env.dist`):

| Biến            | Mặc định           | Ý nghĩa                                   |
|-----------------|--------------------|--------------------------------------------|
| `PORT`          | `8080`             | Cổng HTTP lắng nghe                        |
| `SQLITE_PATH`   | `./data/queue.db`  | Đường dẫn file SQLite lưu hàng đợi         |
| `POLL_INTERVAL` | `2s`               | Chu kỳ worker kiểm tra tin nhắn đến hạn gửi |
| `ADMIN_PASSWORD`| *(rỗng)*           | Mật khẩu cho các route `/admin/*`. Để trống thì các route này bị vô hiệu hóa (trả về 404) |

## Chạy bằng Docker Compose

```bash
cp .env.dist .env
docker compose up -d --build
```

Service sẽ lắng nghe ở `http://localhost:8080`.

## Chạy thủ công (Go)

```bash
go mod download
go run .
```

## API

### `GET /`

Kiểm tra service còn sống:

```json
{ "name": "Telegram Pusher" }
```

### `POST /`

Gửi một tin nhắn:

```json
{
  "bot_token": "123456:ABC-DEF...",
  "chat_id": "111111111",
  "message": "Xin chào!",
  "parse_mode": "HTML",
  "time": null
}
```

Gửi nhiều tin nhắn trong một request:

```json
{
  "messages": [
    { "bot_token": "...", "chat_id": "111111111", "message": "Tin 1" },
    { "bot_token": "...", "chat_id": ["111111111", "222222222"], "message": "Tin 2" }
  ]
}
```

Trường:

- `bot_token` (bắt buộc): token bot Telegram.
- `chat_id` (bắt buộc): string, string phân tách dấu phẩy, mảng, hoặc số. Mỗi id tạo một bản ghi hàng đợi riêng.
- `message` (bắt buộc): nội dung tin nhắn.
- `parse_mode` (tùy chọn): ví dụ `HTML`, `Markdown`.
- `time` (tùy chọn): unix timestamp để lập lịch gửi; bỏ trống/`null`/`0` nghĩa là gửi ngay khi có thể.

Mọi request hợp lệ đều trả về `{"status": true}` ngay lập tức — việc gửi tin diễn ra bất đồng bộ ở background worker.

## Admin panel

Xem tình hình hàng đợi qua giao diện web, bảo vệ bằng HTTP Basic Auth (mật khẩu lấy từ `ADMIN_PASSWORD` trong `.env`, username tùy ý). Nếu `ADMIN_PASSWORD` không được set, toàn bộ route `/admin/*` trả về 404.

- `GET /admin` — tổng số tin nhắn theo từng trạng thái (`PENDING`, `PROCESSING`, `ERROR`).
- `GET /admin/messages?status=PENDING|ERROR|PROCESSING` — danh sách tin nhắn theo trạng thái (hỗ trợ phân trang qua `limit`, `offset`).
- `GET /admin/messages/{id}` — chi tiết một tin nhắn: nội dung đầy đủ, ghi chú, số lần lỗi, lịch gửi, và toàn bộ phản hồi từ Telegram API (để biết lý do gửi thất bại). `bot_token` được che bớt trên giao diện để tránh lộ khi chia sẻ màn hình.

Ví dụ truy cập:

```bash
curl -u admin:your-admin-password http://localhost:8080/admin
```

> Basic Auth gửi mật khẩu ở mỗi request, chỉ an toàn khi chạy sau HTTPS (ví dụ qua reverse proxy). Không nên mở `/admin` ra internet mà không có TLS.

## Lưu ý khi build Docker trên máy cấu hình yếu

`modernc.org/sqlite` transpile C sang Go thành một file rất lớn, build với parallelism mặc định có thể ngốn nhiều RAM và bị OOM-kill trên VPS/server cấu hình thấp. Trong `Dockerfile` có 2 dòng đang bị comment:

```dockerfile
# ENV GOFLAGS=-p=1
# ENV GOGC=50
```

Nếu build bị kill do hết bộ nhớ, hãy bỏ comment 2 dòng này trước khi build:

- `GOFLAGS=-p=1`: build từng package một (chậm hơn nhưng giảm mạnh RAM đỉnh).
- `GOGC=50`: cho GC của compiler chạy tích cực hơn để giảm thêm RAM đỉnh.

## Kiến trúc

- `main.go` — khởi tạo HTTP server, mở SQLite store, chạy worker nền, xử lý graceful shutdown.
- `handler.go` — nhận và chuẩn hóa request, ghi vào hàng đợi.
- `store.go` — lớp truy cập SQLite (schema, insert, claim, update trạng thái).
- `worker.go` — vòng lặp xử lý hàng đợi: lấy tin đến hạn, gọi Telegram API, xử lý lỗi/retry.
- `telegram.go` — helper gọi HTTP tới Telegram API và xử lý escape HTML cho `parse_mode=HTML`.
- `admin.go` — các route `/admin/*` (xác thực, thống kê, danh sách, chi tiết).

## Cơ chế xử lý lỗi khi gửi

- `Unauthorized` / `Bad Request: chat not found`: đánh dấu lỗi tin nhắn hiện tại và toàn bộ tin PENDING cùng `bot_token`+`chat_id`.
- `Bad Request: message is too long`: đánh dấu lỗi, không retry.
- `Bad Request: can't parse entities`: đánh dấu lỗi, không retry.
- `Too Many Requests`: hoãn gửi theo số giây trong `retry after`, áp dụng cho toàn bộ tin PENDING cùng bot+chat.
- Lỗi khác: hoãn 10 giây, retry tối đa 10 lần trước khi đánh dấu lỗi hẳn.
