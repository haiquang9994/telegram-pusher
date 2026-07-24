package main

import (
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const sessionCookieName = "admin_session"
const sessionTTL = 12 * time.Hour

// adminStyle/adminScript carry a "?v=" cache-busting suffix derived from the
// embedded static files' content hash (see static.go), so a CDN/browser cache
// always fetches the latest CSS/JS after a rebuild.
var adminStyle = fmt.Sprintf(`<link rel="stylesheet" href="/admin/static/admin.css?v=%s">`, staticVersion)
var adminScript = fmt.Sprintf(`<script src="/admin/static/admin.js?v=%s" defer></script>`, staticVersion)
var adminFavicon = fmt.Sprintf(`<link rel="icon" type="image/svg+xml" href="/admin/static/favicon.svg?v=%s">`, staticVersion)

const adminNav = `<nav><a href="/admin">Thống kê</a><a href="/admin/messages?status=PENDING">Đang đợi</a><a href="/admin/messages?status=ERROR">Lỗi</a><a href="/admin/logout">Đăng xuất</a></nav>`

const iconEye = `<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M1 12s4-8 11-8 11 8 11 8-4 8-11 8-11-8-11-8Z"/><circle cx="12" cy="12" r="3"/></svg>`
const iconTrash = `<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M3 6h18"/><path d="M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6m3 0V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2"/><line x1="10" y1="11" x2="10" y2="17"/><line x1="14" y1="11" x2="14" y2="17"/></svg>`

var statsTmpl = template.Must(template.New("stats").Parse(
	`<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>Telegram Pusher — Admin</title>` + adminFavicon + adminStyle + `</head><body><div class="wrap">` + adminNav + `
<h1>Tình hình hàng đợi</h1>
<div class="card"><div class="table-wrap"><table><tr><th>Trạng thái</th><th>Số lượng</th></tr>
{{range .Rows}}<tr><td><span class="badge badge-{{.Status}}">{{.Status}}</span></td><td><a class="stat-link" href="/admin/messages?status={{.Status}}">{{.Count}} tin nhắn &rarr;</a></td></tr>{{end}}
</table></div></div>
</div></body></html>`))

var messagesTmpl = template.Must(template.New("messages").Parse(
	`<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>{{.Status}} — Admin</title>` + adminFavicon + adminStyle + adminScript + `</head><body><div class="wrap">` + adminNav + `
<div class="list-header">
<h1>Tin nhắn trạng thái <span class="badge badge-{{.Status}}">{{.Status}}</span></h1>
{{if and (eq .Status "ERROR") .Rows}}<a href="javascript:void(0)" class="btn-delete-all js-delete" data-url="/admin/messages/delete-all?status={{.Status}}" data-confirm="Xóa TẤT CẢ tin nhắn lỗi? Không thể hoàn tác." data-next="/admin/messages?status={{.Status}}" title="Xóa tất cả">` + iconTrash + ` Xóa tất cả</a>{{end}}
</div>
<div class="card">
{{if .Rows}}<div class="table-wrap"><table><tr><th>ID</th><th>Chat ID</th><th>Số lỗi</th><th>Ghi chú</th><th>Lịch gửi</th><th>Cập nhật</th><th></th></tr>
{{range .Rows}}<tr><td>{{.ID}}</td><td>{{.ChatID}}</td><td>{{.ErrorCount}}</td><td>{{.Note}}</td><td>{{.ScheduledAt}}</td><td>{{.UpdatedAt}}</td><td><div class="actions"><a class="icon-btn" href="/admin/messages/{{.ID}}" title="Xem chi tiết" aria-label="Xem chi tiết">` + iconEye + `</a><a href="javascript:void(0)" class="icon-btn icon-btn-delete js-delete" data-url="/admin/messages/{{.ID}}/delete" data-confirm="Xóa tin nhắn #{{.ID}}? Không thể hoàn tác." title="Xóa" aria-label="Xóa">` + iconTrash + `</a></div></td></tr>{{end}}
</table></div>{{else}}<p class="empty">Không có tin nhắn nào.</p>{{end}}
<div class="pager">
{{if .HasPrev}}<a href="?status={{.Status}}&amp;limit={{.Limit}}&amp;offset={{.PrevOffset}}">&laquo; Trước</a>{{end}}
{{if .HasMore}}<a href="?status={{.Status}}&amp;limit={{.Limit}}&amp;offset={{.NextOffset}}">Sau &raquo;</a>{{end}}
</div>
</div>
</div></body></html>`))

var loginTmpl = template.Must(template.New("login").Parse(
	`<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>Đăng nhập — Admin</title>` + adminFavicon + adminStyle + `</head><body><div class="wrap narrow">
<div class="card">
<h1>Đăng nhập quản trị</h1>
{{if .LoggedOut}}<p class="msg-info">Đã đăng xuất.</p>{{end}}
{{if .Error}}<p class="msg-error">{{.Error}}</p>{{end}}
<form method="post" action="/admin/login">
<input type="hidden" name="next" value="{{.Next}}">
<label>Username<input type="text" name="username" autofocus autocomplete="username"></label>
<label>Password<input type="password" name="password" autocomplete="current-password"></label>
<button type="submit">Đăng nhập</button>
</form>
</div>
</div></body></html>`))

var detailTmpl = template.Must(template.New("detail").Parse(
	`<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>Message #{{.ID}} — Admin</title>` + adminFavicon + adminStyle + adminScript + `</head><body><div class="wrap">` + adminNav + `
<h1>Tin nhắn #{{.ID}} <span class="badge badge-{{.Status}}">{{.Status}}</span></h1>
<div class="card">
<dl class="meta">
<dt>Bot token</dt><dd>{{.BotToken}}</dd>
<dt>Chat ID</dt><dd>{{.ChatID}}</dd>
<dt>Parse mode</dt><dd>{{.ParseMode}}</dd>
<dt>Số lần lỗi</dt><dd>{{.ErrorCount}}</dd>
<dt>Ghi chú</dt><dd>{{.Note}}</dd>
<dt>Lịch gửi</dt><dd>{{.ScheduledAt}}</dd>
<dt>Tạo lúc</dt><dd>{{.CreatedAt}}</dd>
<dt>Cập nhật lúc</dt><dd>{{.UpdatedAt}}</dd>
</dl>
<h2>Nội dung</h2><pre>{{.Message}}</pre>
<h2>Phản hồi từ Telegram</h2><pre>{{.Responses}}</pre>
<div class="actions actions-between">
<a class="back" href="/admin/messages?status={{.Status}}">&laquo; Quay lại danh sách</a>
<a href="javascript:void(0)" class="icon-btn icon-btn-delete js-delete" data-url="/admin/messages/{{.ID}}/delete" data-confirm="Xóa tin nhắn #{{.ID}}? Không thể hoàn tác." data-next="/admin/messages?status={{.Status}}" title="Xóa tin nhắn" aria-label="Xóa tin nhắn">` + iconTrash + `</a>
</div>
</div>
</div></body></html>`))

// sessionStore is a minimal in-memory session table. Sessions don't survive a
// restart, which is fine for a small internal admin panel.
type sessionStore struct {
	mu sync.Mutex
	m  map[string]time.Time
}

func newSessionStore() *sessionStore {
	return &sessionStore{m: map[string]time.Time{}}
}

func (s *sessionStore) create() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	token := hex.EncodeToString(b)
	s.mu.Lock()
	s.m[token] = time.Now().Add(sessionTTL)
	s.mu.Unlock()
	return token
}

func (s *sessionStore) valid(token string) bool {
	if token == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	exp, ok := s.m[token]
	if !ok {
		return false
	}
	if time.Now().After(exp) {
		delete(s.m, token)
		return false
	}
	return true
}

func (s *sessionStore) delete(token string) {
	s.mu.Lock()
	delete(s.m, token)
	s.mu.Unlock()
}

// requireAdmin protects a handler with a session cookie set by /admin/login.
// If ADMIN_PASSWORD is unset, the admin routes are disabled entirely (404)
// so their existence isn't revealed.
func (a *App) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.adminPassword == "" {
			http.NotFound(w, r)
			return
		}
		cookie, err := r.Cookie(sessionCookieName)
		if err != nil || !a.sessions.valid(cookie.Value) {
			redirectToLogin(w, r)
			return
		}
		next(w, r)
	}
}

func redirectToLogin(w http.ResponseWriter, r *http.Request) {
	next := sanitizeNext(r.URL.RequestURI())
	target := "/admin/login"
	if next != "" {
		target += "?next=" + template.URLQueryEscaper(next)
	}
	http.Redirect(w, r, target, http.StatusFound)
}

// sanitizeNext only allows redirecting back to a relative /admin path, to
// avoid an open-redirect via the "next" parameter.
func sanitizeNext(next string) string {
	if strings.HasPrefix(next, "/admin") && !strings.HasPrefix(next, "//") {
		return next
	}
	return ""
}

type loginPageData struct {
	Next      string
	Error     string
	LoggedOut bool
}

func (a *App) handleAdminLoginForm(w http.ResponseWriter, r *http.Request) {
	if a.adminPassword == "" {
		http.NotFound(w, r)
		return
	}
	if cookie, err := r.Cookie(sessionCookieName); err == nil && a.sessions.valid(cookie.Value) {
		http.Redirect(w, r, "/admin", http.StatusFound)
		return
	}
	data := loginPageData{
		Next:      sanitizeNext(r.URL.Query().Get("next")),
		LoggedOut: r.URL.Query().Get("logged_out") == "1",
	}
	renderTemplate(w, loginTmpl, data)
}

func (a *App) handleAdminLoginSubmit(w http.ResponseWriter, r *http.Request) {
	if a.adminPassword == "" {
		http.NotFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	next := sanitizeNext(r.FormValue("next"))
	user := r.FormValue("username")
	pass := r.FormValue("password")
	userOK := subtle.ConstantTimeCompare([]byte(user), []byte(a.adminUsername)) == 1
	passOK := subtle.ConstantTimeCompare([]byte(pass), []byte(a.adminPassword)) == 1
	if !userOK || !passOK {
		renderTemplate(w, loginTmpl, loginPageData{Next: next, Error: "Sai username hoặc password."})
		return
	}

	token := a.sessions.create()
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/admin",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Expires:  time.Now().Add(sessionTTL),
	})
	if next == "" {
		next = "/admin"
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}

func (a *App) handleAdminLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(sessionCookieName); err == nil {
		a.sessions.delete(cookie.Value)
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/admin",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, "/admin/login?logged_out=1", http.StatusFound)
}

func renderTemplate(w http.ResponseWriter, tmpl *template.Template, data interface{}) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := tmpl.Execute(w, data); err != nil {
		log.Printf("render admin template: %v", err)
	}
}

func (a *App) handleAdminStats(w http.ResponseWriter, r *http.Request) {
	counts, err := a.store.CountByStatus(r.Context())
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	order := []string{"PENDING", "PROCESSING", "ERROR"}
	seen := map[string]bool{}
	type row struct {
		Status string
		Count  int
	}
	var rows []row
	for _, st := range order {
		rows = append(rows, row{st, counts[st]})
		seen[st] = true
	}
	for st, c := range counts {
		if !seen[st] {
			rows = append(rows, row{st, c})
		}
	}

	renderTemplate(w, statsTmpl, struct{ Rows []row }{rows})
}

type adminRowView struct {
	ID          int64
	ChatID      string
	ErrorCount  int
	Note        string
	ScheduledAt string
	UpdatedAt   string
}

func (a *App) handleAdminMessages(w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	if status == "" {
		status = "PENDING"
	}
	limit := parseIntDefault(r.URL.Query().Get("limit"), 50, 1, 200)
	offset := parseIntDefault(r.URL.Query().Get("offset"), 0, 0, 1<<30)

	rows, err := a.store.ListByStatus(r.Context(), status, limit+1, offset)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}

	views := make([]adminRowView, 0, len(rows))
	for _, q := range rows {
		views = append(views, adminRowView{
			ID:          q.ID,
			ChatID:      q.ChatID,
			ErrorCount:  q.ErrorCount,
			Note:        nullStr(q.Note),
			ScheduledAt: nullTime(q.Time),
			UpdatedAt:   formatUnix(q.UpdatedAt),
		})
	}

	data := struct {
		Status                string
		Rows                  []adminRowView
		Limit, Offset         int
		HasMore, HasPrev      bool
		NextOffset, PrevOffset int
	}{
		Status:     status,
		Rows:       views,
		Limit:      limit,
		Offset:     offset,
		HasMore:    hasMore,
		HasPrev:    offset > 0,
		NextOffset: offset + limit,
		PrevOffset: max(0, offset-limit),
	}
	renderTemplate(w, messagesTmpl, data)
}

func (a *App) handleAdminMessageDetail(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "invalid id", http.StatusBadRequest)
		return
	}

	row, err := a.store.GetByID(r.Context(), id)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if row == nil {
		http.NotFound(w, r)
		return
	}

	data := struct {
		ID          int64
		BotToken    string
		ChatID      string
		ParseMode   string
		Status      string
		ErrorCount  int
		Note        string
		ScheduledAt string
		CreatedAt   string
		UpdatedAt   string
		Message     string
		Responses   string
	}{
		ID:          row.ID,
		BotToken:    maskToken(row.BotToken),
		ChatID:      row.ChatID,
		ParseMode:   nullStr(row.ParseMode),
		Status:      row.Status,
		ErrorCount:  row.ErrorCount,
		Note:        nullStr(row.Note),
		ScheduledAt: nullTime(row.Time),
		CreatedAt:   formatUnix(row.CreatedAt),
		UpdatedAt:   formatUnix(row.UpdatedAt),
		Message:     row.Message,
		Responses:   prettyJSON(nullStr(row.Responses)),
	}
	renderTemplate(w, detailTmpl, data)
}

// handleAdminMessageDelete is called via fetch() from admin.js (see
// static/admin.js), not a form submit, so it replies with a plain status
// code instead of a redirect; the client decides what to do next.
func (a *App) handleAdminMessageDelete(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "invalid id", http.StatusBadRequest)
		return
	}

	if err := a.store.Delete(r.Context(), id); err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// handleAdminMessagesDeleteAll bulk-deletes every row in a given status. It's
// restricted to ERROR on purpose — this button lives on the error list to
// clear out dead messages in one click, not as a general-purpose bulk-delete
// for any status (e.g. wiping the whole PENDING queue by mistake).
func (a *App) handleAdminMessagesDeleteAll(w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	if status != "ERROR" {
		http.Error(w, "bulk delete only supported for ERROR", http.StatusBadRequest)
		return
	}

	if err := a.store.DeleteByStatus(r.Context(), status); err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func maskToken(t string) string {
	if len(t) <= 10 {
		return strings.Repeat("•", len(t))
	}
	return t[:6] + "…" + t[len(t)-4:]
}

func nullStr(v sql.NullString) string {
	if v.Valid && v.String != "" {
		return v.String
	}
	return "—"
}

func nullTime(v sql.NullInt64) string {
	if v.Valid && v.Int64 != 0 {
		return formatUnix(v.Int64)
	}
	return "—"
}

func formatUnix(v int64) string {
	return time.Unix(v, 0).Local().Format("2006-01-02 15:04:05")
}

func prettyJSON(s string) string {
	if s == "" || s == "—" {
		return "—"
	}
	var v interface{}
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		return s
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return s
	}
	return string(b)
}

func parseIntDefault(s string, def, min, max int) int {
	if s == "" {
		return def
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}
