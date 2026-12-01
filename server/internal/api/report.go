package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/Nicod3mo/Floorproof/server/internal/store"
)

// report is the part of a comparator report the service reads. The full
// report is stored and served verbatim.
type report struct {
	Findings []finding
}

// finding is one discrepancy in a report.
type finding struct {
	ID            string   `json:"id"` // "<kind>:<fixture_id>"
	Kind          string   `json:"kind"`
	FixtureID     string   `json:"fixture_id"`
	Type          string   `json:"type"`
	Planned       *placed  `json:"planned"`  // nil for added fixtures
	Observed      *placed  `json:"observed"` // nil for missing fixtures
	DisplacementM *float64 `json:"displacement_m"`
}

// placed is a fixture as echoed in a finding; only its floor position matters
// here.
type placed struct {
	Position struct {
		X float64 `json:"x"`
		Z float64 `json:"z"`
	} `json:"position"`
}

// parseReport reads a comparator report and checks what the service relies
// on: "ok": true and findings with unique ids of a known kind.
func parseReport(raw []byte) (report, error) {
	var doc struct {
		OK       bool       `json:"ok"`
		Findings *[]finding `json:"findings"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return report{}, fmt.Errorf("parse report: %w", err)
	}
	if !doc.OK || doc.Findings == nil {
		return report{}, errors.New(`parse report: need "ok": true and a findings array`)
	}
	seen := make(map[string]bool, len(*doc.Findings))
	for _, f := range *doc.Findings {
		switch {
		case f.ID == "":
			return report{}, errors.New("parse report: a finding has no id")
		case seen[f.ID]:
			return report{}, fmt.Errorf("parse report: duplicate finding id %q", f.ID)
		case f.Kind != "missing" && f.Kind != "added" && f.Kind != "moved":
			return report{}, fmt.Errorf("parse report: finding %q has unknown kind %q", f.ID, f.Kind)
		}
		seen[f.ID] = true
	}
	return report{Findings: *doc.Findings}, nil
}

// has reports whether the report contains a finding with the given id.
func (rep report) has(findingID string) bool {
	for _, f := range rep.Findings {
		if f.ID == findingID {
			return true
		}
	}
	return false
}

// openCount counts the findings that are not accepted.
func (rep report) openCount(decisions map[string]store.Decision) int {
	n := 0
	for _, f := range rep.Findings {
		if decisions[f.ID].Status != store.StatusAccepted {
			n++
		}
	}
	return n
}

var punchListHeader = []string{
	"finding_id", "kind", "fixture_id", "type", "displacement_m",
	"planned_x", "planned_z", "observed_x", "observed_z", "status", "note",
}

// punchRow is one open finding in an exported punch list. Its numbers are
// formatted once, with three decimals, and travel as JSON number literals,
// so the CSV and JSON exports carry identical values. nil means "not
// applicable" (an empty CSV cell, a JSON null).
type punchRow struct {
	FindingID     string       `json:"finding_id"`
	Kind          string       `json:"kind"`
	FixtureID     string       `json:"fixture_id"`
	Type          string       `json:"type"`
	DisplacementM *json.Number `json:"displacement_m"`
	PlannedX      *json.Number `json:"planned_x"`
	PlannedZ      *json.Number `json:"planned_z"`
	ObservedX     *json.Number `json:"observed_x"`
	ObservedZ     *json.Number `json:"observed_z"`
	Status        string       `json:"status"`
	Note          string       `json:"note"`
}

// punchList returns the open findings, in report order.
func (rep report) punchList(decisions map[string]store.Decision) []punchRow {
	rows := make([]punchRow, 0, len(rep.Findings))
	for _, f := range rep.Findings {
		d := decisions[f.ID]
		if d.Status == store.StatusAccepted {
			continue
		}
		row := punchRow{
			FindingID: f.ID,
			Kind:      f.Kind,
			FixtureID: f.FixtureID,
			Type:      f.Type,
			Status:    store.StatusOpen,
			Note:      d.Note, // a finding reopened with a note keeps it
		}
		if f.DisplacementM != nil {
			row.DisplacementM = decimal(*f.DisplacementM)
		}
		if f.Planned != nil {
			row.PlannedX, row.PlannedZ = decimal(f.Planned.Position.X), decimal(f.Planned.Position.Z)
		}
		if f.Observed != nil {
			row.ObservedX, row.ObservedZ = decimal(f.Observed.Position.X), decimal(f.Observed.Position.Z)
		}
		rows = append(rows, row)
	}
	return rows
}

// decimal formats v with three decimals as a JSON number literal.
func decimal(v float64) *json.Number {
	s := strconv.FormatFloat(v, 'f', 3, 64)
	if s == "-0.000" {
		s = "0.000"
	}
	n := json.Number(s)
	return &n
}

// csvRecord renders the row as CSV cells, in punchListHeader order.
func (r punchRow) csvRecord() []string {
	num := func(n *json.Number) string {
		if n == nil {
			return ""
		}
		return n.String()
	}
	return []string{
		csvText(r.FindingID), csvText(r.Kind), csvText(r.FixtureID), csvText(r.Type),
		num(r.DisplacementM), num(r.PlannedX), num(r.PlannedZ), num(r.ObservedX), num(r.ObservedZ),
		csvText(r.Status), csvText(r.Note),
	}
}

// csvText defuses spreadsheet formula injection: a text cell that starts
// with = + - @ (or a tab or carriage return) gets a leading apostrophe, so
// spreadsheet apps show it as text instead of evaluating it. Numeric cells
// come from csvRecord's own formatting and are left alone, which keeps
// negative coordinates numeric.
func csvText(s string) string {
	if s != "" && strings.IndexByte("=+-@\t\r", s[0]) >= 0 {
		return "'" + s
	}
	return s
}
