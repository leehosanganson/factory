# Back up, restore and upgrade on Kubernetes

Use Bash in your working overlay, such as `deploy/kubernetes/overlays/my-factory`. Stop on any error. Check the cluster and pause Flux or Argo CD first (`flux suspend kustomization factory`); resume only after checking the running version and settings.

Without a checkout, substitute your path to [`backup-pods.yaml`](../../deploy/kubernetes/backup-pods.yaml). For external PostgreSQL, substitute its backup and restore commands and checks.

Wait for jobs before stopping [outside Workers](kubernetes-worker.md). Save and restore their folders separately, with `sudo` for other owners. Omit `deploy/worker`, `pod/backup-worker`, the Worker archive and `worker` loop item, and remove `backup-worker` from your manifest. Restart outside Workers last.

## Back up

Check that the overlay and `secrets/` match the running installation. Keep older dumps and archives out of this folder.

Each run makes a fresh private copy. For other owners' files use `sudo cp -a` instead of `cp -a`. Include actual secret files, not symlinks.

```bash
(
  set -euo pipefail
  umask 077
  backup=$(mktemp -d "$HOME/factory-backup.XXXXXXXX")
  cp -a . "$backup/overlay"
  pack='set -eo pipefail; cd /data; find . -mindepth 1 -maxdepth 1 ! -name lost+found -print0 | tar --null -T - -czf -'
  kubectl -n factory scale deploy/controller deploy/worker --replicas=0
  kubectl -n factory wait --for=delete pod -l 'app.kubernetes.io/name in (controller, worker)' --timeout=5m
  kubectl -n factory exec postgres-0 -- bash -c 'set -o pipefail; pg_dump -U factory -Fc -Z0 factory | gzip' > "$backup/database.dump.gz"
  kubectl -n factory apply -f ../../backup-pods.yaml
  kubectl -n factory wait --for=condition=Ready pod/backup-controller pod/backup-worker --timeout=5m
  kubectl -n factory exec backup-controller -- bash -c "$pack" > "$backup/controller.tar.gz"
  kubectl -n factory exec backup-worker -- bash -c "$pack" > "$backup/worker.tar.gz"
  (cd "$backup" && gzip -t database.dump.gz controller.tar.gz worker.tar.gz &&
    sha256sum database.dump.gz controller.tar.gz worker.tar.gz > SHA256SUMS)
  kubectl -n factory delete --ignore-not-found -f ../../backup-pods.yaml
  kubectl -n factory scale deploy/controller deploy/worker --replicas=1
  echo "$backup"
)
```

On failure, fix the cause, delete the backup Pods and scale back to one with the commands above, then retry from scratch.

Encrypt the entire printed directory off-site: it holds passwords, agent logins and work. Include separately managed Secrets. For [S3](kubernetes-options.md#downloads-in-s3), copy the bucket prefix after the database within seven days.

## Restore

**Replaces all data.** Keep the backup untouched. Use its Factory version and a working copy of its overlay at the original relative path. Keep shared files private and use `sudo` to put back other owners' files.

1. Keep users and Workers out. On a new cluster, [install](kubernetes.md#install) from the certificate step, without generating new secrets. Before applying, add `replicas: [{name: controller, count: 0}, {name: worker, count: 0}]` to `kustomization.yaml` (omit outside Workers). Wait for `postgres-0` to be ready instead of checking rollouts.
2. On existing clusters, scale down and wait as below before changing anything. Check or restore matching Secrets first, especially `model-key-secret` for saved keys. Ensure the database login matches PostgreSQL itself. Apply the saved overlay with zero replicas if settings or images changed.
3. Restore matching external files and downloads. Set `backup` to the saved directory. For an older backup without `SHA256SUMS`, independently verify the set before omitting only that check.

```bash
(
  set -euo pipefail
  : "${backup:?Set backup first}"
  (cd "$backup" && sha256sum -c SHA256SUMS)
  gzip -t "$backup/database.dump.gz" "$backup/controller.tar.gz" "$backup/worker.tar.gz"
  kubectl -n factory scale deploy/controller deploy/worker --replicas=0
  kubectl -n factory wait --for=delete pod -l 'app.kubernetes.io/name in (controller, worker)' --timeout=5m
  kubectl -n factory exec postgres-0 -- dropdb -U factory --if-exists --force factory
  kubectl -n factory exec postgres-0 -- createdb -U factory factory
  gzip -dc "$backup/database.dump.gz" | kubectl -n factory exec -i postgres-0 -- pg_restore -U factory -d factory --exit-on-error
  kubectl -n factory apply -f ../../backup-pods.yaml
  kubectl -n factory wait --for=condition=Ready pod/backup-controller pod/backup-worker --timeout=5m
  for part in controller worker; do
    kubectl -n factory exec "backup-$part" -- find /data -mindepth 1 -maxdepth 1 ! -name lost+found -exec rm -rf -- {} +
    kubectl -n factory exec -i "backup-$part" -- tar -C /data -xzpf - < "$backup/$part.tar.gz"
  done
  kubectl -n factory delete -f ../../backup-pods.yaml
  kubectl -n factory scale deploy/controller deploy/worker --replicas=1
)
```

On failure scale back to zero, fix the cause and repeat the restore, including scale-down. After success return the working overlay to one replica and check both rollouts.

## Upgrade

1. Keep users out until checks pass. [Back up](#back-up) and retain the exact images and checkout. A newer Factory changes the database, and an older one may not be able to read it.
2. Pull the new version of the repository.
3. Set `FACTORY_VERSION` in `settings.env` to a [dated tag](../reference/images.md), such as `nightly-20261226`. With the same `dev` or `nightly` as before nothing changes, because nodes keep an image they already have.
4. Run `kubectl apply -k .` and check [both rollouts](kubernetes.md#install). On failure fix and reapply, or [restore](#restore) with the saved version before letting anyone in.
