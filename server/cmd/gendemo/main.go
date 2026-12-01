// Command gendemo writes the demo boutique that Floorproof bundles: the
// planned reset and a synthetic survey of the store after the reset. The
// output is deterministic, so CI can regenerate it and diff:
//
//	go run ./cmd/gendemo -out demo && git diff --exit-code demo
//
// The survey differs from the plan in exactly three ways: rack RACK-02 is
// missing, table TABLE-02 was added, and promo pedestal PED-01 moved
// 0.72 m along x and 0.96 m along z, i.e. 1.20 m horizontally. Every other
// fixture carries survey noise below the 0.25 m movement threshold,
// including SHELF-04, which sits 0.24 m off its planned spot.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"log"
	"os"
	"path/filepath"
)

// Schema identifies the manifest format.
const Schema = "floorproof.manifest.v1"

// Frame is the coordinate frame both demo manifests share.
const Frame = "floorproof-demo-boutique"

type Dimensions struct {
	Width  float64 `json:"width"`
	Depth  float64 `json:"depth"`
	Height float64 `json:"height"`
}

type Position struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	Z float64 `json:"z"`
}

type Item struct {
	ID         string     `json:"id"`
	Type       string     `json:"type"`
	Dimensions Dimensions `json:"dimensions"`
	Position   Position   `json:"position"`
	Color      string     `json:"color"`
}

type Room struct {
	Width  float64 `json:"width"`
	Depth  float64 `json:"depth"`
	Height float64 `json:"height"`
}

type Manifest struct {
	Schema string `json:"schema"`
	Frame  string `json:"frame"`
	Label  string `json:"label"`
	Source string `json:"source"`
	Room   Room   `json:"room"`
	Items  []Item `json:"items"`
}

// xz is a horizontal position; nil means the fixture is absent.
type xz *[2]float64

func at(x, z float64) xz { return &[2]float64{x, z} }

type fixture struct {
	id, kind string
	dims     Dimensions
	color    string
	plan     xz // position in the planned reset
	survey   xz // position in the synthetic survey
}

var (
	shelf     = Dimensions{1.8, 0.45, 2.1}
	sideShelf = Dimensions{0.45, 1.8, 2.1}
	rack      = Dimensions{1.5, 0.55, 1.6}
	mannequin = Dimensions{0.5, 0.5, 1.8}
)

// The demo boutique, 12 m wide (x) by 8 m deep (z). The back wall is z = 0
// and the entrance is in the front wall at z = 8. Positions are footprint
// centres on the floor, in metres.
var fixtures = []fixture{
	{"SHELF-01", "shelving", shelf, "#b08a5a", at(1.6, 0.35), at(1.62, 0.34)},
	{"SHELF-02", "shelving", shelf, "#b08a5a", at(3.6, 0.35), at(3.57, 0.37)},
	{"SHELF-03", "shelving", shelf, "#b08a5a", at(5.6, 0.35), at(5.61, 0.38)},
	{"SHELF-04", "shelving", shelf, "#b08a5a", at(7.6, 0.35), at(7.84, 0.35)}, // 0.24 m: below the threshold
	{"SHELF-05", "shelving", sideShelf, "#b08a5a", at(0.35, 3.0), at(0.37, 3.04)},
	{"RACK-01", "rack", rack, "#9aa5b1", at(2.4, 3.0), at(2.35, 3.06)},
	{"RACK-02", "rack", rack, "#9aa5b1", at(2.4, 4.8), nil}, // missing from the store
	{"RACK-03", "rack", rack, "#9aa5b1", at(4.4, 6.0), at(4.47, 5.96)},
	{"TABLE-01", "table", Dimensions{1.4, 0.8, 0.76}, "#d4a373", at(5.0, 3.4), at(4.94, 3.48)},
	{"TABLE-02", "table", Dimensions{1.2, 0.8, 0.76}, "#d4a373", nil, at(8.6, 4.4)},            // added, not in the plan
	{"PED-01", "pedestal", Dimensions{0.8, 0.8, 0.9}, "#e63946", at(6.4, 5.4), at(7.12, 6.36)}, // moved 1.20 m
	{"MANN-01", "mannequin", mannequin, "#e9e4dc", at(9.0, 2.6), at(9.09, 2.48)},
	{"MANN-02", "mannequin", mannequin, "#e9e4dc", at(10.0, 2.6), at(9.9, 2.65)},
	{"FIT-01", "fitting-room", Dimensions{1.4, 1.4, 2.3}, "#6d597a", at(11.1, 1.0), at(11.1, 1.03)},
	{"REG-01", "register", Dimensions{2.0, 0.7, 1.05}, "#2f3e46", at(10.2, 6.6), at(10.21, 6.6)},
}

func manifest(label, source string, pick func(fixture) xz) Manifest {
	m := Manifest{
		Schema: Schema,
		Frame:  Frame,
		Label:  label,
		Source: source,
		Room:   Room{Width: 12, Depth: 8, Height: 3.2},
		Items:  []Item{},
	}
	for _, f := range fixtures {
		p := pick(f)
		if p == nil {
			continue
		}
		m.Items = append(m.Items, Item{
			ID: f.id, Type: f.kind, Dimensions: f.dims,
			Position: Position{X: p[0], Y: 0, Z: p[1]},
			Color:    f.color,
		})
	}
	return m
}

func write(path string, m Manifest) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(m); err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		log.Fatal(err)
	}
	log.Printf("wrote %s (%d items)", path, len(m.Items))
}

func main() {
	log.SetFlags(0)
	log.SetPrefix("gendemo: ")
	out := flag.String("out", "demo", "directory to write planned.json and observed.json into")
	flag.Parse()
	if err := os.MkdirAll(*out, 0o755); err != nil {
		log.Fatal(err)
	}
	write(filepath.Join(*out, "planned.json"),
		manifest("Planned reset", "plan", func(f fixture) xz { return f.plan }))
	write(filepath.Join(*out, "observed.json"),
		manifest("Synthetic survey (generated demo data, not a real scan)", "synthetic-survey",
			func(f fixture) xz { return f.survey }))
}
