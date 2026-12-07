# Disposable Compose integration tests

Run from the repository root. Requires Bash, Docker Compose with `!reset` support, jq, curl, OpenSSL, Git, GNU timeout, and prebuilt local images. These targets never pull or build implicitly. Build the application images with `make container-build`; build the browser image with `docker build -f frontend/Dockerfile.live -t factory-browser:local .`. PostgreSQL 18 must already be available locally.

## Offline UI regression

After `make frontend-build`, run `FACTORY_TEST_BROWSER_SECCOMP=/absolute/path/to/browser-seccomp.json make test-ui-recovery`. This separate target runs the current `frontend/live/thread-status.spec.ts` against current built assets using a prebuilt browser image (`FACTORY_TEST_BROWSER_IMAGE`, default `factory-browser:local`). It uses a network-disabled disposable container and mocked API responses; no Compose stack, credentials, model calls, or provider writes are involved. It checks operator list/detail status consistency and recovery from a failed list request. It does not run as part of the default frontend end-to-end suite and does not prove real backend behavior. The browser retains its sandbox; only the test and assets are mounted read-only. Results print to the terminal and the container is removed when it exits.

## Browser persistence

```sh
FACTORY_TEST_BROWSER_SECCOMP=/absolute/path/to/browser-seccomp.json make test-compose-persistence
```

The default spec is `persistence-qa.spec.ts`. Set `FACTORY_TEST_PERSISTENCE_SPEC=persistence-uat.spec.ts` to run the separate user-acceptance journey on its own fresh stack.

Use a host-compatible Chromium sandbox seccomp profile; the test does not disable the sandbox or run privileged. The existing Playwright QA test creates an account through the UI, saves settings, verifies them across a Controller restart, rejects the expired session, and checks that unconfigured work stays blocked. Both database snapshots must contain zero jobs, publication attempts, and execution attempts. This is not a full visual usability assessment.

## Real-model smoke

```sh
FACTORY_TEST_PI_DIR=/absolute/path/to/pi-config \
FACTORY_TEST_PROVIDER=your-provider \
FACTORY_TEST_MODEL=your-model \
make test-compose-smoke
```

The Pi directory must contain `auth.json` and `models.json`. Only disposable copies are mounted; those copies are removed during cleanup. Provider charges apply to readiness validation and the single job. The job has a five-minute Worker limit, makes a one-line fixture change, and has no configured GitHub provider. The runner checks API success, exact file contents, absence of other tracked or untracked changes, one database job, one execution attempt, and zero publication attempts. It does not equate agent completion with independent correctness.

## Browser task and follow-up

`make test-compose-journey` uses the same model inputs as the smoke target plus `FACTORY_TEST_BROWSER_SECCOMP` and `FACTORY_TEST_LIVE_AUTHORIZATION=approved`. It makes two real-model jobs: change the fixture to `ready`, reload the Thread, then change it to `verified`. It checks the shared Thread workspace and requires two database jobs/attempts with zero publication attempts. Provider charges apply. Rebuild the browser image to include `journey.spec.ts` and its existing collector.

## Images, evidence, and cleanup

Override local image defaults with `FACTORY_TEST_CONTROLLER_IMAGE`, `FACTORY_TEST_WORKER_IMAGE`, `FACTORY_TEST_UI_IMAGE`, `FACTORY_TEST_POSTGRES_IMAGE`, and `FACTORY_TEST_BROWSER_IMAGE`. Immutable image IDs are supported. Tests verify those supplied images, not necessarily the current checkout; rebuild images after application changes. Browser tests are embedded in the browser image, so rebuild it after test changes.

Each invocation uses a random Compose project and a private `/tmp/factory-compose-test.*` directory. The Controller API uses a random loopback-only port. Application state and test credentials never reuse existing stacks. The runner tears down owned containers, networks, and volumes on success, failure, or catchable interruption, and reports cleanup failures as test failures. SIGKILL and daemon failures can still require manual cleanup; use the project name in `start.log`, never broad Docker pruning.

The final output prints the evidence directory. It contains timestamped `application.log`, startup and cleanup logs, `db-before.txt`, `db-after.txt`, and browser phase logs/screenshots or API result files. Database counts are ordered jobs, publication attempts, execution attempts. Application logs are diagnostic evidence, not assertions based on fragile text matching. Keep this directory private: it can contain synthetic account credentials, browser sessions, and model output. Do not upload it wholesale. Remove it after review when no longer needed.
