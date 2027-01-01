package restjobs

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func testHash(character string) string { return strings.Repeat(character, 64) }

func keepWorkerCode(t *testing.T, store *PostgresStore, prefix, hash string) {
	t.Helper()
	ends, err := store.CreateWorkerCode(context.Background(), WorkerCode{ID: "id-" + prefix, Prefix: prefix, Hash: hash, CreatedBy: "ada"})
	if left := time.Until(ends); err != nil || left < 14*time.Minute || left > 16*time.Minute {
		t.Fatalf("code ends %v, %v", ends, err)
	}
}

func ageWorkerCode(t *testing.T, store *PostgresStore, prefix string) {
	t.Helper()
	if _, err := store.db.Exec(`UPDATE factory_worker_codes SET expires_at=clock_timestamp()-interval '1 second' WHERE prefix=$1`, prefix); err != nil {
		t.Fatal(err)
	}
}

func joinAs(prefix, code, key, name string) WorkerJoin {
	return WorkerJoin{Prefix: prefix, CodeHash: code, KeyHash: key, Name: name, Address: "192.0.2.1"}
}

func TestPostgresAWorkerCodeWorksOnceForFifteenMinutes(t *testing.T) {
	store, ctx := postgresTicketStore(t), context.Background()
	keepWorkerCode(t, store, "AAAA", testHash("a"))
	if code, err := store.WorkerCode(ctx, "id-AAAA"); err != nil || code.Expired || code.WorkerID != "" || code.CreatedBy != "ada" {
		t.Fatalf("waiting: %+v, %v", code, err)
	}
	refused := func(what string, join WorkerJoin) {
		t.Helper()
		if id, err := store.JoinWorker(ctx, join); !errors.Is(err, ErrWorkerCodeRefused) || id != "" {
			t.Fatalf("%s: %q, %v", what, id, err)
		}
	}
	refused("wrong", joinAs("AAAA", testHash("b"), testHash("1"), "mini"))
	refused("unknown", joinAs("BBBB", testHash("a"), testHash("1"), "mini"))
	if id, err := store.JoinWorker(ctx, joinAs("AAAA", testHash("a"), testHash("1"), "mini")); err != nil || id != "mini" {
		t.Fatalf("join: %q, %v", id, err)
	}
	refused("used", joinAs("AAAA", testHash("a"), testHash("2"), "mini"))
	// The answer got lost, so the same computer asks again.
	if id, err := store.JoinWorker(ctx, joinAs("AAAA", testHash("a"), testHash("1"), "mini")); err != nil || id != "mini" {
		t.Fatalf("again: %q, %v", id, err)
	}
	if code, err := store.WorkerCode(ctx, "id-AAAA"); err != nil || code.WorkerID != "mini" {
		t.Fatalf("used: %+v, %v", code, err)
	}
	keepWorkerCode(t, store, "CCCC", testHash("c"))
	ageWorkerCode(t, store, "CCCC")
	refused("old", joinAs("CCCC", testHash("c"), testHash("3"), "mini"))
	if code, err := store.WorkerCode(ctx, "id-CCCC"); err != nil || !code.Expired {
		t.Fatalf("old: %+v, %v", code, err)
	}
	if _, err := store.WorkerCode(ctx, "id-none"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown code: %v", err)
	}
}

// Two server processes get the same code at the same moment: one computer joins.
func TestPostgresOneOfManyComputersGetsACode(t *testing.T) {
	first, second := postgresStorePair(t)
	keepWorkerCode(t, first, "AAAA", testHash("a"))
	var wait sync.WaitGroup
	var lock sync.Mutex
	joined := 0
	for i := range 16 {
		store := []*PostgresStore{first, second}[i%2]
		wait.Go(func() {
			join := joinAs("AAAA", testHash("a"), fmt.Sprintf("%064x", i), "mini")
			join.Address = fmt.Sprint("computer ", i)
			_, err := store.JoinWorker(context.Background(), join)
			lock.Lock()
			defer lock.Unlock()
			if err == nil {
				joined++
			} else if !errors.Is(err, ErrWorkerCodeRefused) {
				t.Errorf("join: %v", err)
			}
		})
	}
	wait.Wait()
	workers, err := second.JoinedWorkers(context.Background())
	if err != nil || joined != 1 || len(workers) != 1 {
		t.Fatalf("%d joined, %+v, %v", joined, workers, err)
	}
}

func TestPostgresASecondComputerWithANameGetsANumber(t *testing.T) {
	first, second := postgresStorePair(t)
	const many = 8
	names := make(chan string, many)
	var wait sync.WaitGroup
	for i := range many {
		store, code := []*PostgresStore{first, second}[i%2], fmt.Sprintf("%064x", i+100)
		prefix := fmt.Sprintf("P%d", i)
		keepWorkerCode(t, store, prefix, code)
		wait.Go(func() {
			join := joinAs(prefix, code, fmt.Sprintf("%064x", i), "mini")
			join.Taken = map[string]bool{"mini-3": true}
			id, err := store.JoinWorker(context.Background(), join)
			if err != nil {
				t.Errorf("join: %v", err)
			}
			names <- id
		})
	}
	wait.Wait()
	close(names)
	got := map[string]bool{}
	for name := range names {
		got[name] = true
	}
	if len(got) != many || !got["mini"] || !got["mini-2"] || got["mini-3"] || !got["mini-9"] {
		t.Fatalf("names %v", got)
	}
}

func TestPostgresAJoinedComputerNeverGetsAUsedName(t *testing.T) {
	store, ctx := postgresTicketStore(t), context.Background()
	attempt := postgresHandIn(t, store)
	used := strings.ToLower(attempt.WorkerID)
	keepWorkerCode(t, store, "AAAA", testHash("a"))
	id, err := store.JoinWorker(ctx, joinAs("AAAA", testHash("a"), testHash("1"), used))
	if err != nil || id != used+"-2" {
		t.Fatalf("join as %q: %q, %v", used, id, err)
	}
	// Also the name of a computer that was removed stays its own.
	if err := store.RemoveJoinedWorker(ctx, id); err != nil {
		t.Fatal(err)
	}
	keepWorkerCode(t, store, "BBBB", testHash("b"))
	if id, err = store.JoinWorker(ctx, joinAs("BBBB", testHash("b"), testHash("2"), used)); err != nil || id != used+"-3" {
		t.Fatalf("after the removal: %q, %v", id, err)
	}
	if ran, err := store.JobsOfWorker(ctx, attempt.WorkerID, []string{attempt.JobID, "other"}); err != nil || len(ran) != 1 || ran[0] != attempt.JobID {
		t.Fatalf("its jobs: %v, %v", ran, err)
	}
	if ran, err := store.JobsOfWorker(ctx, id, []string{attempt.JobID}); err != nil || len(ran) != 0 {
		t.Fatalf("jobs of another: %v, %v", ran, err)
	}
}

func TestPostgresAKeyStopsInEveryServerProcess(t *testing.T) {
	first, second := postgresStorePair(t)
	ctx := context.Background()
	for i, name := range []string{"mini", "desk"} {
		code := fmt.Sprintf("%064x", i+10)
		keepWorkerCode(t, first, name, code)
		if _, err := first.JoinWorker(ctx, joinAs(name, code, fmt.Sprintf("%064x", i), name)); err != nil {
			t.Fatal(err)
		}
	}
	owner := func(key int) string {
		t.Helper()
		id, err := second.WorkerKeyOwner(ctx, fmt.Sprintf("%064x", key))
		if err != nil && !errors.Is(err, ErrNotFound) {
			t.Fatal(err)
		}
		return id
	}
	if owner(0) != "mini" || owner(1) != "desk" || owner(2) != "" {
		t.Fatalf("owners %q %q %q", owner(0), owner(1), owner(2))
	}
	if err := first.RemoveJoinedWorker(ctx, "mini"); err != nil {
		t.Fatal(err)
	}
	if err := second.RemoveJoinedWorker(ctx, "mini"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed twice: %v", err)
	}
	if owner(0) != "" || owner(1) != "desk" {
		t.Fatalf("after the removal: %q %q", owner(0), owner(1))
	}
	for id, want := range map[string]bool{"mini": true, "MINI": true, "desk": true, "other": false} {
		if free, err := second.NameSharedWorker(ctx, []string{"x", id}); err != nil || free == want {
			t.Errorf("%s for a shared Worker: %v, %v", id, free, err)
		}
	}
	workers, err := second.JoinedWorkers(ctx)
	if err != nil || len(workers) != 1 || workers[0].ID != "desk" || time.Since(workers[0].JoinedAt) > time.Minute {
		t.Fatalf("list %+v, %v", workers, err)
	}
}

func TestPostgresWrongCodesAreLimitedButNeverLockANewCode(t *testing.T) {
	store, ctx := postgresTicketStore(t), context.Background()
	try := func(address, prefix, code string) error {
		join := joinAs(prefix, code, testHash("9"), "mini")
		join.Address = address
		_, err := store.JoinWorker(ctx, join)
		return err
	}
	for range maxWrongPerAddress {
		if err := try("one", "XXXX", testHash("a")); !errors.Is(err, ErrWorkerCodeRefused) {
			t.Fatal(err)
		}
	}
	if err := try("one", "XXXX", testHash("a")); !errors.Is(err, ErrWorkerCodeLimited) {
		t.Fatalf("one address: %v", err)
	}
	if err := try("two", "XXXX", testHash("a")); !errors.Is(err, ErrWorkerCodeRefused) {
		t.Fatalf("another address: %v", err)
	}
	for i := 0; i < maxWrongOverAll; i++ {
		_ = try(fmt.Sprint("many-", i), "XXXX", testHash("a"))
	}
	if err := try("new", "XXXX", testHash("a")); !errors.Is(err, ErrWorkerCodeLimited) {
		t.Fatalf("over all: %v", err)
	}
	// The limit over all is used up, and a new code still works.
	keepWorkerCode(t, store, "AAAA", testHash("a"))
	if err := try("new", "AAAA", testHash("a")); err != nil {
		t.Fatalf("a new code: %v", err)
	}
	if _, err := store.db.Exec(`UPDATE factory_worker_join_tries SET started_at=started_at-interval '16 minutes'`); err != nil {
		t.Fatal(err)
	}
	if err := try("one", "XXXX", testHash("a")); !errors.Is(err, ErrWorkerCodeRefused) {
		t.Fatalf("after the window: %v", err)
	}
}

// Who guesses learns nothing from the answers: they are the same for a code that begins like a real one.
func TestPostgresAGuessCountsTheSameForACodeThatExists(t *testing.T) {
	store := postgresTicketStore(t)
	try := func(address, prefix, code string) error {
		join := joinAs(prefix, code, testHash("9"), "mini")
		join.Address = address
		_, err := store.JoinWorker(context.Background(), join)
		return err
	}
	counted := func(scope string) (wrong int) {
		t.Helper()
		if err := store.db.QueryRow(`SELECT coalesce(max(wrong),0) FROM factory_worker_join_tries WHERE scope=$1`, scope).Scan(&wrong); err != nil {
			t.Fatal(err)
		}
		return wrong
	}
	onCode := func() (wrong int) {
		t.Helper()
		if err := store.db.QueryRow(`SELECT wrong FROM factory_worker_codes WHERE prefix='AAAA'`).Scan(&wrong); err != nil {
			t.Fatal(err)
		}
		return wrong
	}
	keepWorkerCode(t, store, "AAAA", testHash("a"))
	for range maxWrongPerAddress {
		if err := try("one", "AAAA", testHash("c")); !errors.Is(err, ErrWorkerCodeRefused) {
			t.Fatal(err)
		}
	}
	if counted("address one") != maxWrongPerAddress || counted(allAddresses) != maxWrongPerAddress {
		t.Fatalf("counted %d for the address and %d over all", counted("address one"), counted(allAddresses))
	}
	for name, err := range map[string]error{"a wrong code like a real one": try("one", "AAAA", testHash("c")), "a code like none": try("one", "XXXX", testHash("c")), "the good code": try("one", "AAAA", testHash("a"))} {
		if !errors.Is(err, ErrWorkerCodeLimited) {
			t.Errorf("at the limit of the address, %s: %v", name, err)
		}
	}
	for range maxWrongPerCode {
		_ = try("one", "AAAA", testHash("c"))
	}
	if onCode() != maxWrongPerAddress {
		t.Errorf("one address used up %d tries of the code", onCode())
	}
	// At the limit over all, both answers are the same too, and the good code works.
	if _, err := store.db.Exec(`UPDATE factory_worker_join_tries SET wrong=$1 WHERE scope=$2`, maxWrongOverAll, allAddresses); err != nil {
		t.Fatal(err)
	}
	for _, prefix := range []string{"AAAA", "XXXX"} {
		if err := try("two", prefix, testHash("c")); !errors.Is(err, ErrWorkerCodeLimited) {
			t.Errorf("%s at the limit over all: %v", prefix, err)
		}
	}
	if err := try("two", "AAAA", testHash("a")); err != nil {
		t.Errorf("the good code: %v", err)
	}
	// A used code counts like a wrong one.
	if _, err := store.db.Exec(`DELETE FROM factory_worker_join_tries`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.JoinWorker(context.Background(), joinAs("AAAA", testHash("a"), testHash("8"), "mini")); !errors.Is(err, ErrWorkerCodeRefused) || counted("address 192.0.2.1") != 1 || counted(allAddresses) != 1 {
		t.Errorf("a used code: %v, counted %d", err, counted("address 192.0.2.1"))
	}
	// Many addresses together end a code.
	keepWorkerCode(t, store, "BBBB", testHash("b"))
	if _, err := store.db.Exec(`UPDATE factory_worker_codes SET wrong=$1 WHERE prefix='BBBB'`, maxWrongPerCode); err != nil {
		t.Fatal(err)
	}
	if err := try("four", "BBBB", testHash("b")); !errors.Is(err, ErrWorkerCodeRefused) {
		t.Errorf("a code that was guessed at too often still works: %v", err)
	}
}

// A computer that joins and a Worker with the shared secret want the same name at the same moment, at two servers.
func TestPostgresOneOfASharedAndAJoiningComputerGetsTheName(t *testing.T) {
	first, second := postgresStorePair(t)
	ctx := context.Background()
	shared := 0
	for i := range 12 {
		name, code := fmt.Sprintf("desk%d", i), fmt.Sprintf("%064x", i+100)
		keepWorkerCode(t, first, name, code)
		var wait sync.WaitGroup
		var free bool
		var got string
		var failed [2]error
		wait.Go(func() { free, failed[0] = second.NameSharedWorker(ctx, []string{strings.ToUpper(name)}) })
		wait.Go(func() { got, failed[1] = first.JoinWorker(ctx, joinAs(name, code, fmt.Sprintf("%064x", i), name)) })
		wait.Wait()
		if err := errors.Join(failed[:]...); err != nil {
			t.Fatal(err)
		}
		if free == (got == name) {
			t.Fatalf("%s: the shared Worker may use it: %v, and the joined computer got %q", name, free, got)
		}
		if free {
			shared++
		}
		if again, err := first.NameSharedWorker(ctx, []string{name}); err != nil || again != free {
			t.Fatalf("%s later: %v, %v", name, again, err)
		}
	}
	var kept int
	if err := first.db.QueryRow(`SELECT count(*) FROM factory_shared_workers`).Scan(&kept); err != nil || kept != shared {
		t.Fatalf("%d names kept, want %d: %v", kept, shared, err)
	}
}

func TestPostgresOnlySomeCodesWait(t *testing.T) {
	store, ctx := postgresTicketStore(t), context.Background()
	for i := range maxWaitingWorkerCodes {
		keepWorkerCode(t, store, fmt.Sprint("C", i), testHash("a"))
	}
	more := WorkerCode{ID: "more", Prefix: "MORE", Hash: testHash("a"), CreatedBy: "ada"}
	if _, err := store.CreateWorkerCode(ctx, more); !errors.Is(err, ErrWorkerCodesFull) {
		t.Fatalf("one more: %v", err)
	}
	ageWorkerCode(t, store, "C0")
	more.Prefix = "C1"
	if _, err := store.CreateWorkerCode(ctx, more); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the same first group: %v", err)
	}
	more.Prefix = "MORE"
	if _, err := store.CreateWorkerCode(ctx, more); err != nil {
		t.Fatalf("after one ended: %v", err)
	}
}

func TestPostgresAStoreThatIsAwaySaysNothingOfAKey(t *testing.T) {
	store := postgresTicketStore(t)
	_ = store.db.Close()
	secret := testHash("7")
	_, joining := store.JoinWorker(context.Background(), joinAs("AAAA", secret, secret, "mini"))
	_, asking := store.WorkerKeyOwner(context.Background(), secret)
	for _, err := range []error{joining, asking} {
		if err == nil || errors.Is(err, ErrNotFound) || errors.Is(err, ErrWorkerCodeRefused) || strings.Contains(err.Error(), secret) {
			t.Errorf("away: %v", err)
		}
	}
}
