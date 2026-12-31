# The architecture we want

**You can throw away the server or a Worker at any time, start a new one, and lose nothing but the run that is going on.** This page shows the goal, not what works today. The table of issues below says what is missing.

![People and their own AI tools use the Factory server. Workers ask the server for work and ask AI services for a model. The server and Workers keep nothing. The database, the file storage and the code host keep everything, and a backup of the database and files is made every night in another place.](architecture/architecture.svg)

Dashed parts keep nothing. The blue part keeps everything. A number is the GitHub issue that gets us there.

## Rules

1. **Everything that matters has one of three homes:** the database, the file storage or the code host. Nothing is only on the disk of the server or a Worker.
2. **Only the server speaks to the database and the file storage.** A Worker needs the server's address and one secret.
3. **A Worker always calls the server,** never the other way round. So a Worker at home or behind a firewall needs no open port.
4. **Every run gets a copy and a sandbox of its own.** The copy is deleted when its result is saved.
5. **The owner gives the secrets at each start:** the database address, the key that seals saved secrets, and the sign-ins of the agents. Factory never copies a sign-in from a Worker.
6. **There is one server at a time.** It owns the open pages. A new one takes over after a short break.

## Ways to deploy it

The parts are always the same. Only their place differs.

![Three setups. One computer: server, Worker, database and a folder for files together. Workers on other computers: the server in one place, Workers on Linux or a Mac. Kubernetes: Pods without a volume, a database in the cluster or rented, and S3.](architecture/deployments.svg)

| | One computer, Docker Compose | One computer, NixOS | Kubernetes |
| --- | --- | --- | --- |
| Choose it when | You want to start fast on Linux | You already manage computers with Nix | You already have a cluster |
| Server | Container | Service | Pod |
| Database | Container on that computer | Service on that computer | In the cluster, or your own PostgreSQL |
| File storage | Folder, or S3 | Folder, or S3 | S3; a volume for a small setup |
| Secrets | Private files on that computer | Private files outside the Nix store | Kubernetes Secrets |
| Safe when the server's computer breaks | Only with a backup in another place | Only with a backup in another place | Yes, when the database and S3 do not depend on that node. A backup is still needed |

In each of these, Workers can also run on other computers. A Worker does not have to run all day: work waits until one can take it.

| Worker on | How |
| --- | --- |
| Linux | With Nix as a service. With Docker once [#982](https://github.com/leehosanganson/factory/issues/982) is done |
| Mac | With Nix as a service |
| Kubernetes | As a Pod |
| Anything else | Your own Worker that meets the same description ([#1265](https://github.com/leehosanganson/factory/issues/1265)) |

One computer cannot reach the whole goal, because its storage breaks with it. There you can throw away the programs, but not the disk.

### Where each way stands today

This is what each guide sets up by default.

| | Docker Compose | NixOS | Kubernetes |
| --- | --- | --- | --- |
| Guide | [Docker Compose](../features/docker-compose.md) | [NixOS](../features/nixos-server.md) | [Kubernetes](../features/kubernetes.md) |
| Sandbox for each run | Yes, a container | Only when turned on | No |
| Accounts and settings | On the server's disk | On the server's disk | On the server's volume |
| Notes | In folders on a Worker. Notes kept in PostgreSQL need no Worker, but moving there is not finished | The same | The same, on the Worker's volume |
| Unfinished work | On a Worker | On a Worker | On the volume of a Worker in the cluster, or on the other computer |
| Backup | By hand, with Factory stopped. The setup from the source code has a command for it | By hand, with Factory stopped | By hand, with Factory stopped |

## The way there

In this order. Each issue has its own stories and checks. [#1270](https://github.com/leehosanganson/factory/issues/1270) keeps them together.

| Issue | What it does |
| --- | --- |
| [#981](https://github.com/leehosanganson/factory/issues/981) | Notes in the database, their pictures in the file storage |
| [#1271](https://github.com/leehosanganson/factory/issues/1271) | Accounts and settings in the database |
| [#1272](https://github.com/leehosanganson/factory/issues/1272) | Continue a ticket on any Worker |
| [#1273](https://github.com/leehosanganson/factory/issues/1273) | The server and Workers without a disk of their own, with a test that deletes them |
| [#1276](https://github.com/leehosanganson/factory/issues/1276) | A sandbox for every run in every setup |
| [#1275](https://github.com/leehosanganson/factory/issues/1275) | One kind of separate Worker, without access to the database |
| [#1274](https://github.com/leehosanganson/factory/issues/1274) | A backup every night in another place, for people without a backup routine of their own |

Beside these, [#1265](https://github.com/leehosanganson/factory/issues/1265) describes the Workers to choose from, and [#1263](https://github.com/leehosanganson/factory/issues/1263) makes setup one command. How notes and files are stored is in the [storage design](storage-design.md).
