package restapi

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// TestMessagesForPeopleSayHelperNotWorker keeps server words off the screen: the dashboard shows these messages as they are,
// and calls the Worker "Factory's helper".
func TestMessagesForPeopleSayHelperNotWorker(t *testing.T) {
	onlyWorkersReadThese := map[string]bool{
		"Worker operation is unavailable.":   true,
		"Worker authentication is required.": true,
		"Worker attempt is no longer valid.": true,
		"Invalid Worker report.":             true,
	}
	sentence := regexp.MustCompile(`^[A-Z].* .*[.]$`)
	serverWord := regexp.MustCompile(`\b(Workers?|Operators?|operators?)\b`)
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	read := 0
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			literal, ok := node.(*ast.BasicLit)
			if !ok || literal.Kind != token.STRING {
				return true
			}
			text, err := strconv.Unquote(literal.Value)
			if err != nil || !sentence.MatchString(text) {
				return true
			}
			read++
			if serverWord.MatchString(text) && !onlyWorkersReadThese[text] {
				t.Errorf("%s: say it without server words: %q", name, text)
			}
			return true
		})
	}
	if read < 100 {
		t.Fatalf("read only %d messages; the test no longer finds them", read)
	}
}
