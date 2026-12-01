package compare_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Nicod3mo/Floorproof/server/internal/compare"
	"github.com/Nicod3mo/Floorproof/server/internal/comparetest"
)

func TestMain(m *testing.M) {
	comparetest.Main()
	os.Exit(m.Run())
}

var (
	planned  = json.RawMessage(`{"schema":"floorproof.manifest.v1","frame":"f","items":[]}`)
	observed = json.RawMessage(`{"schema":"floorproof.manifest.v1","frame":"f","items":[{"id":"A"}]}`)
)

func newRunner(t *testing.T, mode comparetest.Mode, timeout time.Duration) *compare.Runner {
	t.Helper()
	return compare.New(compare.Config{Bin: comparetest.Use(t, mode), Timeout: timeout})
}

func TestReturnsReport(t *testing.T) {
	out, err := newRunner(t, comparetest.OK, 10*time.Second).Compare(t.Context(), planned, observed)
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.TrimSpace(comparetest.DemoReport); string(out) != want {
		t.Errorf("report = %s\nwant %s", out, want)
	}
}

func TestPassesManifestsThroughVerbatim(t *testing.T) {
	// Field order, spacing and number spelling must reach the comparator
	// exactly as the client sent them.
	p := json.RawMessage(`{"items":[],  "schema":"floorproof.manifest.v1","frame":"f","n":1.50}`)
	out, err := newRunner(t, comparetest.Echo, 10*time.Second).Compare(t.Context(), p, observed)
	if err != nil {
		t.Fatal(err)
	}
	var echoed struct {
		Input json.RawMessage `json:"input"`
	}
	if err := json.Unmarshal(out, &echoed); err != nil {
		t.Fatal(err)
	}
	want := `{"planned":` + string(p) + `,"observed":` + string(observed) + `}`
	if string(echoed.Input) != want {
		t.Errorf("comparator stdin = %s\nwant %s", echoed.Input, want)
	}
}

func TestValidationError(t *testing.T) {
	_, err := newRunner(t, comparetest.Invalid, 10*time.Second).Compare(t.Context(), planned, observed)
	var invalid *compare.ValidationError
	if !errors.As(err, &invalid) {
		t.Fatalf("error = %v, want *ValidationError", err)
	}
	if invalid.Code != comparetest.InvalidCode || invalid.Message != comparetest.InvalidMessage {
		t.Errorf("got %q %q", invalid.Code, invalid.Message)
	}
}

func TestTimeoutKillsTheProcess(t *testing.T) {
	start := time.Now()
	_, err := newRunner(t, comparetest.Slow, 300*time.Millisecond).Compare(t.Context(), planned, observed)
	if !errors.Is(err, compare.ErrTimeout) {
		t.Fatalf("error = %v, want ErrTimeout", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("Compare returned after %v; the process was not killed promptly", elapsed)
	}
}

func TestCallerCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(200*time.Millisecond, cancel)
	_, err := newRunner(t, comparetest.Slow, 30*time.Second).Compare(ctx, planned, observed)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}

func TestFailures(t *testing.T) {
	for _, mode := range []comparetest.Mode{comparetest.Crash, comparetest.Garbage, comparetest.BadError, comparetest.Flood} {
		t.Run(string(mode), func(t *testing.T) {
			_, err := newRunner(t, mode, 10*time.Second).Compare(t.Context(), planned, observed)
			assertPlainFailure(t, err)
		})
	}
	t.Run("missing binary", func(t *testing.T) {
		r := compare.New(compare.Config{Bin: filepath.Join(t.TempDir(), "no-such-comparator"), Timeout: 10 * time.Second})
		_, err := r.Compare(t.Context(), planned, observed)
		assertPlainFailure(t, err)
	})
}

// assertPlainFailure checks err is a failure the API reports as 500.
func assertPlainFailure(t *testing.T, err error) {
	t.Helper()
	var invalid *compare.ValidationError
	switch {
	case err == nil:
		t.Fatal("Compare succeeded")
	case errors.As(err, &invalid), errors.Is(err, compare.ErrTimeout), errors.Is(err, compare.ErrBusy),
		errors.Is(err, context.Canceled):
		t.Fatalf("error = %v, want a plain failure", err)
	}
}

func TestOutputCapStopsFlood(t *testing.T) {
	start := time.Now()
	_, err := newRunner(t, comparetest.Flood, 30*time.Second).Compare(t.Context(), planned, observed)
	if err == nil || !strings.Contains(err.Error(), "32 MiB") {
		t.Fatalf("error = %v, want the output limit", err)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Errorf("took %v; the flooding process should be killed at the cap", elapsed)
	}
}

func TestStderrIsLoggedTruncated(t *testing.T) {
	var logs bytes.Buffer
	r := compare.New(compare.Config{
		Bin:     comparetest.Use(t, comparetest.Crash),
		Timeout: 10 * time.Second,
		Logger:  slog.New(slog.NewJSONHandler(&logs, nil)),
	})
	if _, err := r.Compare(t.Context(), planned, observed); err == nil {
		t.Fatal("Compare succeeded")
	}
	var stderrLine struct {
		Stderr    string `json:"stderr"`
		Truncated bool   `json:"truncated"`
	}
	for line := range strings.Lines(logs.String()) {
		if strings.Contains(line, `"msg":"comparator stderr"`) {
			if err := json.Unmarshal([]byte(line), &stderrLine); err != nil {
				t.Fatal(err)
			}
		}
	}
	if !strings.HasPrefix(stderrLine.Stderr, comparetest.CrashMarker) || !stderrLine.Truncated || len(stderrLine.Stderr) > 4<<10 {
		t.Errorf("stderr log = %d bytes, truncated=%v, starts %q; want the first 4 KiB, truncated",
			len(stderrLine.Stderr), stderrLine.Truncated, stderrLine.Stderr[:min(40, len(stderrLine.Stderr))])
	}
}

func TestAtMostFourComparisonsRunAtOnce(t *testing.T) {
	dir := t.TempDir()
	gate := filepath.Join(dir, "gate")
	started := filepath.Join(dir, "started")
	if err := os.Mkdir(started, 0o755); err != nil {
		t.Fatal(err)
	}
	r := compare.New(compare.Config{
		Bin:          comparetest.UseGate(t, gate, started),
		Timeout:      30 * time.Second,
		QueueTimeout: 300 * time.Millisecond,
	})

	// Fill every slot with a comparison that waits at the gate.
	var wg sync.WaitGroup
	errs := make([]error, compare.MaxConcurrent)
	for i := range compare.MaxConcurrent {
		wg.Go(func() { _, errs[i] = r.Compare(t.Context(), planned, observed) })
	}
	waitFor(t, func() bool { return countFiles(t, started) == compare.MaxConcurrent })

	// A fifth comparison finds no free slot and gives up after the queue
	// timeout, without starting a process.
	if _, err := r.Compare(t.Context(), planned, observed); !errors.Is(err, compare.ErrBusy) {
		t.Errorf("fifth comparison: error = %v, want ErrBusy", err)
	}
	if n := countFiles(t, started); n != compare.MaxConcurrent {
		t.Errorf("%d comparator processes started, want %d", n, compare.MaxConcurrent)
	}

	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("gated comparison %d: %v", i, err)
		}
	}
	// The slots are free again.
	if _, err := r.Compare(t.Context(), planned, observed); err != nil {
		t.Errorf("comparison after the gate opened: %v", err)
	}
}

func countFiles(t *testing.T, dir string) int {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatal("condition not met within 20s")
}
