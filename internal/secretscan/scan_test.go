package secretscan

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"strings"
	"testing"
	"time"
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

func TestScanFindsKnownText(t *testing.T) {
	const known = "made-up-value-of-this-computer"
	ctx := WithKnown(t.Context(), []string{known, ""})
	r := Scan(ctx, []Piece{
		{Path: "new", First: 3, Text: "a\n" + known + "\n"},
		{Path: "moved", Text: "b\n" + known, Old: known},
		{Path: "twice", Text: known + "\n" + known, Old: known},
		{Path: known + ".txt", Text: known},
	})
	want := []Finding{{"Secret", "new", 4}, {"Secret", "twice", 2}, {"Secret", "File name", 1}}
	if !r.Valid() || r.Total != 3 || fmt.Sprint(r.Findings) != fmt.Sprint(want) {
		t.Errorf("found %+v", r)
	}
	token := strings.Join([]string{"ghp_", "h1KsYv9BcM6GHu3jPe5TzRk2nQ7VxAb4Ww89"}, "")
	if r := Scan(WithKnown(t.Context(), []string{token}), []Piece{{Path: "file", Text: token}}); r.Total != 1 || r.Findings[0].Kind != "GitHub token" {
		t.Errorf("counted one value as %+v", r)
	}
	if !Scan(t.Context(), []Piece{{Path: "new", Text: known}}).Clean() {
		t.Error("found a text that nobody named")
	}
}

func TestKnownTextOnManyLines(t *testing.T) {
	const known = "made-up-value-16"
	text := strings.Repeat(known+"\n", MaxFile/(len(known)+1))
	ctx, cancel := context.WithTimeout(WithKnown(t.Context(), []string{known}), 2*time.Second)
	defer cancel()
	if matches := FindKnown(ctx, text, ""); ctx.Err() != nil || len(matches) != strings.Count(text, "\n") || matches[len(matches)-1].Line != len(matches)-1 {
		t.Errorf("found %d lines, %v", len(matches), ctx.Err())
	}
	cancel()
	if matches := FindKnown(ctx, text, ""); len(matches) != 0 {
		t.Errorf("went on for %d lines after the end", len(matches))
	}
}
