// Package compare runs floorproof-compare, the Rust comparator, as a bounded
// subprocess. The manifests go to it untouched as raw JSON on stdin; it owns
// manifest validation and the comparison rules.
//
// A comparison is bounded in four ways: at most MaxConcurrent run at once,
// each is killed when its timeout expires, stdout is capped at MaxOutput
// (the process is killed when it prints more), and only the head of stderr
// is kept, for the log.
package compare

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"time"
)

const (
	// MaxConcurrent is how many comparator processes may run at once.
	MaxConcurrent = 4
	// MaxOutput caps the comparator's stdout, in bytes.
	MaxOutput = 32 << 20
	// maxStderr is how much of the comparator's stderr is kept for the log.
	maxStderr = 4 << 10
	// waitDelay bounds how long a run waits for the comparator's pipes to
	// close after the process has been killed.
	waitDelay = 2 * time.Second
)

var (
	// ErrTimeout means the comparison outlived its timeout and was killed.
	ErrTimeout = errors.New("comparison timed out")
	// ErrBusy means no comparison slot freed up within the queue timeout.
	ErrBusy = errors.New("too many comparisons in progress")

	errOutputLimit = fmt.Errorf("comparator output exceeds the %d MiB limit", MaxOutput>>20)
)

// ValidationError is the comparator rejecting its input (exit status 2):
// malformed JSON, an invalid manifest, a duplicate fixture id, mismatched
// coordinate frames or an oversized payload.
type ValidationError struct {
	Code    string // invalid_json, invalid_manifest, duplicate_id, frame_mismatch or too_large
	Message string // names the manifest and the offending id or field
}

func (e *ValidationError) Error() string { return e.Code + ": " + e.Message }

// Config configures a Runner.
type Config struct {
	// Bin is the comparator executable.
	Bin string
	// Timeout is how long one comparison may run before it is killed.
	Timeout time.Duration
	// QueueTimeout is how long to wait for a free slot; 0 means Timeout.
	QueueTimeout time.Duration
	// Logger receives the comparator's stderr and failures; nil discards.
	Logger *slog.Logger
}

// Runner runs comparisons. It is safe for concurrent use.
type Runner struct {
	cfg   Config
	log   *slog.Logger
	slots chan struct{} // a buffered semaphore of MaxConcurrent slots
}

// New returns a Runner for cfg.
func New(cfg Config) *Runner {
	if cfg.QueueTimeout <= 0 {
		cfg.QueueTimeout = cfg.Timeout
	}
	log := cfg.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Runner{cfg: cfg, log: log, slots: make(chan struct{}, MaxConcurrent)}
}

// Compare runs the comparator on a planned and an observed manifest, each a
// raw JSON object, and returns the comparator's report: its stdout, a JSON
// object with "ok": true.
//
// The error is a *ValidationError when the comparator rejected the input,
// ErrTimeout or ErrBusy when a bound was hit, ctx's error when ctx ended
// first, and any other error when the comparator could not be run or
// misbehaved.
func (r *Runner) Compare(ctx context.Context, planned, observed json.RawMessage) ([]byte, error) {
	if err := r.acquire(ctx); err != nil {
		return nil, err
	}
	defer func() { <-r.slots }()

	start := time.Now()
	report, err := r.run(ctx, envelope(planned, observed))
	elapsed := time.Since(start).Round(time.Millisecond)
	var invalid *ValidationError
	switch {
	case err == nil:
		r.log.Debug("comparison finished", "duration", elapsed, "report_bytes", len(report))
	case errors.As(err, &invalid):
		r.log.Info("comparator rejected the manifests", "code", invalid.Code, "duration", elapsed)
	case errors.Is(err, context.Canceled):
		r.log.Info("comparison canceled", "duration", elapsed)
	default:
		r.log.Error("comparison failed", "err", err, "duration", elapsed)
	}
	return report, err
}

// acquire takes a comparison slot, waiting at most the queue timeout.
func (r *Runner) acquire(ctx context.Context) error {
	timer := time.NewTimer(r.cfg.QueueTimeout)
	defer timer.Stop()
	select {
	case r.slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return ErrBusy
	}
}

// run executes the comparator once with input on stdin.
func (r *Runner) run(ctx context.Context, input []byte) ([]byte, error) {
	// Two ways to stop the process early, told apart afterwards through
	// context.Cause: the timeout, and a flood of output.
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	ctx, stop := context.WithTimeoutCause(ctx, r.cfg.Timeout, ErrTimeout)
	defer stop()

	stdout := &cappedBuffer{limit: MaxOutput, onOverflow: func() { cancel(errOutputLimit) }}
	stderr := &cappedBuffer{limit: maxStderr}
	cmd := exec.CommandContext(ctx, r.cfg.Bin)
	cmd.Stdin = bytes.NewReader(input)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.WaitDelay = waitDelay
	runErr := cmd.Run()

	if len(stderr.Bytes()) > 0 {
		r.log.Warn("comparator stderr", "stderr", string(stderr.Bytes()), "truncated", stderr.overflowed)
	}
	if stdout.overflowed {
		return nil, errOutputLimit
	}
	if runErr == nil {
		return checkReport(stdout.Bytes())
	}
	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) && exitErr.ExitCode() == 2 {
		if invalid := parseValidationError(stdout.Bytes()); invalid != nil {
			return nil, invalid
		}
	}
	// Checked after the exit status: a killed process does not exit with 2,
	// but on Windows it does exit with 1, which must not read as a crash.
	if cause := context.Cause(ctx); cause != nil {
		return nil, cause // ErrTimeout, or why the caller's context ended
	}
	return nil, fmt.Errorf("run %s: %w", r.cfg.Bin, runErr)
}

// envelope builds the comparator's stdin, {"planned":…,"observed":…},
// around the manifests' raw JSON without decoding or re-encoding it.
func envelope(planned, observed json.RawMessage) []byte {
	var b bytes.Buffer
	b.Grow(len(planned) + len(observed) + len(`{"planned":,"observed":}`))
	b.WriteString(`{"planned":`)
	b.Write(planned)
	b.WriteString(`,"observed":`)
	b.Write(observed)
	b.WriteByte('}')
	return b.Bytes()
}

// checkReport accepts the stdout of a successful run if it is a JSON object
// with "ok": true.
func checkReport(out []byte) ([]byte, error) {
	out = bytes.TrimSpace(out)
	var head struct {
		OK bool `json:"ok"`
	}
	if err := json.Unmarshal(out, &head); err != nil {
		return nil, fmt.Errorf("comparator printed an unreadable report: %w", err)
	}
	if !head.OK {
		return nil, errors.New(`comparator report does not say "ok": true`)
	}
	return out, nil
}

// parseValidationError reads the comparator's exit-2 output,
// {"ok": false, "error": {"code": …, "message": …}}. It returns nil when the
// output is not shaped like that.
func parseValidationError(out []byte) *ValidationError {
	var doc struct {
		Error *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(out, &doc) != nil || doc.Error == nil || doc.Error.Code == "" {
		return nil
	}
	msg := doc.Error.Message
	if msg == "" {
		msg = "the manifests could not be compared"
	}
	return &ValidationError{Code: doc.Error.Code, Message: msg}
}

// cappedBuffer keeps the first limit bytes written to it and discards the
// rest while still reporting success, so the child never blocks on a full
// pipe. onOverflow, if set, runs once, when the limit is first exceeded.
//
// It deliberately has no ReadFrom method: io.Copy would use it and bypass
// the limit.
type cappedBuffer struct {
	buf        bytes.Buffer
	limit      int
	overflowed bool
	onOverflow func()
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	room := c.limit - c.buf.Len()
	if len(p) <= room {
		return c.buf.Write(p)
	}
	c.buf.Write(p[:max(room, 0)])
	if !c.overflowed {
		c.overflowed = true
		if c.onOverflow != nil {
			c.onOverflow()
		}
	}
	return len(p), nil
}

// Bytes returns what was kept.
func (c *cappedBuffer) Bytes() []byte { return c.buf.Bytes() }
