// Package postgrestest supplies the database address for integration tests.
package postgrestest

import (
	"os"
	"strings"
	"testing"
)

func URL(t *testing.T) string {
	t.Helper()
	name, _, _ := strings.Cut(t.Name(), "/")
	if !strings.Contains(name, "Postgres") {
		t.Fatalf("rename %s to include Postgres in the top-level test name so go test -run Postgres runs it", name)
	}
	if dsn := os.Getenv("FACTORY_TEST_POSTGRES_URL"); dsn != "" {
		return dsn
	}
	if os.Getenv("FACTORY_REQUIRE_POSTGRES_TEST") == "1" {
		t.Fatal("FACTORY_REQUIRE_POSTGRES_TEST=1 but FACTORY_TEST_POSTGRES_URL is unset")
	}
	t.Skip("set FACTORY_TEST_POSTGRES_URL to run PostgreSQL integration tests")
	return ""
}
