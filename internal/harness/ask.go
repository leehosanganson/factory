package harness

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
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
// this attempt's exact marker. Lines with any other nonce are ignored. The
// question has control characters removed and is bounded to MaxAskQuestionRunes.
func ParseAsk(reply, nonce string) (string, bool) {
	if nonce == "" {
		return "", false
	}
	marker := askMarkerPrefix + nonce + ":"
	found := false
	question := ""
	for _, line := range strings.Split(reply, "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), marker)
		if !ok {
			continue
		}
		found = true
		question = CleanAskQuestion(rest)
	}
	return question, found && question != ""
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
