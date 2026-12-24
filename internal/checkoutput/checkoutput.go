// Package checkoutput keeps the end of what a check printed and how long it
// took. Every place that runs checks uses it, so the same limits, cleaning and
// redaction apply to all of them.
package checkoutput

import (
	"strings"
	"time"
	"unicode/utf8"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/workflow"
)

// windowBytes is all that is held of a check's output while it runs. It is many
// times what is kept, so terminal codes in it seldom cost a line of text.
const windowBytes = 64 << 10

// maxSecretBytes is longer than any token Factory holds. It is dropped from the
// start of a window that has no line break, where a token may be half cut.
const maxSecretBytes = 8 << 10

// Recorder is the output of one check. It never holds more than windowBytes.
type Recorder struct {
	started time.Time
	window  []byte
	next    int
	dropped bool
}

// Start marks that the check begins now. A check that never started has no duration.
func (r *Recorder) Start() { r.started = time.Now() }

// Write keeps the last windowBytes of everything written. It never fails.
func (r *Recorder) Write(p []byte) (int, error) {
	written := len(p)
	if len(p) > windowBytes {
		p, r.dropped = p[len(p)-windowBytes:], true
	}
	if free := windowBytes - len(r.window); free > 0 {
		fill := min(free, len(p))
		r.window = append(r.window, p[:fill]...)
		p = p[fill:]
	}
	for len(p) > 0 {
		r.dropped = true
		copied := copy(r.window[r.next:], p)
		r.next = (r.next + copied) % windowBytes
		p = p[copied:]
	}
	return written, nil
}

// Record puts the end of the output and the duration on check, whose outcome
// must be set. redact hides secrets and runs before anything is cut to size, so
// a secret is hidden whole or not kept at all.
func (r *Recorder) Record(check *restjobs.VerificationCheck, redact func(string) string) {
	if !r.started.IsZero() {
		check.DurationMS = min(max(1, time.Since(r.started).Milliseconds()), restjobs.MaxVerificationDurationMS)
	}
	check.Output, check.OutputTruncated = Clean(r.text(), check.Outcome == restjobs.VerificationPassed, redact)
	if r.dropped && check.Output != "" {
		check.OutputTruncated = true
	}
}

// text is the window in the order it was written, from the first whole line
// when the start of the output is gone.
func (r *Recorder) text() string {
	text := string(r.window[r.next:]) + string(r.window[:r.next])
	if !r.dropped {
		return text
	}
	if line := strings.IndexAny(text, "\r\n"); line >= 0 {
		return text[line+1:]
	}
	return text[maxSecretBytes:]
}

// Clean makes a check's output plain text, hides secrets with redact, and then
// keeps its end within the limits. It reports whether it left anything out.
func Clean(text string, passed bool, redact func(string) string) (string, bool) {
	text = strings.ToValidUTF8(text, "")
	text = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text)
	text = workflow.TerminalSafeText(text)
	if redact != nil {
		text = redact(text)
	}
	text = strings.TrimLeft(strings.TrimRight(text, " \t\n"), "\n")
	maxBytes, maxLines := restjobs.MaxVerificationOutputBytes, restjobs.MaxVerificationOutputLines
	if passed {
		maxBytes, maxLines = restjobs.MaxPassedOutputBytes, restjobs.MaxPassedOutputLines
	}
	kept := lastLines(lastBytes(text, maxBytes), maxLines)
	return strings.TrimLeft(kept, "\n"), len(kept) < len(text)
}

// lastBytes keeps whole lines from the end of text. A last line that is itself
// too long loses its start.
func lastBytes(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	cut := len(text) - limit
	if line := strings.IndexByte(text[cut-1:], '\n'); line >= 0 {
		return text[cut+line:]
	}
	for !utf8.RuneStart(text[cut]) {
		cut++
	}
	return text[cut:]
}

func lastLines(text string, limit int) string {
	at := len(text)
	for range limit {
		at = strings.LastIndexByte(text[:at], '\n')
		if at < 0 {
			return text
		}
	}
	return text[at+1:]
}
