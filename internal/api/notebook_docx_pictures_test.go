package restapi

import (
	"bytes"
	"image"
	"image/jpeg"
	"image/png"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func drawnPicture(t *testing.T, width, height int, encode func(*bytes.Buffer, image.Image) error) []byte {
	t.Helper()
	var data bytes.Buffer
	if err := encode(&data, image.NewGray(image.Rect(0, 0, width, height))); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func drawnPNG(t *testing.T, width, height int) []byte {
	return drawnPicture(t, width, height, func(data *bytes.Buffer, picture image.Image) error { return png.Encode(data, picture) })
}

const docxPicturePage = "# Kitchen\n\n" +
	"The plan ![Kitchen <plan>](Kitchen%20plan.png) and ![the oven](oven.JPG).\n\n" +
	"![Kitchen again](Kitchen%20plan.png)\n\n" +
	"![Moving](moving.gif) ![Gone](gone.png) ![Broken](broken.png)\n\n" +
	"![From the web](https://example.com/a.png) ![Inline](data:image/png;base64,AAAA) ![Up](../other/a.png) ![Slash](a%2Fb.png)\n\n" +
	"`![In code](code.png)`\n\n" +
	"| Room | Picture |\n|---|---|\n| Hall | ![Hall](hall.png) |\n"

func TestNotebookPageDocxHoldsItsPictures(t *testing.T) {
	plan := drawnPNG(t, 4000, 1000)
	oven := drawnPicture(t, 20, 10, func(data *bytes.Buffer, picture image.Image) error { return jpeg.Encode(data, picture, nil) })
	var asked []string
	document, err := notebookPageDocx("Kitchen", docxPicturePage, func(files []string) map[string][]byte {
		asked = files
		return map[string][]byte{"Kitchen plan.png": plan, "oven.JPG": oven, "broken.png": []byte(pngHead), "hall.png": plan}
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"Kitchen plan.png", "oven.JPG", "moving.gif", "gone.png", "broken.png", "hall.png"}; !slices.Equal(asked, want) {
		t.Fatalf("asked for %q, want only the pictures beside the page: %q", asked, want)
	}
	parts, paragraphs := readDocx(t, document)
	if parts["word/media/picture1.png"] != string(plan) || parts["word/media/picture2.jpg"] != string(oven) || parts["word/media/picture4.png"] != "" {
		t.Fatalf("the file holds other pictures than the page")
	}
	text := parts["word/document.xml"]
	for part, want := range map[string]string{
		"word/_rels/document.xml.rels": `Id="picture1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="media/picture1.png"`,
		"[Content_Types].xml":          `<Default Extension="jpg" ContentType="image/jpeg"/>`,
		"word/document.xml":            `descr="Kitchen &lt;plan&gt;"`,
	} {
		if !strings.Contains(parts[part], want) {
			t.Errorf("%s does not hold %s", part, want)
		}
	}
	// The same picture twice is one part. A wide one is made to fit, also in a table, and a small one keeps its size.
	if strings.Count(text, `r:embed="picture1"`) != 2 || strings.Count(text, "<wp:inline") != 4 {
		t.Errorf("the page shows its pictures another number of times")
	}
	for _, size := range []string{`<wp:extent cx="5731510" cy="1432877"/>`, `<wp:extent cx="190500" cy="95250"/>`, `<wp:extent cx="2865755" cy="716438"/>`} {
		if !strings.Contains(text, size) {
			t.Errorf("no picture has the size %s", size)
		}
	}
	for _, want := range []string{"Moving Gone Broken", "From the web (https://example.com/a.png) Inline (data:image/png;base64,AAAA) Up (../other/a.png) Slash (a%2Fb.png)", "![In code](code.png)"} {
		if _, ok := findParagraph(paragraphs, want); !ok {
			t.Errorf("no paragraph %q in %+v", want, paragraphs)
		}
	}
}

func TestNotebookPageDocxDownloadHoldsItsPictures(t *testing.T) {
	plan, oven := drawnPNG(t, 300, 200), drawnPNG(t, 30, 20)
	clock := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	page := "![Plan](plan.png) ![Oven](oven.png) ![Gone](gone.png) ![Moving](moving.gif)\n"
	worker := &pictureWorker{page: page, files: map[string][]byte{"plan.png": plan, "oven.png": oven, "moving.gif": []byte("GIF89a")}}
	worker.serve(t, handler)
	response := operatorRequest(handler, http.MethodGet, "/v1/folder/notebooks/house/download/plan.docx", "")
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body)
	}
	parts, paragraphs := readDocx(t, response.Body.Bytes())
	if parts["word/media/picture1.png"] != string(plan) || parts["word/media/picture2.png"] != string(oven) {
		t.Error("the Word file does not hold the pictures")
	}
	if !slices.ContainsFunc(paragraphs, func(p docxParagraphText) bool { return strings.Contains(p.text, "Gone Moving") }) {
		t.Errorf("a picture that is not there does not show its words: %+v", paragraphs)
	}
}

// The Word file of a database page holds none of its pictures yet: docxPictureData reads only through the Worker. This
// pins today's answer, a finding kept open for the pull request that deletes folder notebooks; once the pictures come
// from the database, this test wants them as TestNotebookPageDocxDownloadHoldsItsPictures does.
func TestPostgresDatabasePageDocxShowsThePictureWordsOnly(t *testing.T) {
	s := fileServer(t)
	for file, data := range map[string][]byte{"plan.png": drawnPNG(t, 300, 200), "oven.png": drawnPNG(t, 30, 20)} {
		s.want(200, "", "POST", planPictures, notePiece(file, 0, data, true))
	}
	s.want(200, "", "PUT", planPage, saveBody("![Plan](plan.png) ![Oven](oven.png) ![Gone](gone.png)\n", ""))
	response := s.ask(http.MethodGet, "/v1/folder/notebooks/plan/download/a.docx", "")
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body)
	}
	parts, paragraphs := readDocx(t, response.Body.Bytes())
	if media := slices.DeleteFunc(slices.Collect(maps.Keys(parts)), func(part string) bool { return !strings.HasPrefix(part, "word/media/") }); len(media) > 0 {
		t.Errorf("the database pictures reached the Word file %q: the finding is repaired, so want them here", media)
	}
	if !slices.ContainsFunc(paragraphs, func(p docxParagraphText) bool { return p.text == "Plan Oven Gone" }) {
		t.Errorf("the pictures do not show their words: %+v", paragraphs)
	}
}
