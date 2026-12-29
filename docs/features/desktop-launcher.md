# Desktop launcher core

This page is for operators and developers who run Factory on their own computer. Members do not need the launcher or Docker: they open the web app at the address their team's Factory server gives them, sign in, and can install it from the browser, as described in [Install the web app](rest-web-ui.md#install-the-web-app).

The `factory` binary can start the local Compose stack without a terminal: `factory start`, `factory stop` and `factory status`. A run with no arguments and no terminal (a double-click) shows a status page in the browser and starts Factory behind it, as described below; with a terminal, the no-argument behaviour is unchanged. The two downloads and the versioned images are built only with a release tag (a stable `vX.Y.Z` or a prerelease), and no release has been made yet. `dev` and `nightly` images follow `main`; see [Images and tags](#images-and-tags).

## What `factory start` does

1. Checks Docker: `docker version` and `docker compose version`, each with a timeout. It reports one of three states: missing, not running, or ok.
2. Reopens a running Factory before doing any other work. If `FACTORY_UI_PORT` is set, or `.env` records a port, and Factory answers there, the launcher prints the address, opens the browser and stops. No image is pulled, no setup runs and nothing is restarted. A port counts as Factory only when `https://localhost:<port>/ui` answers 2xx and the page includes the Factory dashboard marker or the exact title used by older versions. The title `Factory` alone is not enough.
3. Creates the state directory, `FACTORY_HOME` or the user configuration directory's `Factory` folder, with mode `0700`. It holds `runtime/`, `.env` (`0600`), `docker-compose.yaml` and `launcher.log`. The path must not contain `,` or `:`, because the setup container mounts it.
4. Downloads the worker image, `factory-worker`, unless `FACTORY_SKIP_PULL=1` or `FACTORY_IMAGE_TAG=dev` with the image already present locally.
5. Runs the same runtime setup as `make up` (`factory compose init`) inside that worker image, as the host user, with the state directory mounted at its own path. It creates the generated secrets, the Controller and Worker configuration, and a Git checkout whose first commit is made by Git in the container. Existing files are kept. The host does not need Git. The launcher's stack runs agents inside the Worker, without the Docker sandbox that `make up` turns on for a new stack.
6. Picks the UI port: `FACTORY_UI_PORT` if set, else the port recorded in `.env`, else the first free port from 8443 across 10 candidates. The chosen port is recorded in `.env`. An explicit port that another program holds is an error. A recorded port that another program holds is replaced by the next free port, and the launcher prints that it did so.
7. Writes the same `docker-compose.yaml` used by `make up`. The binary includes the sandbox and public files too, but `factory start` uses only the base file. It pulls the remaining images unless `FACTORY_SKIP_PULL=1`, or unless `FACTORY_IMAGE_TAG=dev` and all three are already present locally. It then runs `up --detach --wait --no-build`, so Compose never builds from the state directory.
8. Prints `https://localhost:<port>/ui` and opens it with `xdg-open` on Linux or `open` on macOS. `FACTORY_NO_BROWSER=1` skips opening.

`factory stop` runs `compose down` and keeps the volumes. `factory status` prints the address, whether Factory answers there, and says plainly when another program holds the recorded port.

## Double-click status page

A double-click opens a status page in the browser at once, before Docker is checked. The page listens on `127.0.0.1` at a random port, and its path holds a random token. It shows the steps in plain words: checking Docker, downloading Factory (the first time can take a few minutes), setting up, starting, and opening Factory. A problem appears on the same page with one action, Try again, which runs the start again in the same process. Each failure has its own screen with fixed plain text, and the error itself is never sent to the page. A missing Docker names Docker Desktop and links to its download page. When Docker is installed but not running, macOS also gets a request to open Docker Desktop with `open -a Docker`, and the page says whether that request was made; the same request is made when Docker stops during the start. Docker stopping during the start is found by checking Docker again after a step fails, so it is reported as Docker and not as the step that failed. A port another program holds names the port number and says to close that program or restart the computer; when no port in the search range is free, the page says so without a number. A download that did not finish says to check the internet connection. A full disk is recognised only from Docker's own `no space left on device` output, because free space on the host does not show the space Docker Desktop has in its virtual disk. A stack that did not become ready in time is shown when `up --wait` fails while Docker still runs. A `FACTORY_*` setting that cannot be used has its own screen, and no step is marked as failed, because no step had run. Any other failure keeps a generic sentence. The screens for a download, a full disk, a stack that is not ready, a setting and any other failure show the path to `launcher.log`, with the home folder shortened to `~` so the user name does not appear; the Docker and port screens do not show it.

When Factory is ready the page redirects to `https://localhost:<port>/ui` after a short pause. Before it redirects, the page says briefly that the browser may warn about Factory's local certificate, that this is expected because Factory runs on this computer, and which button continues.

The helper exits after the redirect. A problem page that nobody has looked at for five minutes also ends the helper. A start that is still working keeps going after the page closes, and the helper exits when it finishes. Reopening a running Factory reaches the same page; reopen skips the download and setup steps and redirects once Factory answers.

With `FACTORY_NO_BROWSER=1` the page is not opened. Its address is printed and written to `launcher.log` as `status page: http://127.0.0.1:<port>/<token>/`. Every request must carry the token and the exact `127.0.0.1` Host, and the page sends no cross-origin headers and a strict Content-Security-Policy. `factory start` keeps its text output and opens the browser itself, with or without a terminal.

## Images and tags

Images are `${FACTORY_REGISTRY:-ghcr.io/leehosanganson}/factory-{controller,worker,ui}:${FACTORY_IMAGE_TAG}`. The launcher sets `FACTORY_CONTROLLER_IMAGE`, `FACTORY_WORKER_IMAGE` and `FACTORY_UI_IMAGE` from this registry and tag, replacing any values from the shell. The default tag is the build version, but only when that version is a release such as `v1.2.3` or `v1.2.3-rc.1`. A launcher built from a prerelease tag therefore pulls the images for its own version, never `latest`. Any other build (`dev`, a bare commit hash, or a dirty tree) must set `FACTORY_IMAGE_TAG`, or the launcher refuses to start.

The release workflow (`.github/workflows/release.yml`) publishes these three images and `factory-sandbox-agent`, which [`factory install`](server-install.md) uses, to GHCR at `ghcr.io/leehosanganson` for `linux/amd64` and `linux/arm64` when a `vX.Y.Z` or `vX.Y.Z-<prerelease>` tag is pushed and the tests pass. The images are built by `.github/workflows/images.yml`, which the release workflow calls before it publishes the GitHub release. It builds each platform on a machine of that platform, and moves the tags only after every image was built for both. Each image gets the exact tag. Only a stable `vX.Y.Z` tag also gets `latest`, which the launcher does not use. A prerelease tag such as `v0.1.0-alpha.1` gets its exact tag only and never moves `latest`. A manual `workflow_dispatch` run of `images.yml` builds both platforms and pushes nothing. No release has been made yet.

Two more tags follow `main`, for installations that test Factory before a release:

| Tag | Moves | To |
| --- | --- | --- |
| `dev` | After each merge | The newest commit on `main`, once its checks passed: on `main`, or in its pull request when that tested the same files (the last job of `.github/workflows/ci.yml`) |
| `nightly` | Once a day, at 03:23 UTC | The newest `dev` build, unchanged (`.github/workflows/nightly.yml`). Each move also gets a dated tag, such as `nightly-20261226` |

The launcher treats `FACTORY_IMAGE_TAG=dev` as images you built yourself: when they are already on the computer it does not download newer ones. Run `docker pull` for each image first, or use `nightly`.

Both tags move, so pin the digest as well if an installation must not change by itself. The label `org.opencontainers.image.revision` on an image names its commit. A database that a newer build has changed may not work with an older one.

GHCR packages default to private. After the first push, an operator must set each of `factory-controller`, `factory-worker`, `factory-ui` and `factory-sandbox-agent` to public once in the package settings, or a pull without a login fails.

To pull other images, set `FACTORY_REGISTRY` to another image name prefix and `FACTORY_IMAGE_TAG` to the tag to pull, for example `FACTORY_IMAGE_TAG=v1.2.3`.

## Install and open

The release workflow builds two downloads for each `vX.Y.Z` release and each prerelease tag, with GoReleaser in the same run as the GitHub release. A prerelease tag such as `v0.1.0-alpha.1` publishes a GitHub release marked Pre-release, which is not the latest release. No release has been made yet, so neither download exists yet.

On macOS, `Factory-macOS_<version>.zip` contains `Factory.app`, one universal binary for Apple Silicon and Intel. Unzip it and move `Factory.app` to Applications. The app is not signed or notarised yet, so macOS refuses the first open with an "unidentified developer" warning. Right-click `Factory.app`, choose Open, then choose Open again in the dialog. If macOS still blocks it, open System Settings, go to Privacy & Security, and choose Open Anyway for Factory.

The Mac app has no Dock icon and no window. Double-clicking it opens Factory's status page in the browser and starts Factory behind it, as described in [Double-click status page](#double-click-status-page). Docker Desktop must be running. Finder gives the app a minimal PATH, so the launcher also looks for `docker` in `/usr/local/bin` and `~/.docker/bin`, and adds the directory it finds to the PATH of the Docker commands it runs.

On Linux, `factory_<version>_linux_<arch>.tar.gz` contains the `factory` binary, `factory.desktop` and `INSTALL.txt`. Follow `INSTALL.txt`: copy the binary to `~/.local/bin`, then write the desktop entry to `~/.local/share/applications` with its `Exec` line set to that binary's absolute path, so the desktop session PATH does not matter. Then open Factory from the application menu. Docker Engine with the Compose plugin must be running.

The macOS app has not been run on a Mac yet, and Apple Silicon and Gatekeeper behaviour have not been checked. Signing and notarisation are a later slice.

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

## Projects folder

`factory start` keeps the projects folder for your own code at `~/.factory/projects`. Set `FACTORY_PROJECTS_DIR` to an absolute path to use another folder. A relative path is refused. The launcher creates the folder when it is missing and writes `FACTORY_PROJECTS_DIR` to the Compose `.env`. It also writes `FACTORY_PROJECTS_DISPLAY`: the folder shortened to `~/...` under your home folder, or only the folder's name anywhere else, so a full home path never reaches the browser. The Worker mounts the folder at `/var/lib/factory/projects`. See [REST worker processes](rest-worker.md#projects-folder) for how folder projects run.

## Files and secrets

`launcher.log` records each step and the Compose output. The generated database password is redacted from the log and from the terminal output. The setup container prints only created, updated and kept paths, warnings and notes; it never prints secret values, so there is nothing to redact from its output. The launcher mounts no Claude Code login; the browser setup can save an API key instead.

## Verified

- Unit tests in `internal/launcher` use a fake `docker` and browser opener on `PATH` for: Docker missing, not running, and ok; the release-version tag rule and the dev tag rule; the home path check; state permissions; port fallback, the explicit-port rule and a recorded port held by another app; reopen before any pull or setup, with no `docker pull`, `docker run` or init call; pull skipping; the setup container's arguments; stop keeping volumes; status; and secret redaction. The unit tests run the setup in process, because a fake `docker` cannot run the container.
- `cmd/factory` tests cover the no-terminal default routing to the status page, the image-role restriction, and extra-argument rejection.
- `internal/launcher/page_test.go` covers the status page with the same fake docker and browser: the page opens before any Docker check; Docker missing and not running reach the status JSON; Try again recovers after Docker is started; the token, the Host check and POST-only retry; the redirect URL on success; reopening a running Factory; shutdown after success and after an unvisited problem; the port-in-use screen; the macOS Docker Desktop path; and that failure screens carry no secret.
- `internal/localstack` tests cover `SetEnvValue`; the runtime setup itself is covered there and is unchanged for `make up`.
- `make compose-check` checks that switching from local to published images changes only image names, with and without the public and sandbox files.
- `internal/launcher/docker_test.go` covers the Docker fallback: it is used only when PATH lacks `docker`, it is prepended to the child PATH, and a `docker` already on PATH wins.
- Linux only: the real stack was run on a local development build with `FACTORY_IMAGE_TAG=dev`, not on published images.
- Linux only: the double-click status page was run with those images, followed with curl from the first step to success, and checked with an empty PATH for the Docker missing screen.
- `internal/launcher/problem_test.go` and `problem_display_test.go` cover the classification of a failed step, the full-disk message in Docker output, and each failure kind through `Start` with the fake docker (a failed download, a full disk, Docker stopping during the start, a stack that is not ready, an explicit port another program holds, no free port, and a setting that cannot be used). They also check the screen and log path for each kind, the settings screen leaving steps pending, and the `~` form of the log path.

## Not done

- The macOS app has not been run on a Mac; only the `open` command selection and the bundle layout are checked.
- The two downloads and the versioned images are built only on release tags (stable or prerelease) after the tests pass, and no release has been made yet. The prerelease path (Pre-release marking, no `latest`) is checked only by the GoReleaser config check and the workflow file review, not by a real prerelease.
- The macOS app is unsigned and not notarised; no app icon is included.
- The status page was not checked in a real browser for its certificate warning, and its screens were checked only by screenshot.
- Launcher CI is a later slice.
- Identity is the page title, so a different app that uses the same title would be taken as Factory.
- Free disk space is not checked before the start, because on macOS the space that matters is inside the Docker Desktop virtual disk; a full disk is found only when Docker reports it.
- The full-disk and Docker-stopped screens are reached through the fake docker only; no real Docker daemon was filled or stopped during a start.
- A download that fails for a reason other than the network, such as a private image package, still shows the download screen, which says to check the internet connection; its details are in the log.
