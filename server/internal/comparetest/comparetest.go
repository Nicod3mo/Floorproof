// Package comparetest lets tests drive the real comparator subprocess path
// without the Rust build: the test binary re-executes itself as a fake
// floorproof-compare.
//
// Call Main first thing in TestMain:
//
//	func TestMain(m *testing.M) {
//		comparetest.Main()
//		os.Exit(m.Run())
//	}
//
// Then, in a test, Use returns the executable to give the runner and makes
// every comparator process the test starts behave according to a Mode.
package comparetest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Mode selects how the fake comparator behaves.
type Mode string

const (
	// OK checks the stdin envelope and prints DemoReport (exit 0).
	OK Mode = "ok"
	// Echo prints a report with no findings that carries the exact stdin
	// bytes under "input" (exit 0).
	Echo Mode = "echo"
	// Invalid prints a duplicate_id validation error (exit 2).
	Invalid Mode = "invalid"
	// Slow sleeps far longer than any test timeout.
	Slow Mode = "slow"
	// Crash writes a long panic message to stderr and exits 1.
	Crash Mode = "crash"
	// Garbage prints something that is not JSON (exit 0).
	Garbage Mode = "garbage"
	// BadError exits 2 without the JSON error on stdout.
	BadError Mode = "bad-error"
	// Flood prints more than the 32 MiB output cap.
	Flood Mode = "flood"
	// Gate records that it started, waits until a gate file exists, then
	// acts like OK. See UseGate.
	Gate Mode = "gate"
)

const (
	modeEnv    = "FLOORPROOF_FAKE_COMPARE"
	gateEnv    = "FLOORPROOF_FAKE_COMPARE_GATE"
	startedEnv = "FLOORPROOF_FAKE_COMPARE_STARTED"
)

// What Invalid mode reports.
const (
	InvalidCode    = "duplicate_id"
	InvalidMessage = `observed manifest: fixture id "PED-01" appears more than once`
)

// CrashMarker is the first line Crash mode writes to stderr.
const CrashMarker = "fake comparator crashed"

// DemoReport is the report the real comparator produces for the bundled demo
// manifests (server/demo): RACK-02 missing, TABLE-02 added and PED-01 moved
// 1.20 m. OK mode prints it.
const DemoReport = `{
  "ok": true,
  "frame": "floorproof-demo-boutique",
  "threshold_m": 0.25,
  "counts": {"planned": 14, "observed": 14, "missing": 1, "added": 1, "moved": 1, "unchanged": 12},
  "findings": [
    {
      "id": "missing:RACK-02", "kind": "missing", "fixture_id": "RACK-02", "type": "rack",
      "planned": {"id": "RACK-02", "type": "rack", "dimensions": {"width": 1.5, "depth": 0.55, "height": 1.6},
                  "position": {"x": 2.4, "y": 0, "z": 4.8}, "color": "#9aa5b1"},
      "observed": null, "displacement_m": null, "dx_m": null, "dz_m": null
    },
    {
      "id": "added:TABLE-02", "kind": "added", "fixture_id": "TABLE-02", "type": "table",
      "planned": null,
      "observed": {"id": "TABLE-02", "type": "table", "dimensions": {"width": 1.2, "depth": 0.8, "height": 0.76},
                   "position": {"x": 8.6, "y": 0, "z": 4.4}, "color": "#d4a373"},
      "displacement_m": null, "dx_m": null, "dz_m": null
    },
    {
      "id": "moved:PED-01", "kind": "moved", "fixture_id": "PED-01", "type": "pedestal",
      "planned": {"id": "PED-01", "type": "pedestal", "dimensions": {"width": 0.8, "depth": 0.8, "height": 0.9},
                  "position": {"x": 6.4, "y": 0, "z": 5.4}, "color": "#e63946"},
      "observed": {"id": "PED-01", "type": "pedestal", "dimensions": {"width": 0.8, "depth": 0.8, "height": 0.9},
                   "position": {"x": 7.12, "y": 0, "z": 6.36}, "color": "#e63946"},
      "displacement_m": 1.2, "dx_m": 0.72, "dz_m": 0.96
    }
  ]
}
`

// Main makes the process act as the fake comparator, then exit, when a test
// that called Use started it. Otherwise it returns at once.
func Main() {
	mode := Mode(os.Getenv(modeEnv))
	if mode == "" {
		return
	}
	os.Exit(fake(mode, os.Stdin, os.Stdout, os.Stderr))
}

// Use makes comparator processes started during t behave per mode and
// returns the executable to run them from: the test binary itself.
// Like t.Setenv, it cannot be used in parallel tests.
func Use(t testing.TB, mode Mode) string {
	t.Helper()
	t.Setenv(modeEnv, string(mode))
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("locate the test binary: %v", err)
	}
	return exe
}

// UseGate is Use with Gate mode: each fake process creates a file in
// startedDir as soon as it runs, then waits until gateFile exists before
// printing DemoReport.
func UseGate(t testing.TB, gateFile, startedDir string) string {
	t.Helper()
	t.Setenv(gateEnv, gateFile)
	t.Setenv(startedEnv, startedDir)
	return Use(t, Gate)
}

func fake(mode Mode, stdin io.Reader, stdout, stderr io.Writer) int {
	switch mode {
	case OK, Echo, Gate:
		input, err := io.ReadAll(io.LimitReader(stdin, 16<<20))
		if err != nil {
			fmt.Fprintln(stderr, "fake comparator: read stdin:", err)
			return 1
		}
		if err := checkEnvelope(input); err != nil {
			printError(stdout, "invalid_json", "fake comparator: "+err.Error())
			return 2
		}
		switch mode {
		case Echo:
			fmt.Fprintf(stdout, `{"ok":true,"findings":[],"input":%s}`, input)
			return 0
		case Gate:
			if err := waitAtGate(); err != nil {
				fmt.Fprintln(stderr, "fake comparator:", err)
				return 1
			}
		}
		io.WriteString(stdout, DemoReport)
		return 0
	case Invalid:
		printError(stdout, InvalidCode, InvalidMessage)
		return 2
	case Slow:
		time.Sleep(2 * time.Minute)
		io.WriteString(stdout, DemoReport)
		return 0
	case Crash:
		fmt.Fprintln(stderr, CrashMarker)
		fmt.Fprintln(stderr, strings.Repeat("stack frame\n", 1000))
		return 1
	case Garbage:
		io.WriteString(stdout, "this is not json\n")
		return 0
	case BadError:
		io.WriteString(stdout, "error: the manifests are wrong\n")
		return 2
	case Flood:
		chunk := bytes.Repeat([]byte("x"), 1<<20)
		for range 64 {
			if _, err := stdout.Write(chunk); err != nil {
				return 1 // the reader went away, as it should
			}
		}
		return 0
	}
	fmt.Fprintf(stderr, "fake comparator: unknown mode %q\n", mode)
	return 1
}

// checkEnvelope verifies that input is exactly what the real comparator
// accepts at the top level: {"planned": {...}, "observed": {...}}.
func checkEnvelope(input []byte) error {
	var env struct {
		Planned  json.RawMessage `json:"planned"`
		Observed json.RawMessage `json:"observed"`
	}
	dec := json.NewDecoder(bytes.NewReader(input))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&env); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("trailing data after the envelope")
	}
	if len(env.Planned) == 0 || env.Planned[0] != '{' {
		return errors.New("planned is not a JSON object")
	}
	if len(env.Observed) == 0 || env.Observed[0] != '{' {
		return errors.New("observed is not a JSON object")
	}
	return nil
}

func printError(w io.Writer, code, message string) {
	out, _ := json.Marshal(map[string]any{
		"ok":    false,
		"error": map[string]string{"code": code, "message": message},
	})
	w.Write(append(out, '\n'))
}

// waitAtGate announces this process in the started directory, then waits
// for the gate file.
func waitAtGate() error {
	marker := filepath.Join(os.Getenv(startedEnv), strconv.Itoa(os.Getpid()))
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		return err
	}
	gate := os.Getenv(gateEnv)
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); {
		if _, err := os.Stat(gate); err == nil {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	return errors.New("gate never opened")
}
