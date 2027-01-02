package projectsfolder

import (
	"strings"
	"testing"

	"golang.org/x/text/unicode/norm"
)

func TestPictureNamesFollowThePageRule(t *testing.T) {
	for _, file := range []string{"Kitchen plan.png", "a.JPG", "b.jpeg", "c.gif", "d.webp", "計画.png", "Café.png", "v1.2.png"} {
		if !ValidPictureName(file) {
			t.Errorf("%q is refused", file)
		}
	}
	for _, file := range []string{
		"", ".png", ".hidden.png", "../a.png", "..png", "a/b.png", `a\b.png`, "a%2Fb.png/", "a.svg", "a.png.svg", "a.md", "a.png ", " a.png", "-a.png",
		"con.png", "id_card.png", "my.env.png", "a:b.png", "a\x00.png", norm.NFD.String("Café.png"), strings.Repeat("a", 121) + ".png", "a" + string(rune(0x202e)) + ".png",
	} {
		if ValidPictureName(file) {
			t.Errorf("%q is accepted", file)
		}
	}
}
