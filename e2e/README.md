# End-to-end suite

`make e2e` checks Factory the way a user meets it: a fresh three-service stack, driven through the browser.

1. `make e2e-up` initializes a disposable runtime under `.local/e2e` and starts the normal `docker-compose.yaml` stack as Compose project `factory-e2e` on `https://localhost:18444`. `e2e/compose.yaml` adds a `model` service.
2. Playwright runs in the official Playwright image inside the UI container's network, so nothing is installed on the host and it works the same on Linux and Docker Desktop. The numbered specs run in order against the same stack, and each builds on the state the previous one left behind.
3. Controller and Worker are restarted. The specs tagged `@after-restart` then check that work survived.
4. The stack and its runtime are removed. A failed run leaves them in place for inspection, still reachable at `https://localhost:18444`; `make e2e-down` removes them.

| Spec | What a user does |
| --- | --- |
| `01-first-run` | Opens a new installation, enters the setup token, creates the operator account, signs in and out. |
| `02-model-setup` | Sees new work blocked until a model is ready, then chooses a model, checks it, and confirms it. |
| `03-task-and-follow-up` | Starts a Thread, reads the reply, and sends a follow-up that builds on the first task. |
| `04-after-restart` | After Controller and Worker restart, finds the earlier Thread and its replies, and runs new work. |

## The fake model

`fake-model.mjs` is a small OpenAI-compatible server. The Worker's real Pi agent talks to it through `e2e/pi/models.json`, so the whole path is real except the model's answers. It needs no credentials or network access, and it gives the same answers every run:

- "Reply only OK." (the readiness check) gets "OK".
- `create FILE containing "TEXT"` makes Pi call its write tool, then replies "Created FILE.".
- "what did you create?" answers from the earlier messages in the Thread.

The model logs one JSON line per request: `docker compose -p factory-e2e logs model`.

## Options

- `E2E_PORT=18500 make e2e` publishes the UI on another host port.
- After a failure, open `e2e/report/index.html` for screenshots and traces, and read service logs with `docker compose -p factory-e2e logs`.
- To iterate on a spec: run `make e2e-up`, run the `E2E_PLAYWRIGHT` command from the Makefile with `npx playwright test 01 02 03`, and run `make e2e-down` when done. The specs build on each other, so run them in order on a fresh stack.
