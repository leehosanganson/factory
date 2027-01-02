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
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"hash/fnv"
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
	started := time.Now()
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
	slots, err := openSlots(processes)
	if err != nil {
		return err
	}
	if whole || len(tests) == 0 {
		return runWhole(program, args, slots, out)
	}
	tests = share(tests, number, parts)
	work, err := os.MkdirTemp("", "test-cores-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	groups := slices.Collect(slices.Chunk(tests, groupSize))
	if len(groups) == 0 {
		groups = [][]string{nil} // More computers than tests: this one still has to write its coverage.
	}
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
				printed, err := runGroup(program, args, groups[g], started, slots, addresses[i], filepath.Join(work, strconv.Itoa(g)))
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

// runWhole runs the program once, as go test does.
func runWhole(program string, args []string, slots slots, out io.Writer) error {
	addresses, drop, err := createDatabases(os.Getenv(postgresURL), 1)
	defer drop()
	if err != nil {
		return err
	}
	defer slots.take()()
	var printed bytes.Buffer
	cmd := exec.Command(program, args...)
	cmd.Env = testEnv(addresses[0])
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, out, io.MultiWriter(os.Stderr, &printed)
	if err := cmd.Run(); err != nil {
		return err
	}
	if os.Getenv("FACTORY_REQUIRE_POSTGRES_TEST") == "1" && bytes.Contains(printed.Bytes(), []byte("testing: warning: no tests to run")) {
		return errors.New("no test has the wanted name")
	}
	return nil
}

// testEnv is the surroundings of one test process. Tests put their files in GOTMPDIR when it is set. That is the disk,
// where go test builds, and TMPDIR can be memory. Tests also run programs from there, and some computers forbid that in
// memory: then GOTMPDIR stays.
func testEnv(database string) []string {
	env := os.Environ()
	if programsRunIn(os.TempDir()) {
		env = append(env, "GOTMPDIR=")
	}
	if database != "" {
		env = append(env, postgresURL+"="+database)
	}
	return env
}

func programsRunIn(dir string) bool {
	dir, err := os.MkdirTemp(dir, "test-cores-")
	if err != nil {
		return false
	}
	defer func() { _ = os.RemoveAll(dir) }()
	program := filepath.Join(dir, "program")
	return os.WriteFile(program, []byte("#!/bin/sh\n"), 0o700) == nil && exec.Command(program).Run() == nil
}

func parsePart(part string) (number, parts int, err error) {
	if _, err := fmt.Sscanf(part, "%d/%d", &number, &parts); err != nil || number < 1 || number > parts {
		return 0, 0, fmt.Errorf("FACTORY_TEST_PART %s is not a share such as 2/3", part)
	}
	return number, parts, nil
}

var testName = regexp.MustCompile(`^(Test|Example|Fuzz)[\pL\pN_]*$`)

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
	// Every computer must see the same list, or a test could belong to none of them. So other printed text is an error.
	for name := range strings.Lines(string(names)) {
		name = strings.TrimSuffix(name, "\n")
		switch {
		case testName.MatchString(name):
			tests = append(tests, name)
		case !strings.HasPrefix(name, "Benchmark"):
			return nil, false, fmt.Errorf("the list of tests has the line %q, which is not a test", name)
		}
	}
	return tests, false, nil
}

// share gives one of several computers its tests: every test belongs to exactly one of them. The name decides, not the
// place in the list, so that computers with different lists cannot both leave out the same test.
func share(tests []string, number, parts int) []string {
	var mine []string
	for _, name := range tests {
		hash := fnv.New32a()
		_, _ = hash.Write([]byte(name))
		if int(hash.Sum32()%uint32(parts)) == number-1 {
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

func runGroup(program string, args, tests []string, started time.Time, slots slots, database, files string) ([]byte, error) {
	defer slots.take()()
	names := make([]string, len(tests))
	for i, name := range tests {
		names[i] = regexp.QuoteMeta(name)
	}
	mine := []string{"-test.run=^(" + strings.Join(names, "|") + ")$"}
	for _, arg := range args {
		switch name, value, _ := strings.Cut(arg, "="); name {
		case "-test.run":
		case "-test.coverprofile":
			mine = append(mine, name+"="+files+name)
		case "-test.timeout":
			mine = append(mine, name+"="+timeLeft(value, started))
		default:
			mine = append(mine, arg)
		}
	}
	cmd := exec.Command(program, mine...)
	cmd.Env = testEnv(database)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	cmd.WaitDelay = 5 * time.Second // A program that a test left behind can keep the output open.
	err := cmd.Run()
	return out.Bytes(), err
}

// timeLeft is how long a group may take. go test ends this program one minute after the limit of the package and shows
// nothing of the tests. So a group that started late must stop within half of that minute, and then it names the test
// that hangs.
func timeLeft(limit string, started time.Time) string {
	whole, err := time.ParseDuration(limit)
	if err != nil || whole <= 0 {
		return limit // Zero means no limit.
	}
	return min(whole, max(whole+30*time.Second-time.Since(started), time.Second)).String()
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
		joined, err := joinCoverage(all)
		if err != nil {
			return err
		}
		if err := os.WriteFile(file, joined, 0o600); err != nil {
			return err
		}
	}
	return nil
}

var (
	coverageMode  = regexp.MustCompile(`^mode: (set|count|atomic)$`)
	coverageBlock = regexp.MustCompile(`^(.+:\d+\.\d+,\d+\.\d+ \d+) (\d+)$`)
)

// joinCoverage counts each piece of code once, with the sum of its visits. Every process must name the same pieces: a
// file that was cut off would hide code without tests.
func joinCoverage(profiles [][]byte) ([]byte, error) {
	mode := ""
	visits := map[string]int{}
	for i, profile := range profiles {
		lines := strings.Split(strings.TrimSuffix(string(profile), "\n"), "\n")
		if !coverageMode.MatchString(lines[0]) || i > 0 && lines[0] != mode || !bytes.HasSuffix(profile, []byte("\n")) {
			return nil, errors.New("a coverage file is not complete")
		}
		mode = lines[0]
		seen := map[string]bool{}
		for _, line := range lines[1:] {
			part := coverageBlock.FindStringSubmatch(line)
			if part == nil {
				return nil, fmt.Errorf("a coverage file has the line %q", line)
			}
			count, err := strconv.Atoi(part[2])
			if err != nil {
				return nil, err
			}
			if _, known := visits[part[1]]; i > 0 && !known {
				return nil, errors.New("the coverage files are about different code")
			}
			if seen[part[1]] || mode == "mode: set" && count > 1 {
				return nil, fmt.Errorf("a coverage file has the wrong line %q", line)
			}
			visits[part[1]] += count
			seen[part[1]] = true
		}
		if len(seen) != len(visits) {
			return nil, errors.New("the coverage files are about different code")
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
	return out.Bytes(), nil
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
			err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
			if err == nil {
				return func() { _ = file.Close() }
			}
			_ = file.Close()
			if err != syscall.EWOULDBLOCK && err != syscall.EINTR {
				panic(err) // Waiting does not help.
			}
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
	id := make([]byte, 6)
	_, _ = rand.Read(id)
	for i := range addresses {
		name := fmt.Sprintf("factory_tests_%x_%d", id, i)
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
