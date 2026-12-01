package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/Nicod3mo/Floorproof/server/internal/compare"
	"github.com/Nicod3mo/Floorproof/server/internal/store"
)

func TestParseReportRejectsUnusableReports(t *testing.T) {
	for name, raw := range map[string]string{
		"not JSON":           `nope`,
		"not ok":             `{"ok":false,"findings":[]}`,
		"no findings":        `{"ok":true}`,
		"null findings":      `{"ok":true,"findings":null}`,
		"finding without id": `{"ok":true,"findings":[{"kind":"added"}]}`,
		"duplicate ids":      `{"ok":true,"findings":[{"id":"added:A","kind":"added"},{"id":"added:A","kind":"added"}]}`,
		"unknown kind":       `{"ok":true,"findings":[{"id":"rotated:A","kind":"rotated"}]}`,
	} {
		if _, err := parseReport([]byte(raw)); err == nil {
			t.Errorf("%s: parseReport accepted %s", name, raw)
		}
	}
	rep, err := parseReport([]byte(`{"ok":true,"findings":[]}`))
	if err != nil || len(rep.Findings) != 0 {
		t.Errorf("empty report: %+v, %v", rep, err)
	}
}

func TestPunchListRows(t *testing.T) {
	rep, err := parseReport([]byte(`{"ok": true, "findings": [
		{"id": "missing:=CMD", "kind": "missing", "fixture_id": "=CMD", "type": "-rack",
		 "planned": {"position": {"x": -1.5, "y": 0, "z": -0.0001}}, "observed": null, "displacement_m": null},
		{"id": "added:T", "kind": "added", "fixture_id": "T", "type": "table",
		 "planned": null, "observed": {"position": {"x": 12.3456, "y": 0, "z": 0.0005}}, "displacement_m": null},
		{"id": "moved:P", "kind": "moved", "fixture_id": "P", "type": "pedestal",
		 "planned": {"position": {"x": 6.4, "y": 0, "z": 5.4}}, "observed": {"position": {"x": 7.12, "y": 0, "z": 6.36}},
		 "displacement_m": 1.2}
	]}`))
	if err != nil {
		t.Fatal(err)
	}
	decisions := map[string]store.Decision{
		"moved:P": {FindingID: "moved:P", Status: store.StatusAccepted},
		"added:T": {FindingID: "added:T", Status: store.StatusOpen, Note: "@ask the vendor"},
	}
	if got := rep.openCount(decisions); got != 2 {
		t.Errorf("openCount = %d, want 2", got)
	}

	var records [][]string
	for _, row := range rep.punchList(decisions) {
		records = append(records, row.csvRecord())
	}
	want := [][]string{
		// Text cells that could start a formula get an apostrophe; negative
		// numbers stay numbers and negative zero prints as 0.000.
		{"missing:=CMD", "missing", "'=CMD", "'-rack", "", "-1.500", "0.000", "", "", "open", ""},
		{"added:T", "added", "T", "table", "", "", "", "12.346", "0.001", "open", "'@ask the vendor"},
	}
	if !slices.EqualFunc(records, want, slices.Equal) {
		t.Errorf("punch list:\n got %q\nwant %q", records, want)
	}
}

func TestCSVText(t *testing.T) {
	for in, want := range map[string]string{
		"":                "",
		"RACK-02":         "RACK-02",
		"=1+1":            "'=1+1",
		"+44 20":          "'+44 20",
		"-2":              "'-2",
		"@SUM(A1)":        "'@SUM(A1)",
		"\tindent":        "'\tindent",
		"\rreturn":        "'\rreturn",
		"a=b":             "a=b",
		"écran":           "écran",
		"'already quoted": "'already quoted",
	} {
		if got := csvText(in); got != want {
			t.Errorf("csvText(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWriteCompareError(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{&compare.ValidationError{Code: "frame_mismatch", Message: "observed frame differs"}, http.StatusUnprocessableEntity, "frame_mismatch"},
		{compare.ErrTimeout, http.StatusGatewayTimeout, "compare_timeout"},
		{compare.ErrBusy, http.StatusServiceUnavailable, "compare_busy"},
		{fmt.Errorf("wrapped: %w", context.Canceled), http.StatusServiceUnavailable, "canceled"},
		{errors.New("exit status 101"), http.StatusInternalServerError, "compare_failed"},
	} {
		rec := httptest.NewRecorder()
		writeCompareError(rec, tc.err)
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), `"code":"`+tc.code+`"`) {
			t.Errorf("%v: %d %s, want %d %s", tc.err, rec.Code, rec.Body, tc.status, tc.code)
		}
		if tc.err == compare.ErrBusy && rec.Header().Get("Retry-After") == "" {
			t.Error("busy answer lacks Retry-After")
		}
	}
}

func TestNewReviewID(t *testing.T) {
	seen := make(map[string]bool)
	for range 1000 {
		id := newReviewID()
		if !reviewIDPattern.MatchString(id) || seen[id] {
			t.Fatalf("bad or repeated id %q", id)
		}
		seen[id] = true
	}
}
