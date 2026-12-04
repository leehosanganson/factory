.PHONY: test-dashboard-e2e-full frontend-dev build frontend-build frontend-check test-dashboard-e2e container-build test test-coverage test-compose-local test-task-board-compose fmt vet test-postgres-up test-postgres test-postgres-down clean help

build:
	mkdir -p bin
	go build -o bin/factory ./cmd/factory

frontend-dev:
	npm ci --prefix frontend
	npm run dev --prefix frontend

frontend-build:
	npm ci --prefix frontend
	npm run build --prefix frontend

frontend-check:
	@set -eu; output="$$(mktemp -d)"; trap 'rm -rf "$$output"' EXIT; npm ci --prefix frontend; FACTORY_ASSET_OUT_DIR="$$output" npm run build --prefix frontend; for file in index.html dashboard.css dashboard.js; do cmp "internal/web/assets/$$file" "$$output/$$file"; done; test "$$(find "$$output" -type f | wc -l)" -eq 3

DASHBOARD_E2E_SCRIPT ?= test:e2e

test-dashboard-e2e: build
	npm ci --prefix frontend
	@if [ -z "$$PLAYWRIGHT_CHROMIUM_EXECUTABLE" ]; then npm exec --prefix frontend -- playwright install $(PLAYWRIGHT_INSTALL_FLAGS) chromium; fi
	npm run $(DASHBOARD_E2E_SCRIPT) --prefix frontend

test-dashboard-e2e-full:
	$(MAKE) test-dashboard-e2e DASHBOARD_E2E_SCRIPT=test:e2e:full

container-build:
	version=$$(git describe --tags --always --dirty 2>/dev/null || echo dev); \
	printf '%s\n' \
	  'target "controller" {' \
	  '  context = "."' \
	  '  dockerfile = "Dockerfile"' \
	  '  target = "controller"' \
	  '  tags = ["factory-controller:local", "factory-web:local"]' \
	  '}' \
	  'target "worker" {' \
	  '  context = "."' \
	  '  dockerfile = "Dockerfile"' \
	  '  target = "worker"' \
	  '  tags = ["factory-worker:local"]' \
	  '}' | VERSION=$$version docker buildx bake --load --set "*.args.VERSION=$$version" -f - controller worker

test:
	go test ./...

test-coverage:
	go test ./... -coverprofile=coverage.out -count=1
	go run ./cmd/factory-coverage-gate -root . -profile coverage.out

test-compose-local:
	./scripts/test-compose-local.sh

test-task-board-compose:
	npm ci --prefix frontend
	@if [ -z "$$PLAYWRIGHT_CHROMIUM_EXECUTABLE" ]; then npm exec --prefix frontend -- playwright install $(PLAYWRIGHT_INSTALL_FLAGS) chromium; fi
	./scripts/test-task-board-compose.sh

fmt:
	gofmt -w $$(find . -name '*.go' -type f)

vet:
	go vet ./...

test-postgres-up:
	docker compose -f docker-compose.postgres-test.yml up -d --wait

test-postgres: test-postgres-up
	@port="$$(docker compose -f docker-compose.postgres-test.yml port postgres-test 5432 | awk -F: '{print $$NF}')"; \
	  test -n "$$port" || { echo 'could not resolve published PostgreSQL test port' >&2; exit 1; }; \
	  FACTORY_TEST_POSTGRES_URL="postgres://factory:factory@127.0.0.1:$$port/factory_test?sslmode=disable" FACTORY_REQUIRE_POSTGRES_TEST=1 \
	  go test ./internal/api ./internal/jobs ./internal/server/runtime ./internal/issue/poller -run '^(TestPostgresRemoteWorkerHTTPFinishingFinalThreadJobNotifiesOwnerOnce|TestPostgresRemoteWorkerHTTPClaimCancelOrdering|TestPostgresOwnershipIntegration|TestPostgresStoreIntegration|TestPostgresWorkerIdentityAndSafeProgressIntegration|TestPostgresThreadNotificationAtomicTransitionAndConcurrentStores|TestPostgresWorkerSessionIntegration|TestPostgresWorkerCapabilityAuthenticationUsesDatabaseClock|TestPostgresWorkerSessionHeartbeatIsDurableAndFenced|TestPostgresWorkerSessionListingUsesNewestFirstBoundedKeyset|TestPostgresWorkerSessionAndWebhookMigrationsUpgradeFromV10|TestPostgresGitHubWebhookAdmissionIsAtomicAndDeliveryIdempotent|TestPostgresIntakeOwnerRegistrationAndTransferFencesAdapters|TestRunConfiguredPostgresStoreIntegration|TestRunConfiguredPostgresGitHubWebhookOwnerGenerationIntegration|TestPostgresControlPlaneAndSeparateWorkerProcess|TestIssuePollerPostgresGuardAndAdmissionIntegration|TestPostgresProvenanceConflictQuarantinesAndAdvancesScan|TestPostgresIssueAdmissionCreatesOneThreadAtomically|TestPostgresWorkerMappingReconciliationAndAuditFailureAtomicity|TestPostgresWorkerMappingLookupUsesCurrentCommittedRegistry|TestPostgresWorkerMappingAuthenticationIsLiveAcrossHandlers|TestPostgresScheduleRegistryFullRetainsPendingOccurrence|TestPostgresScheduleAllowsOverlappingQueuedOccurrences|TestPostgresScheduleRunsAssociateOnlyRetainedAdmittedJobs|TestPostgresScheduleRunMappingRecordsRevisionAndOccurrence|TestPostgresScheduleStorePersistsAndEnforcesRevision|TestPostgresScheduleAuditMigrationLeavesLegacyHistoryEmpty|TestPostgresScheduleOccurrenceAdmissionIsAtomicAcrossIndependentStores|TestPostgresScheduleDispatchRetryAfterLostCommitResponseDoesNotDuplicate|TestPostgresScheduleMutationAndDispatchSerializeWithCurrentRevision|TestPostgresThreadAdmissionAndDispatchShareCapacityGate|TestPostgresRemoteClaimBindsWorkerIdentityAtomically|TestPostgresRemoteClaimFiltersRepositoryCapabilities|TestPostgresRemoteClaimsRespectThreadOrder|TestPostgresRemoteAttemptFinishingFinalThreadJobNotifiesOwnerOnce|TestPostgresRemoteAttemptProtocol)$$' -count=1 -v

test-postgres-down:
	docker compose -f docker-compose.postgres-test.yml down --volumes

clean:
	rm -rf bin

help:
	@printf '%-8s %s\n' \
		build 'Compile the Factory CLI' \
		frontend-dev 'Watch UI source and reload at https://127.0.0.1:5173 (requires local TLS files)' \
		frontend-build 'Compile React dashboard assets into the embedded Go asset directory' \
		frontend-check 'Build React dashboard assets and verify the checked-in assets are current' \
		test-dashboard-e2e 'Run the authenticated operator dashboard browser test' \
		container-build 'Build the REST controller and worker images' \
		test 'Run all Go tests' \
		test-compose-local 'Build and smoke test the local Compose API control plane' \
		test-task-board-compose 'Run the task-board browser smoke with Pi in Compose' \
		fmt 'Format Go source files' \
		vet 'Run go vet' \
		test-postgres-up 'Start the disposable PostgreSQL 18 test service' \
		test-postgres 'Run PostgreSQL 18 Store, schedule, worker, webhook, migration, and issue-poller integration tests' \
		test-postgres-down 'Stop the PostgreSQL 18 test service' \
		clean 'Remove build artifacts' \
		help 'List available Make targets'
