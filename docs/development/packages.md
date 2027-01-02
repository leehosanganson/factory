# Packages

## Install pnpm

`frontend/`, `e2e/` and `agent-tools/` are separate [pnpm](https://pnpm.io) projects with the same pnpm version in `package.json`. Corepack, part of Node.js 24, gets that version without root:

```sh
mkdir -p ~/.local/bin
corepack enable --install-directory ~/.local/bin pnpm
```

Put `~/.local/bin` on your `PATH`. On NixOS that program does not run. With Nix, `nix develop` gives you pnpm, Node.js, the Go version of CI and [the code map](checks.md#who-uses-a-function) instead. Run pnpm inside the project's folder, and leave out the `--` that npm needs after a script's name.

## Change a package

Choose a new package, scanner or tool by its licence and upkeep: a permissive licence (such as MIT, BSD or Apache 2.0) and active maintenance.

1. Run `make vulncheck` before you change packages or the Go version. It runs [govulncheck](https://go.dev/doc/security/vuln/) and `pnpm audit --audit-level=high` in `frontend/` and `e2e/`, not in `agent-tools/`. CI runs it too.
2. Edit `package.json` and run `pnpm install`, or run `pnpm update <name>`. Commit the lock file with it: `make` and CI stop when it does not fit.
3. An install script runs only when `allowBuilds` in `pnpm-workspace.yaml` names its package, and the install stops at one that is not listed. Read the script before you allow it.
4. Update the files that follow from the change:

| Changed | Also update |
| --- | --- |
| `go.mod`, `go.sum` | `vendorHash` in [`nix/package.nix`](../../nix/package.nix) |
| `frontend/pnpm-lock.yaml` | `hash` in [`nix/dashboard.nix`](../../nix/dashboard.nix) |
| An agent version in `agent-tools/`, or the contents of a Worker image | `worker.json` and pages in [`workers/`](../../workers/README.md), then `make workers-table` |

For a Nix hash, set it to `lib.fakeHash`, run `nix build .#factory` and copy the hash from the error. The **Nix** check fails until then, also for Dependabot.

## Updates

Dependabot proposes minor and patch updates each week for Go, npm packages, GitHub Actions and Docker images. Upgrade these by hand, in a pull request of their own:

- major versions
- the Alpine version in the name of the Node.js image (`node:24-alpine3.25`)
- the Go image, which follows `go.mod`
- `@playwright/test`, which must match the pinned Playwright image
