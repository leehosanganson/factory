package checkoutput

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

const madeUpSecret = "made-up-secret-0123456789"

func hideSecret(text string) string { return strings.ReplaceAll(text, madeUpSecret, "[redacted]") }

// record writes text in small pieces, as a program does, and returns the check.
func record(t *testing.T, outcome, text string) restjobs.VerificationCheck {
	t.Helper()
	var recorder Recorder
	recorder.Start()
	for rest := text; rest != ""; {
		size := min(len(rest), 1000)
		if n, err := recorder.Write([]byte(rest[:size])); n != size || err != nil {
			t.Fatalf("Write = %d, %v; want %d", n, err, size)
		}
		rest = rest[size:]
	}
	check := restjobs.VerificationCheck{Name: "tests", Outcome: outcome}
	recorder.Record(&check, hideSecret)
	if !restjobs.ValidVerificationChecks([]restjobs.VerificationCheck{check}) {
		t.Fatalf("recorded check is not valid evidence: %q", check.Output)
	}
	return check
}

func numbered(count int, line string) string {
	var text strings.Builder
	for i := 1; i <= count; i++ {
		fmt.Fprintf(&text, "%d %s\n", i, line)
	}
	return text.String()
}

func TestRecordKeepsTheEndOfLongOutput(t *testing.T) {
	for _, tc := range []struct {
		name, outcome, text string
		first, last         string
		bytes, lines        int
	}{
		{"many short lines of a failure", restjobs.VerificationFailed, numbered(500, "x"), "441 x", "500 x", 4 << 10, 60},
		{"many short lines of a pass", restjobs.VerificationPassed, numbered(500, "x"), "486 x", "500 x", 1 << 10, 15},
		{"a check that did not finish", restjobs.VerificationNotCompleted, numbered(500, "x"), "441 x", "500 x", 4 << 10, 60},
		{"long lines of a failure", restjobs.VerificationFailed, numbered(300, strings.Repeat("y", 400)), "", "300 " + strings.Repeat("y", 400), 4 << 10, 60},
		{"long lines of a pass", restjobs.VerificationPassed, numbered(300, strings.Repeat("y", 400)), "", "300 " + strings.Repeat("y", 400), 1 << 10, 15},
		{"more than is held while it runs", restjobs.VerificationFailed, numbered(200000, "x"), "199941 x", "200000 x", 4 << 10, 60},
	} {
		t.Run(tc.name, func(t *testing.T) {
			check := record(t, tc.outcome, tc.text)
			lines := strings.Split(check.Output, "\n")
			if !check.OutputTruncated || len(check.Output) > tc.bytes || len(lines) > tc.lines {
				t.Fatalf("kept %d bytes and %d lines, truncated %v", len(check.Output), len(lines), check.OutputTruncated)
			}
			if lines[len(lines)-1] != tc.last || tc.first != "" && lines[0] != tc.first {
				t.Fatalf("kept %q to %q, want the end", lines[0], lines[len(lines)-1])
			}
			// The first line kept is a whole one.
			if !strings.Contains("\n"+tc.text, "\n"+lines[0]+"\n") {
				t.Fatalf("first line %q is cut", lines[0])
			}
		})
	}
}

func TestRecordKeepsShortOutputWhole(t *testing.T) {
	check := record(t, restjobs.VerificationPassed, "\nok\tpackage\n  indented\n\n")
	if check.Output != "ok\tpackage\n  indented" || check.OutputTruncated {
		t.Fatalf("output = %q, truncated %v", check.Output, check.OutputTruncated)
	}
	if check.DurationMS < 1 {
		t.Fatalf("duration = %d, want at least 1 ms", check.DurationMS)
	}
}

func TestRecordOfACheckThatNeverStarted(t *testing.T) {
	var recorder Recorder
	check := restjobs.VerificationCheck{Name: "tests", Outcome: restjobs.VerificationCanceled}
	recorder.Record(&check, nil)
	if check != (restjobs.VerificationCheck{Name: "tests", Outcome: restjobs.VerificationCanceled}) {
		t.Fatalf("check = %+v, want no output and no time", check)
	}
}

func TestSecretAcrossTheCutIsGone(t *testing.T) {
	// Move the secret over every position around the cut, on one line and at a line's end.
	for _, limit := range []int{restjobs.MaxVerificationOutputBytes, restjobs.MaxPassedOutputBytes, windowBytes} {
		outcome := restjobs.VerificationFailed
		if limit == restjobs.MaxPassedOutputBytes {
			outcome = restjobs.VerificationPassed
		}
		for shift := -2; shift <= len(madeUpSecret)+2; shift++ {
			for _, end := range []string{" ", "\n"} {
				text := strings.Repeat("a", 3*windowBytes) + madeUpSecret + end + strings.Repeat("b", limit-shift)
				check := record(t, outcome, text)
				for size := 6; size <= len(madeUpSecret); size++ {
					if tail := madeUpSecret[len(madeUpSecret)-size:]; strings.Contains(check.Output, tail) {
						t.Fatalf("limit %d, shift %d: output keeps %q", limit, shift, tail)
					}
				}
				if !strings.HasSuffix(check.Output, "bbbb") || !check.OutputTruncated {
					t.Fatalf("limit %d, shift %d: the end is gone", limit, shift)
				}
			}
		}
	}
}

func TestSecretSplitByTerminalCodesIsHidden(t *testing.T) {
	check := record(t, restjobs.VerificationFailed, "token "+madeUpSecret[:9]+"\x1b[31m"+madeUpSecret[9:]+"\x1b[0m\n")
	if check.Output != "token [redacted]" {
		t.Fatalf("output = %q", check.Output)
	}
}

func TestTerminalCodesAreGone(t *testing.T) {
	check := record(t, restjobs.VerificationFailed, "\x1b[1;31mFAIL\x1b[0m\tone\r\n\x1b]0;title\x07two\x00\x08\r\x1b[2Kthree\n")
	if check.Output != "FAIL\tone\ntwo\nthree" {
		t.Fatalf("output = %q", check.Output)
	}
}

func TestBinaryOutputStaysValidText(t *testing.T) {
	binary := make([]byte, 200000)
	for i := range binary {
		binary[i] = byte(i*i + i>>7)
	}
	for _, text := range []string{string(binary), strings.Repeat("\xff\xfe", 100000), strings.Repeat("é", 100000), "\xc3"} {
		check := record(t, restjobs.VerificationFailed, text)
		if !utf8.ValidString(check.Output) || len(check.Output) > restjobs.MaxVerificationOutputBytes {
			t.Fatalf("kept %d bytes, valid %v", len(check.Output), utf8.ValidString(check.Output))
		}
	}
	if check := record(t, restjobs.VerificationFailed, "one\xff\xfetwo"); check.Output != "onetwo" {
		t.Fatalf("output = %q, want the bytes that are not text left out", check.Output)
	}
}

func TestRecorderHoldsAFixedAmount(t *testing.T) {
	var recorder Recorder
	piece := []byte(strings.Repeat("z", 3*windowBytes+17))
	for range 20 {
		_, _ = recorder.Write(piece)
	}
	if len(recorder.window) != windowBytes || cap(recorder.window) > 2*windowBytes {
		t.Fatalf("recorder holds %d of %d bytes", len(recorder.window), cap(recorder.window))
	}
}
