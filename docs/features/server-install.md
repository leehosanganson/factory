# Install a Factory server

Use a dedicated Linux server or virtual machine with Docker Engine, the Compose plugin and a user who can run Docker. Use only trusted teammates and repositories. Each job's agent runs in its own container by default, but the Worker has the Docker socket. Anyone who controls the Worker can control the host.

## Install

With the binary and images on the server, run `factory install`. No checkout or Make is needed at runtime. **No images have been released yet.** For now, build the binary and all four images from this checkout on the Docker host with Go and Docker:

```sh
go build -o bin/factory ./cmd/factory
registry=ghcr.io/leehosanganson
docker build --target controller -t "$registry/factory-controller:dev" .
docker build --target agent-worker -t "$registry/factory-worker:dev" .
docker build --target web -t "$registry/factory-ui:dev" .
docker build --provenance=false --target sandbox-agent -t "$registry/factory-sandbox-agent:dev" .
export PATH="$PWD/bin:$PATH" FACTORY_IMAGE_TAG=dev FACTORY_SKIP_PULL=1
factory install
```

Docker may also need to download PostgreSQL. Factory uses `FACTORY_REGISTRY` (default `ghcr.io/leehosanganson`) and the same [image tag rules as the desktop launcher](desktop-launcher.md). The sandbox helper is for tests only.

Open the printed address (normally `https://localhost:8443/ui`) on the server. Expect a local certificate warning. Read the private password file at the printed path and sign in as `admin`. You can delete that file after you have saved the password somewhere safe. Add an API key in **AI model settings**. Claude Code is the default; use `factory install --harness codex` to switch. `factory install --sandbox off` runs agents directly in the Worker without a sandbox. Use `--sandbox on` to switch back.

## Share

Point a private DNS name at the server, restrict the port to your trusted network, then run `factory install --share factory.home.arpa`. This listens on all interfaces by default. Send teammates the exported root certificate over a trusted channel, check its fingerprint and [trust the certificate](compose-local-control-plane.md#trust-the-certificate). Invite people in **Settings > Teammate accounts**.

For public HTTPS, use Compose 2.24.4 or later, point a public domain at this server and open TCP ports 80 and 443. Run `factory install --share factory.example.com --public` with your domain. Factory waits up to two minutes for a trusted certificate. A public server stays public when renamed. `factory install --share off` returns it to this computer only. To go from public to your own network, turn sharing off first, then share again without `--public`.

If a change fails halfway, the earlier settings may still be running. `factory server status` says so. Run `factory install` again to finish, or `factory server stop` to close the server.

## Manage the server

```sh
factory server status
factory server logs
factory server stop
factory install           # start again, keeping the saved choices
factory server uninstall # remove containers and networks, keep data
```

The private folder is `${XDG_DATA_HOME:-$HOME/.local/share}/factory-server`. It holds the settings, `launcher.log`, projects and `runtime/setup/admin-password`. PostgreSQL and the certificate authority use Docker volumes. Uninstall prints the exact commands to erase this data yourself. Factory does not erase it.

For a separate installation, set `FACTORY_HOME` to an empty folder, `FACTORY_PROJECT` to an unused Docker project name and `FACTORY_UI_PORT` to a free port before the first install. Use the same folder for every command. Do not point the desktop launcher or a checkout at this folder or project.
