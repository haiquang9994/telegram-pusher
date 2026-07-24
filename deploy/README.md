# Deploy: build local, upload lên server

Script `deploy.sh` build Docker image `telegram-pusher:latest` ngay trên máy bạn, rồi đóng gói và đẩy sang server bằng `docker save` → `scp` → `docker load`, không cần image registry (Docker Hub, GHCR...). Dùng khi bạn không muốn (hoặc không thể) build trực tiếp trên server — xem mục "Lưu ý khi build Docker trên máy cấu hình yếu" ở README.md gốc, đây chính là cách né vấn đề đó.

## Cần chuẩn bị trước

- Máy local: đã cài Docker, có quyền build (`docker build`).
- SSH vào server bằng key, không cần nhập mật khẩu (script gọi `ssh`/`scp` không tương tác) — kiểm tra bằng `ssh <DEPLOY_HOST> echo ok`.
- Server đã có sẵn checkout của repo này tại `DEPLOY_PATH`, kèm `.env` đã cấu hình — **script này không đụng tới các file đó**, chỉ thay image rồi khởi động lại.
- Nếu `docker-compose.yml` hoặc các file khác vừa sửa trên máy local, tự đồng bộ sang server trước (git pull / scp) — script chỉ lo phần image.

## Cách chạy

```bash
DEPLOY_HOST=user@your-server \
DEPLOY_PATH=/path/to/telegram-pusher-go \
./deploy/deploy.sh
```

- `DEPLOY_HOST`: đích SSH (user@host, hoặc alias trong `~/.ssh/config`).
- `DEPLOY_PATH`: thư mục chứa `docker-compose.yml` trên server.
- `DOCKER_PLATFORM` (tuỳ chọn): đặt `linux/amd64` nếu máy local kiến trúc khác server (vd build trên Mac Apple Silicon, deploy lên server x86_64).

Script sẽ tự:

1. `docker build` image `telegram-pusher:latest` từ thư mục gốc repo.
2. `docker save` + gzip ra file tạm.
3. `scp` file đó lên server.
4. SSH vào server: `docker load` nạp image, xoá file tạm, rồi `cd "$DEPLOY_PATH" && docker compose up -d` để khởi động lại service `app` với image mới — **không** dùng `--build`, vì image đã có sẵn từ bước load (`docker-compose.yml` khai cả `image: telegram-pusher:latest` lẫn `build:`, nên compose ưu tiên dùng image có sẵn thay vì tự build lại).

## Lưu ý quan trọng

- **Tên project Docker Compose lấy theo tên thư mục** (không set `-p`/`COMPOSE_PROJECT_NAME`) — `DEPLOY_PATH` trên server phải là thư mục cùng tên với lúc deploy lần đầu (vd `telegram-pusher-go`), nếu không `docker compose up -d` sẽ tạo project mới, volume `data` (chứa SQLite queue) rỗng khác hoàn toàn.
- Thay image không đụng tới volume `data` — an toàn để deploy lại nhiều lần, hàng đợi tin nhắn không mất.
- Muốn build tiết kiệm RAM (server yếu) vẫn build theo cách cũ (`docker compose up -d --build` trực tiếp trên server với `LOW_MEM_BUILD=true` trong `.env`) thì không cần dùng script này — hai cách không xung đột, chọn 1 trong 2 tuỳ máy nào rảnh RAM hơn.
