// Command factory-postgres-tests runs the PostgreSQL tests of the named packages side by side. "make test-postgres-run" calls it.
//
// Some locks of Factory count for a whole database, so two tests must not share one at the same time. Each of the
// processes here has a database of its own and takes the next few tests when it is done with the last ones.
package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

const variable = "FACTORY_TEST_POSTGRES_URL"

// group is a few tests of one package that run in one process.
type group struct {
	binary, dir string
	tests       []string
}

func main() {
	run := flag.String("run", "Postgres", "run the tests whose name matches this")
	processes := flag.Int("processes", runtime.GOMAXPROCS(0), "how many processes run at the same time")
	size := flag.Int("group", 2, "how many tests one process takes at a time")
	part := flag.String("part", "1/1", "run only this share of the tests, such as 2/3 for the second of three computers")
	flag.Parse()
	if err := runAll(*run, *part, *processes, *size, flag.Args()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func runAll(run, part string, processes, size int, packages []string) error {
	dsn := os.Getenv(variable)
	if dsn == "" {
		return errors.New(variable + " is required")
	}
	if len(packages) == 0 || processes < 1 || size < 1 {
		return errors.New("name at least one package, and use at least one process and one test")
	}
	var number, parts int
	if _, err := fmt.Sscanf(part, "%d/%d", &number, &parts); err != nil || number < 1 || number > parts {
		return fmt.Errorf("-part %s is not a share such as 2/3", part)
	}
	work, err := os.MkdirTemp("", "factory-postgres-tests-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	groups, err := findTests(work, run, number, parts, size, packages)
	if err != nil {
		return err
	}
	databases, drop, err := createDatabases(dsn, processes)
	defer drop()
	if err != nil {
		return err
	}

	started := time.Now()
	queue := make(chan group, len(groups))
	total := 0
	for _, g := range groups {
		total += len(g.tests)
		queue <- g
	}
	close(queue)
	var printing sync.Mutex
	var failed []string
	var waiting sync.WaitGroup
	for _, database := range databases {
		waiting.Go(func() {
			for g := range queue {
				out, err := runGroup(g, database)
				printing.Lock()
				os.Stdout.Write(out)
				if err != nil {
					failed = append(failed, g.tests...)
					fmt.Printf("FAIL %s: %v\n", g.dir, err)
				}
				printing.Unlock()
			}
		})
	}
	waiting.Wait()
	if len(failed) > 0 {
		return fmt.Errorf("failed in a group with: %s", strings.Join(failed, " "))
	}
	fmt.Printf("ok: %d PostgreSQL tests in %s, %d at a time\n", total, time.Since(started).Round(time.Second), processes)
	return nil
}

// findTests builds each package once and divides its tests into groups.
func findTests(work, run string, number, parts, size int, packages []string) ([]group, error) {
	var groups []group
	for i, pkg := range packages {
		binary := filepath.Join(work, fmt.Sprintf("%d.test", i))
		if out, err := exec.Command("go", "test", "-c", "-o", binary, pkg).CombinedOutput(); err != nil {
			return nil, fmt.Errorf("build %s: %w\n%s", pkg, err, out)
		}
		dir, err := exec.Command("go", "list", "-f", "{{.Dir}}", pkg).Output()
		if err != nil {
			return nil, fmt.Errorf("find %s: %w", pkg, err)
		}
		folder := strings.TrimSpace(string(dir))
		list := exec.Command(binary, "-test.list", run)
		list.Dir = folder
		names, err := list.Output()
		if err != nil {
			return nil, fmt.Errorf("list the tests of %s: %w", pkg, err)
		}
		tests := strings.Fields(string(names))
		if len(tests) == 0 {
			return nil, fmt.Errorf("%s has no test that matches %q", pkg, run)
		}
		for tests := range slices.Chunk(share(tests, number, parts), size) {
			groups = append(groups, group{binary, folder, tests})
		}
	}
	return groups, nil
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

func runGroup(g group, dsn string) ([]byte, error) {
	names := make([]string, len(g.tests))
	for i, name := range g.tests {
		names[i] = regexp.QuoteMeta(name)
	}
	cmd := exec.Command(g.binary, "-test.run", "^("+strings.Join(names, "|")+")$", "-test.count=1", "-test.v", "-test.timeout=10m")
	cmd.Dir = g.dir
	cmd.Env = append(os.Environ(), variable+"="+dsn, "FACTORY_REQUIRE_POSTGRES_TEST=1")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.Bytes(), err
}

// createDatabases makes one empty database for each process, and a function that removes them.
func createDatabases(dsn string, count int) ([]string, func(), error) {
	address, err := url.Parse(dsn)
	if err != nil {
		return nil, func() {}, errors.New(variable + " is not a valid address")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, func() {}, err
	}
	ctx := context.Background()
	var names, addresses []string
	drop := func() {
		for _, name := range names {
			if _, err := db.ExecContext(ctx, `DROP DATABASE `+name+` WITH (FORCE)`); err != nil {
				fmt.Fprintf(os.Stderr, "database %s was not removed: %v\n", name, err)
			}
		}
		db.Close()
	}
	for i := range count {
		name := fmt.Sprintf("factory_tests_%d_%d", os.Getpid(), i)
		if _, err := db.ExecContext(ctx, `CREATE DATABASE `+name); err != nil {
			return nil, drop, fmt.Errorf("create a database for the tests: %w", err)
		}
		names = append(names, name)
		own := *address
		own.Path = "/" + name
		addresses = append(addresses, own.String())
	}
	return addresses, drop, nil
}
