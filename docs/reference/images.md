# Images and tags

The container images of Factory, for `linux/amd64` and `linux/arm64`. To build them yourself, see [Build the images](../development/images.md).

| Image | Used by |
| --- | --- |
| `ghcr.io/leehosanganson/factory-controller` | Every setup |
| `ghcr.io/leehosanganson/factory-worker` | Every setup |
| `ghcr.io/leehosanganson/factory-ui` | Every setup |
| `ghcr.io/leehosanganson/factory-sandbox-agent` | The Docker sandbox of the Compose file and `factory install` |

| Tag | Points to | Moves |
| --- | --- | --- |
| `dev` | Newest commit on `main` that passed all checks | After each merge |
| `nightly` | The newest `dev` build | Daily at 03:23 UTC |
| `nightly-YYYYMMDD` | The `nightly` of that day, when it moved | Fixed after that day |
| `vX.Y.Z`, `vX.Y.Z-<prerelease>` | That release. **None exists yet** | No |
| `latest` | The newest stable release. None exists yet | With each stable release |

Pin a dated tag or a digest if an installation must not change by itself. The label `org.opencontainers.image.revision` names an image's commit.

**An older build may not work with a database that a newer one changed.** Back up before you change the tag.

## Choose images

| Setup | Setting |
| --- | --- |
| [Docker Compose](../guides/docker-compose.md), [Kubernetes](../guides/kubernetes.md) | `FACTORY_VERSION`; Compose also `FACTORY_REGISTRY` |
| [`factory install`](../guides/server-install.md), [`factory start`](../guides/desktop-launcher.md) | `FACTORY_IMAGE_TAG` and `FACTORY_REGISTRY` |

A release build of the `factory` binary uses the images of its own version, never `latest`. Any other build refuses to start without `FACTORY_IMAGE_TAG`. With `FACTORY_IMAGE_TAG=dev`, the binary uses `dev` images that are already on the computer and does not download newer ones: run `docker pull` for each image first, or use `nightly`.
