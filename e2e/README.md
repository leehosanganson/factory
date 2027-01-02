# End-to-end suite

`make e2e` checks Factory the way a user meets it: a fresh three-service stack, driven through the browser.

1. `make e2e-up` initializes a disposable runtime under `.local/e2e` and starts the normal `docker-compose.yaml` stack as Compose project `factory-e2e` on `https://localhost:18444`. `e2e/compose.yaml` adds a `model` service.
2. Playwright runs in the official Playwright image inside the UI container's network, so nothing is installed on the host and it works the same on Linux and Docker Desktop. The numbered specs run in order against the same stack, and each builds on the state the previous one left behind.
3. Controller and Worker are restarted. The specs tagged `@after-restart` then check that work survived, and the spec tagged `@github` connects GitHub to a fake one. Steps 1–3 run with `FACTORY_SIGN_IN=required`, so they exercise the account and sign-in.
4. The Controller is restarted with `FACTORY_SIGN_IN=off`, the Compose default. The spec tagged `@sign-in-off` then checks that a browser on this computer opens Factory without signing in.
5. The stack and its runtime are removed. A failed run leaves them in place for inspection, still reachable at `https://localhost:18444`; `make e2e-down` removes them.

| Spec | What a user does |
| --- | --- |
| `01-first-run` | Opens a new installation, creates the operator account without a setup token (the first visitor through the local web proxy), signs in and out. |
| `02-model-setup` | Sees new work blocked until an agent is ready, then checks the agent and uses it. In the sandbox, and with OpenCode or Gemini CLI, also saves a key and chooses a model. |
| `03-task-and-follow-up` | Starts a Thread, reads the reply, and sends a follow-up that builds on the first task. |
| `04-after-restart` | After Controller and Worker restart, finds the earlier Thread and its replies, and runs new work. |
| `05-sign-in-off` | With sign-in off (the Compose default), opens Factory from this computer without a password. |
| `06-github-pull-request` (`@github`) | Connects GitHub in Settings, adds a repository, and sees a finished task open a pull request. |
| `07-schedules` | Sets up a weekday task on the Schedules page in plain words, runs it now, waits for the run to finish, and pauses it. |
| `09-sample-feature` (`@sample`) | Gives one ticket to two agents: one builds from the project's decision and the design on the ticket, the other finds a fault, and the person approves the corrected result. Runs only with `make e2e-sample`. |

## The fake model

`fake-model.mjs` is a small server that speaks the Anthropic Messages API (Claude Code and OpenCode), the OpenAI chat-completions API (Pi), the OpenAI Responses API (Codex), and the Gemini API (Gemini CLI). By default the Worker's real Claude Code talks to it through `ANTHROPIC_BASE_URL` (set in `e2e/compose.yaml`); with `make e2e HARNESS=pi`, the real Pi agent talks to it through `e2e/pi/models.json`; with `make e2e HARNESS=codex`, the real Codex CLI posts to `/v1/responses` at `CODEX_BASE_URL` (set in `e2e/compose.yaml`) and must present `Bearer fake-key`; with `make e2e HARNESS=opencode`, the real OpenCode CLI posts to `/v1/messages` under `OPENCODE_BASE_URL` (set in `e2e/compose.yaml`) with the `fake-key` Anthropic key; with `make e2e HARNESS=gemini`, the real Gemini CLI posts to `/v1beta/models/{model}:generateContent` (or `:streamGenerateContent`) under `GEMINI_BASE_URL` (set in `e2e/compose.yaml`) with the `fake-key` Gemini key. The whole path is real except the model's answers. It needs no credentials or network access, and it gives the same answers every run:

- "Reply only OK." (the readiness check) gets "OK".
- `create FILE containing "TEXT"` makes the agent call its write tool, then replies "Created FILE.".
- An unknown model gets a 404 and a wrong API key a 401, in the provider's error shape.
- "what did you create?" answers from the earlier messages in the Thread.

`sample-model.mjs` plays both agents of spec 09. It reads the notes, the design and the finding from what the agent was given and guesses what is missing, so the spec fails when one of them does not arrive.

The model logs one JSON line per request: `docker compose -p factory-e2e logs model`.

## The fake GitHub

`fake-github/main.go` stands in for GitHub, using only the Go standard library.
It accepts one token, `e2e-fake-github-token-0123456789`, and serves one seeded repository, `e2e-owner/sample-app`.
Controller and Worker reach it only in the `e2efake` build, which `e2e/compose.yaml` sets with `GO_TAGS`.
Production builds compile in `https://api.github.com` and `https://github.com` only (`internal/provider/github_origins.go`).
The fake records pushed branches and pull requests, and counts requests that carry a wrong token, at `/inspect`.

## Options

- `make e2e HARNESS=pi` runs the same suite through Pi instead of Claude Code.
- `make e2e HARNESS=codex` runs the same suite through the Codex CLI. It is tested against this fake model only; the live OpenAI API is not exercised.
- `make e2e HARNESS=gemini` runs the same suite through the Gemini CLI. It is tested against this fake model only; the live Gemini API is not exercised.
- `make e2e SANDBOX=on` runs specs 01 to 03 and `@github` with the Worker's agents in the Docker sandbox, through the model gateway, as `make up` does by default. Without `SANDBOX=on`, `make e2e` runs the agents inside the Worker, whatever `make up` defaults to. `e2e/compose.sandbox.yaml` builds the gateway with the `e2efake` tag, which lets it call the fake model over plain HTTP (`internal/gateway/fake_model_e2efake.go`), and spec 02 saves the `fake-key` Anthropic key in the browser, since sandboxed agents use only keys saved there. Around the specs, the host checks that a labelled sandbox container started for each agent run and that no sandbox container or network is left afterwards. `make e2e-down` also removes any sandbox containers and networks the stack's Worker left behind.
- `make e2e-sample HARNESS=pi` runs specs 01 and 09 in the Docker sandbox with Claude Code and Pi on one Worker. `HARNESS` builds and the other one checks. The [Sample feature](../.github/workflows/sample-feature.yml) workflow runs both ways each night, by hand, and when a pull request changes the spec or its stand-ins. It needs Docker's containerd image store, because Factory records the agent's version only from an image that has a registry digest.
- `make e2e-tour` runs the same suite and saves a full-page screenshot of each step (including one phone-sized view) to `.local/tour`, for visual review. Without `E2E_TOUR`, the specs take no screenshots.
- `E2E_PORT=18500 make e2e` publishes the UI on another host port.
- After a failure, open `e2e/report/index.html` for screenshots and traces, and read service logs with `docker compose -p factory-e2e logs`.
- To iterate on a spec: run `make e2e-up`, install the packages once with `pnpm install --frozen-lockfile` in `e2e/`, run the `E2E_PLAYWRIGHT` command from the Makefile with `node_modules/.bin/playwright test 01 02 03`, and run `make e2e-down` when done. The specs build on each other, so run them in order on a fresh stack.
