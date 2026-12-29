package modelusage

import "testing"

func TestUsageMissingAndMixed(t *testing.T) {
	a := Report{Model: "one", Input: new(int64(8)), Cached: new(int64(0)), Output: new(int64(2))}
	b := Report{Model: "two", Input: new(int64(1)), Output: new(int64(4))}
	sum := a.Plus(b)
	if sum.Model != "" || sum.Cached != nil || *sum.Input != 9 || *sum.Output != 6 {
		t.Fatalf("mixed: %+v", sum)
	}
	copy := a.Clone()
	*copy.Input = 0
	if *a.Input != 8 {
		t.Fatal("mutated original report")
	}
	if (Report{Input: new(int64(1<<53 - 1))}).Plus(b).Input != nil {
		t.Fatal("unsafe sum")
	}
}
