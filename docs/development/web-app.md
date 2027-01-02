# Develop the web app

The source is in [frontend/src](../../frontend/src). Use Node.js 24, the pnpm version in [package.json](../../frontend/package.json) and Go for the embedded app.

## Local UI development with live reload

1. Run a local Factory server with the [web app enabled](../reference/web-proxy.md).
2. From the repository root, create a private development certificate with OpenSSL and start Vite:

```sh
mkdir -p .local/ui-dev
chmod 700 .local .local/ui-dev
(umask 077; openssl req -x509 -newkey rsa:2048 -nodes -keyout .local/ui-dev/key.pem -out .local/ui-dev/cert.pem -days 7 -subj /CN=localhost -addext 'subjectAltName=DNS:localhost,IP:127.0.0.1')
make frontend-dev
```

3. Open `https://127.0.0.1:5173/ui`. Accept the self-signed certificate only for your own server. Sign in and edit a source file: modules reload without rebuilding Go or embedded assets. Unsaved state may reset.
4. Stop with Ctrl-C. Never commit keys or deploy the dev server.

| Setting | Default or constraint |
| --- | --- |
| `FACTORY_UI_BACKEND` | `http://127.0.0.1:8080`. Loopback HTTP(S) origin without credentials. Proxies login, logout, session and API paths under `/ui/`, preserving Host and Origin |
| `NODE_EXTRA_CA_CERTS` | Trust your backend CA for HTTPS; do not disable verification |
| `FACTORY_UI_TLS_CERT`, `FACTORY_UI_TLS_KEY` | `../.local/ui-dev/cert.pem` and `../.local/ui-dev/key.pem` relative to `frontend`. Missing files or busy port stop startup |
| `FACTORY_SIGN_IN_TEST_ORIGIN` | Controller tests only. Replaces Google and GitHub endpoints with HTTP at localhost or 127.0.0.1 and a port |

## Shared screen behavior

Use these for every new screen. The [UI design skill](../../.agents/skills/ui-design/SKILL.md) covers announcements and layout.

| Part | Rule |
| --- | --- |
| Sheet, dialog, menu, confirmation | Open through [`layer.tsx`](../../frontend/src/layer.tsx). It traps Tab, closes only the top layer on Escape, returns focus and turns off letter shortcuts |
| Change a person makes | Run through `runAction` in [`actions.tsx`](../../frontend/src/actions.tsx). It leaves one message for 10 seconds, paused on hover or focus |
| Undo | Offer it only when the change can be taken back. It stays on the card for 10 minutes, until the next action, reload or sign-out. `Z` undoes the latest change |
| Named take-back, such as Stop | On the card only, not in the message |
| Typed text | Keep it when a request fails or a layer closes |

## Browser test tiers

Run from the root. Success means exit status zero.

```sh
make frontend-build
make frontend-check
make test-frontend-unit
make test-dashboard-e2e
```

| Target | Coverage |
| --- | --- |
| `frontend-build` | Dashboard assets only |
| `frontend-check` | Lint (warnings fail), type checks, tests and clean asset build |
| `test-frontend-unit` | Frontend unit tests |
| `test-dashboard-e2e` | Playwright Chromium, local server per parallel worker, separate account fixtures. Requires Python 3 and OpenSSL. Not a live provider or deployment check |

Set `FACTORY_E2E_WORKERS`, not `--workers`: server count must match. Main suite defaults to half the available cores (minimum one), four in CI. CI retries once and fails flaky tests.

For one spec using Docker instead of local Chromium, expect just the selected tests. `GREP` selects titles and `PLAYWRIGHT_ARGS` adds flags.

```sh
make e2e-spec SPEC=e2e/theme.spec.ts
```

## User journeys

1. Change the matching [feature](../../frontend/journeys) with each user-visible workflow change. Write one outcome per scenario in user terms without selectors or URLs. Use `@phone` to repeat at phone size.
2. Put common steps in `steps.ts`, area steps in `*.steps.ts` and shared helpers in `shared.ts`. Prefer role and accessible name. `factory.ts` defines the scripted agent.
3. Install PostgreSQL (`initdb`, `postgres`) on PATH or under `/usr/lib/postgresql`, or set `FACTORY_JOURNEYS_POSTGRES_BIN` to their directory. Run:

```sh
make test-dashboard-e2e DASHBOARD_E2E_SCRIPT=test:journeys
```

Each scenario gets its own server, Worker and database. Expect two parallel workers locally, four in CI. Journeys do not establish Docker sandbox access controls, real external integrations, push delivery or native install prompts.
