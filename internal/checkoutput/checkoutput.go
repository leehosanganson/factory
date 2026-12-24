// Package checkoutput keeps the end of what a check printed and how long it
// took. Every place that runs checks uses it, so the same limits, cleaning and
// redaction apply to all of them.
package checkoutput

import (
	"strings"
	"time"
	"unicode"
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
	text := string(r.window[r.next:]) + string(r.window[:r.next])
	if !r.dropped {
		check.Output, check.OutputTruncated = Clean(text, check.Outcome, redact)
		return
	}
	// The start of the output is gone, so the first whole line is the first to keep.
	if line := strings.IndexAny(text, "\r\n"); line >= 0 {
		check.Output, _ = Clean(text[line+1:], check.Outcome, redact)
	}
	if check.Output == "" {
		// There is no whole line with text, so the end of a cut one is kept.
		text = plain(text, redact)
		check.Output, _ = end(strings.ToValidUTF8(text[min(len(text), maxSecretBytes):], ""), check.Outcome)
	}
	check.OutputTruncated = true
}

// Clean makes a check's output plain text, hides secrets with redact, and only
// then keeps its end within the limits. It reports whether it left anything out.
func Clean(text, outcome string, redact func(string) string) (string, bool) {
	return end(plain(text, redact), outcome)
}

func plain(text string, redact func(string) string) string {
	text = strings.ToValidUTF8(text, "")
	text = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text)
	text = withoutHidden(workflow.TerminalSafeText(text))
	if redact != nil {
		text = redact(text)
	}
	return text
}

// end keeps the last whole lines within the limits, and reports whether it left anything out.
func end(text, outcome string) (string, bool) {
	text = strings.TrimLeft(strings.TrimRight(text, " \t\n"), "\n")
	maxBytes, maxLines := restjobs.CheckOutputLimits(outcome)
	kept := lastLines(lastBytes(text, maxBytes), maxLines)
	return strings.TrimLeft(kept, "\n"), len(kept) < len(text)
}

// withoutHidden removes characters that reorder the text around them or take no
// space, which could make output read as something else or split a secret so
// that it is not found. Some of them build up letters and emoji. Those stay
// between characters outside ASCII, where they cannot split a token.
func withoutHidden(text string) string {
	runes := []rune(text)
	kept := runes[:0]
	for i, r := range runes {
		switch {
		case !hidden(r) && !joins(r):
		case joins(r) && len(kept) > 0 && kept[len(kept)-1] > unicode.MaxASCII && (unicode.Is(unicode.Variation_Selector, r) || i+1 < len(runes) && runes[i+1] > unicode.MaxASCII):
		default:
			continue
		}
		kept = append(kept, r)
	}
	return string(kept)
}

// joins reports a zero-width joiner or non-joiner, or a variation selector.
func joins(r rune) bool {
	return r == 0x200c || r == 0x200d || unicode.Is(unicode.Variation_Selector, r)
}

func hidden(r rune) bool {
	return restjobs.IsBidiFormattingControl(r) || r == 0x00ad || r == 0x034f || r == 0x180e || r == 0x200b || r == 0xfeff ||
		r >= 0x2028 && r <= 0x2029 || r >= 0x2060 && r <= 0x2064 || r >= 0xfff9 && r <= 0xfffb || r >= 0xe0000 && r <= 0xe007f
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
