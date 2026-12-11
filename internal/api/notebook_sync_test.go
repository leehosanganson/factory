package restapi

import (
	"encoding/json"
	"testing"
	"time"
)

// notebookSyncedHandler is a handler whose Worker has just synced, so calls can be queued.
func notebookSyncedHandler(t *testing.T, clock *time.Time) *Handler {
	t.Helper()
	handler := notebookTestHandler(t, clock)
	notebookWorkerSync(handler)
	return handler
}

func TestNotebookSyncHotFlagFollowsRecentCalls(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookSyncedHandler(t, &clock)
	if response := notebookWorkerSync(handler); response.Hot {
		t.Fatal("a Worker with no recent call was told to sync hot")
	}
	if _, err := handler.notebooks.enqueue("list_pages", "plan", json.RawMessage("{}")); err != nil {
		t.Fatal(err)
	}
	if response := notebookWorkerSync(handler); !response.Hot {
		t.Fatal("a call just queued did not make the Worker sync hot")
	}
	clock = clock.Add(notebookHotWindow + time.Second)
	if response := notebookWorkerSync(handler); response.Hot {
		t.Fatal("the hot window did not end")
	}
}

func TestNotebookSyncDeliversEveryQueuedCallInOneBatch(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookSyncedHandler(t, &clock)
	first, err := handler.notebooks.enqueue("list_pages", "plan", json.RawMessage("{}"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := handler.notebooks.enqueue("list_pages", "site", json.RawMessage("{}"))
	if err != nil {
		t.Fatal(err)
	}
	response := notebookWorkerSync(handler)
	if len(response.Ops) != 2 || response.Ops[0].ID != first.id || response.Ops[1].ID != second.id {
		t.Fatalf("batch = %+v, want both calls in queue order", response.Ops)
	}
	if again := notebookWorkerSync(handler); len(again.Ops) != 0 {
		t.Fatalf("claimed calls were handed out again: %+v", again.Ops)
	}
}

func TestNotebookResultsForUnknownDuplicateLateOrUnclaimedCallsAreIgnored(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookSyncedHandler(t, &clock)

	answered, err := handler.notebooks.enqueue("list_pages", "plan", json.RawMessage("{}"))
	if err != nil {
		t.Fatal(err)
	}
	notebookWorkerSync(handler)
	notebookWorkerSync(handler, notebookResultDTO{ID: answered.id, OK: true, Message: "Listed.", Data: json.RawMessage(`{"pages":[]}`)})
	<-answered.done
	// A duplicate of an answer already applied is ignored, and must not close the call again.
	notebookWorkerSync(handler, notebookResultDTO{ID: answered.id, OK: false, Code: "failed", Message: "Late copy."})
	if !answered.result.ok {
		t.Fatalf("a duplicate answer changed the first one: %+v", answered.result)
	}

	abandoned, err := handler.notebooks.enqueue("list_pages", "plan", json.RawMessage("{}"))
	if err != nil {
		t.Fatal(err)
	}
	notebookWorkerSync(handler)
	handler.notebooks.abandon(abandoned)
	notebookWorkerSync(handler, notebookResultDTO{ID: abandoned.id, OK: true, Message: "Too late.", Data: json.RawMessage(`{}`)})
	if abandoned.result.ok {
		t.Fatal("a late answer for an abandoned call was applied")
	}

	unclaimed, err := handler.notebooks.enqueue("list_pages", "plan", json.RawMessage("{}"))
	if err != nil {
		t.Fatal(err)
	}
	notebookWorkerSync(handler, notebookResultDTO{ID: unclaimed.id, OK: true, Message: "Not handed out.", Data: json.RawMessage(`{}`)})
	select {
	case <-unclaimed.done:
		t.Fatal("an answer for a call the Worker was never handed was applied")
	default:
	}

	before := len(handler.notebooks.ops)
	notebookWorkerSync(handler, notebookResultDTO{ID: "unknown-call", OK: true, Message: "Nothing.", Data: json.RawMessage(`{}`)})
	if len(handler.notebooks.ops) != before {
		t.Fatalf("an unknown answer changed the queue: %d -> %d", before, len(handler.notebooks.ops))
	}
}
