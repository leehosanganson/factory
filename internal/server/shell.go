package restserver

import (
	"regexp"
	"strings"
)

var plainShellWord = regexp.MustCompile(`^[A-Za-z0-9_@%+:,./-]+$`)

// ShellWord writes a word so that a person can paste it in any common shell. zsh takes the [ ] of an IPv6 address for a
// pattern, and a folder on a Mac can have a space.
func ShellWord(word string) string {
	if plainShellWord.MatchString(word) {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}
