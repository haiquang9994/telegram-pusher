package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
)

type msgIn struct {
	BotToken  string          `json:"bot_token"`
	ChatID    json.RawMessage `json:"chat_id"`
	Message   string          `json:"message"`
	ParseMode *string         `json:"parse_mode"`
	Time      json.RawMessage `json:"time"`
}

// handleIndex handles the exact "/" path: GET returns the service name, POST
// is treated as a message submission (single object, or {"messages": [...]}).
// Only these two methods are routed here (see main.go); anything else, or any
// other path, gets the mux's default 404/405.
func (a *App) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, map[string]string{"name": "Telegram Pusher"})
		return
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]bool{"status": true})
		return
	}

	var probe map[string]json.RawMessage
	if err := json.Unmarshal(body, &probe); err == nil {
		if raw, ok := probe["messages"]; ok {
			var list []json.RawMessage
			if err := json.Unmarshal(raw, &list); err == nil {
				for _, m := range list {
					a.runMessage(r.Context(), m)
				}
				writeJSON(w, http.StatusOK, map[string]bool{"status": true})
				return
			}
		}
	}

	a.runMessage(r.Context(), body)
	writeJSON(w, http.StatusOK, map[string]bool{"status": true})
}

// runMessage mirrors index.php's run(): validates required fields, expands
// chat_id (string / comma-separated string / array / number) into one queue
// row per recipient, and wakes the worker after each insert.
func (a *App) runMessage(ctx context.Context, raw json.RawMessage) {
	var m msgIn
	if err := json.Unmarshal(raw, &m); err != nil {
		return
	}
	if m.BotToken == "" || m.Message == "" || len(m.ChatID) == 0 {
		return
	}

	chatIDs := normalizeChatIDs(m.ChatID)
	if len(chatIDs) == 0 {
		return
	}

	scheduledTime := parseScheduledTime(m.Time)

	for _, chatID := range chatIDs {
		if _, err := a.store.Insert(ctx, m.BotToken, chatID, m.Message, m.ParseMode, scheduledTime); err != nil {
			log.Printf("insert queue row: %v", err)
			continue
		}
		a.wake()
	}
}

// normalizeChatIDs replicates index.php's chat_id normalization: a JSON array
// becomes one id per element, a JSON string is comma-split (no trimming, matching
// PHP's explode(',', $chat_id)), and anything else (number) becomes a single id.
// Numbers are kept as their raw literal text to avoid float64 precision loss on
// large Telegram chat ids.
func normalizeChatIDs(raw json.RawMessage) []string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}

	switch trimmed[0] {
	case '[':
		var items []json.RawMessage
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return nil
		}
		var out []string
		for _, item := range items {
			if s := scalarToString(item); s != "" {
				out = append(out, s)
			}
		}
		return out
	case '"':
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return nil
		}
		if s == "" {
			return nil
		}
		if strings.Contains(s, ",") {
			return strings.Split(s, ",")
		}
		return []string{s}
	default:
		if s := scalarToString(trimmed); s != "" {
			return []string{s}
		}
		return nil
	}
}

func scalarToString(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return ""
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return ""
		}
		return s
	}
	return string(trimmed)
}

// parseScheduledTime replicates PHP's `if ($time = $message['time'] ?? null)`
// truthy check: absent, null, or zero all mean "send as soon as possible".
func parseScheduledTime(raw json.RawMessage) *int64 {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		trimmed = []byte(strings.TrimSpace(s))
	}
	v, err := strconv.ParseInt(string(trimmed), 10, 64)
	if err != nil || v == 0 {
		return nil
	}
	return &v
}

func writeJSON(w http.ResponseWriter, status int, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}
