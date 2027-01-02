package runtime

import "github.com/leehosanganson/factory/internal/worker/runtimetest"

// What the tests here share with the other runtime's tests.
type (
	runtimeExecutor = runtimetest.Executor
	errorReader     = runtimetest.ErrorReader
)

const (
	serverWait       = runtimetest.ServerWait
	skippedUnchanged = runtimetest.SkippedUnchanged
)

var (
	runtimeFixture                 = runtimetest.Fixture
	initE2ERepository              = runtimetest.InitRepository
	mustWrite                      = runtimetest.MustWrite
	runtimeTestCertificate         = runtimetest.Certificate
	containsLimitation             = runtimetest.ContainsLimitation
	untimed                        = runtimetest.Untimed
	runtimePostgresStore           = runtimetest.PostgresStore
	runtimePostgresStoreWithExpiry = runtimetest.PostgresStoreWithExpiry
	runtimePostgresStoreWithDB     = runtimetest.PostgresStoreWithDB
	postgresWorkerStores           = runtimetest.WorkerStores
)
