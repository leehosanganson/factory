# Desktop launcher core

The `factory` binary can start the local Compose stack without a terminal: `factory start`, `factory stop` and `factory status`. A run with no arguments and no terminal (a double-click) behaves like `factory start`; with a terminal, the no-argument behaviour is unchanged. Status pages, launcher CI, and packaging are not implemented yet; this document covers the Go core and the image publishing workflow.

## What `factory start` does

1. Checks Docker: `docker version` and `docker compose version`, each with a timeout. It reports one of three states: missing, not running, or ok.
2. Reopens a running Factory before doing any other work. If `FACTORY_UI_PORT` is set, or `.env` records a port, and Factory answers there, the launcher prints the address, opens the browser and stops. No image is pulled, no setup runs and nothing is restarted. A port counts as Factory only when `https://localhost:<port>/ui` answers 2xx and the page title is `Factory Control Plane`.
3. Creates the state directory, `FACTORY_HOME` or the user configuration directory's `Factory` folder, with mode `0700`. It holds `runtime/`, `.env` (`0600`), `docker-compose.yaml` and `launcher.log`. The path must not contain `,` or `:`, because the setup container mounts it.
4. Downloads the worker image, `factory-worker`, unless `FACTORY_SKIP_PULL=1` or `FACTORY_IMAGE_TAG=dev` with the image already present locally.
5. Runs the same runtime setup as `make up` (`factory compose init`) inside that worker image, as the host user, with the state directory mounted at its own path. It creates the generated secrets, the Controller and Worker configuration, and a Git checkout whose first commit is made by Git in the container. Existing files are kept. The host does not need Git.
6. Picks the UI port: `FACTORY_UI_PORT` if set, else the port recorded in `.env`, else the first free port from 8443 across 10 candidates. The chosen port is recorded in `.env`. An explicit port that another program holds is an error. A recorded port that another program holds is replaced by the next free port, and the launcher prints that it did so.
7. Writes the embedded `docker-compose.yaml` on every start, so a new launcher build takes effect on the next start. It pulls the remaining images unless `FACTORY_SKIP_PULL=1`, or unless `FACTORY_IMAGE_TAG=dev` and all three are already present locally. It then runs `up --detach --wait`.
8. Prints `https://localhost:<port>/ui` and opens it with `xdg-open` on Linux or `open` on macOS. `FACTORY_NO_BROWSER=1` skips opening.

`factory stop` runs `compose down` and keeps the volumes. `factory status` prints the address, whether Factory answers there, and says plainly when another program holds the recorded port.

## Images and tags

Images are `${FACTORY_REGISTRY:-ghcr.io/leehosanganson}/factory-{controller,worker,ui}:${FACTORY_IMAGE_TAG}`. The default tag is the build version, but only when that version is a release such as `v1.2.3` or `v1.2.3-rc.1`. Any other build (`dev`, a bare commit hash, or a dirty tree) must set `FACTORY_IMAGE_TAG`, or the launcher refuses to start.

The release workflow (`.github/workflows/release.yml`) publishes the three images to GHCR at `ghcr.io/leehosanganson` for `linux/amd64` and `linux/arm64` only when a stable `vX.Y.Z` tag is pushed and the tests pass. The images are built by `.github/workflows/images.yml`, which the release workflow calls before it publishes the GitHub release. Each image gets the exact tag and also `latest`, which the launcher does not use. Pre-release tags such as `vX.Y.Z-pre` are refused by the release workflow, so no pre-release images are published, although the launcher accepts those tags. A manual `workflow_dispatch` run of `images.yml` builds both platforms and pushes nothing. No release has been made yet, so no images are published yet.

GHCR packages default to private. After the first tagged push, an operator must set each of `factory-controller`, `factory-worker` and `factory-ui` to public once in the package settings, or a pull without a login fails.

To pull other images, set `FACTORY_REGISTRY` to another image name prefix and `FACTORY_IMAGE_TAG` to the tag to pull, for example `FACTORY_IMAGE_TAG=v1.2.3`.

## Settings

| Variable | Effect |
| --- | --- |
| `FACTORY_HOME` | State directory. Defaults to the user configuration directory's `Factory` folder. Must not contain `,` or `:`. |
| `FACTORY_PROJECT` | Compose project name. Defaults to `factory-desktop`. |
| `FACTORY_IMAGE_TAG` | Image tag. Required for a development build. |
| `FACTORY_REGISTRY` | Image name prefix. |
| `FACTORY_UI_PORT` | UI port. Otherwise chosen as described above. |
| `FACTORY_SKIP_PULL=1` | Do not pull images. |
| `FACTORY_NO_BROWSER=1` | Do not open the browser. |

## Files and secrets

`launcher.log` records each step and the Compose output. The generated database password is redacted from the log and from the terminal output. The setup container prints only created, updated and kept paths, warnings and notes; it never prints secret values, so there is nothing to redact from its output. The launcher mounts no Claude Code login; the browser setup can save an API key instead.

## Verified

- Unit tests in `internal/launcher` use a fake `docker` and browser opener on `PATH` for: Docker missing, not running, and ok; the release-version tag rule and the dev tag rule; the home path check; state permissions; port fallback, the explicit-port rule and a recorded port held by another app; reopen before any pull or setup, with no `docker pull`, `docker run` or init call; pull skipping; the setup container's arguments; stop keeping volumes; status; and secret redaction. The unit tests run the setup in process, because a fake `docker` cannot run the container.
- `cmd/factory` tests cover the no-terminal default routing, the image-role restriction, and extra-argument rejection.
- `internal/localstack` tests cover `SetEnvValue`; the runtime setup itself is covered there and is unchanged for `make up`.
- `make compose-check` renders `docker-compose.yaml` and `internal/launcher/compose.yaml` and fails if their services, networks or volumes differ, apart from image and build settings.
- Linux only: the real stack was run on a local development build with `FACTORY_IMAGE_TAG=dev`, not on published images.

## Not done

- macOS has not been run; only the `open` command selection is in place.
- Images are published only on stable release tags after the tests pass, and no release has been made yet; no packaging exists.
- Status pages, CI for the launcher, and a double-click package are later slices.
- Identity is the page title, so a different app that uses the same title would be taken as Factory.
