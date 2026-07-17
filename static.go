package main

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"net/http"
)

// staticFiles embeds the admin panel's static assets (CSS/JS) directly into
// the binary, so no extra files need to be copied into the distroless image.
//
//go:embed static
var staticFiles embed.FS

// staticVersion is a hash of every embedded static file's content, computed
// once at startup. Templates append it as a "?v=" query string on asset URLs
// so a CDN/browser cache (e.g. Cloudflare Tunnel) is forced to fetch a fresh
// copy whenever a rebuild changes the CSS/JS, without needing manual
// cache-busting on every deploy.
var staticVersion = computeStaticVersion()

func computeStaticVersion() string {
	h := sha256.New()
	err := fs.WalkDir(staticFiles, "static", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := staticFiles.ReadFile(path)
		if err != nil {
			return err
		}
		h.Write(b)
		return nil
	})
	if err != nil {
		panic(err)
	}
	return hex.EncodeToString(h.Sum(nil))[:8]
}

// cacheStaticAssets marks responses as safe to cache indefinitely: the URL
// only stays valid as long as its content does, since staticVersion changes
// whenever the embedded files change.
func cacheStaticAssets(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		next.ServeHTTP(w, r)
	})
}
