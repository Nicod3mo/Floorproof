package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func openTemp(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "nested", "dir", "floorproof.db")
	st, err := Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	return st, path
}

func sampleReview(id string) Review {
	return Review{
		ID:        id,
		Title:     "Spring reset",
		CreatedAt: time.Date(2026, 11, 30, 9, 15, 0, 0, time.UTC),
		Planned:   []byte(`{"schema":"floorproof.manifest.v1","items":[]}`),
		Observed:  []byte(`{"schema":"floorproof.manifest.v1","items":[{"id":"A"}]}`),
		Report:    []byte(`{"ok":true,"findings":[{"id":"added:A"}]}`),
	}
}

const reviewID = "0123456789abcdef0123456789abcdef"

func TestOpenAppliesPragmasAndCreatesParentDirs(t *testing.T) {
	st, path := openTemp(t)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("database file not created: %v", err)
	}
	var journal string
	var foreignKeys, busyTimeout int
	ctx := t.Context()
	if err := st.db.QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&journal); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&foreignKeys); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRowContext(ctx, `PRAGMA busy_timeout`).Scan(&busyTimeout); err != nil {
		t.Fatal(err)
	}
	if journal != "wal" || foreignKeys != 1 || busyTimeout != 5000 {
		t.Errorf("journal_mode=%s foreign_keys=%d busy_timeout=%d, want wal 1 5000", journal, foreignKeys, busyTimeout)
	}
}

func TestOpenRejectsQuestionMarkInPath(t *testing.T) {
	if _, err := Open(t.Context(), filepath.Join(t.TempDir(), "a?b.db")); err == nil {
		t.Fatal("Open accepted a path containing '?'")
	}
}

func TestReviewRoundTrip(t *testing.T) {
	st, _ := openTemp(t)
	ctx := t.Context()
	want := sampleReview(reviewID)
	if err := st.CreateReview(ctx, want); err != nil {
		t.Fatal(err)
	}
	got, err := st.Review(ctx, reviewID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != want.ID || got.Title != want.Title || !got.CreatedAt.Equal(want.CreatedAt) ||
		string(got.Planned) != string(want.Planned) || string(got.Observed) != string(want.Observed) ||
		string(got.Report) != string(want.Report) {
		t.Errorf("Review = %+v, want %+v", got, want)
	}
	report, err := st.Report(ctx, reviewID)
	if err != nil || string(report) != string(want.Report) {
		t.Errorf("Report = %q, %v; want %q", report, err, want.Report)
	}
	if err := st.CreateReview(ctx, want); err == nil {
		t.Error("CreateReview accepted a duplicate id")
	}
}

func TestUnknownReview(t *testing.T) {
	st, _ := openTemp(t)
	ctx := t.Context()
	if _, err := st.Review(ctx, reviewID); !errors.Is(err, ErrNotFound) {
		t.Errorf("Review error = %v, want ErrNotFound", err)
	}
	if _, err := st.Report(ctx, reviewID); !errors.Is(err, ErrNotFound) {
		t.Errorf("Report error = %v, want ErrNotFound", err)
	}
	decisions, err := st.Decisions(ctx, reviewID)
	if err != nil || len(decisions) != 0 {
		t.Errorf("Decisions = %v, %v; want empty", decisions, err)
	}
}

func TestPutDecisionReplacesEarlierDecision(t *testing.T) {
	st, _ := openTemp(t)
	ctx := t.Context()
	if err := st.CreateReview(ctx, sampleReview(reviewID)); err != nil {
		t.Fatal(err)
	}
	first := Decision{FindingID: "added:A", Status: StatusAccepted, Note: "fine", UpdatedAt: time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)}
	second := Decision{FindingID: "added:A", Status: StatusOpen, Note: "reopened", UpdatedAt: first.UpdatedAt.Add(time.Hour)}
	for _, d := range []Decision{first, second} {
		if err := st.PutDecision(ctx, reviewID, d); err != nil {
			t.Fatal(err)
		}
	}
	decisions, err := st.Decisions(ctx, reviewID)
	if err != nil {
		t.Fatal(err)
	}
	got := decisions["added:A"]
	if len(decisions) != 1 || got.Status != StatusOpen || got.Note != "reopened" || !got.UpdatedAt.Equal(second.UpdatedAt) {
		t.Errorf("Decisions = %+v, want only %+v", decisions, second)
	}
}

func TestDecisionsSurviveReopen(t *testing.T) {
	st, path := openTemp(t)
	ctx := t.Context()
	if err := st.CreateReview(ctx, sampleReview(reviewID)); err != nil {
		t.Fatal(err)
	}
	if err := st.PutDecision(ctx, reviewID, Decision{FindingID: "added:A", Status: StatusAccepted, UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	decisions, err := reopened.Decisions(ctx, reviewID)
	if err != nil {
		t.Fatal(err)
	}
	if decisions["added:A"].Status != StatusAccepted {
		t.Errorf("after reopening, decisions = %+v", decisions)
	}
}

func TestSchemaConstraints(t *testing.T) {
	st, _ := openTemp(t)
	ctx := t.Context()
	if err := st.PutDecision(ctx, reviewID, Decision{FindingID: "added:A", Status: StatusOpen, UpdatedAt: time.Now()}); err == nil {
		t.Error("PutDecision accepted a decision for a review that does not exist (foreign key)")
	}
	if err := st.CreateReview(ctx, sampleReview(reviewID)); err != nil {
		t.Fatal(err)
	}
	if err := st.PutDecision(ctx, reviewID, Decision{FindingID: "added:A", Status: "maybe", UpdatedAt: time.Now()}); err == nil {
		t.Error("PutDecision accepted status \"maybe\" (check constraint)")
	}
}

func TestBackupToWritesConsistentCopy(t *testing.T) {
	st, _ := openTemp(t)
	ctx := t.Context()
	if err := st.CreateReview(ctx, sampleReview(reviewID)); err != nil {
		t.Fatal(err)
	}
	if err := st.PutDecision(ctx, reviewID, Decision{FindingID: "added:A", Status: StatusAccepted, Note: "ok", UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}

	dest := filepath.Join(t.TempDir(), "backup.db")
	if err := st.BackupTo(ctx, dest); err != nil {
		t.Fatal(err)
	}
	copied, err := Open(ctx, dest)
	if err != nil {
		t.Fatal(err)
	}
	defer copied.Close()
	if rv, err := copied.Review(ctx, reviewID); err != nil || rv.Title != "Spring reset" {
		t.Errorf("backup review = %+v, %v", rv, err)
	}
	if decisions, err := copied.Decisions(ctx, reviewID); err != nil || decisions["added:A"].Note != "ok" {
		t.Errorf("backup decisions = %+v, %v", decisions, err)
	}

	if err := st.BackupTo(ctx, dest); err == nil {
		t.Error("BackupTo overwrote an existing database")
	}
}

func TestPing(t *testing.T) {
	st, _ := openTemp(t)
	if err := st.Ping(t.Context()); err != nil {
		t.Fatalf("Ping: %v", err)
	}
	st.Close()
	if err := st.Ping(t.Context()); err == nil {
		t.Fatal("Ping succeeded on a closed store")
	}
}
