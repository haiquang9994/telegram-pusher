package main

import (
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"html/template"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const adminStyle = `<style>
body{font-family:system-ui,-apple-system,sans-serif;margin:2rem;color:#1a1a1a;background:#fff}
h1{font-size:1.3rem} h2{font-size:1.05rem;margin-top:1.5rem}
nav a{margin-right:1rem}
table{border-collapse:collapse;width:100%;margin-top:1rem}
th,td{border:1px solid #ddd;padding:6px 10px;text-align:left;font-size:0.9rem;vertical-align:top}
th{background:#f5f5f5}
pre{background:#f5f5f5;padding:10px;overflow-x:auto;white-space:pre-wrap;word-break:break-word}
.badge{display:inline-block;padding:2px 8px;border-radius:4px;font-size:0.8rem;color:#fff}
.badge-PENDING{background:#b45309} .badge-PROCESSING{background:#2563eb} .badge-ERROR{background:#dc2626}
</style>`

const adminNav = `<nav><a href="/admin">Thống kê</a><a href="/admin/messages?status=PENDING">Đang đợi</a><a href="/admin/messages?status=ERROR">Lỗi</a></nav>`

var statsTmpl = template.Must(template.New("stats").Parse(
	`<!doctype html><html><head><meta charset="utf-8"><title>Telegram Pusher — Admin</title>` + adminStyle + `</head><body>` + adminNav + `
<h1>Tình hình hàng đợi</h1>
<table><tr><th>Trạng thái</th><th>Số lượng</th></tr>
{{range .Rows}}<tr><td><span class="badge badge-{{.Status}}">{{.Status}}</span></td><td><a href="/admin/messages?status={{.Status}}">{{.Count}}</a></td></tr>{{end}}
</table>
</body></html>`))

var messagesTmpl = template.Must(template.New("messages").Parse(
	`<!doctype html><html><head><meta charset="utf-8"><title>{{.Status}} — Admin</title>` + adminStyle + `</head><body>` + adminNav + `
<h1>Tin nhắn trạng thái <span class="badge badge-{{.Status}}">{{.Status}}</span></h1>
<table><tr><th>ID</th><th>Chat ID</th><th>Số lỗi</th><th>Ghi chú</th><th>Lịch gửi</th><th>Cập nhật</th><th></th></tr>
{{range .Rows}}<tr><td>{{.ID}}</td><td>{{.ChatID}}</td><td>{{.ErrorCount}}</td><td>{{.Note}}</td><td>{{.ScheduledAt}}</td><td>{{.UpdatedAt}}</td><td><a href="/admin/messages/{{.ID}}">chi tiết</a></td></tr>{{end}}
</table>
{{if not .Rows}}<p>Không có tin nhắn nào.</p>{{end}}
<p>
{{if .HasPrev}}<a href="?status={{.Status}}&amp;limit={{.Limit}}&amp;offset={{.PrevOffset}}">&laquo; Trước</a>{{end}}
{{if .HasMore}}<a href="?status={{.Status}}&amp;limit={{.Limit}}&amp;offset={{.NextOffset}}">Sau &raquo;</a>{{end}}
</p>
</body></html>`))

var detailTmpl = template.Must(template.New("detail").Parse(
	`<!doctype html><html><head><meta charset="utf-8"><title>Message #{{.ID}} — Admin</title>` + adminStyle + `</head><body>` + adminNav + `
<h1>Tin nhắn #{{.ID}} <span class="badge badge-{{.Status}}">{{.Status}}</span></h1>
<table>
<tr><th>Bot token</th><td>{{.BotToken}}</td></tr>
<tr><th>Chat ID</th><td>{{.ChatID}}</td></tr>
<tr><th>Parse mode</th><td>{{.ParseMode}}</td></tr>
<tr><th>Số lần lỗi</th><td>{{.ErrorCount}}</td></tr>
<tr><th>Ghi chú</th><td>{{.Note}}</td></tr>
<tr><th>Lịch gửi</th><td>{{.ScheduledAt}}</td></tr>
<tr><th>Tạo lúc</th><td>{{.CreatedAt}}</td></tr>
<tr><th>Cập nhật lúc</th><td>{{.UpdatedAt}}</td></tr>
</table>
<h2>Nội dung</h2><pre>{{.Message}}</pre>
<h2>Phản hồi từ Telegram</h2><pre>{{.Responses}}</pre>
<p><a href="/admin/messages?status={{.Status}}">&laquo; Quay lại danh sách</a></p>
</body></html>`))

// requireAdmin protects a handler with HTTP Basic Auth checked against
// ADMIN_PASSWORD. If the password is unset, the admin routes are disabled
// entirely (404) so their existence isn't revealed.
func (a *App) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.adminPassword == "" {
			http.NotFound(w, r)
			return
		}
		_, pass, ok := r.BasicAuth()
		if !ok || subtle.ConstantTimeCompare([]byte(pass), []byte(a.adminPassword)) != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="telegram-pusher admin"`)
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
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
