package restapi

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

const (
	pngHead      = "\x89PNG\r\n\x1a\n"
	planPictures = "/v1/folder/notebooks/plan/pictures"
)

// testPicture is a file that starts as a PNG does, filled with mark.
func testPicture(size int, mark byte) []byte {
	return append([]byte(pngHead), bytes.Repeat([]byte{mark}, size-len(pngHead))...)
}

// pictureWorker answers picture calls from files, as the Worker does.
type pictureWorker struct {
	mu    sync.Mutex
	files map[string][]byte
	page  string // the text of every page
	// before runs ahead of each answer, with the lock held.
	before func(kind string, offset int64)
	// silent is a Worker that takes calls and answers none.
	silent bool
	reads  int // of pieces
	looks  int // for only the size and the hash
	most   int // reads in one delivery
}

type pictureArgs struct {
	ShortID string `json:"short_id"`
	Before  bool   `json:"before"`
	File    string `json:"file"`
	Offset  int64  `json:"offset"`
	Limit   int    `json:"limit"`
}

func (p *pictureWorker) answer(op notebookOpDeliver) notebookResultDTO {
	p.mu.Lock()
	defer p.mu.Unlock()
	var args pictureArgs
	_ = json.Unmarshal(op.Args, &args)
	if p.before != nil {
		p.before(op.Kind, args.Offset)
	}
	if p.silent {
		return notebookResultDTO{}
	}
	result := notebookResultDTO{ID: op.ID, OK: true, Message: "Done."}
	var answer any
	switch op.Kind {
	case notebookReadPictureKind:
		if args.Limit == 0 {
			p.looks++
		} else {
			p.reads++
		}
		// The pictures of a result are kept under its short ID and side, as "1234abcd/after/a.png".
		from, side := args.File, "/after/"
		if args.Before {
			side = "/before/"
		}
		if args.ShortID != "" {
			from = args.ShortID + side + args.File
		}
		data, found := p.files[from]
		if !found {
			return notebookResultDTO{ID: op.ID, Code: "not_found", Message: projectsfolder.ErrPictureMissing.Error()}
		}
		sum := sha256.Sum256(data)
		start := min(args.Offset, int64(len(data)))
		answer = map[string]any{"size": len(data), "hash": hex.EncodeToString(sum[:]), "data": data[start:min(start+int64(args.Limit), int64(len(data)))]}
	case "read_page":
		answer = map[string]any{"page": map[string]string{"file": "plan.md", "title": "Kitchen"}, "content": p.page}
	case "export_pages":
		answer = map[string]any{"pages": []map[string]string{{"file": "plan.md", "content": "![Kitchen](Kitchen.png)"}}}
	case "list_pages":
		pictures := []projectsfolder.Picture{}
		for _, file := range []string{"Bath.png", "Gone.png", "Kitchen.png", "Loft.png"} {
			if data, found := p.files[file]; found || file == "Gone.png" {
				pictures = append(pictures, projectsfolder.Picture{File: file, Size: int64(len(data))})
			}
		}
		answer = map[string]any{"pages": []any{}, "pictures": pictures}
	default:
		answer = map[string]any{"file": args.File, "size": 1}
	}
	result.Data, _ = json.Marshal(answer)
	return result
}

// serve runs the Worker until the test ends or stop is called. Each sync carries one answer, as the real one does.
func (p *pictureWorker) serve(t *testing.T, handler *Handler) (stop func()) {
	t.Helper()
	done, ended := make(chan struct{}), make(chan struct{})
	first := notebookWorkerSync(handler).Ops
	go func() {
		defer close(ended)
		var pending []notebookResultDTO
		for ops := first; ; ops = nil {
			select {
			case <-done:
				return
			default:
			}
			var send []notebookResultDTO
			if len(pending) > 0 {
				send, pending = pending[:1], pending[1:]
			}
			reads := 0
			for _, op := range append(ops, notebookWorkerSync(handler, send...).Ops...) {
				if op.Kind == notebookReadPictureKind {
					reads++
				}
				if result := p.answer(op); result.ID != "" {
					pending = append(pending, result)
				}
			}
			p.mu.Lock()
			p.most = max(p.most, reads)
			p.mu.Unlock()
			if len(pending) == 0 {
				time.Sleep(time.Millisecond)
			}
		}
	}()
	stop = sync.OnceFunc(func() { close(done); <-ended })
	t.Cleanup(stop)
	return stop
}

func (p *pictureWorker) put(file string, data []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if data == nil {
		delete(p.files, file)
		return
	}
	p.files[file] = data
}

func (p *pictureWorker) counts() (reads, looks int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.reads, p.looks
}

func pictureTestHandler(t *testing.T, files map[string][]byte) (*Handler, *pictureWorker) {
	t.Helper()
	handler := sourcesTestHandler(t)
	return handler, &pictureWorker{files: files}
}

func getPicture(handler *Handler, file string) *httptest.ResponseRecorder {
	return operatorRequest(handler, http.MethodGet, planPictures+"/"+file, "")
}

// One name can be three pictures: the notebook's, and the one a result found and left.
func TestAResultsPicturesAreItsOwn(t *testing.T) {
	handler, worker := pictureTestHandler(t, map[string][]byte{"Plan.png": testPicture(100, 'n')})
	result := finishedNotebookJob(t, handler, "result-job", "plan", "Draw the plan")
	large := testPicture(projectsfolder.MaxPictureReadBytes+500, 'a')
	worker.put(result[:8]+"/before/Plan.png", testPicture(100, 'b'))
	worker.put(result[:8]+"/after/Plan.png", large)
	worker.serve(t, handler)
	for range 2 {
		for path, want := range map[string][]byte{
			planPictures + "/Plan.png": testPicture(100, 'n'),
			"/v1/folder/notebooks/plan/results/" + result + "/pictures/before/Plan.png": testPicture(100, 'b'),
			"/v1/folder/notebooks/plan/results/" + result + "/pictures/after/Plan.png":  large,
		} {
			response := operatorRequest(handler, http.MethodGet, path, "")
			if response.Code != http.StatusOK || !bytes.Equal(response.Body.Bytes(), want) || response.Header().Get("Content-Type") != "image/png" {
				t.Fatalf("%s = %d, %d bytes", path, response.Code, response.Body.Len())
			}
		}
	}
	if missing := operatorRequest(handler, http.MethodGet, "/v1/folder/notebooks/plan/results/"+result+"/pictures/after/Gone.png", ""); missing.Code != http.StatusNotFound {
		t.Errorf("a picture the result does not have = %d", missing.Code)
	}
}

func TestPictureIsReadInPiecesAndKeptForAShortTime(t *testing.T) {
	picture := testPicture(3*projectsfolder.MaxPictureReadBytes+17, 'a')
	handler, worker := pictureTestHandler(t, map[string][]byte{"Kitchen plan.png": picture})
	now := time.Now()
	handler.pictures.now = func() time.Time { return now }
	worker.serve(t, handler)

	response := getPicture(handler, "Kitchen%20plan.png")
	if response.Code != http.StatusOK || !bytes.Equal(response.Body.Bytes(), picture) {
		t.Fatalf("status %d, %d bytes, want the picture of %d bytes", response.Code, response.Body.Len(), len(picture))
	}
	for header, want := range map[string]string{
		"Content-Type": "image/png", "Content-Length": fmt.Sprint(len(picture)), "X-Content-Type-Options": "nosniff",
		"Content-Disposition": "inline", "Cache-Control": "no-store", "Content-Security-Policy": "sandbox; default-src 'none'",
	} {
		if got := response.Header().Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
	if reads, looks := worker.counts(); reads != 4 || looks != 0 {
		t.Errorf("%d reads and %d looks, want 4 pieces", reads, looks)
	}
	worker.mu.Lock()
	if worker.most < 2 {
		t.Error("the pieces were asked for one after another")
	}
	worker.mu.Unlock()

	now = now.Add(pictureFreshFor - time.Second)
	getPicture(handler, "Kitchen%20plan.png")
	if reads, looks := worker.counts(); reads != 4 || looks != 0 {
		t.Errorf("the same picture a moment later: %d reads, %d looks", reads, looks)
	}
	now = now.Add(2 * time.Second)
	if response := getPicture(handler, "Kitchen%20plan.png"); !bytes.Equal(response.Body.Bytes(), picture) {
		t.Errorf("the same picture later = %d", response.Code)
	}
	if reads, looks := worker.counts(); reads != 4 || looks != 1 {
		t.Errorf("the same picture later: %d reads, %d looks, want only a look", reads, looks)
	}

	other := testPicture(100, 'b')
	worker.put("Kitchen plan.png", other)
	now = now.Add(pictureFreshFor)
	if response := getPicture(handler, "Kitchen%20plan.png"); !bytes.Equal(response.Body.Bytes(), other) {
		t.Errorf("a replaced picture is still shown")
	}
	worker.put("Kitchen plan.png", nil)
	now = now.Add(pictureFreshFor)
	gone := getPicture(handler, "Kitchen%20plan.png")
	closed := operatorRequest(handler, http.MethodGet, "/v1/folder/notebooks/other/pictures/Kitchen%20plan.png", "")
	if gone.Code != http.StatusNotFound || closed.Code != http.StatusNotFound || gone.Body.String() != closed.Body.String() {
		t.Errorf("a removed picture = %d %s, a notebook that is not there = %d %s", gone.Code, gone.Body, closed.Code, closed.Body)
	}
	if handler.pictures.bytes != 0 || handler.pictures.recent.Len() != 0 {
		t.Errorf("a removed picture still takes %d bytes", handler.pictures.bytes)
	}
}

func TestManyPeopleReadOnePictureOnce(t *testing.T) {
	picture := testPicture(projectsfolder.MaxPictureReadBytes+1, 'a')
	handler, worker := pictureTestHandler(t, map[string][]byte{"a.png": picture})
	notebookWorkerSync(handler)
	var people sync.WaitGroup
	for range 30 {
		people.Go(func() {
			if response := getPicture(handler, "a.png"); !bytes.Equal(response.Body.Bytes(), picture) {
				t.Errorf("status = %d", response.Code)
			}
		})
	}
	waitUntil(t, func() bool {
		handler.pictures.mu.Lock()
		defer handler.pictures.mu.Unlock()
		flight := handler.pictures.flights[pictureKey{notebook: "plan", file: "a.png"}]
		return flight != nil && flight.waiting == 30
	})
	worker.serve(t, handler)
	people.Wait()
	// The size is unknown until the first answer, so up to maxPictureReads pieces are asked for.
	if reads, _ := worker.counts(); reads > maxPictureReads {
		t.Errorf("30 people caused %d reads", reads)
	}
}

func waitUntil(t *testing.T, ready func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ready(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("it did not happen in time")
		}
	}
}

// One person who closes the page does not stop the picture for the others, and the last one does.
func TestLeavingAPictureThatIsBeingRead(t *testing.T) {
	handler, worker := pictureTestHandler(t, map[string][]byte{"a.png": testPicture(100, 'a')})
	notebookWorkerSync(handler)
	ask := func() (leave func(), answered chan int) {
		request := httptest.NewRequest(http.MethodGet, planPictures+"/a.png", nil)
		ctx, cancel := context.WithCancel(request.Context())
		answered = make(chan int, 1)
		go func() {
			response := httptest.NewRecorder()
			handler.ServeAsDashboardOperator(response, request.WithContext(ctx))
			answered <- response.Body.Len()
		}()
		return cancel, answered
	}
	waiting := func(want int) {
		t.Helper()
		waitUntil(t, func() bool {
			handler.pictures.mu.Lock()
			defer handler.pictures.mu.Unlock()
			flight := handler.pictures.flights[pictureKey{notebook: "plan", file: "a.png"}]
			return want == 0 && flight == nil || flight != nil && flight.waiting == want
		})
	}
	firstLeaves, first := ask()
	waiting(1)
	secondLeaves, second := ask()
	waiting(2)
	firstLeaves()
	<-first
	waiting(1)
	secondLeaves()
	<-second
	waiting(0)
	waitUntil(t, func() bool { return len(handler.pictures.slots) == 0 })
	if left := len(notebookWorkerSync(handler).Ops); left != 0 {
		t.Errorf("%d calls are left after everyone left", left)
	}
	_, third := ask()
	worker.serve(t, handler)
	if size := <-third; size != 100 {
		t.Errorf("the next person got %d bytes", size)
	}
}

func TestPictureThatChangesWhileItIsRead(t *testing.T) {
	first, second := testPicture(3*projectsfolder.MaxPictureReadBytes, 'a'), testPicture(3*projectsfolder.MaxPictureReadBytes+5, 'b')
	handler, worker := pictureTestHandler(t, map[string][]byte{"a.png": first})
	worker.before = func(_ string, offset int64) {
		if offset > 0 {
			worker.files["a.png"] = second
		}
	}
	worker.serve(t, handler)
	if response := getPicture(handler, "a.png"); response.Code != http.StatusOK || !bytes.Equal(response.Body.Bytes(), second) {
		t.Fatalf("status %d, %d bytes, want the whole new picture", response.Code, response.Body.Len())
	}

	// One that never holds still is refused, and is not kept.
	turn := byte(0)
	worker.mu.Lock()
	worker.files["b.png"] = first
	worker.before = func(string, int64) { turn++; worker.files["b.png"] = testPicture(len(first), turn) }
	worker.mu.Unlock()
	assertError(t, getPicture(handler, "b.png"), http.StatusConflict, "notebook_busy")
	if len(handler.pictures.kept) != 1 {
		t.Errorf("%d pictures are kept, want only the whole one", len(handler.pictures.kept))
	}
}

// Whatever a Worker answers, a browser only gets a picture of the kind its name says.
func TestPictureAnswersAreChecked(t *testing.T) {
	handler, worker := pictureTestHandler(t, map[string][]byte{
		"page.png": []byte("<html><script>alert(1)</script></html>"), "drawing.png": []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`),
		"photo.jpg": testPicture(50, 'a'), "empty.png": {}, "large.png": testPicture(projectsfolder.MaxPictureBytes+1, 'a'),
	})
	worker.serve(t, handler)
	for file := range worker.files {
		assertError(t, getPicture(handler, file), http.StatusInternalServerError, "notebook_failed")
	}
	reads, _ := worker.counts()
	for _, file := range []string{"drawing.svg", "plan.md", ".hidden.png", "-rf.png", "a.png.html", "Cafe%CC%81.png", "%2E%2E%2Fa.png", "..", "a%2Fb.png"} {
		if response := getPicture(handler, file); response.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d", file, response.Code)
		}
	}
	if after, _ := worker.counts(); after != reads {
		t.Error("a name that is no picture's reached the Worker")
	}
}

func TestOldWorkerHasNoPictures(t *testing.T) {
	handler := sourcesTestHandler(t)
	notebookWorkerSync(handler)
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, planPictures + "/a.png", ""},
		{http.MethodPost, planPictures, uploadBody("a.png", 0, []byte(pngHead), true)},
		{http.MethodPost, planPictures, `{"upload":"` + strings.Repeat("a", 32) + `","abort":true}`},
	} {
		answered := make(chan *httptest.ResponseRecorder, 1)
		go func() { answered <- operatorRequest(handler, tc.method, tc.path, tc.body) }()
		var response *httptest.ResponseRecorder
		var results []notebookResultDTO
		waitUntil(t, func() bool {
			ops := notebookWorkerSync(handler, results...).Ops
			results = nil
			for _, op := range ops {
				results = append(results, notebookResultDTO{ID: op.ID, Code: "invalid", Message: notebookKindUnknownMessage})
			}
			select {
			case response = <-answered:
				return true
			default:
				return false
			}
		})
		assertError(t, response, http.StatusBadRequest, "worker_outdated")
	}
}

// Pictures nobody has answered yet take no place of a page, and go to the Worker behind it.
func TestPicturesNeverKeepAPageWaiting(t *testing.T) {
	handler := sourcesTestHandler(t)
	notebookWorkerSync(handler)
	var people sync.WaitGroup
	for i := range 100 {
		people.Go(func() { getPicture(handler, fmt.Sprintf("p%d.png", i)) })
	}
	waitUntil(t, func() bool {
		return len(handler.pictures.slots) == maxPictureReads && waitingCalls(handler) == maxPictureReads
	})
	for i := range maxNotebookOpsPerNotebook {
		if _, err := handler.notebooks.enqueue("save_page", "plan", json.RawMessage("{}")); err != nil {
			t.Fatalf("save %d: %v", i, err)
		}
	}
	ops := notebookWorkerSync(handler).Ops
	if len(ops) != maxNotebookOpsPerNotebook+maxPictureReads {
		t.Fatalf("%d calls were handed over", len(ops))
	}
	for i, op := range ops {
		if (op.Kind == "save_page") != (i < maxNotebookOpsPerNotebook) {
			t.Fatalf("call %d is %s", i, op.Kind)
		}
	}
	// Someone who reads the queue directly is held to the same number.
	if _, err := handler.notebooks.enqueue(notebookReadPictureKind, "other", json.RawMessage("{}")); err != errNotebookBusy {
		t.Errorf("a fifth piece at once: err = %v", err)
	}
	stop := (&pictureWorker{files: map[string][]byte{}}).serve(t, handler)
	defer stop()
	for _, op := range ops {
		notebookWorkerSync(handler, notebookResultDTO{ID: op.ID, Code: "not_found"})
	}
	people.Wait()
}

func waitingCalls(handler *Handler) int {
	handler.notebooks.mu.Lock()
	defer handler.notebooks.mu.Unlock()
	return len(handler.notebooks.ops)
}

func TestKeptPicturesStayWithinTheLimit(t *testing.T) {
	handler, worker := pictureTestHandler(t, map[string][]byte{})
	const size = 9 << 10
	handler.pictures.limit = 64 << 10
	for i := range 9 {
		worker.files[fmt.Sprintf("p%d.png", i)] = testPicture(size, byte('a'+i))
	}
	worker.serve(t, handler)
	for i := range 9 {
		if response := getPicture(handler, fmt.Sprintf("p%d.png", i)); response.Body.Len() != size {
			t.Fatalf("picture %d = %d", i, response.Code)
		}
		getPicture(handler, "p0.png")
		if handler.pictures.bytes > handler.pictures.limit || handler.pictures.bytes != size*len(handler.pictures.kept) {
			t.Fatalf("%d bytes are kept for %d pictures", handler.pictures.bytes, len(handler.pictures.kept))
		}
	}
	reads, _ := worker.counts()
	getPicture(handler, "p0.png")
	getPicture(handler, "p8.png")
	if after, _ := worker.counts(); after != reads {
		t.Error("the last pictures are not kept")
	}
}

func TestAddPictureChecksEachPiece(t *testing.T) {
	handler := sourcesTestHandler(t)
	notebookWorkerSync(handler)
	upload := strings.Repeat("a", 32)
	for body, want := range map[string]struct {
		status int
		code   string
	}{
		uploadBody("a.svg", 0, []byte("x"), true):                                         {400, "invalid_request"},
		uploadBody("a.md", 0, []byte("x"), true):                                          {400, "invalid_request"},
		uploadBody("../a.png", 0, []byte("x"), true):                                      {400, "invalid_request"},
		uploadBody(".a.png", 0, []byte("x"), true):                                        {400, "invalid_request"},
		uploadBody("a/b.png", 0, []byte("x"), true):                                       {400, "invalid_request"},
		uploadBody("a.png", -1, []byte("x"), true):                                        {400, "invalid_request"},
		uploadBody("a.png", 0, nil, false):                                                {400, "invalid_request"},
		uploadBody("a.png", 0, make([]byte, 256<<10+1), true):                             {400, "invalid_request"},
		uploadBody("a.png", projectsfolder.MaxPictureBytes, []byte("x"), true):            {413, "picture_too_large"},
		`{"upload":"x","file":"a.png","offset":0,"data":"eA==","done":true}`:              {400, "invalid_request"},
		`{"upload":"` + upload + `","abort":true,"file":"a.png"}`:                         {400, "invalid_request"},
		`{"upload":"` + upload + `","file":"a.png","offset":0,"data":"eA==","where":"/"}`: {400, "invalid_request"},
	} {
		assertError(t, operatorRequest(handler, http.MethodPost, planPictures, body), want.status, want.code)
	}
	if waiting := waitingCalls(handler); waiting != 0 {
		t.Fatalf("%d refused pieces reached the Worker", waiting)
	}

	add := func(body string, result notebookResultDTO) (*httptest.ResponseRecorder, notebookOpDeliver) {
		return historyAnswer(t, handler, http.MethodPost, planPictures, body, result)
	}
	response, call := add(uploadBody("Plan.PNG", 0, []byte(pngHead), true), notebookResultDTO{OK: true, Data: json.RawMessage(`{"file":"Plan 2.png","size":8}`)})
	if response.Code != http.StatusOK || strings.TrimSpace(response.Body.String()) != `{"file":"Plan 2.png","size":8}` {
		t.Errorf("status = %d %s", response.Code, response.Body)
	}
	var args struct {
		File, Data, Credits string
		Done                bool
	}
	if json.Unmarshal(call.Args, &args) != nil || call.Kind != notebookAddPictureKind || args.File != "Plan.PNG" || args.Data != base64.StdEncoding.EncodeToString([]byte(pngHead)) || !args.Done || args.Credits != handler.pageCredits(handler.config.DashboardOperatorID, "") {
		t.Errorf("the Worker got %s %s", call.Kind, call.Args)
	}
	if response, call = add(`{"upload":"`+upload+`","abort":true}`, notebookResultDTO{OK: true, Data: json.RawMessage(`{"aborted":true}`)}); response.Code != http.StatusOK || call.Kind != notebookAbortPictureKind || string(call.Args) != `{"upload":"`+upload+`"}` {
		t.Errorf("abort = %d %s, call %s %s", response.Code, response.Body, call.Kind, call.Args)
	}
	for code, want := range map[string]struct {
		status int
		code   string
	}{
		"invalid": {400, "invalid_request"}, "picture_too_large": {413, "picture_too_large"}, "notebook_full": {409, "notebook_full"},
		"upload_lost": {409, "upload_lost"}, "uploads_busy": {409, "notebook_busy"},
	} {
		response, _ := add(uploadBody("a.png", 0, []byte("x"), true), notebookResultDTO{Code: code, Message: "It did not work."})
		assertError(t, response, want.status, want.code)
	}
}

// Someone removes a picture in the folder and adds another under the same name. They see theirs at once.
func TestAddedPictureIsShownAtOnce(t *testing.T) {
	handler, worker := pictureTestHandler(t, map[string][]byte{"a.png": testPicture(100, 'a')})
	worker.serve(t, handler)
	getPicture(handler, "a.png")
	mine := testPicture(100, 'b')
	worker.put("a.png", mine)
	if response := operatorRequest(handler, http.MethodPost, planPictures, uploadBody("a.png", 0, mine, true)); response.Code != http.StatusOK {
		t.Fatalf("add = %d %s", response.Code, response.Body)
	}
	if response := getPicture(handler, "a.png"); !bytes.Equal(response.Body.Bytes(), mine) {
		t.Error("the picture that was there before is still shown")
	}
}

func zipFiles(t *testing.T, response *httptest.ResponseRecorder) map[string]string {
	t.Helper()
	body := response.Body.Bytes()
	reader, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatalf("status %d, the download is not a zip: %v", response.Code, err)
	}
	files := map[string]string{}
	for _, file := range reader.File {
		entry, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(entry)
		if err != nil {
			t.Fatal(err)
		}
		if _, twice := files[file.Name]; twice {
			t.Errorf("%s is in the zip twice", file.Name)
		}
		files[file.Name] = string(data)
	}
	return files
}

func TestNotebookDownloadHoldsThePictures(t *testing.T) {
	bath, kitchen, loft := testPicture(projectsfolder.MaxPictureReadBytes+9, 'b'), testPicture(200, 'k'), testPicture(300, 'l')
	handler, worker := pictureTestHandler(t, map[string][]byte{"Bath.png": bath, "Kitchen.png": kitchen, "Loft.png": loft})
	worker.serve(t, handler)
	const download = "/v1/folder/notebooks/plan/download"
	files := zipFiles(t, operatorRequest(handler, http.MethodGet, download, ""))
	if len(files) != 5 || files["plan.md"] != "![Kitchen](Kitchen.png)" || files["Bath.png"] != string(bath) || files["Kitchen.png"] != string(kitchen) || files["Loft.png"] != string(loft) {
		t.Errorf("the zip holds %d files", len(files))
	}
	if left := files[zipLeftOutFile]; !strings.HasSuffix(left, ":\n\nGone.png\n") {
		t.Errorf("left out = %q", left)
	}
	if len(handler.pictures.kept) != 0 {
		t.Error("a download pushed out the pictures people look at")
	}

	// The Worker stops in the middle. The pages still arrive, and the zip names what is missing.
	saved := notebookWaitTimeout
	notebookWaitTimeout = 200 * time.Millisecond
	t.Cleanup(func() { notebookWaitTimeout = saved })
	worker.put("Kitchen.png", testPicture(5*projectsfolder.MaxPictureReadBytes, 'k'))
	worker.mu.Lock()
	worker.before = func(kind string, offset int64) {
		worker.silent = worker.silent || kind == notebookReadPictureKind && offset == 4*projectsfolder.MaxPictureReadBytes
	}
	worker.mu.Unlock()
	files = zipFiles(t, operatorRequest(handler, http.MethodGet, download, ""))
	left := files[zipLeftOutFile]
	if files["plan.md"] == "" || files["Kitchen.png"] != "" || !strings.HasSuffix(left, "\nKitchen.png\nLoft.png\n") || (files["Bath.png"] == "") != strings.Contains(left, "Bath.png") {
		t.Errorf("after the Worker stopped, left out = %q", left)
	}
}
