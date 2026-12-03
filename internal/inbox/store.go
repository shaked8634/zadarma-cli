// Package inbox stores authenticated incoming SMS messages in a private local SQLite database.
package inbox

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const MaxPageSize = 100

var ErrNotFound = errors.New("inbox message not found")
var encodedPath = regexp.MustCompile(`%[0-9a-fA-F]{2}`)

type Message struct {
	ID         int64     `json:"id"`
	Event      string    `json:"event"`
	CallerID   string    `json:"caller_id"`
	CallerDID  string    `json:"caller_did"`
	Text       string    `json:"text"`
	Timestamp  string    `json:"timestamp,omitempty"`
	ReceivedAt time.Time `json:"received_at"`
}

type Page struct {
	Messages    []Message `json:"messages"`
	NextAfterID int64     `json:"next_after_id,omitempty"`
}

type Store struct {
	db            *sql.DB
	retentionDays int
}

// ValidatePath applies the CLI path hardening rules without touching the filesystem.
func ValidatePath(path string) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("inbox database path is required")
	}
	for _, r := range path {
		if r < 0x20 {
			return fmt.Errorf("inbox database path contains a control character")
		}
	}
	if encodedPath.MatchString(path) {
		return fmt.Errorf("inbox database path contains a percent-encoded sequence")
	}
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		if part == ".." {
			return fmt.Errorf("inbox database path must not contain path traversal")
		}
	}
	if filepath.Clean(path) == "." {
		return fmt.Errorf("inbox database path must name a file")
	}
	return nil
}

// Open opens or creates the database. retentionDays=0 keeps messages indefinitely.
// The immediate parent directory must be private (0700); the database is forced to 0600.
func Open(path string, retentionDays int) (*Store, error) {
	if err := ValidatePath(path); err != nil {
		return nil, err
	}
	if retentionDays < 0 || retentionDays > 36500 {
		return nil, fmt.Errorf("retention days must be from 0 to 36500")
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve inbox path: %w", err)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("create inbox directory: %w", err)
	}
	dirInfo, err := os.Stat(dir)
	if err != nil {
		return nil, fmt.Errorf("inspect inbox directory: %w", err)
	}
	if !dirInfo.IsDir() {
		return nil, fmt.Errorf("inbox parent is not a directory")
	}
	if dirInfo.Mode().Perm()&0077 != 0 {
		return nil, fmt.Errorf("inbox parent directory must be private (0700); fix permissions for %s", dir)
	}
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("inbox database must not be a symbolic link")
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("inspect inbox database: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, fmt.Errorf("create inbox database: %w", err)
	}
	if err := f.Chmod(0600); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("set inbox database permissions: %w", err)
	}
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("close inbox database setup: %w", err)
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open inbox database: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	fail := func(err error) (*Store, error) { _ = db.Close(); return nil, err }
	if _, err := db.Exec(`PRAGMA busy_timeout=5000; PRAGMA journal_mode=DELETE;`); err != nil {
		return fail(fmt.Errorf("configure inbox database: %w", err))
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS sms_messages (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		event TEXT NOT NULL,
		caller_id TEXT NOT NULL DEFAULT '',
		caller_did TEXT NOT NULL DEFAULT '',
		text TEXT NOT NULL DEFAULT '',
		timestamp TEXT NOT NULL DEFAULT '',
		received_at INTEGER NOT NULL
	)`); err != nil {
		return fail(fmt.Errorf("initialize inbox database: %w", err))
	}
	store := &Store{db: db, retentionDays: retentionDays}
	if retentionDays > 0 {
		if err := store.prune(context.Background(), time.Now().UTC()); err != nil {
			return fail(fmt.Errorf("apply inbox retention: %w", err))
		}
	}
	return store, nil
}

// OpenReadOnly opens an existing inbox without creating schema, changing permissions,
// pruning retention, or issuing a SQLite write.
func OpenReadOnly(path string) (*Store, error) {
	if err := ValidatePath(path); err != nil {
		return nil, err
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve inbox path: %w", err)
	}
	info, err := os.Lstat(absPath)
	if err != nil {
		return nil, fmt.Errorf("inspect inbox database: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("inbox database must be a regular non-symlink file")
	}
	if info.Mode().Perm()&0077 != 0 {
		return nil, fmt.Errorf("inbox database must be private (0600); fix its permissions")
	}
	dirInfo, err := os.Stat(filepath.Dir(absPath))
	if err != nil {
		return nil, fmt.Errorf("inspect inbox directory: %w", err)
	}
	if !dirInfo.IsDir() || dirInfo.Mode().Perm()&0077 != 0 {
		return nil, fmt.Errorf("inbox parent directory must be private (0700)")
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(absPath)}
	query := u.Query()
	query.Set("mode", "ro")
	query.Add("_pragma", "busy_timeout(5000)")
	u.RawQuery = query.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, fmt.Errorf("open inbox database read-only: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("open inbox database read-only: %w", err)
	}
	var table string
	if err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name='sms_messages'`).Scan(&table); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("inbox schema is unavailable: %w", err)
	}
	return &Store{db: db}, nil
}

// Append commits one authenticated arrival and returns its stable local ID.
func (s *Store) Append(ctx context.Context, message Message) (Message, error) {
	if s == nil || s.db == nil {
		return Message{}, fmt.Errorf("inbox is closed")
	}
	if message.Event == "" {
		message.Event = "SMS"
	}
	if message.ReceivedAt.IsZero() {
		message.ReceivedAt = time.Now().UTC()
	} else {
		message.ReceivedAt = message.ReceivedAt.UTC()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Message{}, fmt.Errorf("begin inbox write: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if s.retentionDays > 0 {
		cutoff := message.ReceivedAt.Add(-time.Duration(s.retentionDays) * 24 * time.Hour).UnixNano()
		if _, err := tx.ExecContext(ctx, `DELETE FROM sms_messages WHERE received_at < ?`, cutoff); err != nil {
			return Message{}, fmt.Errorf("apply inbox retention: %w", err)
		}
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO sms_messages(event,caller_id,caller_did,text,timestamp,received_at) VALUES(?,?,?,?,?,?)`, message.Event, message.CallerID, message.CallerDID, message.Text, message.Timestamp, message.ReceivedAt.UnixNano())
	if err != nil {
		return Message{}, fmt.Errorf("store SMS in inbox: %w", err)
	}
	message.ID, err = result.LastInsertId()
	if err != nil {
		return Message{}, fmt.Errorf("read inbox message ID: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return Message{}, fmt.Errorf("commit SMS inbox write: %w", err)
	}
	return message, nil
}

// List returns messages after afterID in ascending ID order. A nonzero next cursor means more exist.
func (s *Store) List(ctx context.Context, afterID int64, limit int) (Page, error) {
	if afterID < 0 {
		return Page{}, fmt.Errorf("after ID must be 0 or greater")
	}
	if limit < 1 || limit > MaxPageSize {
		return Page{}, fmt.Errorf("limit must be from 1 to %d", MaxPageSize)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,event,caller_id,caller_did,text,timestamp,received_at FROM sms_messages WHERE id > ? ORDER BY id ASC LIMIT ?`, afterID, limit+1)
	if err != nil {
		return Page{}, fmt.Errorf("list inbox messages: %w", err)
	}
	defer func() { _ = rows.Close() }()
	page := Page{Messages: make([]Message, 0, limit)}
	for rows.Next() {
		var m Message
		var received int64
		if err := rows.Scan(&m.ID, &m.Event, &m.CallerID, &m.CallerDID, &m.Text, &m.Timestamp, &received); err != nil {
			return Page{}, fmt.Errorf("read inbox message: %w", err)
		}
		m.ReceivedAt = time.Unix(0, received).UTC()
		if len(page.Messages) == limit {
			page.NextAfterID = page.Messages[len(page.Messages)-1].ID
			break
		}
		page.Messages = append(page.Messages, m)
	}
	if err := rows.Err(); err != nil {
		return Page{}, fmt.Errorf("iterate inbox messages: %w", err)
	}
	return page, nil
}

// Show fetches one message by stable local ID.
func (s *Store) Show(ctx context.Context, id int64) (Message, error) {
	if id < 1 {
		return Message{}, fmt.Errorf("message ID must be greater than 0")
	}
	var m Message
	var received int64
	err := s.db.QueryRowContext(ctx, `SELECT id,event,caller_id,caller_did,text,timestamp,received_at FROM sms_messages WHERE id=?`, id).Scan(&m.ID, &m.Event, &m.CallerID, &m.CallerDID, &m.Text, &m.Timestamp, &received)
	if errors.Is(err, sql.ErrNoRows) {
		return Message{}, ErrNotFound
	}
	if err != nil {
		return Message{}, fmt.Errorf("show inbox message: %w", err)
	}
	m.ReceivedAt = time.Unix(0, received).UTC()
	return m, nil
}

func (s *Store) prune(ctx context.Context, now time.Time) error {
	if s.retentionDays == 0 {
		return nil
	}
	cutoff := now.Add(-time.Duration(s.retentionDays) * 24 * time.Hour).UTC().UnixNano()
	_, err := s.db.ExecContext(ctx, `DELETE FROM sms_messages WHERE received_at < ?`, cutoff)
	return err
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}
