# Kubernetes options

Change these parts of a [Kubernetes setup](kubernetes.md) in your overlay, then run `kubectl apply -k .`.

## GitOps and Secrets

You need no checkout. Copy the files of [`overlays/example`](../../deploy/kubernetes/overlays/example) into your repository, delete the whole `secretGenerator` part of `kustomization.yaml`, and point `resources` and `components` at Factory. Give every address the same tag or full commit:

```yaml
resources:
  - namespace.yaml
  - ingress.yaml
  - secrets.yaml
  - https://github.com/leehosanganson/factory//deploy/kubernetes/base?ref=COMMIT
components:
  - https://github.com/leehosanganson/factory//deploy/kubernetes/components/postgres?ref=COMMIT
```

`secrets.yaml` is yours. It must make these Secrets in the `factory` namespace, with these keys. [Install](kubernetes.md#install) shows how to make each value.

| Secret | Keys |
| --- | --- |
| `factory-controller` | `admin-username`, `admin-password`, `api-key`, `database-url`, `model-key-secret`, `operator-verifier.json` |
| `factory-worker` | `remote-worker-secret` |
| `factory-postgres` | `postgres-password`. Leave it out with [your own PostgreSQL](#your-own-postgresql) |

With SOPS, encrypt three plain Secrets. With External Secrets, write three of these:

```yaml
apiVersion: external-secrets.io/v1
kind: ExternalSecret
metadata:
  name: factory-controller
spec:
  secretStoreRef: {kind: ClusterSecretStore, name: my-store}
  dataFrom:
    - extract: {key: factory-controller}
```

Pods wait until their Secrets exist. After a change, restart them: `kubectl -n factory rollout restart deploy`. The admin and database passwords are read on the first start only.

To upgrade, change the addresses and `FACTORY_VERSION` together. Pause your GitOps tool before a [backup or restore](kubernetes-backup.md).

## Your own PostgreSQL

Remove only `- ../../components/postgres` from `components` in `kustomization.yaml`. Keep `outside-worker` if you use it. Write the database URL into `secrets/database-url`, such as `postgres://factory:PASSWORD@db.example.com:5432/factory?sslmode=verify-full`.

Until the database answers, Kubernetes keeps restarting the Controller. Back up that database yourself.

## Downloads in S3

Downloads stay on the Controller's setup volume by default. To use S3 or Garage:

1. Add the [`file_store` setting](../features/rest-server-config.md#job-downloads) to the Controller's `server.json`.
2. Put the access key ID and secret in a Kubernetes Secret, as `s3-id` and `s3-secret`.
3. Project that Secret into the Controller's read-only `/etc/factory` volume. Do not mount it on the Worker.
4. Restart the Controller.

The volume backup does not include the bucket.

## Private work copies

The Controller removes private work copies 7 days after a ticket closes; reopening it resets the clock. To change that, set `FACTORY_WORK_COPY_DAYS` (1–365) in the Controller's environment, or `work_copy_days` in `server.json`, and restart it. The environment wins. Downloads and project branches stay.

## Home network and node network

The Worker in the cluster reaches no private address. To allow one, such as a model server, add this under `patches` in `kustomization.yaml`:

```yaml
  - target: {kind: NetworkPolicy, name: worker}
    patch: |-
      - op: add
        path: /spec/egress/-
        value: {to: [{ipBlock: {cidr: 192.168.1.20/32}}], ports: [{port: 11434}]}
```

If the Ingress controller uses the node's network, let the nodes' addresses reach the UI the same way: `name: ui`, `path: /spec/ingress/-`, `from` instead of `to`, port 8080. Add them to `FACTORY_INGRESS_ADDRESSES` too, separated by spaces.

## Your own images

[Build the images](../development/images.md) for the Controller, Worker and UI, then copy them to every node. On k3s:

```sh
registry=ghcr.io/leehosanganson
docker save "$registry/factory-controller:dev" "$registry/factory-worker:dev" "$registry/factory-ui:dev" -o factory-images.tar &&
sudo k3s ctr images import factory-images.tar
```
