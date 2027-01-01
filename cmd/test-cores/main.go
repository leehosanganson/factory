// Command test-cores runs the tests of one package on several processor cores. Go runs the tests inside a package one
// after another; this divides them over several processes. "go test -exec bin/test-cores" gives it each test program, so
// the names, results and coverage stay those of go test. Only its saved results ("cached") do not work with -exec.
//
// All packages that run at the same time share one limit, also those of other commands on this computer:
// FACTORY_TEST_PROCESSES, or GOMAXPROCS, or the number of cores.
// With FACTORY_TEST_POSTGRES_URL each process gets an empty database of its own, because some locks of Factory count for
// a whole database. FACTORY_TEST_PART=2/3 runs the second of three shares, for a check that uses several computers.
package main

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

const (
	postgresURL = "FACTORY_TEST_POSTGRES_URL"
	groupSize   = 4 // One process takes a few tests, so that starting it costs little and nobody waits long at the end.
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: go test -exec bin/test-cores <packages>")
		os.Exit(2)
	}
	if err := run(os.Args[1], os.Args[2:], os.Stdout); err != nil {
		if exit := (*exec.ExitError)(nil); !errors.As(err, &exit) {
			fmt.Println("test-cores:", err)
		}
		fmt.Println("FAIL")
		os.Exit(1)
	}
}

func run(program string, args []string, out io.Writer) error {
	processes, err := strconv.Atoi(cmp.Or(os.Getenv("FACTORY_TEST_PROCESSES"), strconv.Itoa(runtime.GOMAXPROCS(0))))
	if err != nil || processes < 1 {
		return errors.New("FACTORY_TEST_PROCESSES is not a number above 0")
	}
	number, parts, err := parsePart(cmp.Or(os.Getenv("FACTORY_TEST_PART"), "1/1"))
	if err != nil {
		return err
	}
	tests, whole, err := listTests(program, args)
	if err != nil {
		return err
	}
	if len(tests) == 0 && os.Getenv("FACTORY_REQUIRE_POSTGRES_TEST") == "1" {
		return errors.New("no test has the wanted name")
	}
	slots, err := openSlots(processes)
	if err != nil {
		return err
	}
	if !whole {
		tests = share(tests, number, parts)
	}
	if whole || len(tests) < 2 && parts == 1 {
		defer slots.take()()
		cmd := exec.Command(program, args...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, out, os.Stderr
		return cmd.Run()
	}
	work, err := os.MkdirTemp("", "test-cores-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	groups := slices.Collect(slices.Chunk(tests, groupSize))
	processes = min(processes, len(groups))
	addresses, drop, err := createDatabases(os.Getenv(postgresURL), processes)
	defer drop()
	if err != nil {
		return err
	}

	queue := make(chan int, len(groups))
	for i := range groups {
		queue <- i
	}
	close(queue)
	shown := isSet(args, "-test.v")
	errs := make([]error, len(groups))
	var printing sync.Mutex
	var waiting sync.WaitGroup
	for i := range processes {
		waiting.Go(func() {
			for g := range queue {
				printed, err := runGroup(program, args, groups[g], slots, addresses[i], filepath.Join(work, strconv.Itoa(g)))
				errs[g] = err
				printing.Lock()
				if shown || err != nil {
					_, _ = out.Write(printed)
				}
				printing.Unlock()
			}
		})
	}
	waiting.Wait()
	if err := errors.Join(errs...); err != nil {
		return err
	}
	return saveCoverage(args, work, len(groups))
}

func parsePart(part string) (number, parts int, err error) {
	if _, err := fmt.Sscanf(part, "%d/%d", &number, &parts); err != nil || number < 1 || number > parts {
		return 0, 0, fmt.Errorf("FACTORY_TEST_PART %s is not a share such as 2/3", part)
	}
	return number, parts, nil
}

// listTests names the tests that the command asks for. Whole means that the program must run as it is.
func listTests(program string, args []string) (tests []string, whole bool, err error) {
	pattern := "."
	for _, arg := range args {
		name, value, _ := strings.Cut(arg, "=")
		switch name {
		case "-test.run":
			pattern = value
		case "-test.bench", "-test.fuzz", "-test.list", "-test.cpuprofile", "-test.memprofile", "-test.blockprofile", "-test.mutexprofile", "-test.trace":
			return nil, true, nil
		}
	}
	// A part after a slash names tests inside a test.
	if strings.Contains(pattern, "/") {
		return nil, true, nil
	}
	names, err := exec.Command(program, "-test.list="+pattern).Output()
	if err != nil {
		return nil, false, fmt.Errorf("list the tests: %w", err)
	}
	for name := range strings.FieldsSeq(string(names)) {
		if !strings.HasPrefix(name, "Benchmark") {
			tests = append(tests, name)
		}
	}
	return tests, false, nil
}

// share gives one of several computers its tests: every test belongs to exactly one of them.
func share(tests []string, number, parts int) []string {
	var mine []string
	for i, name := range tests {
		if i%parts == number-1 {
			mine = append(mine, name)
		}
	}
	return mine
}

func isSet(args []string, name string) bool {
	return slices.ContainsFunc(args, func(arg string) bool {
		return arg == name || strings.HasPrefix(arg, name+"=") && arg != name+"=false"
	})
}

func runGroup(program string, args, tests []string, slots slots, database, files string) ([]byte, error) {
	names := make([]string, len(tests))
	for i, name := range tests {
		names[i] = regexp.QuoteMeta(name)
	}
	mine := []string{"-test.run=^(" + strings.Join(names, "|") + ")$"}
	for _, arg := range args {
		switch name, _, _ := strings.Cut(arg, "="); name {
		case "-test.run":
		case "-test.coverprofile":
			mine = append(mine, name+"="+files+name)
		default:
			mine = append(mine, arg)
		}
	}
	cmd := exec.Command(program, mine...)
	// Tests put their files in GOTMPDIR when it is set. That is the disk, where go test builds, and TMPDIR can be memory.
	cmd.Env = append(os.Environ(), "GOTMPDIR=")
	if database != "" {
		cmd.Env = append(cmd.Env, postgresURL+"="+database)
	}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	defer slots.take()()
	err := cmd.Run()
	return out.Bytes(), err
}

// saveCoverage makes one coverage file out of those of all processes.
func saveCoverage(args []string, work string, groups int) error {
	for _, arg := range args {
		name, file, _ := strings.Cut(arg, "=")
		if name != "-test.coverprofile" {
			continue
		}
		var all [][]byte
		for g := range groups {
			part, err := os.ReadFile(filepath.Join(work, strconv.Itoa(g)) + name)
			if err != nil {
				return err
			}
			all = append(all, part)
		}
		if err := os.WriteFile(file, joinCoverage(all), 0o600); err != nil {
			return err
		}
	}
	return nil
}

// joinCoverage counts each piece of code once, with the sum of its visits.
func joinCoverage(profiles [][]byte) []byte {
	mode := ""
	visits := map[string]int{}
	for _, profile := range profiles {
		for line := range strings.Lines(string(profile)) {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "mode: ") {
				mode = line
				continue
			}
			if at := strings.LastIndexByte(line, ' '); at > 0 {
				count, _ := strconv.Atoi(line[at+1:])
				visits[line[:at]] += count
			}
		}
	}
	var out bytes.Buffer
	fmt.Fprintln(&out, mode)
	for _, block := range slices.Sorted(maps.Keys(visits)) {
		count := visits[block]
		if mode == "mode: set" {
			count = min(count, 1)
		}
		fmt.Fprintln(&out, block, count)
	}
	return out.Bytes()
}

// slots limits how many test processes run at the same time, also over several packages and commands: each
// slot is a file that one process can lock.
type slots []string

func openSlots(count int) (slots, error) {
	dir := filepath.Join(os.TempDir(), fmt.Sprintf("test-cores-%d", os.Getuid()))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	all := make(slots, count)
	for i := range all {
		all[i] = filepath.Join(dir, strconv.Itoa(i))
	}
	return all, nil
}

func (s slots) take() (giveBack func()) {
	for {
		for _, name := range s {
			file, err := os.OpenFile(name, os.O_CREATE|os.O_RDWR, 0o600)
			if err != nil {
				panic(err)
			}
			if syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil {
				return func() { _ = file.Close() }
			}
			_ = file.Close()
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// createDatabases makes an empty database for each process, and a function that removes them. Without a server the
// addresses are empty.
func createDatabases(dsn string, count int) ([]string, func(), error) {
	addresses := make([]string, count)
	if dsn == "" {
		return addresses, func() {}, nil
	}
	address, err := url.Parse(dsn)
	if err != nil {
		return nil, func() {}, errors.New(postgresURL + " is not a valid address")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, func() {}, err
	}
	ctx := context.Background()
	var names []string
	drop := func() {
		for _, name := range names {
			if _, err := db.ExecContext(ctx, `DROP DATABASE `+name+` WITH (FORCE)`); err != nil {
				fmt.Fprintf(os.Stderr, "database %s was not removed: %v\n", name, err)
			}
		}
		_ = db.Close()
	}
	for i := range addresses {
		name := fmt.Sprintf("factory_tests_%d_%d", os.Getpid(), i)
		if _, err := db.ExecContext(ctx, `CREATE DATABASE `+name); err != nil {
			return nil, drop, fmt.Errorf("create a database for the tests: %w", err)
		}
		names = append(names, name)
		own := *address
		own.Path = "/" + name
		addresses[i] = own.String()
	}
	return addresses, drop, nil
}
