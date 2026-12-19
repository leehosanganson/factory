package livepage

import (
	"encoding/json"
	"testing"
)

func mustChanges(t *testing.T, wire string) ChangeSet {
	t.Helper()
	var changes ChangeSet
	if err := json.Unmarshal([]byte(wire), &changes); err != nil {
		t.Fatalf("decode %s: %v", wire, err)
	}
	return changes
}

func wireOf(t *testing.T, changes ChangeSet) string {
	t.Helper()
	data, err := json.Marshal(changes)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// The expected values were produced by ChangeSet.map and ChangeDesc.mapPos from @codemirror/state
// 6 in frontend/node_modules, so the server maps exactly as the dashboard does.
func TestMapMatchesCodeMirror(t *testing.T) {
	for _, test := range []struct{ a, b, mapped, mappedBefore string }{
		{`[5,[0,"A"],6]`, `[5,[0,"B"],6]`, `[6,[0,"A"],6]`, `[5,[0,"A"],7]`},
		{`[2,[3,"xy"],6]`, `[4,[4],3]`, `[2,[2,"xy"],3]`, `[2,[2,"xy"],3]`},
		{`[11,[0,"!"]]`, `[[0,"Hi "],11]`, `[14,[0,"!"]]`, `[14,[0,"!"]]`},
		{`[[11]]`, `[3,[2,"ab","c"],6]`, `[[3],4,[6]]`, `[[3],4,[6]]`},
		{`[3,[2],[0,"q"],6]`, `[2,[6,"z"],3]`, `[3,[0,"q"],3]`, `[3,[0,"q"],3]`},
		{`[[0,"a"],2,[3,"😀"],6]`, `[[2,"x"],[0,"y"],9]`, `[[0,"a"],2,[3,"😀"],6]`, `[[0,"a"],2,[3,"😀"],6]`},
		{`[[0,"a"],[1,"b"],3]`, `[[1],3]`, `[[0,"ab"],3]`, `[[0,"ab"],3]`},
		{`[1,[2,"xy"],[1,"z"],2]`, `[[6,"Q"]]`, `[1,[0,"xyz"]]`, `[1,[0,"xyz"]]`},
		{`[2,[0,"m"],[2,"n"],2]`, `[1,[4],1]`, `[1,[0,"mn"],1]`, `[1,[0,"mn"],1]`},
	} {
		a, b := mustChanges(t, test.a), mustChanges(t, test.b)
		for _, before := range []bool{false, true} {
			want := test.mapped
			if before {
				want = test.mappedBefore
			}
			got, err := a.Map(b, before)
			if err != nil {
				t.Fatal(err)
			}
			if wire := wireOf(t, got); wire != want {
				t.Errorf("%s.Map(%s, %v) = %s, want %s", test.a, test.b, before, wire, want)
			}
		}
	}
}

func TestMapPosMatchesCodeMirror(t *testing.T) {
	changes := mustChanges(t, `[2,[3,"xyz"],[0,"k"],4,[0,"w"],2]`)
	// Each row is pos, mapPos(pos, -1), mapPos(pos, 1).
	for _, row := range [][3]int{{0, 0, 0}, {1, 1, 1}, {2, 2, 2}, {3, 2, 5}, {4, 2, 5}, {5, 5, 6}, {6, 7, 7}, {7, 8, 8}, {8, 9, 9}, {9, 10, 11}, {10, 12, 12}, {11, 13, 13}} {
		if got := changes.MapPos(row[0], -1); got != row[1] {
			t.Errorf("MapPos(%d, -1) = %d, want %d", row[0], got, row[1])
		}
		if got := changes.MapPos(row[0], 1); got != row[2] {
			t.Errorf("MapPos(%d, 1) = %d, want %d", row[0], got, row[2])
		}
	}
}

func TestMapRefusesDifferentLengths(t *testing.T) {
	if _, err := mustChanges(t, `[3]`).Map(mustChanges(t, `[4]`), false); err == nil {
		t.Fatal("mapped changes of different lengths")
	}
}

// A.compose(B.map(A)) and B.compose(A.map(B, true)) give the same document: two concurrent
// changes converge whichever side applies first.
func TestMapConverges(t *testing.T) {
	const text = "Café ☕ and 🚀 go\nnext line"
	for _, test := range []struct{ a, b string }{
		{`[5,[0,"A"],21]`, `[5,[0,"B"],21]`},
		{`[2,[6,"xy"],18]`, `[4,[10],12]`},
		{`[[26]]`, `[11,[2,"🎉","!"],13]`},
		{`[7,[0,"one","two"],19]`, `[7,[0,"three"],19]`},
	} {
		a, b := mustChanges(t, test.a), mustChanges(t, test.b)
		afterA, err := a.Apply(text)
		if err != nil {
			t.Fatal(err)
		}
		afterB, err := b.Apply(text)
		if err != nil {
			t.Fatal(err)
		}
		bOverA, err := b.Map(a, false)
		if err != nil {
			t.Fatal(err)
		}
		aOverB, err := a.Map(b, true)
		if err != nil {
			t.Fatal(err)
		}
		left, err := bOverA.Apply(afterA)
		if err != nil {
			t.Fatal(err)
		}
		right, err := aOverB.Apply(afterB)
		if err != nil {
			t.Fatal(err)
		}
		if left != right {
			t.Errorf("%s and %s diverge: %q and %q", test.a, test.b, left, right)
		}
	}
}

func TestDiffTurnsOneTextIntoTheOther(t *testing.T) {
	for _, test := range []struct{ before, after string }{
		{"", ""},
		{"same", "same"},
		{"", "new\ntext"},
		{"old text", ""},
		{"Hello world", "Hello brave world"},
		{"a🚀b", "a🚁b"}, // the two emoji share their high surrogate
		{"🚀x", "🚁x"},
		{"x🚀", "x🚁"},
		{"line one\nline two", "line one\nline 2\nline three"},
	} {
		changes := Diff(test.before, test.after)
		got, err := changes.Apply(test.before)
		if err != nil {
			t.Fatalf("Diff(%q, %q) = %s: %v", test.before, test.after, wireOf(t, changes), err)
		}
		if got != test.after {
			t.Errorf("Diff(%q, %q) applied gives %q", test.before, test.after, got)
		}
		if (test.before == test.after) != changes.Empty() {
			t.Errorf("Diff(%q, %q).Empty() = %v", test.before, test.after, changes.Empty())
		}
	}
	if wire := wireOf(t, Diff("Hello world", "Hello brave world")); wire != `[6,[0,"brave "],5]` {
		t.Errorf("diff is %s, want the smallest replacement", wire)
	}
}
