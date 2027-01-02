# Target architecture: stateless server and Workers

Status: partly built (Worker catalog/contract, Docker/host sandboxes, and file-store downloads exist; DB notes creation/migration, DB accounts/settings, cross-Worker continuation, universal sandboxes, the Worker choices of #1265, and built-in offsite backup remain). Last checked: 2 January 2027.

Goal, not today's behavior: delete and recreate the Controller or any Worker at any time, losing at most the currently running attempt. See [storage design](storage-design.md) for data persistence details.

![People and their own AI tools use the Factory server. Workers ask the server for work and ask AI services for a model. The server and Workers keep nothing. The database, the file storage and the code host keep everything, and a backup of the database and files is made every night in another place.](architecture/architecture.svg)

Dashed components are stateless; blue components hold durable state; numbers link to GitHub issues.

## Architectural rules

1. **Three durable homes only:** database, file store, or code host. No durable state lives solely on Controller or Worker local disks.
2. **Controller-only storage access.** Only the Controller talks to the database and file store; a Worker needs only the Controller address and its Worker secret/key.
3. **Outbound Worker connections.** Workers always initiate connections to the Controller so home/firewalled Workers need no inbound port.
4. **Isolated ephemeral runs.** Every attempt uses its own workspace copy and sandbox, deleted once its result is persisted.
5. **Runtime-supplied secrets.** The operator injects the database DSN, secret-encryption key, and agent credentials at startup. Factory never copies agent logins off a Worker.
6. **Single active Controller.** One Controller owns open live-editing sessions at a time; a replacement takes over after a brief interruption.

## Deployment topologies

![Three setups. One computer: server, Worker, database and a folder for files together. Workers on other computers: the server in one place, Workers on Linux or a Mac. Kubernetes: Pods without a volume, a database in the cluster or rented, and S3.](architecture/deployments.svg)

| Dimension | Docker Compose (one host) | NixOS (one host) | Kubernetes |
| --- | --- | --- | --- |
| Guide | [Docker Compose](../features/docker-compose.md) | [NixOS](../guides/nixos-server.md) | [Kubernetes](../features/kubernetes.md) |
| Runtime | Container | Systemd service | Pod |
| Database | Local container | Local service | In-cluster or external PostgreSQL |
| File store | Folder or S3 | Folder or S3 | S3 (or PVC for small installs) |
| Secrets | Private host files | Private files outside Nix store | Kubernetes Secrets |
| Default job sandbox today | Container (Docker) | Off unless enabled (bubblewrap) | None (shared Worker Pod) |
| Accounts/settings today | Server disk | Server disk | Server PVC |
| Notes today | Worker folder (DB notes incomplete) | Worker folder (DB notes incomplete) | Worker PVC (DB notes incomplete) |
| Unfinished work today | Worker disk (work copy uploaded, not resumable elsewhere) | Same | Worker PVC/host disk |
| Backup today | Manual offline (script in checkout stack) | Manual offline | Manual offline |
| Survives losing the host, after the move | Only with offsite backup | Only with offsite backup | Yes if DB and S3 are off-node (backup still required) |

Until the move is finished, every setup also depends on the local disks and volumes named in the "today" rows.

Workers run on any topology (offline Workers simply pause work) via [supported Workers](../../workers/README.md) (`Standard` Docker, `Kubernetes`, `Linux` Nix/systemd, `Mac` Nix/launchd) or custom Workers implementing the [Worker contract](../../workers/CONTRACT.md). A single-host deployment can replace binaries/containers freely, not its local storage.

## Ordered work ([#1270](https://github.com/leehosanganson/factory/issues/1270))

| Issue | Scope |
| --- | --- |
| [#981](https://github.com/leehosanganson/factory/issues/981) | Store notes in the database and their pictures/uploads in the file store |
| [#1271](https://github.com/leehosanganson/factory/issues/1271) | Move accounts and settings from server disk to the database |
| [#1272](https://github.com/leehosanganson/factory/issues/1272) | Resume a ticket on any Worker from saved work copies |
| [#1273](https://github.com/leehosanganson/factory/issues/1273) | Remove local disk requirements from Controller and Workers; add deletion test |
| [#1276](https://github.com/leehosanganson/factory/issues/1276) | Enforce a per-run sandbox across every deployment setup |
| [#1275](https://github.com/leehosanganson/factory/issues/1275) | Converge on one standalone HTTP Worker with no direct database access |
| [#1274](https://github.com/leehosanganson/factory/issues/1274) | Add scheduled offsite backup for operators without an external backup pipeline |

Beside these, in any order: [#1265](https://github.com/leehosanganson/factory/issues/1265) describes the Workers to choose from, [#982](https://github.com/leehosanganson/factory/issues/982) adds a second computer with Docker, and [#1263](https://github.com/leehosanganson/factory/issues/1263) makes setup one command.
