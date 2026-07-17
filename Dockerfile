FROM golang:1.22-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# modernc.org/sqlite/lib is a large transpiled-C-to-Go file; compiling it with the
# default parallelism can spike memory enough to get OOM-killed on small servers.
# -p=1 compiles one package at a time (slower, much lower peak RAM); GOGC=50 makes
# the compiler's own GC more aggressive to further cap peak memory.
# ENV GOFLAGS=-p=1
# ENV GOGC=50
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /out/telegram-pusher .

FROM gcr.io/distroless/static-debian12
COPY --from=build /out/telegram-pusher /app/telegram-pusher
ENV PORT=8080
ENV SQLITE_PATH=/data/queue.db
EXPOSE 8080
ENTRYPOINT ["/app/telegram-pusher"]
