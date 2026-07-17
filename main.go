package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

type App struct {
	store         *Store
	wakeCh        chan struct{}
	adminPassword string
}

func getEnv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func main() {
	port := getEnv("PORT", "8080")
	dbPath := getEnv("SQLITE_PATH", "./data/queue.db")
	pollInterval, err := time.ParseDuration(getEnv("POLL_INTERVAL", "2s"))
	if err != nil {
		pollInterval = 2 * time.Second
	}

	if dir := filepath.Dir(dbPath); dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			log.Fatalf("create db dir: %v", err)
		}
	}

	store, err := OpenStore(dbPath)
	if err != nil {
		log.Fatalf("open store: %v", err)
	}
	defer store.Close()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	adminPassword := getEnv("ADMIN_PASSWORD", "")
	if adminPassword == "" {
		log.Println("ADMIN_PASSWORD not set; /admin routes are disabled")
	}

	app := &App{store: store, wakeCh: make(chan struct{}, 1), adminPassword: adminPassword}

	mux := http.NewServeMux()
	mux.HandleFunc("/", app.handleIndex)
	mux.HandleFunc("GET /admin", app.requireAdmin(app.handleAdminStats))
	mux.HandleFunc("GET /admin/messages", app.requireAdmin(app.handleAdminMessages))
	mux.HandleFunc("GET /admin/messages/{id}", app.requireAdmin(app.handleAdminMessageDetail))
	srv := &http.Server{Addr: ":" + port, Handler: mux}

	go func() {
		log.Printf("telegram-pusher listening on :%s", port)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("http server: %v", err)
		}
	}()

	go app.runWorker(ctx, pollInterval)

	<-ctx.Done()
	log.Println("shutting down...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
}
