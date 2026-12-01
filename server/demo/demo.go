// Package demo embeds the demo boutique that cmd/gendemo writes: the planned
// reset and a synthetic survey of the store after the reset (generated data,
// not a real scan).
package demo

import _ "embed"

//go:embed planned.json
var planned string

//go:embed observed.json
var observed string

// Planned returns the planned reset manifest.
func Planned() []byte { return []byte(planned) }

// Observed returns the synthetic survey manifest.
func Observed() []byte { return []byte(observed) }
