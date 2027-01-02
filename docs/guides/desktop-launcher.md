# Desktop launcher

`factory start` runs Compose for one person on Linux or macOS, without a checkout. For local access only, unset `FACTORY_UI_BIND` and `FACTORY_UI_HOSTNAME` first: the launcher inherits both. For a shared server, use [`factory install`](server-install.md).

**Agents run inside the Worker, without the Docker sandbox**: they can read every project on it. Use only repositories you trust.

## Install

You need Docker Engine with the Compose plugin on Linux, or Docker Desktop on a Mac.

No release exists yet. Run `make build` on `main` with Go, Node.js 24 and [pnpm](../../CONTRIBUTING.md#packages-of-the-web-app), then set `FACTORY_IMAGE_TAG=dev`. Each release will have:

| Download | Install |
| --- | --- |
| `Factory-macOS_<version>.zip`, a universal `Factory.app` | Move the app to Applications. It is not signed or notarised: right-click it, choose Open, then Open again. If macOS still blocks it, choose Open Anyway under System Settings → Privacy & Security |
| `factory_<version>_linux_<arch>.tar.gz` | Follow its `INSTALL.txt`, which puts the binary in `~/.local/bin` and adds a menu entry |

## Use

| Command | Action |
| --- | --- |
| `factory start` | Start or open Factory |
| `factory status` | Check the address and response |
| `factory stop` | Stop and keep data |

Opening the app, or running `factory` without arguments and without a terminal, starts Factory behind a local status page in the browser. The browser then warns about Factory's local certificate.

`factory start` uses the first free port from 8443, trying ten, and remembers it. If another program takes that port later, Factory moves to the next free one.

## Settings

| Variable | Effect | Default |
| --- | --- | --- |
| `FACTORY_HOME` | State folder; the path must not contain `,` or `:` | `Factory` in the user configuration folder |
| `FACTORY_PROJECTS_DIR` | Folder for your own code; an absolute path | `~/.factory/projects` |
| `FACTORY_PROJECT` | Compose project name | `factory-desktop` |
| `FACTORY_UI_PORT` | UI port; an error if another program uses it | chosen as above |
| `FACTORY_REGISTRY` | Image name prefix | `ghcr.io/leehosanganson` |
| `FACTORY_IMAGE_TAG` | [Image tag](../reference/images.md); required unless the binary is a release | the binary's version |
| `FACTORY_SKIP_PULL=1` | Do not download images | |
| `FACTORY_NO_BROWSER=1` | Do not open a browser; the address is printed and logged | |

The projects folder is remembered in the state folder's `.env`. [Projects folder](../reference/worker-config.md#projects-folder) describes how agents use it.

## Files

The state folder has mode `0700`. It holds `.env` with the database password, `runtime/` with other secrets and settings, `docker-compose.yaml` and `launcher.log`. The database is in a Docker volume. The generated database password is removed from the log.

The launcher does not use a Claude Code login from your computer. Enter an API key in the browser.

## If it does not start

| Problem | Do |
| --- | --- |
| Docker is missing or not running | Install or start it, then run `factory start` again |
| `FACTORY_UI_PORT` is in use | Close the other program or set another port |
| A download fails | Check the connection and the image name. A private image shows the same message; the reason is in `launcher.log` |
| The disk is full | Free space in Docker, on a Mac in Docker Desktop's virtual disk. Factory does not check it before the start |
| Anything else | Read `launcher.log` in the state folder |

## Limits

- There is no backup command for this stack. `factory server backup` and `make backup` do not cover it.
- The macOS app has not been run on a Mac yet.
