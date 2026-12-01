// Command floorproof serves the Floorproof review API and web UI.
//
//	floorproof [serve]          run the HTTP server (the default)
//	floorproof healthcheck      exit 0 when the local server's /healthz answers 200
//	floorproof backup DEST.db   write a consistent copy of the database to DEST.db
//
// Configuration comes from the environment; see usage below.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"github.com/Nicod3mo/Floorproof/server/internal/api"
	"github.com/Nicod3mo/Floorproof/server/internal/compare"
	"github.com/Nicod3mo/Floorproof/server/internal/store"
)

const usage = `usage:
  floorproof [serve]          run the HTTP server (default)
  floorproof healthcheck      check the local server's /healthz; exit 0 when healthy
  floorproof backup DEST.db   write a consistent copy of the database to DEST.db

environment:
  PORT                        listen port (default 8080)
  FLOORPROOF_DB               SQLite database path (default data/floorproof.db)
  FLOORPROOF_COMPARE_BIN      comparator executable (default: floorproof-compare
                              next to this executable, else on PATH)
  FLOORPROOF_COMPARE_TIMEOUT  per-comparison timeout (default 10s)
  STATIC_DIR                  built web UI (default ../web/dist)
`

const (
	defaultPort      = "8080"
	defaultDB        = "data/floorproof.db"
	defaultStaticDir = "../web/dist"
	defaultTimeout   = 10 * time.Second
	compareBinName   = "floorproof-compare"

	// shutdownGrace is how long in-flight requests get to finish after
	// SIGINT or SIGTERM.
	shutdownGrace = 15 * time.Second
)

// listen is net.Listen; tests swap it to stay on the loopback interface.
var listen = net.Listen

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	go func() {
		// Once the first signal has started the shutdown, restore default
		// handling so a second one ends the process at once.
		<-ctx.Done()
		stop()
	}()
	code := run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

// run executes one subcommand and returns the process exit code.
func run(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	cmd, rest := "serve", args
	if len(args) > 0 {
		cmd, rest = args[0], args[1:]
	}
	switch cmd {
	case "serve":
		if len(rest) > 0 {
			fmt.Fprint(stderr, usage)
			return 2
		}
		log := slog.New(slog.NewJSONHandler(stdout, nil))
		if err := serve(ctx, getenv, log); err != nil {
			log.Error("server stopped", "err", err)
			return 1
		}
		return 0
	case "healthcheck":
		return healthcheck(ctx, getenv, stdout, stderr)
	case "backup":
		return backup(ctx, rest, getenv, stdout, stderr)
	case "help", "-h", "-help", "--help":
		fmt.Fprint(stdout, usage)
		return 0
	default:
		fmt.Fprintf(stderr, "floorproof: unknown command %q\n\n%s", cmd, usage)
		return 2
	}
}

type config struct {
	port           string
	dbPath         string
	compareBin     string
	compareTimeout time.Duration
	staticDir      string
}

func loadConfig(getenv func(string) string) (config, error) {
	port, err := listenPort(getenv)
	if err != nil {
		return config{}, err
	}
	cfg := config{
		port:           port,
		dbPath:         envOr(getenv, "FLOORPROOF_DB", defaultDB),
		compareBin:     getenv("FLOORPROOF_COMPARE_BIN"),
		compareTimeout: defaultTimeout,
		staticDir:      envOr(getenv, "STATIC_DIR", defaultStaticDir),
	}
	if v := getenv("FLOORPROOF_COMPARE_TIMEOUT"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return config{}, fmt.Errorf("FLOORPROOF_COMPARE_TIMEOUT must be a positive duration such as 10s, got %q", v)
		}
		cfg.compareTimeout = d
	}
	if cfg.compareBin == "" {
		cfg.compareBin = defaultCompareBin()
	}
	return cfg, nil
}

func envOr(getenv func(string) string, key, fallback string) string {
	if v := getenv(key); v != "" {
		return v
	}
	return fallback
}

func listenPort(getenv func(string) string) (string, error) {
	port := envOr(getenv, "PORT", defaultPort)
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return "", fmt.Errorf("PORT must be a TCP port number, got %q", port)
	}
	return port, nil
}

// defaultCompareBin prefers floorproof-compare next to this executable (the
// Docker image installs both in /usr/local/bin), then one on PATH. If
// neither exists the bare name is kept, and comparisons fail with a logged
// error.
func defaultCompareBin() string {
	name := compareBinName
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if exe, err := os.Executable(); err == nil {
		candidate := filepath.Join(filepath.Dir(exe), name)
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			return candidate
		}
	}
	if found, err := exec.LookPath(compareBinName); err == nil {
		return found
	}
	return compareBinName
}

func serve(ctx context.Context, getenv func(string) string, log *slog.Logger) error {
	cfg, err := loadConfig(getenv)
	if err != nil {
		return err
	}
	st, err := store.Open(ctx, cfg.dbPath)
	if err != nil {
		return err
	}
	defer st.Close()

	if _, err := exec.LookPath(cfg.compareBin); err != nil {
		log.Warn("comparator not found; comparisons will fail until it is installed",
			"compare_bin", cfg.compareBin, "err", err)
	}
	if info, err := os.Stat(cfg.staticDir); err != nil || !info.IsDir() {
		log.Warn("web UI not found; only the API is served until it is built", "static_dir", cfg.staticDir)
	}

	srv := &http.Server{
		Handler: api.New(api.Config{
			Store:     st,
			Compare:   compare.New(compare.Config{Bin: cfg.compareBin, Timeout: cfg.compareTimeout, Logger: log}),
			StaticDir: cfg.staticDir,
			Logger:    log,
		}),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       time.Minute,
		// Spans reading the body plus waiting for a comparison slot and
		// running the comparison, each bounded by the compare timeout.
		WriteTimeout: time.Minute + 2*cfg.compareTimeout,
		IdleTimeout:  2 * time.Minute,
		ErrorLog:     slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	ln, err := listen("tcp", net.JoinHostPort("0.0.0.0", cfg.port))
	if err != nil {
		return err
	}
	log.Info("floorproof listening",
		"addr", ln.Addr().String(),
		"db", cfg.dbPath,
		"compare_bin", cfg.compareBin,
		"compare_timeout", cfg.compareTimeout.String(),
		"static_dir", cfg.staticDir)
	return runServer(ctx, srv, ln, log)
}

// runServer serves on ln until ctx ends, then shuts down gracefully:
// in-flight requests get shutdownGrace to finish before the remaining
// connections are closed.
func runServer(ctx context.Context, srv *http.Server, ln net.Listener, log *slog.Logger) error {
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()

	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
	}

	log.Info("shutting down", "grace", shutdownGrace.String())
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownGrace)
	defer cancel()
	err := srv.Shutdown(shutdownCtx)
	if err != nil {
		// Out of grace: drop what is left. Closing a connection cancels its
		// request context, which kills any comparator it started.
		srv.Close()
	}
	<-serveErr // http.ErrServerClosed
	if err != nil {
		return fmt.Errorf("graceful shutdown: %w", err)
	}
	log.Info("stopped")
	return nil
}

// healthcheck asks the server on this machine for /healthz. Docker's
// HEALTHCHECK runs it.
func healthcheck(ctx context.Context, getenv func(string) string, stdout, stderr io.Writer) int {
	port, err := listenPort(getenv)
	if err != nil {
		fmt.Fprintln(stderr, "floorproof healthcheck:", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	url := "http://" + net.JoinHostPort("127.0.0.1", port) + "/healthz"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		fmt.Fprintln(stderr, "floorproof healthcheck:", err)
		return 1
	}
	// A bare transport: no proxy from the environment, no kept-alive
	// connection left behind.
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	resp, err := client.Do(req)
	if err != nil {
		fmt.Fprintln(stderr, "floorproof healthcheck:", err)
		return 1
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintf(stderr, "floorproof healthcheck: %s answered %s\n", url, resp.Status)
		return 1
	}
	fmt.Fprintln(stdout, "ok")
	return 0
}

// backup writes a consistent copy of the database to the path in args,
// refusing to overwrite anything. It works while the server is running.
func backup(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args) != 1 || args[0] == "" {
		fmt.Fprintln(stderr, "usage: floorproof backup DEST.db")
		return 2
	}
	dest := args[0]
	if _, err := os.Lstat(dest); err == nil {
		fmt.Fprintf(stderr, "floorproof backup: %s already exists; refusing to overwrite it\n", dest)
		return 1
	} else if !errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintln(stderr, "floorproof backup:", err)
		return 1
	}
	dbPath := envOr(getenv, "FLOORPROOF_DB", defaultDB)
	// Opening a missing database would create an empty one; back up only
	// what exists.
	if _, err := os.Stat(dbPath); err != nil {
		fmt.Fprintf(stderr, "floorproof backup: database %s: %v\n", dbPath, err)
		return 1
	}
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		fmt.Fprintln(stderr, "floorproof backup:", err)
		return 1
	}
	defer st.Close()
	if err := st.BackupTo(ctx, dest); err != nil {
		fmt.Fprintln(stderr, "floorproof backup:", err)
		return 1
	}
	info, err := os.Stat(dest)
	if err != nil {
		fmt.Fprintln(stderr, "floorproof backup:", err)
		return 1
	}
	fmt.Fprintf(stdout, "floorproof backup: wrote %s (%d bytes) from %s\n", dest, info.Size(), dbPath)
	return 0
}
