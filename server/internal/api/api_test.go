package api_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Nicod3mo/Floorproof/server/demo"
	"github.com/Nicod3mo/Floorproof/server/internal/api"
	"github.com/Nicod3mo/Floorproof/server/internal/compare"
	"github.com/Nicod3mo/Floorproof/server/internal/comparetest"
	"github.com/Nicod3mo/Floorproof/server/internal/store"
)

func TestMain(m *testing.M) {
	comparetest.Main()
	os.Exit(m.Run())
}

// harness runs the API on a real SQLite file behind an httptest server.
type harness struct {
	t       *testing.T
	cfg     harnessConfig
	dbPath  string
	store   *store.Store
	handler http.Handler
	server  *httptest.Server
}

type harnessConfig struct {
	bin     string        // comparator executable
	timeout time.Duration // per comparison; default 10s
	static  string        // STATIC_DIR; "" serves no UI
}

// newHarness starts a server whose comparator is the fake in the given mode.
func newHarness(t *testing.T, mode comparetest.Mode) *harness {
	t.Helper()
	return startHarness(t, harnessConfig{bin: comparetest.Use(t, mode)})
}

func startHarness(t *testing.T, cfg harnessConfig) *harness {
	t.Helper()
	if cfg.timeout == 0 {
		cfg.timeout = 10 * time.Second
	}
	h := &harness{t: t, cfg: cfg, dbPath: filepath.Join(t.TempDir(), "data", "floorproof.db")}
	h.open()
	t.Cleanup(h.close)
	return h
}

func (h *harness) open() {
	h.t.Helper()
	st, err := store.Open(context.Background(), h.dbPath)
	if err != nil {
		h.t.Fatalf("open store: %v", err)
	}
	log := slog.New(slog.NewTextHandler(h.t.Output(), &slog.HandlerOptions{Level: slog.LevelDebug}))
	h.store = st
	h.handler = api.New(api.Config{
		Store:     st,
		Compare:   compare.New(compare.Config{Bin: h.cfg.bin, Timeout: h.cfg.timeout, Logger: log}),
		StaticDir: h.cfg.static,
		Logger:    log,
	})
	h.server = httptest.NewServer(h.handler)
}

func (h *harness) close() {
	if h.server != nil {
		h.server.Close()
		h.server = nil
	}
	if h.store != nil {
		h.store.Close()
		h.store = nil
	}
}

// restart stops the server and closes the database, then opens both again
// on the same file, as a process restart (or a page reload against a fresh
// process) would.
func (h *harness) restart() {
	h.t.Helper()
	h.close()
	h.open()
}

// do sends a request and returns the response with its body read. body may
// be nil, a string, []byte, or a value to encode as JSON. header holds
// name/value pairs.
func (h *harness) do(method, path string, body any, header ...string) (*http.Response, []byte) {
	h.t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	case []byte:
		rd = bytes.NewReader(b)
	default:
		data, err := json.Marshal(b)
		if err != nil {
			h.t.Fatal(err)
		}
		rd = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(h.t.Context(), method, h.server.URL+path, rd)
	if err != nil {
		h.t.Fatal(err)
	}
	if rd != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := h.server.Client().Do(req)
	if err != nil {
		h.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		h.t.Fatal(err)
	}
	return resp, data
}

var reviewIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// created checks a 201 answer to a review creation and returns the id.
func (h *harness) created(resp *http.Response, body []byte) string {
	h.t.Helper()
	if resp.StatusCode != http.StatusCreated {
		h.t.Fatalf("create review: %s %s", resp.Status, body)
	}
	var doc struct {
		ID  string `json:"id"`
		URL string `json:"url"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		h.t.Fatal(err)
	}
	if !reviewIDPattern.MatchString(doc.ID) {
		h.t.Fatalf("review id %q is not 32 lowercase hex characters", doc.ID)
	}
	if doc.URL != "/r/"+doc.ID {
		h.t.Errorf("url = %q, want /r/%s", doc.URL, doc.ID)
	}
	if loc := resp.Header.Get("Location"); loc != "/api/reviews/"+doc.ID {
		h.t.Errorf("Location = %q", loc)
	}
	return doc.ID
}

func (h *harness) createDemo() string {
	h.t.Helper()
	resp, body := h.do(http.MethodPost, "/api/reviews/demo", nil)
	return h.created(resp, body)
}

// importBody is a POST /api/reviews body carrying the demo manifests.
func importBody(title string) map[string]any {
	body := map[string]any{
		"planned":  json.RawMessage(demo.Planned()),
		"observed": json.RawMessage(demo.Observed()),
	}
	if title != "" {
		body["title"] = title
	}
	return body
}

type reviewDoc struct {
	ID        string                 `json:"id"`
	Title     string                 `json:"title"`
	CreatedAt string                 `json:"created_at"`
	Planned   json.RawMessage        `json:"planned"`
	Observed  json.RawMessage        `json:"observed"`
	Report    json.RawMessage        `json:"report"`
	Decisions map[string]decisionDoc `json:"decisions"`
	OpenCount int                    `json:"open_count"`
}

type decisionDoc struct {
	Status    string `json:"status"`
	Note      string `json:"note"`
	UpdatedAt string `json:"updated_at"`
}

type reportDoc struct {
	OK         bool           `json:"ok"`
	Frame      string         `json:"frame"`
	ThresholdM float64        `json:"threshold_m"`
	Counts     map[string]int `json:"counts"`
	Findings   []struct {
		ID            string   `json:"id"`
		Kind          string   `json:"kind"`
		FixtureID     string   `json:"fixture_id"`
		Type          string   `json:"type"`
		DisplacementM *float64 `json:"displacement_m"`
		DxM           *float64 `json:"dx_m"`
		DzM           *float64 `json:"dz_m"`
	} `json:"findings"`
}

func (h *harness) review(id string) reviewDoc {
	h.t.Helper()
	resp, body := h.do(http.MethodGet, "/api/reviews/"+id, nil)
	if resp.StatusCode != http.StatusOK {
		h.t.Fatalf("GET review: %s %s", resp.Status, body)
	}
	var doc reviewDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		h.t.Fatal(err)
	}
	return doc
}

func parseReport(t *testing.T, raw json.RawMessage) reportDoc {
	t.Helper()
	var rep reportDoc
	if err := json.Unmarshal(raw, &rep); err != nil {
		t.Fatal(err)
	}
	return rep
}

func (r reportDoc) ids() []string {
	ids := make([]string, len(r.Findings))
	for i, f := range r.Findings {
		ids[i] = f.ID
	}
	return ids
}

func decisionPath(id, findingID string) string {
	return "/api/reviews/" + id + "/decisions/" + url.PathEscape(findingID)
}

func (h *harness) decide(id, findingID, status, note string) decisionDoc {
	h.t.Helper()
	resp, body := h.do(http.MethodPut, decisionPath(id, findingID), map[string]string{"status": status, "note": note})
	if resp.StatusCode != http.StatusOK {
		h.t.Fatalf("PUT decision %s: %s %s", findingID, resp.Status, body)
	}
	var doc struct {
		FindingID string `json:"finding_id"`
		decisionDoc
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		h.t.Fatal(err)
	}
	if doc.FindingID != findingID || doc.Status != status || doc.Note != note {
		h.t.Errorf("PUT answered %+v, want %s %s %q", doc, findingID, status, note)
	}
	return doc.decisionDoc
}

// wantError checks a JSON error response.
func wantError(t *testing.T, resp *http.Response, body []byte, status int, code string) {
	t.Helper()
	if resp.StatusCode != status {
		t.Errorf("status = %s, want %d (body %s)", resp.Status, status, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	var doc struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatalf("error body %s: %v", body, err)
	}
	if doc.Error.Code != code || doc.Error.Message == "" {
		t.Errorf("error = %+v, want code %q and a message", doc.Error, code)
	}
}

func jsonEqual(t *testing.T, got, want []byte) bool {
	t.Helper()
	var g, w any
	if err := json.Unmarshal(got, &g); err != nil {
		t.Fatalf("unmarshal %s: %v", got, err)
	}
	if err := json.Unmarshal(want, &w); err != nil {
		t.Fatalf("unmarshal %s: %v", want, err)
	}
	return reflect.DeepEqual(g, w)
}

func TestCreateReviewFromImportedManifests(t *testing.T) {
	h := newHarness(t, comparetest.OK)
	id := h.created(h.do(http.MethodPost, "/api/reviews", importBody("  Spring reset, store 12  ")))

	doc := h.review(id)
	if doc.ID != id || doc.Title != "Spring reset, store 12" {
		t.Errorf("id %q title %q", doc.ID, doc.Title)
	}
	if !jsonEqual(t, doc.Planned, demo.Planned()) || !jsonEqual(t, doc.Observed, demo.Observed()) {
		t.Error("stored manifests differ from the imported ones")
	}
	if !jsonEqual(t, doc.Report, []byte(comparetest.DemoReport)) {
		t.Errorf("report = %s, want the comparator output", doc.Report)
	}
	if doc.OpenCount != 3 {
		t.Errorf("open_count = %d, want 3", doc.OpenCount)
	}

	untitled := h.created(h.do(http.MethodPost, "/api/reviews", importBody("")))
	if got := h.review(untitled).Title; got != "Imported review" {
		t.Errorf("default title = %q", got)
	}
	if untitled == id {
		t.Error("two reviews got the same id")
	}
}

func TestDemoReview(t *testing.T) {
	h := newHarness(t, comparetest.OK)
	id := h.createDemo()
	doc := h.review(id)
	if doc.Title != "Demo boutique reset" {
		t.Errorf("title = %q", doc.Title)
	}
	var observed struct {
		Label  string `json:"label"`
		Source string `json:"source"`
	}
	if err := json.Unmarshal(doc.Observed, &observed); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(observed.Label, "Synthetic survey") || observed.Source != "synthetic-survey" {
		t.Errorf("observed label %q source %q: the demo survey must say it is synthetic", observed.Label, observed.Source)
	}
	if !jsonEqual(t, doc.Planned, demo.Planned()) || !jsonEqual(t, doc.Observed, demo.Observed()) {
		t.Error("demo review does not carry the embedded demo manifests")
	}
	rep := parseReport(t, doc.Report)
	if want := []string{"missing:RACK-02", "added:TABLE-02", "moved:PED-01"}; !slices.Equal(rep.ids(), want) {
		t.Errorf("findings = %v, want %v", rep.ids(), want)
	}
	if doc.OpenCount != 3 {
		t.Errorf("open_count = %d, want 3", doc.OpenCount)
	}
	if again := h.createDemo(); again == id {
		t.Error("every demo request must create its own private review")
	}
}

func TestGetReviewShape(t *testing.T) {
	h := newHarness(t, comparetest.OK)
	id := h.createDemo()
	resp, body := h.do(http.MethodGet, "/api/reviews/"+id, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s %s", resp.Status, body)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		t.Fatal(err)
	}
	keys := slices.Sorted(maps.Keys(fields))
	want := []string{"created_at", "decisions", "id", "observed", "open_count", "planned", "report", "title"}
	if !slices.Equal(keys, want) {
		t.Errorf("keys = %v, want %v", keys, want)
	}
	if string(fields["decisions"]) != "{}" {
		t.Errorf("decisions = %s, want {} before any decision", fields["decisions"])
	}
	var created string
	if err := json.Unmarshal(fields["created_at"], &created); err != nil {
		t.Fatal(err)
	}
	if ts, err := time.Parse(time.RFC3339, created); err != nil || time.Since(ts) > time.Minute {
		t.Errorf("created_at = %q (%v)", created, err)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
}

func TestDecisionsUpdateOpenCount(t *testing.T) {
	h := newHarness(t, comparetest.OK)
	id := h.createDemo()

	accepted := h.decide(id, "moved:PED-01", "accepted", "Moved on purpose for the holiday display")
	if _, err := time.Parse(time.RFC3339, accepted.UpdatedAt); err != nil {
		t.Errorf("updated_at %q: %v", accepted.UpdatedAt, err)
	}
	doc := h.review(id)
	if doc.OpenCount != 2 {
		t.Errorf("open_count after accepting = %d, want 2", doc.OpenCount)
	}
	if got := doc.Decisions["moved:PED-01"]; got != accepted {
		t.Errorf("decision = %+v, want %+v", got, accepted)
	}
	if len(doc.Decisions) != 1 {
		t.Errorf("decisions = %v, want only the explicit one", doc.Decisions)
	}

	// Reopening is an explicit decision too. A PUT replaces the decision,
	// so the note goes when omitted.
	resp, body := h.do(http.MethodPut, decisionPath(id, "moved:PED-01"), `{"status":"open"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s %s", resp.Status, body)
	}
	doc = h.review(id)
	if doc.OpenCount != 3 || doc.Decisions["moved:PED-01"].Status != "open" || doc.Decisions["moved:PED-01"].Note != "" {
		t.Errorf("after reopening: open_count %d, decisions %+v", doc.OpenCount, doc.Decisions)
	}

	// A percent-encoded finding id reaches the same finding.
	resp, body = h.do(http.MethodPut, "/api/reviews/"+id+"/decisions/added%3ATABLE-02", `{"status":"accepted"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("encoded finding id: %s %s", resp.Status, body)
	}
	if got := h.review(id).Decisions["added:TABLE-02"].Status; got != "accepted" {
		t.Errorf("added:TABLE-02 = %q, want accepted", got)
	}
}

func TestReloadRestoresDecisions(t *testing.T) {
	h := newHarness(t, comparetest.OK)
	id := h.createDemo()
	accepted := h.decide(id, "moved:PED-01", "accepted", "Agreed with the store manager")
	h.decide(id, "missing:RACK-02", "open", "Rack on back order")

	h.restart()

	doc := h.review(id)
	if doc.OpenCount != 2 {
		t.Errorf("open_count after reload = %d, want 2", doc.OpenCount)
	}
	if got := doc.Decisions["moved:PED-01"]; got != accepted {
		t.Errorf("pedestal decision after reload = %+v, want %+v", got, accepted)
	}
	if got := doc.Decisions["missing:RACK-02"]; got.Status != "open" || got.Note != "Rack on back order" {
		t.Errorf("rack decision after reload = %+v", got)
	}
	_, records := h.punchListCSV(id)
	if len(records) != 3 {
		t.Errorf("punch list after reload has %d rows, want header + 2", len(records))
	}
}

var (
	csvHeader = []string{"finding_id", "kind", "fixture_id", "type", "displacement_m",
		"planned_x", "planned_z", "observed_x", "observed_z", "status", "note"}
	rackRow  = []string{"missing:RACK-02", "missing", "RACK-02", "rack", "", "2.400", "4.800", "", "", "open", ""}
	tableRow = []string{"added:TABLE-02", "added", "TABLE-02", "table", "", "", "", "8.600", "4.400", "open", ""}
	pedRow   = []string{"moved:PED-01", "moved", "PED-01", "pedestal", "1.200", "6.400", "5.400", "7.120", "6.360", "open", ""}
)

func (h *harness) punchListCSV(id string) (*http.Response, [][]string) {
	h.t.Helper()
	resp, body := h.do(http.MethodGet, "/api/reviews/"+id+"/punchlist.csv", nil)
	if resp.StatusCode != http.StatusOK {
		h.t.Fatalf("punch list CSV: %s %s", resp.Status, body)
	}
	records, err := csv.NewReader(bytes.NewReader(body)).ReadAll()
	if err != nil {
		h.t.Fatalf("punch list CSV %q: %v", body, err)
	}
	return resp, records
}

type punchListDoc struct {
	ReviewID string           `json:"review_id"`
	Open     []map[string]any `json:"open"`
}

func (h *harness) punchListJSON(id string) punchListDoc {
	h.t.Helper()
	resp, body := h.do(http.MethodGet, "/api/reviews/"+id+"/punchlist.json", nil)
	if resp.StatusCode != http.StatusOK {
		h.t.Fatalf("punch list JSON: %s %s", resp.Status, body)
	}
	// UseNumber keeps number literals as written, so "2.400" stays "2.400".
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var doc punchListDoc
	if err := dec.Decode(&doc); err != nil {
		h.t.Fatal(err)
	}
	return doc
}

// assertPunchListsAgree checks the CSV and JSON exports list the same
// findings with the same values, cell for cell.
func assertPunchListsAgree(t *testing.T, records [][]string, doc punchListDoc) {
	t.Helper()
	if len(records) == 0 || !slices.Equal(records[0], csvHeader) {
		t.Fatalf("CSV header = %v", records)
	}
	rows := records[1:]
	if len(rows) != len(doc.Open) {
		t.Fatalf("CSV has %d rows, JSON %d", len(rows), len(doc.Open))
	}
	for i, row := range rows {
		for j, column := range csvHeader {
			var want string
			switch v := doc.Open[i][column].(type) {
			case nil:
			case json.Number:
				want = v.String()
			case string:
				want = v
				if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) {
					want = "'" + v // the CSV defuses formulas; JSON stays raw
				}
			default:
				t.Fatalf("JSON %s = %#v", column, v)
			}
			if row[j] != want {
				t.Errorf("row %d %s: CSV %q, JSON %q", i, column, row[j], want)
			}
		}
	}
}

func TestPunchListHasOnlyOpenFindings(t *testing.T) {
	h := newHarness(t, comparetest.OK)
	id := h.createDemo()

	_, records := h.punchListCSV(id)
	if want := [][]string{csvHeader, rackRow, tableRow, pedRow}; !reflect.DeepEqual(records, want) {
		t.Errorf("before any decision:\n got %q\nwant %q", records, want)
	}

	h.decide(id, "moved:PED-01", "accepted", "")
	resp, records := h.punchListCSV(id)
	if want := [][]string{csvHeader, rackRow, tableRow}; !reflect.DeepEqual(records, want) {
		t.Errorf("after accepting the pedestal:\n got %q\nwant %q", records, want)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Errorf("Content-Type = %q", ct)
	}
	if cd, want := resp.Header.Get("Content-Disposition"), `attachment; filename="floorproof-punchlist-`+id[:8]+`.csv"`; cd != want {
		t.Errorf("Content-Disposition = %q, want %q", cd, want)
	}

	doc := h.punchListJSON(id)
	if doc.ReviewID != id {
		t.Errorf("review_id = %q", doc.ReviewID)
	}
	assertPunchListsAgree(t, records, doc)

	h.decide(id, "missing:RACK-02", "accepted", "")
	h.decide(id, "added:TABLE-02", "accepted", "")
	_, records = h.punchListCSV(id)
	if !reflect.DeepEqual(records, [][]string{csvHeader}) {
		t.Errorf("all accepted: CSV = %q, want only the header", records)
	}
	if doc := h.punchListJSON(id); doc.Open == nil || len(doc.Open) != 0 {
		t.Errorf("all accepted: JSON open = %#v, want []", doc.Open)
	}
}

func TestPunchListDefusesSpreadsheetFormulas(t *testing.T) {
	h := newHarness(t, comparetest.OK)
	id := h.createDemo()
	notes := map[string]string{
		"missing:RACK-02": `=HYPERLINK("http://evil.example","open me")`,
		"added:TABLE-02":  "+1-555-0100 call the vendor",
		"moved:PED-01":    "@SUM(A1:A9)",
	}
	for findingID, note := range notes {
		h.decide(id, findingID, "open", note)
	}
	_, records := h.punchListCSV(id)
	noteColumn := slices.Index(csvHeader, "note")
	for _, row := range records[1:] {
		if want := "'" + notes[row[0]]; row[noteColumn] != want {
			t.Errorf("%s note cell = %q, want %q", row[0], row[noteColumn], want)
		}
	}
	doc := h.punchListJSON(id)
	for _, entry := range doc.Open {
		if entry["note"] != notes[entry["finding_id"].(string)] {
			t.Errorf("JSON note = %q, want it unchanged", entry["note"])
		}
	}
	assertPunchListsAgree(t, records, doc)
}

func TestUnknownAndMalformedReviewIDs(t *testing.T) {
	h := newHarness(t, comparetest.OK)
	id := h.createDemo()
	unknown := strings.Repeat("ab", 16)
	for _, bad := range []string{
		unknown,                   // well formed, not stored
		strings.ToUpper(id),       // ids are lowercase
		id[:31],                   // too short
		id + "0",                  // too long
		"demo",                    // not an id at all
		id[:30] + "zz",            // not hex
		url.PathEscape(id + "\n"), // trailing newline
	} {
		resp, body := h.do(http.MethodGet, "/api/reviews/"+bad, nil)
		wantError(t, resp, body, http.StatusNotFound, "not_found")
		resp, body = h.do(http.MethodPut, decisionPath(bad, "moved:PED-01"), `{"status":"accepted"}`)
		wantError(t, resp, body, http.StatusNotFound, "not_found")
		resp, body = h.do(http.MethodGet, "/api/reviews/"+bad+"/punchlist.csv", nil)
		wantError(t, resp, body, http.StatusNotFound, "not_found")
		resp, body = h.do(http.MethodGet, "/api/reviews/"+bad+"/punchlist.json", nil)
		wantError(t, resp, body, http.StatusNotFound, "not_found")
	}

	resp, body := h.do(http.MethodPut, decisionPath(id, "moved:SHELF-04"), `{"status":"accepted"}`)
	wantError(t, resp, body, http.StatusNotFound, "finding_not_found")
	if doc := h.review(id); len(doc.Decisions) != 0 {
		t.Errorf("a rejected decision was stored: %v", doc.Decisions)
	}
}

func TestBadRequestBodies(t *testing.T) {
	h := newHarness(t, comparetest.OK)
	planned, observed := string(demo.Planned()), string(demo.Observed())
	pair := func(extra string) string {
		return `{"planned":` + planned + `,"observed":` + observed + extra + `}`
	}
	for _, tc := range []struct {
		name, body, code string
	}{
		{"empty body", ``, "invalid_json"},
		{"malformed JSON", `{"planned":`, "invalid_json"},
		{"not JSON", `planned=1`, "invalid_json"},
		{"trailing data", pair("") + ` {}`, "invalid_json"},
		{"array body", `[]`, "invalid_request"},
		{"unknown field", pair(`,"titel":"typo"`), "invalid_request"},
		{"missing observed", `{"planned":` + planned + `}`, "invalid_request"},
		{"missing both", `{}`, "invalid_request"},
		{"null planned", `{"planned":null,"observed":` + observed + `}`, "invalid_request"},
		{"array manifest", `{"planned":[],"observed":` + observed + `}`, "invalid_request"},
		{"string manifest", `{"planned":"x","observed":` + observed + `}`, "invalid_request"},
		{"numeric title", pair(`,"title":5`), "invalid_request"},
		{"long title", pair(`,"title":"` + strings.Repeat("é", 201) + `"`), "invalid_request"},
	} {
		t.Run("create/"+tc.name, func(t *testing.T) {
			resp, body := h.do(http.MethodPost, "/api/reviews", tc.body)
			wantError(t, resp, body, http.StatusBadRequest, tc.code)
		})
	}
	// Exactly at the limit is fine; the limit counts characters, not bytes.
	h.created(h.do(http.MethodPost, "/api/reviews", pair(`,"title":"`+strings.Repeat("é", 200)+`"`)))

	id := h.createDemo()
	for _, tc := range []struct {
		name, body, code string
	}{
		{"malformed JSON", `{"status":`, "invalid_json"},
		{"empty body", ``, "invalid_json"},
		{"no status", `{}`, "invalid_request"},
		{"unknown status", `{"status":"done"}`, "invalid_request"},
		{"unknown field", `{"status":"accepted","reason":"x"}`, "invalid_request"},
		{"numeric note", `{"status":"accepted","note":1}`, "invalid_request"},
		{"long note", `{"status":"accepted","note":"` + strings.Repeat("é", 501) + `"}`, "invalid_request"},
	} {
		t.Run("decision/"+tc.name, func(t *testing.T) {
			resp, body := h.do(http.MethodPut, decisionPath(id, "moved:PED-01"), tc.body)
			wantError(t, resp, body, http.StatusBadRequest, tc.code)
		})
	}
	h.decide(id, "moved:PED-01", "accepted", strings.Repeat("é", 500))
}

func TestCreateBodyLimit(t *testing.T) {
	h := newHarness(t, comparetest.OK)
	// body returns {"planned":{"pad":"xxx…"},"observed":{}} padded to n bytes.
	body := func(n int) []byte {
		head, tail := `{"planned":{"pad":"`, `"},"observed":{}}`
		return []byte(head + strings.Repeat("x", n-len(head)-len(tail)) + tail)
	}
	// Served in process: over the network the server may reset the
	// connection before the client has finished sending the oversized body.
	for _, tc := range []struct {
		size   int
		status int
	}{
		{8 << 20, http.StatusCreated},
		{8<<20 + 1, http.StatusRequestEntityTooLarge},
	} {
		rec := httptest.NewRecorder()
		h.handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/reviews", bytes.NewReader(body(tc.size))))
		if rec.Code != tc.status {
			t.Errorf("%d-byte body: status %d, want %d (%s)", tc.size, rec.Code, tc.status, rec.Body.Bytes()[:min(rec.Body.Len(), 200)])
		}
		if tc.status == http.StatusRequestEntityTooLarge {
			wantError(t, rec.Result(), rec.Body.Bytes(), tc.status, "too_large")
		}
	}
}

func TestComparatorValidationErrorIs422(t *testing.T) {
	h := newHarness(t, comparetest.Invalid)
	resp, body := h.do(http.MethodPost, "/api/reviews", importBody(""))
	wantError(t, resp, body, http.StatusUnprocessableEntity, comparetest.InvalidCode)
	if !strings.Contains(string(body), "appears more than once") {
		t.Errorf("the comparator's message was not passed through: %s", body)
	}
	resp, body = h.do(http.MethodPost, "/api/reviews/demo", nil)
	wantError(t, resp, body, http.StatusUnprocessableEntity, comparetest.InvalidCode)
}

func TestComparatorTimeoutIs504(t *testing.T) {
	h := startHarness(t, harnessConfig{bin: comparetest.Use(t, comparetest.Slow), timeout: 300 * time.Millisecond})
	start := time.Now()
	resp, body := h.do(http.MethodPost, "/api/reviews", importBody(""))
	wantError(t, resp, body, http.StatusGatewayTimeout, "compare_timeout")
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("answered after %v; the comparator was not killed promptly", elapsed)
	}
}

func TestComparatorFailuresAre500(t *testing.T) {
	for _, mode := range []comparetest.Mode{comparetest.Crash, comparetest.Garbage, comparetest.BadError, comparetest.Flood} {
		t.Run(string(mode), func(t *testing.T) {
			h := newHarness(t, mode)
			resp, body := h.do(http.MethodPost, "/api/reviews", importBody(""))
			wantError(t, resp, body, http.StatusInternalServerError, "compare_failed")
		})
	}
	t.Run("missing binary", func(t *testing.T) {
		h := startHarness(t, harnessConfig{bin: filepath.Join(t.TempDir(), "floorproof-compare-missing")})
		resp, body := h.do(http.MethodPost, "/api/reviews/demo", nil)
		wantError(t, resp, body, http.StatusInternalServerError, "compare_failed")
	})
}

func TestReviewWithoutFindings(t *testing.T) {
	// A reset that matches the plan: Echo reports no findings.
	h := newHarness(t, comparetest.Echo)
	id := h.created(h.do(http.MethodPost, "/api/reviews", importBody("")))
	if doc := h.review(id); doc.OpenCount != 0 || len(doc.Decisions) != 0 {
		t.Errorf("open_count %d, decisions %v; want 0 and none", doc.OpenCount, doc.Decisions)
	}
	if _, records := h.punchListCSV(id); !reflect.DeepEqual(records, [][]string{csvHeader}) {
		t.Errorf("CSV = %q, want only the header", records)
	}
	if doc := h.punchListJSON(id); doc.Open == nil || len(doc.Open) != 0 {
		t.Errorf("JSON open = %#v, want []", doc.Open)
	}
	resp, body := h.do(http.MethodPut, decisionPath(id, "moved:PED-01"), `{"status":"accepted"}`)
	wantError(t, resp, body, http.StatusNotFound, "finding_not_found")
}

func TestHealthz(t *testing.T) {
	h := newHarness(t, comparetest.OK)
	resp, body := h.do(http.MethodGet, "/healthz", nil)
	if resp.StatusCode != http.StatusOK || strings.TrimSpace(string(body)) != `{"status":"ok"}` {
		t.Errorf("healthz = %s %s", resp.Status, body)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q", got)
	}

	h.store.Close() // the database goes away under the running server
	resp, body = h.do(http.MethodGet, "/healthz", nil)
	wantError(t, resp, body, http.StatusServiceUnavailable, "unavailable")
}

// staticFixture builds a UI directory with a secret file next to it, outside
// the served tree.
func staticFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	dist := filepath.Join(root, "dist")
	files := map[string]string{
		filepath.Join(root, "secret.txt"):                  "TOP-SECRET",
		filepath.Join(dist, "index.html"):                  "<!doctype html><title>Floorproof</title>SPA-SHELL",
		filepath.Join(dist, "robots.txt"):                  "User-agent: *",
		filepath.Join(dist, "assets", "index-3f2a1b9c.js"): "console.log('floorproof')",
	}
	for name, content := range files {
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dist
}

func TestStaticUIWithSPAFallback(t *testing.T) {
	h := startHarness(t, harnessConfig{bin: comparetest.Use(t, comparetest.OK), static: staticFixture(t)})
	id := h.createDemo()
	for _, tc := range []struct {
		path, want, cache string
		status            int
	}{
		{"/", "SPA-SHELL", "no-cache", http.StatusOK},
		{"/r/" + id, "SPA-SHELL", "no-cache", http.StatusOK},
		{"/r/unknown-review", "SPA-SHELL", "no-cache", http.StatusOK},
		{"/assets/index-3f2a1b9c.js", "console.log", "public, max-age=31536000, immutable", http.StatusOK},
		{"/robots.txt", "User-agent", "", http.StatusOK},
		{"/assets/missing-0000.js", "404", "", http.StatusNotFound},
		{"/favicon.ico", "404", "", http.StatusNotFound},
	} {
		resp, body := h.do(http.MethodGet, tc.path, nil)
		if resp.StatusCode != tc.status || !strings.Contains(string(body), tc.want) {
			t.Errorf("GET %s = %s %q, want %d containing %q", tc.path, resp.Status, body, tc.status, tc.want)
		}
		if got := resp.Header.Get("Cache-Control"); got != tc.cache {
			t.Errorf("GET %s Cache-Control = %q, want %q", tc.path, got, tc.cache)
		}
	}
	if resp, body := h.do(http.MethodGet, "/", nil); !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
		t.Errorf("index Content-Type = %q (%s)", resp.Header.Get("Content-Type"), body)
	}

	// API paths never fall back to the UI.
	resp, body := h.do(http.MethodGet, "/api/nothing-here", nil)
	wantError(t, resp, body, http.StatusNotFound, "not_found")

	resp, _ = h.do(http.MethodPost, "/r/"+id, nil)
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST to a UI path = %s, want 405", resp.Status)
	}
}

func TestStaticUIMissingServesAPIOnly(t *testing.T) {
	h := startHarness(t, harnessConfig{bin: comparetest.Use(t, comparetest.OK), static: filepath.Join(t.TempDir(), "not-built")})
	if resp, _ := h.do(http.MethodGet, "/", nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("GET / without a built UI = %s, want 404", resp.Status)
	}
	h.createDemo()
}

// rawGet sends a request line exactly as written, bypassing the client's
// URL normalisation.
func (h *harness) rawGet(target string) (int, string) {
	h.t.Helper()
	conn, err := net.Dial("tcp", h.server.Listener.Addr().String())
	if err != nil {
		h.t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: floorproof.test\r\nConnection: close\r\n\r\n", target)
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		h.t.Fatalf("GET %s: %v", target, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func TestStaticUIRejectsPathTraversal(t *testing.T) {
	h := startHarness(t, harnessConfig{bin: comparetest.Use(t, comparetest.OK), static: staticFixture(t)})
	for _, target := range []string{
		"/../secret.txt",
		"/%2e%2e/secret.txt",
		"/%2e%2e%2fsecret.txt",
		"/assets/..%2f..%2fsecret.txt",
		"/assets/%2e%2e/%2e%2e/secret.txt",
		"/..%5csecret.txt",
		`/..\secret.txt`,
		"/%2e%2e/%2e%2e/%2e%2e/%2e%2e/secret.txt",
		"/r/%2e%2e%2f%2e%2e%2fsecret.txt",
	} {
		status, body := h.rawGet(target)
		if strings.Contains(body, "TOP-SECRET") {
			t.Errorf("GET %s leaked a file outside the UI directory (status %d)", target, status)
		}
	}
}

func TestUnknownAPIRoutes(t *testing.T) {
	h := newHarness(t, comparetest.OK)
	id := h.createDemo()

	resp, body := h.do(http.MethodGet, "/api/nope", nil)
	wantError(t, resp, body, http.StatusNotFound, "not_found")

	for _, tc := range []struct{ method, path, allow string }{
		{http.MethodGet, "/api/reviews", "POST"},
		{http.MethodDelete, "/api/reviews/" + id, "GET, HEAD"},
		{http.MethodPost, "/api/reviews/" + id + "/punchlist.csv", "GET, HEAD"},
		{http.MethodGet, decisionPath(id, "moved:PED-01"), "PUT"},
	} {
		resp, body := h.do(tc.method, tc.path, nil)
		wantError(t, resp, body, http.StatusMethodNotAllowed, "method_not_allowed")
		if got := resp.Header.Get("Allow"); got != tc.allow {
			t.Errorf("%s %s Allow = %q, want %q", tc.method, tc.path, got, tc.allow)
		}
	}
}

func TestSecurityHeaders(t *testing.T) {
	h := startHarness(t, harnessConfig{bin: comparetest.Use(t, comparetest.OK), static: staticFixture(t)})
	id := h.createDemo()
	for _, path := range []string{"/api/reviews/" + id, "/r/" + id, "/healthz", "/api/nope"} {
		resp, _ := h.do(http.MethodGet, path, nil)
		if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("%s X-Content-Type-Options = %q", path, got)
		}
		if got := resp.Header.Get("Referrer-Policy"); got != "no-referrer" {
			t.Errorf("%s Referrer-Policy = %q", path, got)
		}
		wantCache := "no-store"
		if strings.HasPrefix(path, "/r/") {
			wantCache = "no-cache"
		}
		if got := resp.Header.Get("Cache-Control"); got != wantCache {
			t.Errorf("%s Cache-Control = %q, want %q", path, got, wantCache)
		}
	}
}

func TestCrossOriginWritesAreRejected(t *testing.T) {
	h := newHarness(t, comparetest.OK)
	resp, body := h.do(http.MethodPost, "/api/reviews/demo", nil, "Sec-Fetch-Site", "cross-site")
	wantError(t, resp, body, http.StatusForbidden, "cross_origin")
	resp, body = h.do(http.MethodPost, "/api/reviews/demo", nil, "Origin", "https://attacker.example")
	wantError(t, resp, body, http.StatusForbidden, "cross_origin")

	id := h.created(h.do(http.MethodPost, "/api/reviews/demo", nil, "Sec-Fetch-Site", "same-origin"))
	resp, body = h.do(http.MethodPut, decisionPath(id, "moved:PED-01"), `{"status":"accepted"}`, "Sec-Fetch-Site", "cross-site")
	wantError(t, resp, body, http.StatusForbidden, "cross_origin")
	// Reads stay open to any origin: they need the private id anyway.
	if resp, _ := h.do(http.MethodGet, "/api/reviews/"+id, nil, "Sec-Fetch-Site", "cross-site"); resp.StatusCode != http.StatusOK {
		t.Errorf("cross-site GET = %s", resp.Status)
	}
}
