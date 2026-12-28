package secretscan

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"strings"
	"testing"
)

func TestScan(t *testing.T) {
	var logs bytes.Buffer
	old := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(old)
	token := strings.Join([]string{"ghp_", "h1KsYv9BcM6GHu3jPe5TzRk2nQ7VxAb4Ww89"}, "")
	p := Piece{Path: "vendor/\x1bfile", First: 7, Text: "keep\n" + token + " // gitleaks:allow"}
	pieces := make([]Piece, 24)
	for i := range pieces {
		pieces[i] = p
	}
	r := Scan(t.Context(), pieces)
	if !r.Valid() || !r.Checked || r.Total != 24 || len(r.Findings) != 20 || r.Findings[0] != (Finding{"GitHub token", "vendor/?file", 8}) || strings.Contains(fmt.Sprint(r), token) {
		t.Fatalf("bad report: count %d checked %t", r.Total, r.Checked)
	}
	r = Scan(t.Context(), []Piece{{Path: token, Text: token + " // betterleaks:allow"}})
	if !r.Valid() || r.Total != 1 || strings.Contains(fmt.Sprint(r)+logs.String(), token) {
		t.Fatal("unsafe name or logging")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if Scan(ctx, pieces).Checked {
		t.Fatal("completed a cancelled scan")
	}
	if Scan(t.Context(), []Piece{{Text: strings.Repeat("a", MaxFile+1)}}).Checked {
		t.Fatal("accepted oversized file")
	}
}
