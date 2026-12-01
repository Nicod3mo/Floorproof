package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Nicod3mo/Floorproof/server/internal/comparetest"
	"github.com/Nicod3mo/Floorproof/server/internal/store"
)

func TestMain(m *testing.M) {
	comparetest.Main()
	os.Exit(m.Run())
}

// env returns a getenv over vars.
func env(vars map[string]string) func(string) string {
	return func(key string) string { return vars[key] }
}

// TestServeEndToEnd runs `floorproof serve` as main would, twice on the same
// database: a decision made against the first process is restored by the
// second. healthcheck and backup run against the live server in between.
func TestServeEndToEnd(t *testing.T) {
	addrs := make(chan string, 1)
	listen = func(network, _ string) (net.Listener, error) {
		ln, err := net.Listen(network, "127.0.0.1:0") // not 0.0.0.0 in tests
		if err == nil {
			addrs <- ln.Addr().String()
		}
		return ln, err
	}
	t.Cleanup(func() { listen = net.Listen })

	dir := t.TempDir()
	vars := map[string]string{
		"FLOORPROOF_DB":          filepath.Join(dir, "data", "floorproof.db"),
		"FLOORPROOF_COMPARE_BIN": comparetest.Use(t, comparetest.OK),
		"STATIC_DIR":             filepath.Join(dir, "ui-not-built"),
	}

	// start runs the server; stop ends it like SIGTERM and returns its log.
	start := func() (addr string, stop func() string) {
		t.Helper()
		ctx, cancel := context.WithCancel(t.Context())
		var logs bytes.Buffer // slog serializes its writes
		exit := make(chan int, 1)
		go func() { exit <- run(ctx, nil, env(vars), &logs, io.Discard) }()
		select {
		case addr = <-addrs:
		case code := <-exit:
			cancel()
			t.Fatalf("serve exited with %d before listening: %s", code, logs.String())
		case <-time.After(10 * time.Second):
			cancel()
			t.Fatal("serve did not start listening")
		}
		return addr, func() string {
			cancel()
			if code := <-exit; code != 0 {
				t.Errorf("serve exited with %d", code)
			}
			return logs.String()
		}
	}

	call := func(addr, method, path, body string) (int, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, "http://"+addr+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, string(data)
	}

	addr, stop := start()
	status, body := call(addr, http.MethodPost, "/api/reviews/demo", "{}")
	var created struct{ ID string }
	if err := json.Unmarshal([]byte(body), &created); status != http.StatusCreated || err != nil {
		t.Fatalf("create demo review: %d %s", status, body)
	}
	id := created.ID
	if status, body := call(addr, http.MethodPut, "/api/reviews/"+id+"/decisions/moved:PED-01", `{"status":"accepted"}`); status != http.StatusOK {
		t.Fatalf("accept the pedestal: %d %s", status, body)
	}

	_, port, _ := net.SplitHostPort(addr)
	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), []string{"healthcheck"}, env(map[string]string{"PORT": port}), &stdout, &stderr); code != 0 {
		t.Errorf("healthcheck against the running server: exit %d: %s", code, stderr.String())
	}
	backupPath := filepath.Join(dir, "floorproof-backup.db")
	if code := run(t.Context(), []string{"backup", backupPath}, env(vars), &stdout, &stderr); code != 0 {
		t.Errorf("backup while serving: exit %d: %s", code, stderr.String())
	}

	logs := stop()
	for _, want := range []string{`"msg":"floorproof listening"`, `"route":"POST /api/reviews/demo"`, `"msg":"stopped"`} {
		if !strings.Contains(logs, want) {
			t.Errorf("server log lacks %s:\n%s", want, logs)
		}
	}
	if strings.Contains(logs, id) {
		t.Error("the server log contains a full review id")
	}

	// A new process on the same database file, as after a redeploy.
	addr, stop = start()
	defer stop()
	status, body = call(addr, http.MethodGet, "/api/reviews/"+id, "")
	var review struct {
		OpenCount int `json:"open_count"`
		Decisions map[string]struct {
			Status string `json:"status"`
		} `json:"decisions"`
	}
	if err := json.Unmarshal([]byte(body), &review); status != http.StatusOK || err != nil {
		t.Fatalf("reload review: %d %s", status, body)
	}
	if review.OpenCount != 2 || review.Decisions["moved:PED-01"].Status != "accepted" {
		t.Errorf("after restart: open_count %d, decisions %+v; want 2 with moved:PED-01 accepted", review.OpenCount, review.Decisions)
	}
	status, body = call(addr, http.MethodGet, "/api/reviews/"+id+"/punchlist.csv", "")
	if want := "finding_id,kind,fixture_id,type,displacement_m,planned_x,planned_z,observed_x,observed_z,status,note\n" +
		"missing:RACK-02,missing,RACK-02,rack,,2.400,4.800,,,open,\n" +
		"added:TABLE-02,added,TABLE-02,table,,,,8.600,4.400,open,\n"; status != http.StatusOK || body != want {
		t.Errorf("punch list after restart: %d\n%s\nwant\n%s", status, body, want)
	}

	// The backup taken while serving holds the review and its decision.
	copied, err := store.Open(t.Context(), backupPath)
	if err != nil {
		t.Fatal(err)
	}
	defer copied.Close()
	if d, err := copied.Decisions(t.Context(), id); err != nil || d["moved:PED-01"].Status != store.StatusAccepted {
		t.Errorf("backup decisions: %+v, %v", d, err)
	}
}

func TestLoadConfigDefaults(t *testing.T) {
	cfg, err := loadConfig(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.port != "8080" || cfg.dbPath != "data/floorproof.db" || cfg.staticDir != "../web/dist" ||
		cfg.compareTimeout != 10*time.Second || cfg.compareBin == "" {
		t.Errorf("defaults = %+v", cfg)
	}
}

func TestLoadConfigOverrides(t *testing.T) {
	cfg, err := loadConfig(env(map[string]string{
		"PORT":                       "9090",
		"FLOORPROOF_DB":              "/data/floorproof.db",
		"FLOORPROOF_COMPARE_BIN":     "/usr/local/bin/floorproof-compare",
		"FLOORPROOF_COMPARE_TIMEOUT": "2500ms",
		"STATIC_DIR":                 "/app/web",
	}))
	if err != nil {
		t.Fatal(err)
	}
	want := config{
		port:           "9090",
		dbPath:         "/data/floorproof.db",
		compareBin:     "/usr/local/bin/floorproof-compare",
		compareTimeout: 2500 * time.Millisecond,
		staticDir:      "/app/web",
	}
	if cfg != want {
		t.Errorf("config = %+v, want %+v", cfg, want)
	}
}

func TestLoadConfigRejectsBadValues(t *testing.T) {
	for _, vars := range []map[string]string{
		{"PORT": "http"},
		{"PORT": "0"},
		{"PORT": "70000"},
		{"FLOORPROOF_COMPARE_TIMEOUT": "10"},
		{"FLOORPROOF_COMPARE_TIMEOUT": "-1s"},
		{"FLOORPROOF_COMPARE_TIMEOUT": "0s"},
	} {
		if _, err := loadConfig(env(vars)); err == nil {
			t.Errorf("loadConfig accepted %v", vars)
		}
	}
}

func TestRunRejectsUnknownCommands(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), []string{"migrate"}, env(nil), &stdout, &stderr); code != 2 {
		t.Errorf("exit code %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), "usage:") {
		t.Errorf("stderr = %q, want usage", stderr.String())
	}
	if code := run(t.Context(), []string{"serve", "extra"}, env(nil), &stdout, &stderr); code != 2 {
		t.Errorf("serve with arguments: exit code %d, want 2", code)
	}
	stdout.Reset()
	if code := run(t.Context(), []string{"help"}, env(nil), &stdout, &stderr); code != 0 || !strings.Contains(stdout.String(), "FLOORPROOF_DB") {
		t.Errorf("help: exit code %d, stdout %q", code, stdout.String())
	}
}

func TestRunServerFinishesInFlightRequestsOnShutdown(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		time.Sleep(300 * time.Millisecond) // still working when the signal arrives
		io.WriteString(w, "finished")
	})}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- runServer(ctx, srv, ln, slog.New(slog.DiscardHandler)) }()

	type result struct {
		body string
		err  error
	}
	got := make(chan result, 1)
	go func() {
		resp, err := http.Get("http://" + ln.Addr().String() + "/")
		if err != nil {
			got <- result{err: err}
			return
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		got <- result{string(body), err}
	}()

	<-started
	cancel() // as SIGTERM would
	if r := <-got; r.err != nil || r.body != "finished" {
		t.Errorf("in-flight request: %q, %v; want it to finish", r.body, r.err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("runServer: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("runServer did not return after shutdown")
	}
	if _, err := http.Get("http://" + ln.Addr().String() + "/"); err == nil {
		t.Error("server still accepts connections after shutdown")
	}
}

func TestHealthcheckCommand(t *testing.T) {
	var status atomic.Int32
	status.Store(http.StatusOK)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(int(status.Load()))
	}))
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	vars := env(map[string]string{"PORT": u.Port()})

	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), []string{"healthcheck"}, vars, &stdout, &stderr); code != 0 {
		t.Errorf("healthy server: exit code %d (%s)", code, stderr.String())
	}
	status.Store(http.StatusServiceUnavailable)
	if code := run(t.Context(), []string{"healthcheck"}, vars, &stdout, &stderr); code != 1 {
		t.Errorf("unhealthy server: exit code %d, want 1", code)
	}
	srv.Close()
	if code := run(t.Context(), []string{"healthcheck"}, vars, &stdout, &stderr); code != 1 {
		t.Errorf("no server: exit code %d, want 1", code)
	}
}

func TestBackupCommand(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "data", "floorproof.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close() // the server keeps running during an online backup
	const id = "fedcba9876543210fedcba9876543210"
	if err := st.CreateReview(ctx, store.Review{
		ID: id, Title: "Demo boutique reset", CreatedAt: time.Now(),
		Planned: []byte(`{}`), Observed: []byte(`{}`), Report: []byte(comparetest.DemoReport),
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.PutDecision(ctx, id, store.Decision{
		FindingID: "moved:PED-01", Status: store.StatusAccepted, Note: "approved", UpdatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	vars := env(map[string]string{"FLOORPROOF_DB": dbPath})
	dest := filepath.Join(t.TempDir(), "floorproof-backup.db")
	var stdout, stderr bytes.Buffer
	if code := run(ctx, []string{"backup", dest}, vars, &stdout, &stderr); code != 0 {
		t.Fatalf("backup: exit code %d: %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "wrote "+dest) {
		t.Errorf("stdout = %q", stdout.String())
	}

	copied, err := store.Open(ctx, dest)
	if err != nil {
		t.Fatal(err)
	}
	defer copied.Close()
	if rv, err := copied.Review(ctx, id); err != nil || rv.Title != "Demo boutique reset" || string(rv.Report) != comparetest.DemoReport {
		t.Errorf("review in backup: %+v, %v", rv.Title, err)
	}
	if d, err := copied.Decisions(ctx, id); err != nil || d["moved:PED-01"].Status != store.StatusAccepted || d["moved:PED-01"].Note != "approved" {
		t.Errorf("decisions in backup: %+v, %v", d, err)
	}

	before, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	stderr.Reset()
	if code := run(ctx, []string{"backup", dest}, vars, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "refusing to overwrite") {
		t.Errorf("backup over an existing file: exit code %d, stderr %q", code, stderr.String())
	}
	if after, _ := os.ReadFile(dest); !bytes.Equal(before, after) {
		t.Error("the existing backup was modified")
	}

	// An empty file counts as existing too.
	empty := filepath.Join(t.TempDir(), "empty.db")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if code := run(ctx, []string{"backup", empty}, vars, &stdout, &stderr); code != 1 {
		t.Errorf("backup over an empty file: exit code %d, want 1", code)
	}
}

func TestBackupCommandErrors(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), []string{"backup"}, env(nil), &stdout, &stderr); code != 2 {
		t.Errorf("no destination: exit code %d, want 2", code)
	}
	missing := filepath.Join(t.TempDir(), "absent.db")
	vars := env(map[string]string{"FLOORPROOF_DB": missing})
	dest := filepath.Join(t.TempDir(), "backup.db")
	if code := run(t.Context(), []string{"backup", dest}, vars, &stdout, &stderr); code != 1 {
		t.Errorf("missing database: exit code %d, want 1", code)
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Error("backup created the missing database")
	}
}
