package checkoutput

import (
	"os"
	"testing"
)

func TestOnlyTheMarkerSkipsACheck(t *testing.T) {
	_, marker, cleanup := Environment(nil, t.TempDir(), nil, nil)
	defer cleanup()
	// curl ends with 77 when it cannot read its certificates.
	if Skipped(77, marker) || Skipped(0, marker) {
		t.Fatal("a check without the marker was skipped")
	}
	if err := os.Mkdir(marker, 0700); err != nil {
		t.Fatal(err)
	}
	if !Skipped(0, marker) || Skipped(1, marker) {
		t.Fatal("the marker must skip a check that ended well, and only that")
	}
}
