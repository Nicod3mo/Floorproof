// Package store persists reviews and their decisions in SQLite, through the
// pure-Go modernc.org/sqlite driver (no cgo).
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

// Decision statuses.
const (
	StatusOpen     = "open"
	StatusAccepted = "accepted"
)

// ErrNotFound reports that no review has the requested id.
var ErrNotFound = errors.New("review not found")

// Review is one stored comparison. The JSON documents are kept as received
// from the client and the comparator.
type Review struct {
	ID        string
	Title     string
	CreatedAt time.Time
	Planned   []byte // planned manifest JSON
	Observed  []byte // observed manifest JSON
	Report    []byte // comparator report JSON
}

// Decision is a reviewer's explicit verdict on one finding of a review.
type Decision struct {
	FindingID string
	Status    string // StatusOpen or StatusAccepted
	Note      string
	UpdatedAt time.Time
}

// Store is a SQLite-backed review store. It is safe for concurrent use.
type Store struct {
	db *sql.DB
}

var schema = []string{
	`CREATE TABLE IF NOT EXISTS reviews (
		id TEXT PRIMARY KEY,
		title TEXT NOT NULL,
		created_at TEXT NOT NULL,
		planned_json TEXT NOT NULL,
		observed_json TEXT NOT NULL,
		report_json TEXT NOT NULL
	)`,
	`CREATE TABLE IF NOT EXISTS decisions (
		review_id TEXT NOT NULL REFERENCES reviews(id) ON DELETE CASCADE,
		finding_id TEXT NOT NULL,
		status TEXT NOT NULL CHECK (status IN ('open','accepted')),
		note TEXT NOT NULL DEFAULT '',
		updated_at TEXT NOT NULL,
		PRIMARY KEY (review_id, finding_id)
	)`,
}

// Open opens the database at path, creating the file and its parent
// directory if needed, and creates the schema.
func Open(ctx context.Context, path string) (*Store, error) {
	if path == "" {
		return nil, errors.New("store: empty database path")
	}
	// The driver splits the DSN at the first '?', so such a path cannot be
	// passed through faithfully.
	if strings.ContainsRune(path, '?') {
		return nil, fmt.Errorf("store: database path %q must not contain '?'", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, fmt.Errorf("store: create database directory: %w", err)
	}
	// The driver runs these pragmas on every new connection. WAL lets a
	// backup read while the server writes; busy_timeout makes writers wait
	// for a lock instead of failing at once.
	dsn := path + "?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("store: open %s: %w", path, err)
	}
	// SQLite has a single writer anyway; one connection turns lock contention
	// inside this process into queueing on the pool instead of SQLITE_BUSY.
	db.SetMaxOpenConns(1)
	for _, stmt := range schema {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			db.Close()
			return nil, fmt.Errorf("store: open %s: create schema: %w", path, err)
		}
	}
	return &Store{db: db}, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// Ping checks that the database answers a query.
func (s *Store) Ping(ctx context.Context) error {
	var one int
	return s.db.QueryRowContext(ctx, `SELECT 1`).Scan(&one)
}

// CreateReview inserts a new review.
func (s *Store) CreateReview(ctx context.Context, rv Review) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO reviews (id, title, created_at, planned_json, observed_json, report_json)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		rv.ID, rv.Title, formatTime(rv.CreatedAt),
		string(rv.Planned), string(rv.Observed), string(rv.Report))
	if err != nil {
		return fmt.Errorf("store: create review: %w", err)
	}
	return nil
}

// Review returns the review with the given id, or ErrNotFound.
func (s *Store) Review(ctx context.Context, id string) (Review, error) {
	rv := Review{ID: id}
	var created string
	err := s.db.QueryRowContext(ctx,
		`SELECT title, created_at, planned_json, observed_json, report_json
		 FROM reviews WHERE id = ?`, id).
		Scan(&rv.Title, &created, &rv.Planned, &rv.Observed, &rv.Report)
	if errors.Is(err, sql.ErrNoRows) {
		return Review{}, ErrNotFound
	}
	if err != nil {
		return Review{}, fmt.Errorf("store: load review: %w", err)
	}
	if rv.CreatedAt, err = time.Parse(time.RFC3339, created); err != nil {
		return Review{}, fmt.Errorf("store: load review: created_at: %w", err)
	}
	return rv, nil
}

// Report returns only the comparator report of a review, or ErrNotFound.
func (s *Store) Report(ctx context.Context, id string) ([]byte, error) {
	var report []byte
	err := s.db.QueryRowContext(ctx, `SELECT report_json FROM reviews WHERE id = ?`, id).Scan(&report)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: load report: %w", err)
	}
	return report, nil
}

// Decisions returns the explicit decisions of a review keyed by finding id.
// A review without decisions, or an unknown review, yields an empty map.
func (s *Store) Decisions(ctx context.Context, reviewID string) (map[string]Decision, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT finding_id, status, note, updated_at FROM decisions WHERE review_id = ?`, reviewID)
	if err != nil {
		return nil, fmt.Errorf("store: load decisions: %w", err)
	}
	defer rows.Close()
	decisions := make(map[string]Decision)
	for rows.Next() {
		var d Decision
		var updated string
		if err := rows.Scan(&d.FindingID, &d.Status, &d.Note, &updated); err != nil {
			return nil, fmt.Errorf("store: load decisions: %w", err)
		}
		if d.UpdatedAt, err = time.Parse(time.RFC3339, updated); err != nil {
			return nil, fmt.Errorf("store: load decisions: updated_at: %w", err)
		}
		decisions[d.FindingID] = d
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: load decisions: %w", err)
	}
	return decisions, nil
}

// PutDecision records d for a finding of an existing review, replacing any
// earlier decision on that finding.
func (s *Store) PutDecision(ctx context.Context, reviewID string, d Decision) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO decisions (review_id, finding_id, status, note, updated_at)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT (review_id, finding_id) DO UPDATE SET
		   status = excluded.status, note = excluded.note, updated_at = excluded.updated_at`,
		reviewID, d.FindingID, d.Status, d.Note, formatTime(d.UpdatedAt))
	if err != nil {
		return fmt.Errorf("store: put decision: %w", err)
	}
	return nil
}

// BackupTo writes a consistent copy of the database to dest with VACUUM
// INTO, which runs as a read transaction: the server can keep working while
// it runs. SQLite refuses to write into an existing non-empty file.
func (s *Store) BackupTo(ctx context.Context, dest string) error {
	if _, err := s.db.ExecContext(ctx, `VACUUM INTO ?`, dest); err != nil {
		return fmt.Errorf("store: backup to %s: %w", dest, err)
	}
	return nil
}

// formatTime renders t the way the schema stores times: RFC 3339, UTC,
// whole seconds.
func formatTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }
