# Beta release-notes preview

A small, dependency-free Node.js sample for drafting a release title and notes.
The responsive, labeled form previews plain text using `textContent`. It uses no
external assets, application requests, packages, credentials, or persistence.
Draft input stays in the current page; nothing is sent to the server or saved.
Reloading restores the example draft. This is a local preview, not a publishing
tool or a production deployment example.

## Run locally

Use Node.js 24. From the repository root:

```sh
cd examples/beta-release-notes
node server.mjs
```

Open `http://127.0.0.1:3000`. Stop with Ctrl-C. `HOST` defaults to `127.0.0.1`
and `PORT` defaults to `3000`. To choose another local port:

```sh
HOST=127.0.0.1 PORT=3001 node server.mjs
```

Only `GET /` and `GET /healthz` are served. Health returns
`{"status":"ok"}`; all other routes and methods return 404. Importing
`createServer()` from `server.mjs` does not open a listener.

## Test

From this sample directory:

```sh
node --test server.test.mjs
```

Tests use real HTTP on an ephemeral loopback port, verify the page, health,
missing routes and unsupported methods, and close the server afterward.
No package installation or outbound network access is needed.

## Optional disposable Docker preview

These commands are instructions only; Docker is not required for local tests.
With Docker available and `node:24-alpine` already available locally, run from
this sample directory. Building may otherwise require fetching the base image;
do not do that in an offline environment.

```sh
docker build --pull=false -t beta-release-notes-preview .
docker run --rm --name beta-release-notes-preview -p 127.0.0.1:3000:3000 beta-release-notes-preview
```

Open `http://127.0.0.1:3000`. The process runs as the container's `node` user.
`HOST=0.0.0.0` allows access inside the container, while the explicit
`127.0.0.1` port mapping keeps the published host port loopback-only. Do not
replace it with a public binding. No volumes or credentials are needed.
Stop with Ctrl-C; `--rm` removes the disposable container. Optionally remove
the local image afterward:

```sh
docker image rm beta-release-notes-preview
```

This sample has no authentication, TLS, persistence, or production hardening.
Do not deploy it or expose it publicly.

## Task notes

The sample is intentionally isolated in these five files. Standard-library HTTP
and Node's built-in test runner keep setup small and allow loopback-only checks.
Docker execution and browser-based visual verification are not part of these
checks.
