package harness

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

// askMarkerPrefix starts the line an agent writes when it needs a decision from
// the person. The attempt nonce that follows it keeps repository text from
// forging a request.
const askMarkerPrefix = "FACTORY-ASK-"

// MaxAskQuestionRunes bounds the question kept from an ask marker line.
const MaxAskQuestionRunes = 500

// NewAskNonce returns an unguessable nonce for one harness attempt.
func NewAskNonce() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("create ask nonce: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}

// WithAskInstruction appends the fixed ask instruction for nonce to prompt.
func WithAskInstruction(prompt, nonce string) string {
	return prompt + "\n\nIf you cannot continue without a decision from the person, end your final message with one line of the form `" +
		askMarkerPrefix + nonce + ": <one question>`. Otherwise do not write that line."
}

// ParseAsk returns the question from the last line of reply that starts with
// this attempt's exact marker, with or without Markdown around it. Lines with
// any other nonce are ignored. The
// question has control characters removed and is bounded to MaxAskQuestionRunes.
func ParseAsk(reply, nonce string) (string, bool) {
	if nonce == "" {
		return "", false
	}
	marker := askMarkerPrefix + nonce + ":"
	found := false
	question := ""
	for _, line := range strings.Split(reply, "\n") {
		decoration, rest, ok := strings.Cut(line, marker)
		if !ok || strings.Trim(decoration, askDecoration) != "" {
			continue
		}
		found = true
		question = askQuestion(decoration, rest)
	}
	return question, found && question != ""
}

// askDecoration is the Markdown and space that may come before a marker.
const askDecoration = " \t\r>-*_`"

// askQuestion cleans the text after a marker. Emphasis or a code span opened
// before the marker is closed after it, so those characters go too.
func askQuestion(decoration, rest string) string {
	if strings.ContainsAny(decoration, "*_`") {
		rest = strings.Trim(rest, " \t\r*_`")
	}
	return CleanAskQuestion(rest)
}

var askMarkerPattern = regexp.MustCompile(askMarkerPrefix + `[0-9a-f]{32}:[ \t]*`)

// HideAskMarkers returns text as people may read it: without ask markers, and
// without the line that only repeats question, which is shown on its own. It
// never turns a marker into a question.
func HideAskMarkers(text, question string) string {
	if !askMarkerPattern.MatchString(text) {
		return text
	}
	var kept []string
	for _, line := range strings.Split(text, "\n") {
		if at := askMarkerPattern.FindStringIndex(line); at != nil {
			if question != "" && strings.Trim(line[:at[0]], askDecoration) == "" && askQuestion(line[:at[0]], line[at[1]:]) == question {
				continue
			}
			line = askMarkerPattern.ReplaceAllString(line, "")
		}
		kept = append(kept, line)
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}

// CleanAskQuestion strips control characters, trims spaces, and bounds the
// question to MaxAskQuestionRunes runes.
func CleanAskQuestion(text string) string {
	stripped := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, text)
	runes := []rune(strings.TrimSpace(stripped))
	if len(runes) > MaxAskQuestionRunes {
		runes = runes[:MaxAskQuestionRunes]
	}
	return strings.TrimSpace(string(runes))
}
