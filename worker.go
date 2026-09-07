package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var retryAfterRe = regexp.MustCompile(`(?i)retry after\s*(\d+)`)

// wake nudges the worker loop to run immediately instead of waiting for the
// next poll tick. It's a non-blocking send so a burst of inserts never blocks
// the HTTP handler.
func (a *App) wake() {
	select {
	case a.wakeCh <- struct{}{}:
	default:
	}
}

// runWorker is the single-goroutine equivalent of the PHP consumer's loop:
// it processes one due row at a time, immediately re-checking for more work
// after each one (self re-trigger), and otherwise waits for either a wake()
// signal (new message inserted) or the poll ticker (catches up on rows whose
// scheduled `time` has just arrived, replacing bin/run_trigger.php's cron).
func (a *App) runWorker(ctx context.Context, pollInterval time.Duration) {
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	for {
		processed := a.processTrigger(ctx)
		if processed {
			continue
		}

		select {
		case <-ctx.Done():
			return
		case <-a.wakeCh:
		case <-ticker.C:
		}
	}
}

// processTrigger claims and handles a single due queue row, replicating
// Platform::trigger() from the PHP consumer. Returns true if a row was claimed
// (regardless of send outcome), false if there was nothing to do.
func (a *App) processTrigger(ctx context.Context) bool {
	row, err := a.store.ClaimNextDue(ctx, time.Now().Unix())
	if err != nil {
		log.Printf("claim next due: %v", err)
		return false
	}
	if row == nil {
		return false
	}

	text := PrepareHTMLLines(row.Message)
	values := url.Values{}
	values.Set("chat_id", row.ChatID)
	values.Set("text", text)
	if row.ParseMode.Valid && row.ParseMode.String != "" {
		values.Set("parse_mode", row.ParseMode.String)
	}
	apiURL := fmt.Sprintf("https://api.telegram.org/bot%s/sendMessage", row.BotToken)

	log.Println("Sending...")
	statusCode, respBody, sendErr := postForm(apiURL, values, 5*time.Second)

	var body map[string]interface{}
	ok := false
	switch {
	case sendErr != nil:
		log.Printf("row %d: send request failed: %v", row.ID, sendErr)
		body = map[string]interface{}{
			"ok":          false,
			"description": fmt.Sprintf("request failed: %v", sendErr),
		}
	case json.Unmarshal(respBody, &body) != nil:
		log.Printf("row %d: non-JSON response (status %d): %s", row.ID, statusCode, truncate(respBody, 300))
		body = map[string]interface{}{
			"ok":          false,
			"http_status": statusCode,
			"description": fmt.Sprintf("non-JSON response (status %d): %s", statusCode, truncate(respBody, 300)),
		}
	default:
		if v, exists := body["ok"]; exists {
			if b, isBool := v.(bool); isBool && b {
				ok = true
			}
		}
	}

	if ok {
		log.Println("Sent!")
		if err := a.store.Delete(ctx, row.ID); err != nil {
			log.Printf("delete row %d: %v", row.ID, err)
		}
		a.wake()
		return true
	}

	description, _ := body["description"].(string)
	if description != "" {
		log.Println(description)
	}
	responsesJSON := appendResponse(row.Responses, body)

	switch {
	case strings.Contains(description, "Unauthorized") || strings.Contains(description, "Bad Request: chat not found"):
		if err := a.store.MarkErrorWithResponses(ctx, row.ID, responsesJSON); err != nil {
			log.Printf("mark error row %d: %v", row.ID, err)
		}
		note := "Unauthorized | Bad Request: chat not found"
		if err := a.store.BulkMarkErrorSameBotChat(ctx, row.BotToken, row.ChatID, note, responsesJSON); err != nil {
			log.Printf("bulk mark error: %v", err)
		}

	case strings.Contains(description, "Bad Request: message is too long"):
		if err := a.store.MarkErrorWithNote(ctx, row.ID, "Bad Request: message is too long", responsesJSON); err != nil {
			log.Printf("mark error row %d: %v", row.ID, err)
		}

	case strings.Contains(description, "Bad Request: can't parse entities"):
		if err := a.store.MarkErrorWithNote(ctx, row.ID, "Bad Request: can't parse entities", responsesJSON); err != nil {
			log.Printf("mark error row %d: %v", row.ID, err)
		}

	default:
		seconds := 10
		if strings.Contains(description, "Too Many Requests") {
			if m := retryAfterRe.FindStringSubmatch(description); len(m) == 2 {
				if v, err := strconv.Atoi(m[1]); err == nil {
					seconds = v
				}
			}
		}
		log.Printf("System delay: %d", seconds)

		if row.ErrorCount >= 10 {
			if err := a.store.MarkErrorGiveUp(ctx, row.ID, responsesJSON); err != nil {
				log.Printf("mark error row %d: %v", row.ID, err)
			}
		} else {
			if err := a.store.MarkPendingRetry(ctx, row.ID, row.ErrorCount+1, responsesJSON); err != nil {
				log.Printf("mark pending retry row %d: %v", row.ID, err)
			}
		}

		newTime := time.Now().Unix() + int64(seconds)
		if err := a.store.BulkDelaySameBotChat(ctx, row.BotToken, row.ChatID, newTime); err != nil {
			log.Printf("bulk delay: %v", err)
		}
	}

	a.wake()
	return true
}

func truncate(b []byte, n int) string {
	if len(b) <= n {
		return string(b)
	}
	return string(b[:n]) + "..."
}

// appendResponse decodes the row's existing responses JSON array (if any),
// appends the freshly decoded Telegram response body, and re-encodes it.
func appendResponse(existing sql.NullString, body map[string]interface{}) string {
	var arr []interface{}
	if existing.Valid && existing.String != "" {
		_ = json.Unmarshal([]byte(existing.String), &arr)
	}
	arr = append(arr, body)
	b, err := json.Marshal(arr)
	if err != nil {
		return existing.String
	}
	return string(b)
}
