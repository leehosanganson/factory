# Build the images

Build the images to run your own changes with [Docker Compose](../guides/docker-compose.md) or [Kubernetes](../guides/kubernetes-options.md#your-own-images). In a checkout, on a computer with Docker:

```sh
registry=ghcr.io/leehosanganson
docker build --target controller -t "$registry/factory-controller:dev" . &&
docker build --target agent-worker -t "$registry/factory-worker:dev" . &&
docker build --target web -t "$registry/factory-ui:dev" . &&
docker build --provenance=false --target sandbox-agent -t "$registry/factory-sandbox-agent:dev" .
```

If you run Factory on another computer, copy them there with `docker save` and `docker load`. Skip `docker compose pull` for images you built. After building `dev` again, run `docker compose up -d --force-recreate`.

To change a coding agent's version in `agent-worker` and `sandbox-agent`, edit its exact version in `agent-tools/package.json` and in the label `factory.agents` of the `Dockerfile`, refresh `agent-tools/pnpm-lock.yaml` with `pnpm install --lockfile-only` in `agent-tools/`, and rebuild both images.

## Publish the images

| Workflow | Publishes |
| --- | --- |
| `.github/workflows/images.yml` | Builds both platforms. A manual run pushes nothing |
| `.github/workflows/ci.yml` | `dev`, after all checks on `main` |
| `.github/workflows/nightly.yml` | `nightly` and its dated tag |
| `.github/workflows/release.yml` | The exact tag, and `latest` for a stable release |

[Images and tags](../reference/images.md) explains the tags. GHCR packages are private at first: set each of the four to public once in its package settings, or a pull without a login fails.
