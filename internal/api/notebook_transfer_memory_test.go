package restapi

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// transferStore keeps only what a move needs to know, so that its steps are also tested without PostgreSQL.
type transferStore struct {
	restjobs.NoteStore
	home, origin string
	files        map[string]bool
	// failing is the step that fails once. With lost its work is done and only the answer fails.
	failing string
	lost    bool
	// other is true while another server moves a notebook.
	other bool
}

func (s *transferStore) step(name string, work func()) error {
	if s.failing != name {
		work()
		return nil
	}
	s.failing = ""
	if s.lost {
		work()
	}
	return errors.New("connection lost")
}
func (s *transferStore) LockNotebookMoves(context.Context) (func(), bool, error) {
	if err := s.step("lock", func() {}); err != nil || s.other {
		return nil, false, err
	}
	s.other = true
	return func() { s.other = false }, true, nil
}
func (s *transferStore) NotebookHomes(context.Context, ...string) ([]restjobs.NotebookHome, error) {
	if s.home == "" {
		return nil, nil
	}
	return []restjobs.NotebookHome{{Notebook: "plan", Title: "Plan", Copying: s.home != "database", Moved: s.home == "database", Worker: "worker-one"}}, nil
}
func (s *transferStore) GuardWorkerWrite(_ context.Context, _ string, enqueue func()) error {
	enqueue()
	return nil
}
func (s *transferStore) UnsavedNotes(context.Context, string) ([]string, error) { return nil, nil }
func (s *transferStore) WaitingNotes(context.Context, string) ([]string, error) { return nil, nil }
func (s *transferStore) BeginNotebookImport(context.Context, string, string, projectsfolder.MoveList) error {
	if s.home != "" {
		return restjobs.ErrNotebookExists
	}
	return s.step("begin", func() { s.home = "worker" })
}
func (s *transferStore) ReserveImportFile(_ context.Context, _, key string, _ projectsfolder.MoveItem) error {
	return s.step("reserve", func() { s.files[key] = true })
}
func (s *transferStore) ImportNotebookBatch(context.Context, string, projectsfolder.MoveList, int, map[int]string) error {
	return s.step("batch", func() {})
}
func (s *transferStore) FreezeNotebookImport(context.Context, string) error {
	return s.step("freeze", func() {})
}
func (s *transferStore) SwitchNotebookImport(_ context.Context, _ string, list projectsfolder.MoveList, _ map[int]string) error {
	return s.step("switch", func() { s.home, s.origin = "database", list.Head+":"+list.Fingerprint })
}
func (s *transferStore) ImportOrigin(context.Context, string) (string, error) {
	return s.origin, nil
}
func (s *transferStore) UnfinishedNotebookImports(context.Context) ([]string, error) {
	if s.home != "worker" {
		return nil, nil
	}
	return []string{"plan"}, nil
}
func (s *transferStore) AbortNotebookImport(context.Context, string) ([]string, error) {
	return s.leave(), nil
}

// leave gives the notebook back. Its row stays while files wait for the clean-up.
func (s *transferStore) leave() []string {
	s.home = ""
	if len(s.files) > 0 {
		s.home = "worker"
	}
	return slices.Collect(maps.Keys(s.files))
}
func (s *transferStore) FinishImportCleanup(context.Context, string) error {
	return s.step("cleanup", func() { s.home, s.files = "", map[string]bool{} })
}

func newMemoryTransfer(t *testing.T) (*transferFixture, *transferStore) {
	now := time.Now()
	store := &transferStore{files: map[string]bool{}}
	s := &noteServer{t: t, handler: notebookTestHandler(t, &now)}
	s.handler.notes = store
	x := newTransferOn(s)
	x.write("sources/menu.txt", "lunch")
	return x, store
}

// Every step of a move can fail. The notebook then has one clear home, and the next try works. Where files
// or a row were left behind, it works after the clean-up.
func TestNotebookTransferStepFails(t *testing.T) {
	for _, tt := range []struct {
		step, state, message string
		lost                 bool
	}{
		{step: "lock", state: "folder", message: moveDatabaseAway},
		{step: "begin", state: "folder", message: moveStopped},
		{step: "begin", lost: true, state: "copying", message: moveStopped},
		{step: "reserve", state: "folder", message: moveFileError},
		{step: "batch", state: "folder", message: moveStopped},
		{step: "freeze", state: "folder", message: moveStopped},
		{step: "switch", state: "folder", message: moveStopped},
		{step: "switch", lost: true, state: "database"},
	} {
		name := tt.step
		if tt.lost {
			name += ", answer lost"
		}
		t.Run(name, func(t *testing.T) {
			x, store := newMemoryTransfer(t)
			store.failing, store.lost = tt.step, tt.lost
			x.run(tt.state, tt.message)
			if store.failing != "" {
				t.Fatal("the step was never reached")
			}
			if tt.state == "database" {
				return
			}
			x.handler.recoverTransfers()
			if store.home != "" || len(store.files) != 0 {
				t.Fatalf("left behind: home %q, %d files", store.home, len(store.files))
			}
			x.run("database", "")
		})
	}
}

func TestNotebookTransferRefusals(t *testing.T) {
	x, _ := newMemoryTransfer(t)
	files := x.handler.config.FileStore
	x.handler.config.FileStore = nil
	x.run("folder", moveStorage)
	x.handler.config.FileStore = files
	x.alter = func(page *projectsfolder.MoveList) { page.Waiting = []string{"0123456789abcdef"} }
	x.run("folder", "Review the waiting changes first.")
	x.alter = func(page *projectsfolder.MoveList) { page.Fingerprint = "" }
	x.run("folder", moveUpdate)
	x.alter = nil
	x.run("database", "")
}
