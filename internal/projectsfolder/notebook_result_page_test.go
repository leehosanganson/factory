package projectsfolder

import (
	"context"
	"errors"
	"testing"
)

func TestResultPageReadsBothSidesOfOnePage(t *testing.T) {
	folder, name, dir := resultFixture(t)
	publishTestResult(t, dir, testShortID, editWelcomeAndAddNew(t, dir))
	ctx := context.Background()

	got, err := folder.ResultPage(ctx, name, testShortID, "pages/welcome.md")
	if err != nil {
		t.Fatal(err)
	}
	want := ResultPageText{Base: "# Welcome\n\none\ntwo\nthree\nfour\n", After: welcomeEdited(), Changed: true, OtherPages: true}
	if got != want {
		t.Fatalf("welcome = %+v, want %+v", got, want)
	}

	got, err = folder.ResultPage(ctx, name, testShortID, "pages/new.md")
	if err != nil || got != (ResultPageText{After: "# New\n", Changed: true, OtherPages: true}) {
		t.Fatalf("added page = %+v, %v", got, err)
	}
	got, err = folder.ResultPage(ctx, name, testShortID, "pages/extra.md")
	if err != nil || got != (ResultPageText{Base: "# Extra\n", Changed: true, OtherPages: true}) {
		t.Fatalf("removed page = %+v, %v", got, err)
	}
	got, err = folder.ResultPage(ctx, name, testShortID, "pages/missing.md")
	if err != nil || got != (ResultPageText{OtherPages: true}) {
		t.Fatalf("untouched missing page = %+v, %v", got, err)
	}

	if _, err := folder.ResultPage(ctx, name, "9f9f9f9f", "pages/welcome.md"); !errors.Is(err, ErrResultMissing) {
		t.Fatalf("missing result err = %v", err)
	}
	if _, err := folder.ResultPage(ctx, name, testShortID, "../welcome.md"); !errors.Is(err, ErrBadInput) {
		t.Fatalf("bad page err = %v", err)
	}
}
