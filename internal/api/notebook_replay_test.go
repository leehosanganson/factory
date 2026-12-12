package restapi

import (
	"testing"
	"time"
)

func TestNotebookReplaysExpireAfterTheirTTLAndAreNotHeldForever(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	notebooks := newNotebookRegistry(func() time.Time { return clock })
	combineID := combineKey{principal: "alice", key: "combine-old"}
	chooseID := combineKey{principal: "alice", key: "choose-old"}
	notebooks.rememberCombine(combineID, combineReplay{result: "result-1", job: "job-1"})
	notebooks.rememberChoose(chooseID, chooseReplay{result: "result-1", choice: "mine"})

	if _, ok := notebooks.combineReplay(combineID); !ok {
		t.Fatal("combine replay is missing inside its TTL")
	}
	if _, ok := notebooks.chooseReplay(chooseID); !ok {
		t.Fatal("choose replay is missing inside its TTL")
	}

	clock = clock.Add(notebookReplayTTL + time.Second)
	if _, ok := notebooks.combineReplay(combineID); ok {
		t.Fatal("combine replay still answers after its TTL")
	}
	if _, ok := notebooks.chooseReplay(chooseID); ok {
		t.Fatal("choose replay still answers after its TTL")
	}

	notebooks.rememberCombine(combineKey{principal: "alice", key: "combine-new"}, combineReplay{result: "result-2", job: "job-2"})
	notebooks.rememberChoose(combineKey{principal: "alice", key: "choose-new"}, chooseReplay{result: "result-2", choice: "factory"})
	if len(notebooks.combines) != 1 || len(notebooks.chooses) != 1 {
		t.Fatalf("expired replays are still held: %d combine, %d choose", len(notebooks.combines), len(notebooks.chooses))
	}
}
