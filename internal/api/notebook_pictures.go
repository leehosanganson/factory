package restapi

import (
	"archive/zip"
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// The Worker calls for the pictures beside a notebook's pages: add one in pieces, stop adding it, and read a piece.
const (
	notebookAddPictureKind   = "add_picture"
	notebookAbortPictureKind = "abort_picture"
	notebookReadPictureKind  = "read_picture"
)

const (
	// maxPictureReads is how many pieces of pictures are with the Worker at once, for the whole server. More would only
	// hold up what people type, because the Worker sends its answers one after another. Fewer would let the Worker rest
	// between two pieces.
	maxPictureReads = 4
	// pictureCacheBytes bounds the pictures kept in memory, for the whole server.
	pictureCacheBytes = 64 << 20
	// pictureFreshFor is how long a kept picture is shown without asking the Worker again. A picture that was changed or
	// removed in the folder is shown for no longer than this.
	pictureFreshFor = 30 * time.Second
	// pictureReadTries is how often a picture that changes while it is read is started again.
	pictureReadTries = 3
	// pictureSendTime is how long a browser may take to receive one picture.
	pictureSendTime = 2 * time.Minute
)

// pictureReadTimeout is how long everyone waits for one picture. It leaves an answer time to reach the browser. It is a
// variable so tests can shorten it.
var pictureReadTimeout = 25 * time.Second

const (
	pictureOutdatedMessage = "Factory's helper for this notebook is an older version, so it can't add or show pictures. Update it, or put the pictures in the notebook's pages folder."
	pictureChangedMessage  = "This picture is being changed. Try again in a moment."
)

var (
	errPictureChanged = &notebookCallError{code: "picture_changed", respond: func(w http.ResponseWriter) {
		writeError(w, http.StatusConflict, "notebook_busy", pictureChangedMessage)
	}}
	errPictureTimeout = &notebookCallError{code: "timeout", respond: func(w http.ResponseWriter) {
		writeError(w, http.StatusGatewayTimeout, "notebook_timeout", notebookTimeoutMessage)
	}}
	// errPictureAnswer is an answer from the Worker that can't be a picture it checked.
	errPictureAnswer = &notebookCallError{code: "picture_answer", respond: func(w http.ResponseWriter) {
		writeError(w, http.StatusInternalServerError, "notebook_failed", notebookFailedMessage)
	}}
)

// addPicture passes one piece of a picture the person adds to the Worker, or stops that picture. The piece is checked
// here so a bad one never reaches the Worker; the Worker checks the name, the kind and the size again as it writes.
func (h *Handler) addPicture(w http.ResponseWriter, r *http.Request, name string, caller restserver.Principal) {
	var input struct {
		Upload string `json:"upload"`
		File   string `json:"file"`
		Offset int64  `json:"offset"`
		Data   []byte `json:"data"`
		Done   bool   `json:"done"`
		Abort  bool   `json:"abort"`
	}
	if !decodeRemoteWorkerJSON(w, r, &input, maxNotebookRequestBytes) {
		return
	}
	if !projectsfolder.ValidSourceUploadID(input.Upload) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	if input.Abort {
		if input.File != "" || input.Offset != 0 || input.Data != nil || input.Done {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
		h.notebookCall(w, r, http.StatusOK, notebookAbortPictureKind, name, map[string]string{"upload": input.Upload})
		return
	}
	if !projectsfolder.ValidPictureName(input.File) {
		writeError(w, http.StatusBadRequest, "invalid_request", projectsfolder.ErrBadPictureName.Error())
		return
	}
	if input.Offset < 0 || len(input.Data) > projectsfolder.MaxPictureChunkBytes || len(input.Data) == 0 && !input.Done {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	if input.Offset > projectsfolder.MaxPictureBytes-int64(len(input.Data)) {
		writeError(w, http.StatusRequestEntityTooLarge, "picture_too_large", projectsfolder.ErrPictureTooLarge.Error())
		return
	}
	args := map[string]any{"upload": input.Upload, "file": input.File, "offset": input.Offset, "data": input.Data, "done": input.Done, "credits": h.pageCredits(caller.ID, "")}
	data, ok := h.awaitNotebookCall(w, r, notebookAddPictureKind, name, args)
	if !ok {
		return
	}
	var added projectsfolder.Picture
	if input.Done && json.Unmarshal(data, &added) == nil {
		// The name may have been another picture's a moment ago.
		h.pictures.forget(name, added.File)
	}
	writeNotebookAnswer(w, data)
}

// servePicture sends one picture. The caller was already found to have access to the notebook, and to the result.
func (h *Handler) servePicture(w http.ResponseWriter, r *http.Request, key pictureKey) {
	if !projectsfolder.ValidPictureName(key.file) {
		writeNotFound(w)
		return
	}
	data, err := h.pictures.get(r.Context(), key)
	var refusal *notebookCallError
	switch {
	case refusedAs(err, "not_found"):
		// The same words as for a notebook the caller may not open.
		writeNotFound(w)
		return
	case errors.As(err, &refusal):
		refusal.respond(w)
		return
	case err != nil:
		return // The request ended first.
	}
	w.Header().Set("Content-Type", projectsfolder.PictureContentType(key.file))
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("Content-Disposition", "inline")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	allowSlowReader(w)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// allowSlowReader gives the browser more than the server's usual time to receive what is written next.
func allowSlowReader(w http.ResponseWriter) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(pictureSendTime))
}

// pictureKey is one name in one notebook. With result, the short ID of a job, it is the picture as that job left it, or
// as the job found it when before is set.
type pictureKey struct {
	notebook, file, result string
	before                 bool
}

// keptPicture is a picture in memory. Its hash is the hash of data, and at seenAt or later the folder held it.
type keptPicture struct {
	key    pictureKey
	hash   string
	data   []byte
	seenAt time.Time
}

// pictureFlight is one picture being read, for everyone who asked for it meanwhile.
type pictureFlight struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiting int
	data    []byte
	err     error
}

// pictureReader reads pictures from the Worker in pieces, and keeps the last ones in memory. It knows nothing of who
// may see a picture: each request is checked before it gets here.
type pictureReader struct {
	call  func(ctx context.Context, kind, notebook string, args any) (json.RawMessage, error)
	now   func() time.Time
	slots chan struct{}
	limit int // of bytes kept

	mu      sync.Mutex
	kept    map[pictureKey]*list.Element
	recent  *list.List // of *keptPicture, the last used first
	bytes   int
	flights map[pictureKey]*pictureFlight
}

func newPictureReader(call func(context.Context, string, string, any) (json.RawMessage, error)) *pictureReader {
	return &pictureReader{
		call: call, now: time.Now, slots: make(chan struct{}, maxPictureReads), limit: pictureCacheBytes,
		kept: map[pictureKey]*list.Element{}, recent: list.New(), flights: map[pictureKey]*pictureFlight{},
	}
}

// get returns a picture from memory when the folder held it a moment ago. Otherwise it asks the Worker, once for
// everyone who asks at the same time. It returns a *notebookCallError, or ctx's error when ctx ended first.
func (p *pictureReader) get(ctx context.Context, key pictureKey) ([]byte, error) {
	p.mu.Lock()
	if element := p.kept[key]; element != nil {
		if picture := element.Value.(*keptPicture); p.now().Sub(picture.seenAt) < pictureFreshFor {
			p.recent.MoveToFront(element)
			p.mu.Unlock()
			return picture.data, nil
		}
	}
	flight := p.flights[key]
	if flight == nil {
		// The person who asked first may leave while others still wait.
		reading, cancel := context.WithTimeout(context.WithoutCancel(ctx), pictureReadTimeout)
		flight = &pictureFlight{done: make(chan struct{}), cancel: cancel}
		p.flights[key] = flight
		go p.fly(reading, key, flight)
	}
	flight.waiting++
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if flight.waiting--; flight.waiting == 0 {
			flight.cancel()
			if p.flights[key] == flight {
				delete(p.flights, key)
			}
		}
	}()
	select {
	case <-flight.done:
		return flight.data, flight.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// fly reads one picture for its flight, and keeps it.
func (p *pictureReader) fly(ctx context.Context, key pictureKey, flight *pictureFlight) {
	asked := p.now()
	picture, err := p.current(ctx, key)
	p.mu.Lock()
	defer p.mu.Unlock()
	if err == nil {
		flight.data = picture.data
	}
	flight.err = err
	close(flight.done)
	if p.flights[key] != flight {
		return // Everyone left, or the name got another picture meanwhile.
	}
	delete(p.flights, key)
	p.dropLocked(key)
	if err != nil {
		return
	}
	p.kept[key] = p.recent.PushFront(&keptPicture{key: key, hash: picture.hash, data: picture.data, seenAt: asked})
	p.bytes += len(picture.data)
	for p.bytes > p.limit {
		p.dropLocked(p.recent.Back().Value.(*keptPicture).key)
	}
}

// current returns the kept picture when the folder still holds it, and otherwise reads it.
func (p *pictureReader) current(ctx context.Context, key pictureKey) (*keptPicture, error) {
	p.mu.Lock()
	var kept *keptPicture
	if element := p.kept[key]; element != nil {
		kept = element.Value.(*keptPicture)
	}
	p.mu.Unlock()
	if kept != nil {
		var piece projectsfolder.PicturePiece
		err := p.inTurn(ctx, func() (err error) {
			piece, err = p.piece(ctx, key, 0, 0)
			return err
		})
		if err != nil {
			return nil, pictureReadError(err)
		}
		if piece.Hash == kept.hash {
			return kept, nil
		}
	}
	data, hash, err := p.read(ctx, key)
	if err != nil {
		return nil, err
	}
	return &keptPicture{hash: hash, data: data}, nil
}

func (p *pictureReader) dropLocked(key pictureKey) {
	if element := p.kept[key]; element != nil {
		p.bytes -= len(element.Value.(*keptPicture).data)
		p.recent.Remove(element)
		delete(p.kept, key)
	}
}

// forget drops what is kept under a name, and what is being read under it.
func (p *pictureReader) forget(notebook, file string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	key := pictureKey{notebook: notebook, file: file}
	p.dropLocked(key)
	delete(p.flights, key)
}

// read reads a whole picture from the Worker and keeps nothing. It starts again when the picture changes meanwhile.
func (p *pictureReader) read(ctx context.Context, key pictureKey) (data []byte, hash string, err error) {
	for range pictureReadTries {
		if data, hash, err = p.readOnce(ctx, key); !errors.Is(err, errPictureChanged) {
			break
		}
	}
	return data, hash, err
}

// readOnce asks for several pieces at once. All must be cut from the same picture.
func (p *pictureReader) readOnce(ctx context.Context, key pictureKey) ([]byte, string, error) {
	reading, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	var (
		mu      sync.Mutex
		whole   projectsfolder.PicturePiece
		started bool
		next    int64
	)
	// take returns where the next piece starts. The first answer tells how many there are.
	take := func() (offset int64, more bool) {
		mu.Lock()
		defer mu.Unlock()
		if next >= projectsfolder.MaxPictureBytes || started && next >= whole.Size {
			return 0, false
		}
		offset = next
		next += projectsfolder.MaxPictureReadBytes
		return offset, true
	}
	put := func(offset int64, piece projectsfolder.PicturePiece) error {
		mu.Lock()
		defer mu.Unlock()
		if !started {
			started = true
			whole = projectsfolder.PicturePiece{Size: piece.Size, Hash: piece.Hash, Data: make([]byte, piece.Size)}
		}
		if piece.Size != whole.Size || piece.Hash != whole.Hash {
			return errPictureChanged
		}
		if int64(len(piece.Data)) != max(0, min(projectsfolder.MaxPictureReadBytes, whole.Size-offset)) {
			return errPictureAnswer
		}
		if len(piece.Data) > 0 {
			copy(whole.Data[offset:], piece.Data)
		}
		return nil
	}
	var asking sync.WaitGroup
	for range maxPictureReads {
		asking.Go(func() {
			more := true
			for more {
				err := p.inTurn(reading, func() error {
					var offset int64
					if offset, more = take(); !more {
						return nil
					}
					piece, err := p.piece(reading, key, offset, projectsfolder.MaxPictureReadBytes)
					if err != nil {
						return err
					}
					return put(offset, piece)
				})
				if err != nil {
					stop(err)
					return
				}
			}
		})
	}
	asking.Wait()
	if err := context.Cause(reading); err != nil {
		return nil, "", pictureReadError(err)
	}
	if sum := sha256.Sum256(whole.Data); hex.EncodeToString(sum[:]) != whole.Hash || !projectsfolder.PictureMatchesName(whole.Data, key.file) {
		return nil, "", errPictureAnswer
	}
	return whole.Data, whole.Hash, nil
}

// inTurn runs ask when fewer than maxPictureReads others do.
func (p *pictureReader) inTurn(ctx context.Context, ask func() error) error {
	select {
	case p.slots <- struct{}{}:
		defer func() { <-p.slots }()
		return ask()
	case <-ctx.Done():
		return ctx.Err()
	}
}

// piece asks the Worker for one piece. A limit of 0 asks only for the size and the hash.
func (p *pictureReader) piece(ctx context.Context, key pictureKey, offset int64, limit int) (projectsfolder.PicturePiece, error) {
	args := map[string]any{"file": key.file, "offset": offset, "limit": limit}
	if key.result != "" {
		args["short_id"], args["before"] = key.result, key.before
	}
	answer, err := p.call(ctx, notebookReadPictureKind, key.notebook, args)
	if err != nil {
		return projectsfolder.PicturePiece{}, err
	}
	var piece projectsfolder.PicturePiece
	if json.Unmarshal(answer, &piece) != nil || piece.Size < 1 || piece.Size > projectsfolder.MaxPictureBytes || !sha256HexPattern.MatchString(piece.Hash) {
		return projectsfolder.PicturePiece{}, errPictureAnswer
	}
	return piece, nil
}

func pictureReadError(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return errPictureTimeout
	}
	return err
}

const (
	// zipPicturesAhead is how many pictures of a download are read while an earlier one is sent, so at most this many
	// more are in memory.
	zipPicturesAhead = 3
	// zipLeftOutFile is in a download that misses pictures.
	zipLeftOutFile = "Pictures left out.txt"
)

// zipPictures adds the pictures to a notebook's zip, a few at a time. They are not kept in memory afterwards, so a
// download does not push out what people look at. A picture that can't be read is named in a text file in the zip. Once
// the Worker stops answering, the rest is named there too. It returns an error when the browser left.
func (h *Handler) zipPictures(ctx context.Context, w http.ResponseWriter, archive *zip.Writer, notebook string, pictures []projectsfolder.Picture) error {
	ctx, stop := context.WithCancel(ctx)
	var reading sync.WaitGroup
	defer reading.Wait()
	defer stop()
	type read struct {
		file string
		data []byte
		err  error
	}
	reads := make(chan chan read, zipPicturesAhead-1)
	reading.Go(func() {
		defer close(reads)
		for _, picture := range pictures {
			one := make(chan read, 1)
			select {
			case reads <- one:
			case <-ctx.Done():
				return
			}
			reading.Go(func() {
				if !projectsfolder.ValidPictureName(picture.File) {
					one <- read{file: picture.File, err: errPictureAnswer}
					return
				}
				ctx, cancel := context.WithTimeout(ctx, pictureReadTimeout)
				defer cancel()
				data, _, err := h.pictures.read(ctx, pictureKey{notebook: notebook, file: picture.File})
				one <- read{picture.File, data, err}
			})
		}
	})
	var leftOut []string
	sent := 0
	for one := range reads {
		picture := <-one
		if ctx.Err() != nil {
			return ctx.Err()
		}
		sent++
		if picture.err != nil {
			leftOut = append(leftOut, picture.file)
			if !onePictureFailed(picture.err) {
				break
			}
			continue
		}
		allowSlowReader(w)
		// A picture is already as small as it gets.
		if err := writeZipEntry(archive, picture.file, zip.Store, time.Time{}, picture.data); err != nil {
			return err
		}
	}
	for _, picture := range pictures[sent:] {
		leftOut = append(leftOut, picture.File)
	}
	if len(leftOut) == 0 {
		return nil
	}
	allowSlowReader(w)
	return writeZipEntry(archive, zipLeftOutFile, zip.Deflate, time.Time{}, []byte("Factory could not read these pictures, so they are not in this download:\n\n"+strings.Join(leftOut, "\n")+"\n"))
}

// onePictureFailed reports whether only this picture can't be read, so the next one may still be.
func onePictureFailed(err error) bool {
	for _, code := range []string{"not_found", "invalid", "unsupported", "picture_too_large", errPictureChanged.code, errPictureAnswer.code} {
		if refusedAs(err, code) {
			return true
		}
	}
	return false
}
