package projectsfolder

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/text/unicode/norm"
)

// pngOf is a PNG header followed by filler, size bytes in all. mark tells two pictures of one size apart.
func pngOf(size int, mark string) []byte {
	return append([]byte("\x89PNG\r\n\x1a\n"+mark), bytes.Repeat([]byte("x"), size-8-len(mark))...)
}

func pictureFixture(t *testing.T) (*Folder, string, string) {
	t.Helper()
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	name := newNotebookForTest(t, folder, "Kitchen", "blank")
	return folder, name, notebookDirFor(root, name)
}

func addPicture(t *testing.T, folder *Folder, name, upload, file string, content []byte) (Picture, error) {
	t.Helper()
	for offset := 0; ; {
		end := min(offset+MaxPictureChunkBytes, len(content))
		picture, err := folder.AddPicture(context.Background(), name, PictureChunk{Upload: upload, File: file, Offset: int64(offset), Data: content[offset:end], Done: end == len(content)})
		if err != nil || end == len(content) {
			return picture, err
		}
		offset = end
	}
}

func mustAddPicture(t *testing.T, folder *Folder, name, upload, file string, content []byte) Picture {
	t.Helper()
	picture, err := addPicture(t, folder, name, upload, file, content)
	if err != nil {
		t.Fatalf("add %s: %v", file, err)
	}
	return picture
}

func samePictures(listed []Picture, want ...Picture) bool {
	return slices.EqualFunc(listed, want, func(a, b Picture) bool { return a.File == b.File && a.Size == b.Size && !a.UpdatedAt.IsZero() })
}

func listedPictures(t *testing.T, folder *Folder, name string) []string {
	t.Helper()
	list, err := folder.ListPages(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	files := []string{}
	for _, picture := range list.Pictures {
		files = append(files, picture.File)
	}
	return files
}

func TestAPictureIsAddedInPiecesListedAndRead(t *testing.T) {
	folder, name, dir := pictureFixture(t)
	content := pngOf(MaxPictureReadBytes*2+100, "a")
	picture := mustAddPicture(t, folder, name, uploadOne, "Kitchen plan.PNG", content)
	if picture != (Picture{File: "Kitchen plan.png", Size: int64(len(content))}) {
		t.Fatalf("picture = %+v", picture)
	}
	if got := testGit(t, dir, "log", "-1", "--format=%an|%s", "--name-status"); !strings.Contains(got, "You|Added Kitchen plan") || !strings.Contains(got, "A\tpages/Kitchen plan.png") {
		t.Fatalf("the commit of the picture = %q", got)
	}
	list, err := folder.ListPages(context.Background(), name)
	if err != nil || !samePictures(list.Pictures, picture) || len(list.Skipped) != 0 || len(list.Pages) != 1 {
		t.Fatalf("list = %+v err = %v", list, err)
	}
	sum := sha256.Sum256(content)
	var read []byte
	for len(read) < len(content) {
		piece, err := folder.ReadPicture(context.Background(), name, picture.File, int64(len(read)), MaxPictureReadBytes)
		if err != nil || piece.Hash != hex.EncodeToString(sum[:]) || piece.Size != int64(len(content)) || len(piece.Data) == 0 {
			t.Fatalf("piece at %d: size=%d hash=%s err=%v", len(read), piece.Size, piece.Hash, err)
		}
		read = append(read, piece.Data...)
	}
	again, err := folder.ListPages(context.Background(), name)
	if err != nil || len(again.Pictures) != 1 {
		t.Fatalf("list after read: %+v, %v", again, err)
	}
	data, err := json.Marshal(again.Pictures[0])
	var listed struct {
		UpdatedAt time.Time `json:"updated_at"`
	}
	if err != nil || json.Unmarshal(data, &listed) != nil || listed.UpdatedAt.IsZero() || !listed.UpdatedAt.Equal(list.Pictures[0].UpdatedAt) {
		t.Fatalf("reading a picture must preserve its listed modification time: %s", data)
	}
	if !bytes.Equal(read, content) {
		t.Fatal("the pieces do not make the picture")
	}
	if piece, err := folder.ReadPicture(context.Background(), name, picture.File, 0, 0); err != nil || len(piece.Data) != 0 || piece.Size != int64(len(content)) {
		t.Fatalf("size and hash only = %+v err = %v", piece, err)
	}
	if _, err := folder.SavePage(context.Background(), name, "pages/ideas.md", "# Ideas\n", "", ActorYou, ""); err != nil {
		t.Fatalf("a page save beside a picture: %v", err)
	}
	if exported, err := folder.ExportPages(context.Background(), name); err != nil || len(exported) != 2 {
		t.Fatalf("export beside a picture = %d pages, err = %v", len(exported), err)
	}
}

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
	folder, name, _ := pictureFixture(t)
	for _, file := range []string{"../a.png", "a/b.png", ".hidden.png", "a.svg"} {
		if _, err := addPicture(t, folder, name, uploadOne, file, pngOf(100, "")); !errors.Is(err, ErrBadPictureName) {
			t.Errorf("add %q: err = %v", file, err)
		}
		if _, err := folder.ReadPicture(context.Background(), name, file, 0, 10); !errors.Is(err, ErrBadPictureName) {
			t.Errorf("read %q: err = %v", file, err)
		}
	}
}

func TestOnlyRealPicturesAreAdded(t *testing.T) {
	folder, name, dir := pictureFixture(t)
	for file, content := range map[string]string{
		"page.png": "<!doctype html><script>alert(1)</script>", "drawing.png": `<svg xmlns="http://www.w3.org/2000/svg"></svg>`,
		"photo.jpg": string(pngOf(100, "")), "loop.gif": "GIF12a and more text", "x.webp": "RIFF0000WAVEfmt ", "empty.png": "",
	} {
		if _, err := addPicture(t, folder, name, uploadOne, file, []byte(content)); !errors.Is(err, ErrPictureKind) {
			t.Errorf("%s: err = %v, want ErrPictureKind", file, err)
		}
	}
	for file, content := range map[string]string{"photo.jpg": "\xff\xd8\xff\xe0 jpeg body", "loop.gif": "GIF89a and more", "x.webp": "RIFF0000WEBPVP8 "} {
		if _, err := addPicture(t, folder, name, uploadOne, file, []byte(content)); err != nil {
			t.Errorf("%s: %v", file, err)
		}
	}
	if _, err := addPicture(t, folder, name, uploadTwo, "big.png", pngOf(MaxPictureBytes+1, "")); !errors.Is(err, ErrPictureTooLarge) {
		t.Errorf("a picture over 10 MB: err = %v", err)
	}
	if _, err := addPicture(t, folder, name, uploadTwo, "full size.png", pngOf(MaxPictureBytes, "")); err != nil {
		t.Errorf("a picture of 10 MB: %v", err)
	}
	for _, left := range uploadLeftovers(t, filepath.Join(dir, "pages")) {
		if strings.HasPrefix(left, pictureUploadPrefix) {
			t.Errorf("a refused picture left %s behind", left)
		}
	}
}

func TestATakenPictureNameGetsANumber(t *testing.T) {
	folder, name, dir := pictureFixture(t)
	add := func(upload, file, mark string) string {
		return mustAddPicture(t, folder, name, upload, file, pngOf(100, mark)).File
	}
	if got := []string{
		add(uploadOne, "Plan.png", "a"), add(uploadTwo, "Plan.png", "b"), add(uploadThree, "plan.png", "c"), add(uploadFour, "Plan.jpeg.png", "d"),
	}; !slices.Equal(got, []string{"Plan.png", "Plan 2.png", "plan 3.png", "Plan.jpeg.png"}) {
		t.Fatalf("names = %q", got)
	}
	// The same picture again, under any case of the name or as one of its numbered names, makes no second file.
	commits := testGit(t, dir, "rev-list", "--count", "HEAD")
	for file, mark := range map[string]string{"Plan.png": "a", "PLAN.png": "b"} {
		want := map[string]string{"a": "Plan.png", "b": "Plan 2.png"}[mark]
		if got := add("0000000000000000000000000000000"+mark, file, mark); got != want {
			t.Errorf("%s again = %q, want %q", file, got, want)
		}
	}
	if after := testGit(t, dir, "rev-list", "--count", "HEAD"); after != commits {
		t.Errorf("a picture that was there made a commit")
	}
	// A name with an accent, and a page that some computers hold as the same file.
	if first, second := add(uploadOne, "Café.png", "e"), add(uploadTwo, "CAFÉ.png", "f"); first != "Café.png" || second != "CAFÉ 2.png" {
		t.Errorf("twins in accents = %q and %q", first, second)
	}
	if err := os.Mkdir(filepath.Join(dir, "pages", "Trip.png"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := add(uploadOne, "Trip.png", "g"); got != "Trip 2.png" {
		t.Errorf("beside a folder of that name = %q", got)
	}
}

func TestTwoPeopleAddingOneNameBothKeepTheirPicture(t *testing.T) {
	folder, name, _ := pictureFixture(t)
	uploads := []string{uploadOne, uploadTwo, uploadThree, uploadFour}
	got := make([]string, len(uploads))
	var group sync.WaitGroup
	for i, upload := range uploads {
		group.Go(func() {
			picture, err := addPicture(t, folder, name, upload, "Photo.png", pngOf(MaxPictureChunkBytes+10, fmt.Sprint("p", i)))
			if err != nil {
				t.Error(err)
			}
			got[i] = picture.File
		})
	}
	group.Wait()
	slices.Sort(got)
	if !slices.Equal(got, []string{"Photo 2.png", "Photo 3.png", "Photo 4.png", "Photo.png"}) {
		t.Fatalf("names = %q", got)
	}
}

func TestTheLastPieceOfAPictureMayBeSentAgain(t *testing.T) {
	folder, name, dir := pictureFixture(t)
	ctx := context.Background()
	mustAddPicture(t, folder, name, uploadTwo, "Photo.png", pngOf(100, "other"))
	content := pngOf(MaxPictureChunkBytes+10, "a")
	first := PictureChunk{Upload: uploadOne, File: "Photo.png", Data: content[:MaxPictureChunkBytes]}
	last := PictureChunk{Upload: uploadOne, File: "Photo.png", Offset: MaxPictureChunkBytes, Data: content[MaxPictureChunkBytes:], Done: true}
	for range 2 {
		if picture, err := folder.AddPicture(ctx, name, first); err != nil || picture != (Picture{File: "Photo.png", Size: MaxPictureChunkBytes}) {
			t.Fatalf("first piece = %+v err = %v", picture, err)
		}
	}
	if got := listedPictures(t, folder, name); !slices.Equal(got, []string{"Photo.png"}) {
		t.Fatalf("a picture being added is listed: %q", got)
	}
	for range 3 {
		if picture, err := folder.AddPicture(ctx, name, last); err != nil || picture != (Picture{File: "Photo 2.png", Size: int64(len(content))}) {
			t.Fatalf("last piece = %+v err = %v", picture, err)
		}
	}
	if got := listedPictures(t, folder, name); !slices.Equal(got, []string{"Photo 2.png", "Photo.png"}) {
		t.Fatalf("pictures = %q", got)
	}
	if files := folderFiles(t, filepath.Join(dir, "pages")); slices.ContainsFunc(files, isSaveTemp) {
		t.Fatalf("an added picture leaves a hidden file: %q", files)
	}
	if status := testGit(t, dir, "status", "--porcelain"); strings.Contains(status, "Photo") {
		t.Fatalf("a picture is not committed: %q", status)
	}
	other := last
	other.Data = slices.Clone(last.Data)
	other.Data[0]++
	if _, err := folder.AddPicture(ctx, name, other); !errors.Is(err, ErrSourceUploadLost) {
		t.Fatalf("the last piece of another picture: err = %v", err)
	}
	if picture := mustAddPicture(t, folder, name, uploadThree, "Photo.png", content); picture.File != "Photo 2.png" {
		t.Fatalf("the picture again = %q", picture.File)
	}
}

func TestAnInterruptedPictureNeverBlocksTheNotebook(t *testing.T) {
	folder, name, dir := pictureFixture(t)
	ctx := context.Background()
	content := pngOf(MaxPictureChunkBytes*2, "a")
	piece := PictureChunk{Upload: uploadOne, File: "Photo.png", Data: content[:MaxPictureChunkBytes]}
	if _, err := folder.AddPicture(ctx, name, piece); err != nil {
		t.Fatal(err)
	}
	if _, err := folder.SavePage(ctx, name, "pages/ideas.md", "# Ideas\n", "", ActorYou, ""); err != nil {
		t.Fatalf("a save while a picture is being added: %v", err)
	}
	if committed := testGit(t, dir, "ls-files"); strings.Contains(committed, ".save") {
		t.Fatalf("a save committed a piece of a picture: %q", committed)
	}
	for range 2 {
		if err := folder.AbortPicture(ctx, name, uploadOne); err != nil {
			t.Fatal(err)
		}
	}
	if left := uploadLeftovers(t, filepath.Join(dir, "pages")); len(left) != 0 {
		t.Fatalf("left behind: %q", left)
	}
	if _, err := folder.AddPicture(ctx, name, PictureChunk{Upload: uploadOne, File: "Photo.png", Offset: MaxPictureChunkBytes, Data: content[:10], Done: true}); !errors.Is(err, ErrSourceUploadLost) {
		t.Fatalf("a piece after the stop: err = %v", err)
	}
	for i := range MaxPictureUploads + 1 {
		piece.Upload = fmt.Sprintf("%032x", i)
		_, err := folder.AddPicture(ctx, name, piece)
		if i < MaxPictureUploads && err != nil || i == MaxPictureUploads && !errors.Is(err, ErrPictureUploadsBusy) {
			t.Fatalf("picture %d at once: err = %v", i+1, err)
		}
	}
	old := time.Now().Add(-time.Hour)
	for _, left := range uploadLeftovers(t, filepath.Join(dir, "pages")) {
		if err := os.Chtimes(filepath.Join(dir, "pages", left), old, old); err != nil {
			t.Fatal(err)
		}
	}
	mustAddPicture(t, folder, name, uploadTwo, "Photo.png", content)
}

func TestLinksAreNeverFollowedForPictures(t *testing.T) {
	ctx := context.Background()
	outside := filepath.Join(t.TempDir(), "outside.png")
	writeFile(t, outside, string(pngOf(100, "secret")))
	folder, name, dir := pictureFixture(t)
	if err := os.Symlink(outside, filepath.Join(dir, "pages", "Link.png")); err != nil {
		t.Fatal(err)
	}
	if _, err := folder.ReadPicture(ctx, name, "Link.png", 0, 10); !errors.Is(err, ErrPictureUnsupported) {
		t.Fatalf("read a link: err = %v", err)
	}
	list, err := folder.ListPages(ctx, name)
	if err != nil || len(list.Pictures) != 0 || len(list.Skipped) != 1 || list.Skipped[0].Problem != problemLink {
		t.Fatalf("list with a link = %+v err = %v", list, err)
	}
	if picture := mustAddPicture(t, folder, name, uploadOne, "Link.png", pngOf(100, "mine")); picture.File != "Link 2.png" {
		t.Fatalf("beside a link = %q", picture.File)
	}
	// A link at the hidden name of the upload.
	if err := os.Symlink(outside, filepath.Join(dir, "pages", pictureUploadFile(pictureUploadPrefix, uploadTwo))); err != nil {
		t.Fatal(err)
	}
	if _, err := addPicture(t, folder, name, uploadTwo, "New.png", pngOf(100, "mine")); err == nil {
		t.Fatal("a piece was written through a link")
	}
	if there, _ := os.ReadFile(outside); !bytes.Equal(there, pngOf(100, "secret")) {
		t.Fatal("the file behind the link changed")
	}

	// A link at pages/ itself.
	elsewhere := t.TempDir()
	writeFile(t, filepath.Join(elsewhere, "secret.png"), string(pngOf(100, "secret")))
	if err := os.RemoveAll(filepath.Join(dir, "pages")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(dir, "pages")); err != nil {
		t.Fatal(err)
	}
	if _, err := folder.ReadPicture(ctx, name, "secret.png", 0, 10); err == nil {
		t.Fatal("a picture was read through a linked pages folder")
	}
	if _, err := addPicture(t, folder, name, uploadThree, "New.png", pngOf(100, "mine")); err == nil {
		t.Fatal("a picture was added through a linked pages folder")
	}
	if entries, _ := os.ReadDir(elsewhere); len(entries) != 1 {
		t.Fatalf("files were written outside the notebook: %d", len(entries))
	}
}

func TestPicturesPutInTheFolderByHand(t *testing.T) {
	folder, name, dir := pictureFixture(t)
	ctx := context.Background()
	pages := filepath.Join(dir, "pages")
	writeFile(t, filepath.Join(pages, "Good.JPG"), "\xff\xd8\xff good")
	writeFile(t, filepath.Join(pages, "Fake.png"), "<html>")
	writeFile(t, filepath.Join(pages, "Huge.png"), string(pngOf(MaxPictureBytes+1, "")))
	writeFile(t, filepath.Join(pages, "my.env.png"), string(pngOf(100, "")))
	writeFile(t, filepath.Join(pages, "drawing.svg"), "<svg/>")
	list, err := folder.ListPages(ctx, name)
	if err != nil || !samePictures(list.Pictures, Picture{File: "Good.JPG", Size: 8}) || len(list.Skipped) != 4 {
		t.Fatalf("list = %+v err = %v", list, err)
	}
	for _, skipped := range list.Skipped {
		if notebookWordings.MatchString(skipped.Problem) {
			t.Errorf("%q uses a banned word", skipped.Problem)
		}
	}
	if _, err := folder.SavePage(ctx, name, "pages/ideas.md", "# Ideas\n", "", ActorYou, ""); err != nil {
		t.Fatalf("a save beside pictures put in by hand: %v", err)
	}
	if committed := testGit(t, dir, "ls-files", "pages"); !strings.Contains(committed, "Good.JPG") || strings.Contains(committed, "Fake") || strings.Contains(committed, "Huge") || strings.Contains(committed, "env") || strings.Contains(committed, "svg") {
		t.Fatalf("committed = %q", committed)
	}
	if err := os.Remove(filepath.Join(pages, "Good.JPG")); err != nil {
		t.Fatal(err)
	}
	if _, err := folder.SavePage(ctx, name, "pages/more.md", "# More\n", "", ActorYou, ""); err != nil {
		t.Fatal(err)
	}
	if committed := testGit(t, dir, "ls-files", "pages"); strings.Contains(committed, "Good.JPG") {
		t.Fatal("a picture taken out by hand is still in the notebook")
	}
	if _, err := folder.ReadPicture(ctx, name, "Good.JPG", 0, 10); !errors.Is(err, ErrPictureMissing) {
		t.Fatalf("read a picture that is gone: err = %v", err)
	}
}

func TestANotebookHoldsAtMost500PicturesAndStaysOpen(t *testing.T) {
	folder, name, dir := pictureFixture(t)
	for i := range MaxNotebookPictures - 1 {
		writeFile(t, filepath.Join(dir, "pages", "p"+pad3(i)+".png"), string(pngOf(20, pad3(i))))
	}
	mustAddPicture(t, folder, name, uploadOne, "Last.png", pngOf(50, "last"))
	if _, err := addPicture(t, folder, name, uploadTwo, "Extra.png", pngOf(50, "extra")); !errors.Is(err, ErrPicturesFull) {
		t.Fatalf("picture 501: err = %v", err)
	}
	if picture := mustAddPicture(t, folder, name, uploadTwo, "Last.png", pngOf(50, "last")); picture.File != "Last.png" {
		t.Fatalf("a picture that is there, in a full notebook = %q", picture.File)
	}
	writeFile(t, filepath.Join(dir, "pages", "by hand.png"), string(pngOf(50, "hand")))
	list, err := folder.ListPages(context.Background(), name)
	if err != nil || len(list.Pictures) != MaxNotebookPictures || len(list.Skipped) != 1 {
		t.Fatalf("pictures = %d skipped = %d err = %v", len(list.Pictures), len(list.Skipped), err)
	}

	// Pictures stop before the size at which the whole notebook can no longer be opened.
	root := t.TempDir()
	small := openFolder(t, root, Limits{MaxProjects: 10, MaxFiles: 1000, MaxBytes: 1 << 20})
	other := newNotebookForTest(t, small, "Small", "blank")
	for i := range 10 {
		if _, err = addPicture(t, small, other, fmt.Sprintf("%032x", i), fmt.Sprintf("p%d.png", i), pngOf(200<<10, fmt.Sprint(i))); err != nil {
			break
		}
	}
	if !errors.Is(err, ErrPicturesNoRoom) {
		t.Fatalf("a notebook with no room: err = %v", err)
	}
	if _, err := small.SavePage(context.Background(), other, "pages/ideas.md", "# Ideas\n", "", ActorYou, ""); err != nil {
		t.Fatalf("a save in a notebook with no room for pictures: %v", err)
	}
}

func folderFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}
