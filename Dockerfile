FROM golang:1.22-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /out/telegram-pusher .

FROM gcr.io/distroless/static-debian12
COPY --from=build /out/telegram-pusher /app/telegram-pusher
ENV PORT=8080
ENV SQLITE_PATH=/data/queue.db
EXPOSE 8080
ENTRYPOINT ["/app/telegram-pusher"]
