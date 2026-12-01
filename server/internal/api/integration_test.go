package api_test

// The tests in this file run the real Rust comparator. CI builds it and
// points FLOORPROOF_COMPARE_BIN at it; without that variable they skip.

import (
	"encoding/json"
	"math"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Nicod3mo/Floorproof/server/demo"
)

func realHarness(t *testing.T) *harness {
	t.Helper()
	bin := os.Getenv("FLOORPROOF_COMPARE_BIN")
	if bin == "" {
		t.Skip("FLOORPROOF_COMPARE_BIN is not set; build compare/ and point it at floorproof-compare to run these")
	}
	return startHarness(t, harnessConfig{bin: bin})
}

// manifestMap decodes a manifest so a test can alter it.
func manifestMap(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestRealDemoHasExactlyThreeFindings(t *testing.T) {
	h := realHarness(t)
	doc := h.review(h.createDemo())
	rep := parseReport(t, doc.Report)

	if want := []string{"missing:RACK-02", "added:TABLE-02", "moved:PED-01"}; !slices.Equal(rep.ids(), want) {
		t.Fatalf("findings = %v, want exactly %v", rep.ids(), want)
	}
	moved := rep.Findings[2]
	if moved.DisplacementM == nil || *moved.DisplacementM != 1.2 ||
		moved.DxM == nil || *moved.DxM != 0.72 || moved.DzM == nil || *moved.DzM != 0.96 {
		t.Errorf("PED-01 displacement %v dx %v dz %v, want 1.2 0.72 0.96",
			deref(moved.DisplacementM), deref(moved.DxM), deref(moved.DzM))
	}
	wantCounts := map[string]int{"planned": 14, "observed": 14, "missing": 1, "added": 1, "moved": 1, "unchanged": 12}
	if !reflect.DeepEqual(rep.Counts, wantCounts) {
		t.Errorf("counts = %v, want %v", rep.Counts, wantCounts)
	}
	if !rep.OK || rep.Frame != "floorproof-demo-boutique" || rep.ThresholdM != 0.25 {
		t.Errorf("ok %v frame %q threshold %v", rep.OK, rep.Frame, rep.ThresholdM)
	}
	if doc.OpenCount != 3 {
		t.Errorf("open_count = %d, want 3", doc.OpenCount)
	}
}

func deref(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}

func TestRealDuplicateIDs(t *testing.T) {
	h := realHarness(t)
	for _, side := range []string{"planned", "observed"} {
		t.Run(side, func(t *testing.T) {
			planned, observed := manifestMap(t, demo.Planned()), manifestMap(t, demo.Observed())
			m := map[string]map[string]any{"planned": planned, "observed": observed}[side]
			items := m["items"].([]any)
			m["items"] = append(items, items[0]) // SHELF-01 twice

			resp, body := h.do(http.MethodPost, "/api/reviews", map[string]any{"planned": planned, "observed": observed})
			wantError(t, resp, body, http.StatusUnprocessableEntity, "duplicate_id")
			if msg := string(body); !strings.Contains(msg, side) || !strings.Contains(msg, "SHELF-01") {
				t.Errorf("message should name the %s manifest and SHELF-01: %s", side, body)
			}
		})
	}
}

func TestRealFrameMismatch(t *testing.T) {
	h := realHarness(t)
	observed := manifestMap(t, demo.Observed())
	observed["frame"] = "some-other-store"
	resp, body := h.do(http.MethodPost, "/api/reviews", map[string]any{
		"planned": json.RawMessage(demo.Planned()), "observed": observed,
	})
	wantError(t, resp, body, http.StatusUnprocessableEntity, "frame_mismatch")
}

func TestRealInvalidManifest(t *testing.T) {
	h := realHarness(t)
	observed := manifestMap(t, demo.Observed())
	observed["items"].([]any)[0].(map[string]any)["colour"] = "#ffffff" // a typo the schema rejects
	resp, body := h.do(http.MethodPost, "/api/reviews", map[string]any{
		"planned": json.RawMessage(demo.Planned()), "observed": observed,
	})
	wantError(t, resp, body, http.StatusUnprocessableEntity, "invalid_manifest")
}

func TestRealAcceptPedestalSurvivesReload(t *testing.T) {
	h := realHarness(t)
	id := h.createDemo()
	h.decide(id, "moved:PED-01", "accepted", "")

	h.restart()

	if doc := h.review(id); doc.OpenCount != 2 || doc.Decisions["moved:PED-01"].Status != "accepted" {
		t.Errorf("after reload: open_count %d, decisions %+v", doc.OpenCount, doc.Decisions)
	}
	_, records := h.punchListCSV(id)
	if want := [][]string{csvHeader, rackRow, tableRow}; !reflect.DeepEqual(records, want) {
		t.Errorf("punch list:\n got %q\nwant %q", records, want)
	}
	assertPunchListsAgree(t, records, h.punchListJSON(id))
}

func TestRealDecisionOnAwkwardFixtureID(t *testing.T) {
	// Fixture ids may hold "/", "?", "#", "%" and spaces; clients
	// percent-encode the finding id into one path segment.
	h := realHarness(t)
	const fixtureID = "AISLE 3/BAY #2?50%"
	planned := manifestMap(t, demo.Planned())
	observed := manifestMap(t, demo.Observed())
	for _, m := range []map[string]any{planned, observed} {
		for _, it := range m["items"].([]any) {
			if item := it.(map[string]any); item["id"] == "PED-01" {
				item["id"] = fixtureID
			}
		}
	}
	id := h.created(h.do(http.MethodPost, "/api/reviews", map[string]any{"planned": planned, "observed": observed}))
	findingID := "moved:" + fixtureID
	if ids := parseReport(t, h.review(id).Report).ids(); !slices.Contains(ids, findingID) {
		t.Fatalf("findings = %v, want %q among them", ids, findingID)
	}
	h.decide(id, findingID, "accepted", "")
	if doc := h.review(id); doc.OpenCount != 2 || doc.Decisions[findingID].Status != "accepted" {
		t.Errorf("open_count %d, decisions %+v", doc.OpenCount, doc.Decisions)
	}
}

func TestRealMovementBoundary(t *testing.T) {
	h := realHarness(t)
	item := func(id string, x, y, z float64) map[string]any {
		return map[string]any{
			"id": id, "type": "pedestal", "color": "#e63946",
			"dimensions": map[string]float64{"width": 0.5, "depth": 0.5, "height": 1},
			"position":   map[string]float64{"x": x, "y": y, "z": z},
		}
	}
	manifest := func(items ...map[string]any) map[string]any {
		return map[string]any{"schema": "floorproof.manifest.v1", "frame": "boundary-test", "items": items}
	}
	planned := manifest(
		item("AT-LIMIT-X", 2, 0, 2),
		item("AT-LIMIT-XZ", 4, 0, 4),
		item("JUST-OVER", 6, 0, 6),
		item("LIFTED", 8, 0, 8),
	)
	observed := manifest(
		item("AT-LIMIT-X", 2.25, 0, 2),    // exactly 0.25 m: not moved
		item("AT-LIMIT-XZ", 4.15, 0, 4.2), // 0.15/0.20 triangle, 0.25 m give or take float noise: not moved
		item("JUST-OVER", 6.250001, 0, 6), // one micrometre over: moved
		item("LIFTED", 8, 1.5, 8),         // vertical only: not moved
	)
	id := h.created(h.do(http.MethodPost, "/api/reviews", map[string]any{"planned": planned, "observed": observed}))
	rep := parseReport(t, h.review(id).Report)
	if !slices.Equal(rep.ids(), []string{"moved:JUST-OVER"}) {
		t.Fatalf("findings = %v, want only moved:JUST-OVER", rep.ids())
	}
	if d := rep.Findings[0].DisplacementM; d == nil || math.Abs(*d-0.250001) > 1e-12 {
		t.Errorf("displacement = %v, want 0.250001", deref(d))
	}
	if rep.Counts["unchanged"] != 3 {
		t.Errorf("unchanged = %d, want 3", rep.Counts["unchanged"])
	}
}
