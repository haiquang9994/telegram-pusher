package main

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	_ "modernc.org/sqlite"
)

const schemaSQL = `
CREATE TABLE IF NOT EXISTS queue (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  bot_token   TEXT    NOT NULL,
  chat_id     TEXT    NOT NULL,
  message     TEXT    NOT NULL,
  parse_mode  TEXT,
  status      TEXT    NOT NULL DEFAULT 'PENDING',
  note        TEXT,
  time        INTEGER,
  error_count INTEGER NOT NULL DEFAULT 0,
  responses   TEXT,
  created_at  INTEGER NOT NULL,
  updated_at  INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_queue_dispatch ON queue(status, time, id);
CREATE INDEX IF NOT EXISTS idx_queue_bot_chat ON queue(bot_token, chat_id, status);
`

// QueueRow mirrors one row of the queue table (equivalent of libs/Queue.php).
type QueueRow struct {
	ID         int64
	BotToken   string
	ChatID     string
	Message    string
	ParseMode  sql.NullString
	Status     string
	Note       sql.NullString
	Time       sql.NullInt64
	ErrorCount int
	Responses  sql.NullString
	CreatedAt  int64
	UpdatedAt  int64
}

type Store struct {
	db *sql.DB
}

func OpenStore(path string) (*Store, error) {
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)", path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// Single connection: this is a single-process app, so there is no cross-process
	// write contention to worry about; this simply avoids SQLITE_BUSY entirely.
	db.SetMaxOpenConns(1)

	if _, err := db.Exec(schemaSQL); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) Insert(ctx context.Context, botToken, chatID, message string, parseMode *string, scheduledTime *int64) (int64, error) {
	now := time.Now().Unix()
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO queue (bot_token, chat_id, message, parse_mode, status, time, error_count, created_at, updated_at)
		 VALUES (?, ?, ?, ?, 'PENDING', ?, 0, ?, ?)`,
		botToken, chatID, message, nullableStr(parseMode), nullableInt(scheduledTime), now, now)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

const queueColumns = `id, bot_token, chat_id, message, parse_mode, status, note, time, error_count, responses, created_at, updated_at`

// rowScanner is satisfied by both *sql.Row and *sql.Rows.
type rowScanner interface {
	Scan(dest ...interface{}) error
}

func scanQueueRow(sc rowScanner) (QueueRow, error) {
	var q QueueRow
	err := sc.Scan(&q.ID, &q.BotToken, &q.ChatID, &q.Message, &q.ParseMode, &q.Status, &q.Note, &q.Time, &q.ErrorCount, &q.Responses, &q.CreatedAt, &q.UpdatedAt)
	return q, err
}

// ClaimNextDue atomically picks the oldest PENDING row whose scheduled time has
// arrived (or has none) and marks it PROCESSING, returning nil if none is due.
func (s *Store) ClaimNextDue(ctx context.Context, now int64) (*QueueRow, error) {
	row := s.db.QueryRowContext(ctx, `
		UPDATE queue
		SET status = 'PROCESSING', updated_at = ?
		WHERE id = (
			SELECT id FROM queue
			WHERE status = 'PENDING' AND (time IS NULL OR time < ?)
			ORDER BY time ASC, id ASC
			LIMIT 1
		)
		RETURNING `+queueColumns+`
	`, now, now)

	q, err := scanQueueRow(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &q, nil
}

// CountByStatus returns the number of queue rows grouped by status.
func (s *Store) CountByStatus(ctx context.Context) (map[string]int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT status, COUNT(*) FROM queue GROUP BY status`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := map[string]int{}
	for rows.Next() {
		var status string
		var count int
		if err := rows.Scan(&status, &count); err != nil {
			return nil, err
		}
		out[status] = count
	}
	return out, rows.Err()
}

// ListByStatus returns queue rows with the given status, most recently updated first.
func (s *Store) ListByStatus(ctx context.Context, status string, limit, offset int) ([]QueueRow, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+queueColumns+` FROM queue WHERE status = ? ORDER BY updated_at DESC, id DESC LIMIT ? OFFSET ?`,
		status, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []QueueRow
	for rows.Next() {
		q, err := scanQueueRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

// GetByID returns a single queue row, or nil if it doesn't exist.
func (s *Store) GetByID(ctx context.Context, id int64) (*QueueRow, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+queueColumns+` FROM queue WHERE id = ?`, id)
	q, err := scanQueueRow(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &q, nil
}

func (s *Store) Delete(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM queue WHERE id = ?`, id)
	return err
}

func (s *Store) DeleteByStatus(ctx context.Context, status string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM queue WHERE status = ?`, status)
	return err
}

// MarkErrorWithResponses sets status=ERROR and stores the response history,
// leaving note untouched (used for the triggering row on Unauthorized/chat-not-found).
func (s *Store) MarkErrorWithResponses(ctx context.Context, id int64, responsesJSON string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE queue SET status='ERROR', responses=?, updated_at=? WHERE id=?`,
		responsesJSON, time.Now().Unix(), id)
	return err
}

// BulkMarkErrorSameBotChat propagates ERROR to every other PENDING row sharing
// the same (bot_token, chat_id) pair, matching the PHP consumer's bulk update.
func (s *Store) BulkMarkErrorSameBotChat(ctx context.Context, botToken, chatID, note, responsesJSON string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE queue SET status='ERROR', note=?, responses=?, updated_at=? WHERE status='PENDING' AND bot_token=? AND chat_id=?`,
		note, responsesJSON, time.Now().Unix(), botToken, chatID)
	return err
}

func (s *Store) MarkErrorWithNote(ctx context.Context, id int64, note, responsesJSON string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE queue SET status='ERROR', note=?, responses=?, updated_at=? WHERE id=?`,
		note, responsesJSON, time.Now().Unix(), id)
	return err
}

func (s *Store) MarkPendingRetry(ctx context.Context, id int64, newErrorCount int, responsesJSON string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE queue SET status='PENDING', error_count=?, responses=?, updated_at=? WHERE id=?`,
		newErrorCount, responsesJSON, time.Now().Unix(), id)
	return err
}

func (s *Store) MarkErrorGiveUp(ctx context.Context, id int64, responsesJSON string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE queue SET status='ERROR', responses=?, updated_at=? WHERE id=?`,
		responsesJSON, time.Now().Unix(), id)
	return err
}

// BulkDelaySameBotChat pushes back the send time of every other PENDING row
// sharing the same (bot_token, chat_id) pair -- the per-bot/chat rate-limit backoff.
func (s *Store) BulkDelaySameBotChat(ctx context.Context, botToken, chatID string, newTime int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE queue SET time=?, updated_at=? WHERE status='PENDING' AND bot_token=? AND chat_id=?`,
		newTime, time.Now().Unix(), botToken, chatID)
	return err
}

func nullableStr(s *string) interface{} {
	if s == nil {
		return nil
	}
	return *s
}

func nullableInt(v *int64) interface{} {
	if v == nil {
		return nil
	}
	return *v
}
