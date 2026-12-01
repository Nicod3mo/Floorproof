package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Nicod3mo/Floorproof/server/demo"
	"github.com/Nicod3mo/Floorproof/server/internal/compare"
	"github.com/Nicod3mo/Floorproof/server/internal/store"
)

const (
	maxCreateBody   = 8 << 20  // POST /api/reviews
	maxDecisionBody = 64 << 10 // PUT /api/reviews/{id}/decisions/{findingId}
	maxTitleLen     = 200      // characters
	maxNoteLen      = 500      // characters

	demoTitle    = "Demo boutique reset"
	defaultTitle = "Imported review"
)

// The bundled demo pair, compacted once.
var demoPlanned, demoObserved = mustCompact(demo.Planned()), mustCompact(demo.Observed())

var reviewIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// newReviewID returns a fresh private review id: 16 random bytes, hex.
func newReviewID() string {
	var b [16]byte
	rand.Read(b[:]) // never fails: since Go 1.24 it crashes the program instead
	return hex.EncodeToString(b[:])
}

// reviewIDFrom returns the {id} path value, or writes 404 and returns false
// when it is not a well-formed review id. Malformed ids never reach the
// database.
func reviewIDFrom(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := r.PathValue("id")
	if !reviewIDPattern.MatchString(id) {
		writeError(w, http.StatusNotFound, "not_found", "review not found")
		return "", false
	}
	return id, true
}

func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if err := s.store.Ping(ctx); err != nil {
		s.log.Warn("health check failed", "err", err)
		writeError(w, http.StatusServiceUnavailable, "unavailable", "the database is unavailable")
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// createReview handles POST /api/reviews: an imported pair of manifests.
func (s *Server) createReview(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Planned  json.RawMessage `json:"planned"`
		Observed json.RawMessage `json:"observed"`
		Title    string          `json:"title"`
	}
	if !decodeBody(w, r, maxCreateBody, &req) {
		return
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = defaultTitle
	}
	if utf8.RuneCountInString(title) > maxTitleLen {
		writeError(w, http.StatusBadRequest, "invalid_request",
			fmt.Sprintf("the title must be at most %d characters", maxTitleLen))
		return
	}
	planned, err := manifestJSON("planned", req.Planned)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	observed, err := manifestJSON("observed", req.Observed)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	s.createFrom(w, r, title, planned, observed)
}

// createDemoReview handles POST /api/reviews/demo: the bundled demo pair.
func (s *Server) createDemoReview(w http.ResponseWriter, r *http.Request) {
	s.createFrom(w, r, demoTitle, demoPlanned, demoObserved)
}

// manifestJSON checks that a manifest is present and is a JSON object and
// returns it compacted. Validating its content is the comparator's job.
func manifestJSON(name string, raw json.RawMessage) ([]byte, error) {
	raw = bytes.TrimSpace(raw)
	switch {
	case len(raw) == 0 || string(raw) == "null":
		return nil, fmt.Errorf("the %s manifest is missing", name)
	case raw[0] != '{':
		return nil, fmt.Errorf("the %s manifest must be a JSON object", name)
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return nil, fmt.Errorf("the %s manifest is not valid JSON", name)
	}
	return buf.Bytes(), nil
}

// createFrom compares a manifest pair, stores the review and answers 201.
func (s *Server) createFrom(w http.ResponseWriter, r *http.Request, title string, planned, observed []byte) {
	out, err := s.compare.Compare(r.Context(), planned, observed)
	if err != nil {
		writeCompareError(w, err)
		return
	}
	rep, err := parseReport(out)
	if err != nil {
		s.log.Error("comparator report rejected", "err", err)
		writeError(w, http.StatusInternalServerError, "compare_failed", "the comparator returned an unusable report")
		return
	}
	rv := store.Review{
		ID:        newReviewID(),
		Title:     title,
		CreatedAt: time.Now(),
		Planned:   planned,
		Observed:  observed,
		Report:    out,
	}
	if err := s.store.CreateReview(r.Context(), rv); err != nil {
		s.internalError(w, "save review", err)
		return
	}
	s.log.Info("review created", "review", rv.ID[:8], "findings", len(rep.Findings))
	w.Header().Set("Location", "/api/reviews/"+rv.ID)
	s.writeJSON(w, http.StatusCreated, struct {
		ID  string `json:"id"`
		URL string `json:"url"`
	}{rv.ID, "/r/" + rv.ID})
}

// writeCompareError maps a comparison error to its HTTP response.
func writeCompareError(w http.ResponseWriter, err error) {
	var invalid *compare.ValidationError
	switch {
	case errors.As(err, &invalid):
		writeError(w, http.StatusUnprocessableEntity, invalid.Code, invalid.Message)
	case errors.Is(err, compare.ErrTimeout):
		writeError(w, http.StatusGatewayTimeout, "compare_timeout", "the comparison took too long and was stopped")
	case errors.Is(err, compare.ErrBusy):
		w.Header().Set("Retry-After", "5")
		writeError(w, http.StatusServiceUnavailable, "compare_busy", "too many comparisons are running; try again shortly")
	case errors.Is(err, context.Canceled):
		// The client went away; nobody reads this.
		writeError(w, http.StatusServiceUnavailable, "canceled", "the request was canceled")
	default:
		// The runner has already logged the details.
		writeError(w, http.StatusInternalServerError, "compare_failed", "the comparator failed")
	}
}

// writeStoreError answers a failed review lookup.
func (s *Server) writeStoreError(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "review not found")
		return
	}
	s.internalError(w, "load review", err)
}

type decisionJSON struct {
	Status    string `json:"status"`
	Note      string `json:"note"`
	UpdatedAt string `json:"updated_at"`
}

func toDecisionJSON(d store.Decision) decisionJSON {
	return decisionJSON{Status: d.Status, Note: d.Note, UpdatedAt: d.UpdatedAt.UTC().Format(time.RFC3339)}
}

// getReview handles GET /api/reviews/{id}.
func (s *Server) getReview(w http.ResponseWriter, r *http.Request) {
	id, ok := reviewIDFrom(w, r)
	if !ok {
		return
	}
	rv, err := s.store.Review(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err)
		return
	}
	rep, err := parseReport(rv.Report)
	if err != nil {
		s.internalError(w, "parse stored report", err)
		return
	}
	decisions, err := s.store.Decisions(r.Context(), id)
	if err != nil {
		s.internalError(w, "load decisions", err)
		return
	}
	views := make(map[string]decisionJSON, len(decisions))
	for findingID, d := range decisions {
		views[findingID] = toDecisionJSON(d)
	}
	s.writeJSON(w, http.StatusOK, struct {
		ID        string                  `json:"id"`
		Title     string                  `json:"title"`
		CreatedAt string                  `json:"created_at"`
		Planned   json.RawMessage         `json:"planned"`
		Observed  json.RawMessage         `json:"observed"`
		Report    json.RawMessage         `json:"report"`
		Decisions map[string]decisionJSON `json:"decisions"`
		OpenCount int                     `json:"open_count"`
	}{
		ID:        rv.ID,
		Title:     rv.Title,
		CreatedAt: rv.CreatedAt.UTC().Format(time.RFC3339),
		Planned:   rv.Planned,
		Observed:  rv.Observed,
		Report:    rv.Report,
		Decisions: views,
		OpenCount: rep.openCount(decisions),
	})
}

// putDecision handles PUT /api/reviews/{id}/decisions/{findingId}. A PUT
// replaces the decision: an omitted note clears it.
func (s *Server) putDecision(w http.ResponseWriter, r *http.Request) {
	id, ok := reviewIDFrom(w, r)
	if !ok {
		return
	}
	findingID := r.PathValue("findingId")
	var req struct {
		Status string `json:"status"`
		Note   string `json:"note"`
	}
	if !decodeBody(w, r, maxDecisionBody, &req) {
		return
	}
	if req.Status != store.StatusAccepted && req.Status != store.StatusOpen {
		writeError(w, http.StatusBadRequest, "invalid_request", `status must be "accepted" or "open"`)
		return
	}
	if utf8.RuneCountInString(req.Note) > maxNoteLen {
		writeError(w, http.StatusBadRequest, "invalid_request",
			fmt.Sprintf("the note must be at most %d characters", maxNoteLen))
		return
	}

	raw, err := s.store.Report(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err)
		return
	}
	rep, err := parseReport(raw)
	if err != nil {
		s.internalError(w, "parse stored report", err)
		return
	}
	if !rep.has(findingID) {
		writeError(w, http.StatusNotFound, "finding_not_found", "this review has no finding with that id")
		return
	}

	d := store.Decision{
		FindingID: findingID,
		Status:    req.Status,
		Note:      req.Note,
		UpdatedAt: time.Now().UTC().Truncate(time.Second), // the stored precision
	}
	if err := s.store.PutDecision(r.Context(), id, d); err != nil {
		s.internalError(w, "save decision", err)
		return
	}
	s.writeJSON(w, http.StatusOK, struct {
		FindingID string `json:"finding_id"`
		decisionJSON
	}{findingID, toDecisionJSON(d)})
}

// punchList loads the open findings of the {id} review. On failure it
// writes the error response and returns false.
func (s *Server) punchList(w http.ResponseWriter, r *http.Request) (string, []punchRow, bool) {
	id, ok := reviewIDFrom(w, r)
	if !ok {
		return "", nil, false
	}
	raw, err := s.store.Report(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err)
		return "", nil, false
	}
	rep, err := parseReport(raw)
	if err != nil {
		s.internalError(w, "parse stored report", err)
		return "", nil, false
	}
	decisions, err := s.store.Decisions(r.Context(), id)
	if err != nil {
		s.internalError(w, "load decisions", err)
		return "", nil, false
	}
	return id, rep.punchList(decisions), true
}

// punchListCSV handles GET /api/reviews/{id}/punchlist.csv.
func (s *Server) punchListCSV(w http.ResponseWriter, r *http.Request) {
	id, rows, ok := s.punchList(w, r)
	if !ok {
		return
	}
	var buf bytes.Buffer
	cw := csv.NewWriter(&buf)
	cw.Write(punchListHeader)
	for _, row := range rows {
		cw.Write(row.csvRecord())
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		s.internalError(w, "write punch list", err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/csv; charset=utf-8")
	h.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="floorproof-punchlist-%s.csv"`, id[:8]))
	w.WriteHeader(http.StatusOK)
	w.Write(buf.Bytes())
}

// punchListJSON handles GET /api/reviews/{id}/punchlist.json.
func (s *Server) punchListJSON(w http.ResponseWriter, r *http.Request) {
	id, rows, ok := s.punchList(w, r)
	if !ok {
		return
	}
	s.writeJSON(w, http.StatusOK, struct {
		ReviewID string     `json:"review_id"`
		Open     []punchRow `json:"open"`
	}{id, rows})
}

func mustCompact(raw []byte) []byte {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		panic(fmt.Sprintf("api: embedded demo manifest is not valid JSON: %v", err))
	}
	return buf.Bytes()
}
