// Package api is Floorproof's HTTP interface. It creates reviews by running
// the comparator on paired manifests, serves reviews with their decisions,
// records decisions, exports punch lists and serves the web UI.
//
// Review ids are capability secrets: whoever has one can read and decide the
// review. They are never listed and never logged in full.
package api

import (
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/Nicod3mo/Floorproof/server/internal/compare"
	"github.com/Nicod3mo/Floorproof/server/internal/store"
)

// Config wires a Server to its dependencies.
type Config struct {
	Store   *store.Store
	Compare *compare.Runner
	// StaticDir is the built web UI, served for paths outside /api/ with a
	// single-page-app fallback. Empty serves no UI.
	StaticDir string
	// Logger receives request and error logs; nil discards.
	Logger *slog.Logger
}

// Server is the Floorproof HTTP handler. Create it with New.
type Server struct {
	store   *store.Store
	compare *compare.Runner
	log     *slog.Logger
	static  http.Handler // nil when no UI is configured
	csrf    *http.CrossOriginProtection
	mux     *http.ServeMux
}

// New returns a Server for cfg.
func New(cfg Config) *Server {
	s := &Server{
		store:   cfg.Store,
		compare: cfg.Compare,
		log:     cfg.Logger,
		csrf:    http.NewCrossOriginProtection(),
		mux:     http.NewServeMux(),
	}
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	if cfg.StaticDir != "" {
		s.static = newStaticHandler(cfg.StaticDir)
	}

	s.mux.HandleFunc("GET /healthz", s.healthz)
	s.mux.HandleFunc("POST /api/reviews", s.createReview)
	s.mux.HandleFunc("POST /api/reviews/demo", s.createDemoReview)
	s.mux.HandleFunc("GET /api/reviews/{id}", s.getReview)
	s.mux.HandleFunc("PUT /api/reviews/{id}/decisions/{findingId}", s.putDecision)
	s.mux.HandleFunc("GET /api/reviews/{id}/punchlist.csv", s.punchListCSV)
	s.mux.HandleFunc("GET /api/reviews/{id}/punchlist.json", s.punchListJSON)
	s.mux.HandleFunc("/api/", s.apiFallback)
	// Method-less on purpose: "GET /" would conflict with "/api/" (each
	// would be more specific than the other in one dimension).
	s.mux.HandleFunc("/", s.serveUI)
	return s
}

// ServeHTTP applies the headers every response carries, rejects
// cross-origin writes, logs the request and dispatches it.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
	h := rec.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	// Review ids live in page URLs; never leak them through Referer.
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
	if isAPIPath(r.URL.Path) {
		h.Set("Cache-Control", "no-store")
	}

	defer func() {
		if v := recover(); v != nil {
			if v == http.ErrAbortHandler {
				panic(v)
			}
			s.log.Error("panic serving request", "route", r.Pattern, "panic", v, "stack", string(debug.Stack()))
			if !rec.wroteHeader {
				writeError(rec, http.StatusInternalServerError, "internal", "internal server error")
			}
		}
		s.logRequest(r, rec.status, time.Since(start))
	}()

	// Browsers flag cross-site requests (Sec-Fetch-Site, Origin); refuse
	// state-changing ones. Same-origin pages, curl and scripts pass.
	if err := s.csrf.Check(r); err != nil {
		writeError(rec, http.StatusForbidden, "cross_origin", "cross-origin requests may not change reviews")
		return
	}
	// The mux records the matched pattern in r.Pattern, which the log uses
	// instead of the path: paths carry review ids.
	s.mux.ServeHTTP(rec, r)
}

func (s *Server) logRequest(r *http.Request, status int, elapsed time.Duration) {
	level := slog.LevelInfo
	if r.URL.Path == "/healthz" {
		level = slog.LevelDebug // health probes run every few seconds
	}
	route := r.Pattern
	if route == "" {
		route = "unmatched"
	}
	s.log.LogAttrs(r.Context(), level, "request",
		slog.String("method", r.Method),
		slog.String("route", route),
		slog.Int("status", status),
		slog.Duration("duration", elapsed.Round(time.Microsecond)))
}

func isAPIPath(p string) bool {
	return p == "/healthz" || p == "/api" || strings.HasPrefix(p, "/api/")
}

// apiFallback answers /api/ requests that no route matched: 405 when the
// path exists under other methods, 404 otherwise, both as JSON.
func (s *Server) apiFallback(w http.ResponseWriter, r *http.Request) {
	var allowed []string
	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut} {
		probe := *r // shallow copy, only to ask the mux about another method
		probe.Method = method
		if _, pattern := s.mux.Handler(&probe); pattern != "/api/" {
			allowed = append(allowed, method)
		}
	}
	if len(allowed) > 0 {
		w.Header().Set("Allow", strings.Join(allowed, ", "))
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", r.Method+" is not allowed here")
		return
	}
	writeError(w, http.StatusNotFound, "not_found", "no such API endpoint")
}

// serveUI answers every path outside /api/: the web UI, or 404 when none is
// configured.
func (s *Server) serveUI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.static == nil {
		http.NotFound(w, r)
		return
	}
	s.static.ServeHTTP(w, r)
}

// statusRecorder notes the response status for the request log.
type statusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (s *statusRecorder) WriteHeader(code int) {
	if !s.wroteHeader {
		s.status, s.wroteHeader = code, true
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(p []byte) (int, error) {
	s.wroteHeader = true
	return s.ResponseWriter.Write(p)
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }
