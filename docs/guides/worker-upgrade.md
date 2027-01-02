# Upgrade a Worker and go back

For the person who runs a [Worker](../../workers/README.md). Settings, sign-in and the files of tickets stay where they are, so a ticket goes on with the next version and after going back.

Stopping a Worker ends its running jobs at once, and Factory does not run them again.

## Before you start

1. In **Settings → Compute**, pause the computer. It finishes its runs and starts nothing new. Wait until none is left. Queued tickets wait.
2. Keep the program or the image tag that you have now. `dev` and `nightly` move, so note a [fixed tag](../reference/images.md).
3. Update the server first, with its [backup](../reference/server-storage.md#upgrade), then the Workers.

## Upgrade

| Worker | Do this |
| --- | --- |
| Standard, in Docker Compose | It moves with the server: [Update](docker-compose.md#update). The sandbox image must be of the same version, so pull it too and restart the Worker |
| Kubernetes | It moves with the server: [Upgrade](kubernetes-backup.md#upgrade) |
| Linux, as a user service | Put the new `factory` where the old one was. Then run `systemctl --user restart factory-host-worker.service` |
| Linux, with NixOS | `nix flake update factory`, then `sudo nixos-rebuild switch` |
| Mac, with nix-darwin | `nix flake update factory`, then `sudo darwin-rebuild switch` |

## Check it

1. Run [`factory worker check`](../reference/worker.md#check-a-computer) on the computer: it names the version of the Worker and what is missing. In a container it is `/factory worker check`. With Nix, use the program and the `--config` path that the service starts with.
2. In **Settings → Compute**, see that the computer is connected and resume it.
3. Send a small ticket, and a follow-up on an older one.

Each run keeps the version of the Worker and of the agent that did it, when the Worker knows them. No screen shows them yet: read `worker_profile_version` and `program_version` of a finished run in the [ticket API](../reference/ticket-api.md). An older Worker or server leaves them out.

## Go back

Pause the computer first, as above. Going back needs no change to settings or files, unless you added a setting that the older version does not know. It then stops with `invalid schema`: remove that setting.

| Worker | Do this |
| --- | --- |
| Standard, in Docker Compose | Put the old `FACTORY_VERSION` in `.env` and run `docker compose pull && docker compose up -d` |
| Kubernetes | In the version of the repository that you had before, put the old `FACTORY_VERSION` in `settings.env` and run `kubectl apply -k .` |
| Linux, as a user service | Put the old `factory` back and restart the service |
| Linux, with NixOS | `sudo nixos-rebuild switch --rollback` |
| Mac, with nix-darwin | `sudo darwin-rebuild switch --rollback` |

With Nix, also put the old `flake.lock` back, or the next switch upgrades again.

**An older server does not start when a newer one has updated the tables of its database.** In Docker Compose and Kubernetes the server goes back together with the Worker, so it can then need the [backup](../reference/server-storage.md#upgrade), which loses everything since. A Worker on its own computer can go back alone.

## If a run was cut off

The ticket waits for you after about a minute. Changed files stay, except in the [Docker sandbox](../reference/docker-sandbox.md#a-stopped-run), which loses them. A follow-up waits until an admin settles the old run. That is not possible when it had begun to publish: see [Interrupted work](interrupted-work.md).
