package projectsfolder

import (
	"strings"
	"testing"
)

func TestValidSourceName(t *testing.T) {
	for _, name := range []string{"paper.pdf", "Smith 2021 (draft).PDF", "prices.csv", "notes.txt", "notes.md", "a_b-c.d.pdf", "Budget.docx", "Plan.DOCX"} {
		if !ValidSourceName(name) {
			t.Errorf("ValidSourceName(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"", "../paper.pdf", "a/b.pdf", `a\b.pdf`, ".hidden.pdf", "run.sh", "paper", "old.doc", "Budget.docx.text", "paper.pdf ", "paper.pdf\n", "id_rsa.txt", "my.env.txt", "key.pem.txt", strings.Repeat("a", 76) + ".pdf"} {
		if ValidSourceName(name) {
			t.Errorf("ValidSourceName(%q) = true, want false", name)
		}
	}
}
