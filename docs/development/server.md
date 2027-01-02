# Server code

Where a job travels through the server's code, and the tests that start a real server process. For contributors.

## Path of a job

| Step | Code |
| --- | --- |
| A request becomes a job | `Handler.createJob` in `internal/api/handler.go` |
| Storage contract and memory store | `Store` and `LocalManager` in `internal/jobs/manager.go` |
| SQLite and PostgreSQL | `internal/jobs/sqlite_store.go`, `internal/jobs/postgres_store.go` |
| A worker claims and runs it | `Coordinator` in `internal/worker/worker.go` |
| Workspace | `Manager` in `internal/workspace/manager.go` |
| Agent, checks, publishing | `FactoryExecutor` in `internal/worker/factory_executor.go`, `internal/workflow/workflow.go` |
| GitHub and GitLab | `internal/provider/github.go`, `internal/provider/gitlab.go` |
| Lookup after an interruption | `FactoryExecutor.ReconcileInterruptedProvider` |
| Process start and stop | `Run` in `internal/server/runtime/runtime.go`, `RunWorker` in `internal/worker/runtime/worker.go` |

## Process tests

These start a server with temporary repositories and fake agents and providers. They need no credentials.

| Behavior | Test in `internal/server/runtime` |
| --- | --- |
| Memory is lost at a restart | `TestRESTServerMemoryPersistenceLostOnProcessRestartE2E` |
| Queued jobs go on, running ones do not | `TestRESTServerProcessRecoversQueuedAndRetainsInterruptedRunningSQLiteJobs` |
| No start without the database | `TestRESTServerProcessRejectsUnavailableSQLiteBeforeListening` |
| A locked database means not ready | `TestRESTServerProcessSQLiteWriteLockFailsReadinessAndAdmission` |
| Backup and restore | `TestRESTServerBackupRestoreProcessE2E` |
| Cancel | `TestRESTServerPerJobCancellationProcessE2E` |
| Reconcile does not run the job again | `TestRESTServerProcessReconcilesInterruptedJobsWithoutReplay` |
| PostgreSQL with a separate Worker | `TestPostgresControlPlaneAndSeparateWorkerProcess` |

```sh
go test ./internal/server/runtime -run '^TestRESTServerBackupRestoreProcessE2E$' -count=1
```

PostgreSQL tests need `FACTORY_TEST_POSTGRES_URL`, the address of an empty PostgreSQL 18 database, and are skipped without it. Use a database for tests only.

No automated test covers a restore of a real server. Live GitHub is a [separate test](github-app-live-test.md).
