.PHONY: up watch down logs frontend-dev build frontend-build frontend-check test-dashboard-e2e container-build test test-coverage fmt vet test-postgres-up test-postgres test-postgres-down clean help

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

# Local three-service stack. `make up PI_DIR=~/.pi/agent` also copies Pi credentials.
COMPOSE ?= docker compose
PI_DIR ?=
PI_SOURCE := $(if $(PI_DIR),$(shell cd "$(patsubst ~%,$(HOME)%,$(PI_DIR))" 2>/dev/null && pwd))

up:
	@if [ -n "$(PI_DIR)" ] && [ -z "$(PI_SOURCE)" ]; then echo "PI_DIR $(PI_DIR) is not a directory" >&2; exit 2; fi
	docker build --quiet --target pi-worker --tag factory-pi-worker:local . >/dev/null
	docker run --rm --user "$$(id -u):$$(id -g)" --env FACTORY_IMAGE_ROLE= --env HOME=/tmp \
		--volume "$(CURDIR):$(CURDIR)" --workdir "$(CURDIR)" \
		$(if $(PI_SOURCE),--volume "$(PI_SOURCE):/pi-source:ro") \
		--entrypoint /factory factory-pi-worker:local compose init $(if $(PI_SOURCE),--pi-dir /pi-source)
	$(COMPOSE) up --build --detach --wait
	@port="$${FACTORY_UI_PORT:-$$(sed -n 's/^FACTORY_UI_PORT=//p' .env)}"; printf '\nFactory is running at https://localhost:%s/ui\n' "$${port:-8443}"
	@if [ ! -e .local/factory-runtime/setup/web-passwords.json ]; then printf 'First-run setup token: %s\n' "$$(cat .local/factory-runtime/setup/setup-token)"; fi

watch:
	$(COMPOSE) -f docker-compose.yaml -f docker-compose.dev.yaml up --build --watch

down:
	$(COMPOSE) down

logs:
	$(COMPOSE) logs --follow

container-build:
	version=$$(git describe --tags --always --dirty 2>/dev/null || echo dev); \
	docker compose -f docker-compose.yaml build --build-arg VERSION=$$version controller worker ui

.PHONY: test-compose-persistence test-compose-smoke test-compose-journey test-ui-recovery

test-ui-recovery:
	@test -n "$(FACTORY_TEST_BROWSER_SECCOMP)" || { echo 'Set FACTORY_TEST_BROWSER_SECCOMP to an absolute sandbox profile path'; exit 2; }
	docker run --rm --pull never --network none --security-opt "seccomp=$(FACTORY_TEST_BROWSER_SECCOMP)" --security-opt label=disable --shm-size=256m \
		--mount "type=bind,src=$(CURDIR)/frontend/live/thread-status.spec.ts,dst=/app/live/thread-status.spec.ts,readonly" \
		--mount "type=bind,src=$(CURDIR)/internal/web/assets,dst=/run/test-assets,readonly" \
		$(if $(FACTORY_TEST_BROWSER_IMAGE),$(FACTORY_TEST_BROWSER_IMAGE),factory-browser:local) thread-status.spec.ts

test-compose-journey:
	bash scripts/test-compose.sh journey

test-compose-persistence:
	bash scripts/test-compose.sh persistence

test-compose-smoke:
	bash scripts/test-compose.sh smoke

test:
	go test ./...

test-coverage:
	go test ./... -coverprofile=coverage.out -count=1
	go run ./cmd/factory-coverage-gate -root . -profile coverage.out

fmt:
	gofmt -w $$(find . -name '*.go' -type f)

vet:
	go vet ./...

# Override the name for parallel test runs. No application volumes are mounted.
POSTGRES_TEST_CONTAINER ?= factory-postgres-test

test-postgres-up:
	@set -eu; \
	  docker run --detach --rm --name "$(POSTGRES_TEST_CONTAINER)" \
	    --label factory.disposable-postgres-test=true \
	    --env POSTGRES_USER=factory --env POSTGRES_PASSWORD=factory --env POSTGRES_DB=factory_test \
	    --publish 127.0.0.1::5432 --tmpfs /var/lib/postgresql \
	    --health-cmd 'pg_isready -U factory -d factory_test' \
	    --health-interval 2s --health-timeout 5s --health-retries 15 postgres:18 >/dev/null; \
	  trap 'docker rm -f "$(POSTGRES_TEST_CONTAINER)" >/dev/null 2>&1 || true' EXIT HUP INT TERM; \
	  attempts=0; \
	  until [ "$$(docker inspect --format '{{.State.Health.Status}}' "$(POSTGRES_TEST_CONTAINER)")" = healthy ]; do \
	    attempts=$$((attempts + 1)); \
	    [ "$$attempts" -lt 60 ] || { echo 'PostgreSQL test container did not become healthy' >&2; exit 1; }; \
	    sleep 1; \
	  done; \
	  trap - EXIT HUP INT TERM

test-postgres: test-postgres-up
	@set -eu; trap 'docker rm -f "$(POSTGRES_TEST_CONTAINER)" >/dev/null 2>&1 || true' EXIT HUP INT TERM; \
	  port="$$(docker port "$(POSTGRES_TEST_CONTAINER)" 5432/tcp | awk -F: '{print $$NF}')"; \
	  test -n "$$port" || { echo 'could not resolve published PostgreSQL test port' >&2; exit 1; }; \
	  FACTORY_TEST_POSTGRES_URL="postgres://factory:factory@127.0.0.1:$$port/factory_test?sslmode=disable" FACTORY_REQUIRE_POSTGRES_TEST=1 \
	  go test ./internal/api ./internal/jobs ./internal/server/runtime ./internal/issue/poller -run '^(TestPostgresRemoteWorkerHTTPFinishingFinalThreadJobNotifiesOwnerOnce|TestPostgresRemoteWorkerHTTPClaimCancelOrdering|TestPostgresOwnershipIntegration|TestPostgresStoreIntegration|TestPostgresWorkerIdentityAndSafeProgressIntegration|TestPostgresThreadNotificationAtomicTransitionAndConcurrentStores|TestPostgresWorkerSessionIntegration|TestPostgresWorkerCapabilityAuthenticationUsesDatabaseClock|TestPostgresWorkerSessionHeartbeatIsDurableAndFenced|TestPostgresWorkerSessionListingUsesNewestFirstBoundedKeyset|TestPostgresWorkerSessionAndWebhookMigrationsUpgradeFromV10|TestPostgresGitHubWebhookAdmissionIsAtomicAndDeliveryIdempotent|TestPostgresIntakeOwnerRegistrationAndTransferFencesAdapters|TestRunConfiguredPostgresStoreIntegration|TestRunConfiguredPostgresGitHubWebhookOwnerGenerationIntegration|TestPostgresControlPlaneAndSeparateWorkerProcess|TestIssuePollerPostgresGuardAndAdmissionIntegration|TestPostgresProvenanceConflictQuarantinesAndAdvancesScan|TestPostgresIssueAdmissionCreatesOneThreadAtomically|TestPostgresWorkerMappingReconciliationAndAuditFailureAtomicity|TestPostgresWorkerMappingLookupUsesCurrentCommittedRegistry|TestPostgresWorkerMappingAuthenticationIsLiveAcrossHandlers|TestPostgresScheduleRegistryFullRetainsPendingOccurrence|TestPostgresScheduleAllowsOverlappingQueuedOccurrences|TestPostgresScheduleRunsAssociateOnlyRetainedAdmittedJobs|TestPostgresScheduleRunMappingRecordsRevisionAndOccurrence|TestPostgresScheduleStorePersistsAndEnforcesRevision|TestPostgresScheduleAuditMigrationLeavesLegacyHistoryEmpty|TestPostgresScheduleOccurrenceAdmissionIsAtomicAcrossIndependentStores|TestPostgresScheduleDispatchRetryAfterLostCommitResponseDoesNotDuplicate|TestPostgresScheduleMutationAndDispatchSerializeWithCurrentRevision|TestPostgresThreadAdmissionAndDispatchShareCapacityGate|TestPostgresRemoteClaimBindsWorkerIdentityAtomically|TestPostgresRemoteClaimFiltersRepositoryCapabilities|TestPostgresRemoteClaimsRespectThreadOrder|TestPostgresRemoteAttemptFinishingFinalThreadJobNotifiesOwnerOnce|TestPostgresRemoteAttemptProtocol|TestPostgresRemoteFinishCannotDiscardProviderIntent|TestPostgresRemotePublicationPolicyIsStable)$$' -count=1 -v

test-postgres-down:
	@set -eu; \
	  label=$$(docker inspect --format '{{index .Config.Labels "factory.disposable-postgres-test"}}' "$(POSTGRES_TEST_CONTAINER)"); \
	  [ "$$label" = true ] || { echo 'refusing to remove a container without the test label' >&2; exit 1; }; \
	  docker rm -f "$(POSTGRES_TEST_CONTAINER)"

clean:
	rm -rf bin

help:
	@printf '%-8s %s\n' \
		up 'Build and start Factory locally; PI_DIR=~/.pi/agent copies Pi credentials' \
		watch 'Run the stack with rebuild-on-change (after make up)' \
		down 'Stop the stack and keep its data' \
		logs 'Follow service logs' \
		build 'Compile the Factory CLI' \
		frontend-dev 'Watch UI source and reload at https://127.0.0.1:5173 (requires local TLS files)' \
		frontend-build 'Compile React dashboard assets into the embedded Go asset directory' \
		frontend-check 'Build React dashboard assets and verify the checked-in assets are current' \
		test-dashboard-e2e 'Run the authenticated operator dashboard browser test' \
		container-build 'Build the Compose controller, Pi worker, and UI images' \
		test-ui-recovery 'Run offline browser status/recovery regression against built assets' \
		test-compose-journey 'Run real-model browser Thread and follow-up checks (provider charges apply)' \
		test-compose-persistence 'Run disposable browser persistence checks (prebuilt images required)' \
		test-compose-smoke 'Run disposable real-model smoke with file and DB checks (provider charges apply)' \
		test 'Run all Go tests' \
		fmt 'Format Go source files' \
		vet 'Run go vet' \
		test-postgres-up 'Start the disposable PostgreSQL 18 test service' \
		test-postgres 'Run PostgreSQL integration tests and remove the disposable container' \
		test-postgres-down 'Stop the PostgreSQL 18 test service' \
		clean 'Remove build artifacts' \
		help 'List available Make targets'
