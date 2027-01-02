# Run Factory on Kubernetes

Run Factory on your own Kubernetes cluster, such as k3s on a home server. You copy one folder, fill in a few values and apply it. You get one Controller, one Worker, one UI and one PostgreSQL. The Worker can also [run on another machine](#run-the-worker-on-another-machine).

**Agents run inside the Worker's Pod, with no sandbox of their own.** An agent can read everything that Pod can read: every project, the coding agents' logins, the AI key it works with and the secret that connects the Worker to the Controller. Use only repositories and people you trust. The Docker sandbox needs the Docker socket, which would give agents the whole node, so it is not used here.

## What you need

- A cluster you control, and `kubectl` 1.27 or later and `openssl` on your computer.
- An Ingress controller. k3s comes with Traefik.
- A host name that points at the cluster, and a certificate for it. Factory needs `https`.
- A default storage class. `kubectl get storageclass` shows it.
- A network plugin that enforces NetworkPolicy, such as the one in k3s, Calico or Cilium. Without one, the rules that keep agents away from the database and your home network do nothing.
- About 1 GB of free memory, and up to 4 GB more while an agent works.

There is no versioned release yet. The images on `ghcr.io/leehosanganson` follow the newest code, and `FACTORY_VERSION` in `settings.env` picks one: `dev`, `nightly` or a dated tag such as `nightly-20261226`. See [Images and tags](../guides/desktop-launcher.md#images-and-tags). To run your own changes, [build the first three images](docker-compose.md#build-the-images) on a computer with Docker, then copy them to every node. For k3s:

```sh
registry=ghcr.io/leehosanganson
docker save "$registry/factory-controller:dev" "$registry/factory-worker:dev" "$registry/factory-ui:dev" -o factory-images.tar
sudo k3s ctr images import factory-images.tar
```

## Install

Copy the example. Git ignores your copy, so updates leave it alone.

```sh
cd deploy/kubernetes/overlays
cp -r example my-factory
cd my-factory
```

Do you keep your cluster in Git, or your secrets in another tool? Read [Your own GitOps repository and Secrets](#your-own-gitops-repository-and-secrets) first.

Then edit these files:

| File | What to set |
| --- | --- |
| `settings.env` | Your host name, the Factory version, and the addresses your cluster gives to Pods |
| `ingress.yaml` | Your Ingress class, and your certificate issuer if you use cert-manager |
| `remote-worker.json` | The coding agent, if not Claude Code. See [Connect an agent](#connect-an-agent) |
| `kustomization.yaml` | Volume sizes and storage class, if the defaults do not suit you |

Make the secrets, once, in the same folder. This stops if they already exist:

```sh
(
  set -eu
  umask 077
  mkdir secrets
  cd secrets
  random() { openssl rand -hex 32 | tr -d '\n'; }
  printf admin > admin-username
  random > admin-password
  random > api-key
  random > model-key-secret
  random > remote-worker-secret
  random > postgres-password
  printf 'postgres://factory:%s@postgres:5432/factory?sslmode=disable' "$(cat postgres-password)" > database-url
  printf '{"version":1,"principals":[{"id":"local-operator","token_sha256":"%s"}]}' "$(random | openssl dgst -sha256 -r | cut -d ' ' -f 1)" > operator-verifier.json
)
```

Keep a private copy of this folder. Without `model-key-secret`, saved AI keys cannot be read again.

Without cert-manager, add your own certificate:

```sh
kubectl create namespace factory
kubectl -n factory create secret tls factory-tls --cert=fullchain.pem --key=privkey.pem
```

Start Factory and wait until it is ready. The first start can take a few minutes:

```sh
kubectl apply -k .
kubectl -n factory rollout status deploy/controller --timeout=10m
kubectl -n factory rollout status deploy/worker --timeout=10m
```

## Your own GitOps repository and Secrets

You do not need a checkout, and you can use Secrets that Flux or Argo CD already manages, from External Secrets, SOPS or by hand. Copy the files of [`overlays/example`](../../deploy/kubernetes/overlays/example) into your repository. In `kustomization.yaml`, delete the whole `secretGenerator` part and point `resources` and `components` at Factory's repository. Give every address the same tag, or the same full commit:

```yaml
resources:
  - namespace.yaml
  - ingress.yaml
  - secrets.yaml
  - https://github.com/leehosanganson/factory//deploy/kubernetes/base?ref=COMMIT
components:
  - https://github.com/leehosanganson/factory//deploy/kubernetes/components/postgres?ref=COMMIT
```

`secrets.yaml` is yours. It must make these three Secrets in the `factory` namespace, with exactly these names and keys. The commands under [Install](#install) show how to make each value:

| Secret | Keys |
| --- | --- |
| `factory-controller` | `admin-username`, `admin-password`, `api-key`, `database-url`, `model-key-secret`, `operator-verifier.json` |
| `factory-worker` | `remote-worker-secret` |
| `factory-postgres` | `postgres-password`. Leave it out with [your own PostgreSQL](#your-own-postgresql) |

With SOPS, that file is three plain Secrets, encrypted. With External Secrets, it is three of these:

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

Then `kubectl apply -k .`, or let Flux or Argo CD apply the folder. Pods wait until their Secrets exist. When a Secret changes, restart the Pods yourself: `kubectl -n factory rollout restart deploy`. The admin password and the database password are used on the first start only.

To upgrade, change the addresses and `FACTORY_VERSION` together. Before a [backup](#back-up) or restore, pause the tool that applies the folder, for example with `flux suspend kustomization factory`, or it starts Factory again halfway. The commands there read `../../backup-pods.yaml`: copy that file from [Factory's repository](../../deploy/kubernetes/backup-pods.yaml) and use your copy.

## Sign in

Open `https://` and your host name. Sign in as `admin` with the password in `secrets/admin-password`. Invite people in **Users > People**.

Factory creates this account before it accepts any connection, so a stranger who finds the address first cannot claim it. Changing the file later does not change the password. Change it in Factory instead.

## Connect an agent

For Claude Code, sign in inside the Worker before activating the agent in **Users**: run the command below, type `/login` and follow the steps. The login stays on the Worker's volume.

```sh
kubectl -n factory exec -it deploy/worker -- claude
```

For another agent, change `harness_profiles` in `remote-worker.json` and run `kubectl apply -k .` again. You can list more than one. Keep only the agents you will use:

```json
"harness_profiles": {
  "claude": {"adapter": "claude", "executable": "/usr/local/bin/claude", "repositories": ["local"]},
  "codex": {"adapter": "codex", "executable": "/usr/local/bin/codex", "repositories": ["local"]},
  "gemini": {"adapter": "gemini", "executable": "/usr/local/bin/gemini", "repositories": ["local"]},
  "opencode": {"adapter": "opencode", "executable": "/usr/local/bin/opencode", "repositories": ["local"]},
  "pi": {"adapter": "a2a-pi", "executable": "/usr/local/bin/pi", "repositories": ["local"]}
}
```

Then create a ticket for the `local` repository, for example "Add a Hello section to README.md", and assign it to the agent. Each task stops after five minutes. Raise `job_timeout` in the same file to allow more.

## Store downloads in S3

The Controller removes private copies of work 7 days after the ticket closes. Reopening it resets the clock. Set `work_copy_days` in the server JSON or set `FACTORY_WORK_COPY_DAYS` in the Controller container environment and restart it. The environment takes precedence. Use an integer from 1 to 365. Ordinary downloads and project branches are not removed.

The Controller keeps downloads on the setup volume by default. To use Garage or S3 instead, add the [file_store setting](../reference/server-storage.md#files) to the Controller's `server.json`. Put the access key ID and secret in two keys named `s3-id` and `s3-secret` in a Kubernetes Secret. Project that Secret into the Controller's read-only `/etc/factory` volume alongside the database URL. Use the paths from the example. Do not mount these keys on the Worker. Restart the Controller after changes.

The volume backup does not include S3. Back up the database first, then the bucket prefix within seven days.

## Back up

Do this when no agent is working. Factory is not available until the last command. In your overlay folder:

```sh
(
  set -eu
  umask 077
  pack='cd /data && find . -mindepth 1 -maxdepth 1 -not -name lost+found -print0 | tar --null -T - -czf -'
  kubectl -n factory scale deploy/controller deploy/worker --replicas=0
  kubectl -n factory wait --for=delete pod -l 'app.kubernetes.io/name in (controller, worker)' --timeout=5m
  kubectl -n factory exec postgres-0 -- bash -c 'set -o pipefail; pg_dump -U factory -Fc -Z0 factory | gzip' > database.dump.gz
  kubectl -n factory apply -f ../../backup-pods.yaml
  kubectl -n factory wait --for=condition=Ready pod/backup-controller pod/backup-worker --timeout=5m
  kubectl -n factory exec backup-controller -- sh -c "$pack" > controller.tar.gz
  kubectl -n factory exec backup-worker -- sh -c "$pack" > worker.tar.gz
  gzip -t database.dump.gz controller.tar.gz worker.tar.gz
  kubectl -n factory delete -f ../../backup-pods.yaml
  kubectl -n factory scale deploy/controller deploy/worker --replicas=1
)
```

If a command fails, the rest does not run: fix the cause, run the last two commands to start Factory again, and take a new backup. When all is well, copy the whole overlay folder somewhere safe. The three files and `secrets/` belong together. They hold passwords, agent logins and everything your team wrote, and they are not encrypted.

## Restore

Restoring replaces everything in Factory. It first checks that the three files are whole, and stops at the first error. If it stops, fix the cause and run it all again. Use the same Factory version as the backup, or a newer one. On a new cluster, put your overlay folder back, with its `secrets/`, and follow [Install](#install) from the certificate on. Then, in that folder:

```sh
(
  set -eu
  gzip -t database.dump.gz controller.tar.gz worker.tar.gz
  kubectl -n factory scale deploy/controller deploy/worker --replicas=0
  kubectl -n factory wait --for=delete pod -l 'app.kubernetes.io/name in (controller, worker)' --timeout=5m
  kubectl -n factory exec postgres-0 -- dropdb -U factory --if-exists --force factory
  kubectl -n factory exec postgres-0 -- createdb -U factory factory
  gzip -dc database.dump.gz | kubectl -n factory exec -i postgres-0 -- pg_restore -U factory -d factory --exit-on-error
  kubectl -n factory apply -f ../../backup-pods.yaml
  kubectl -n factory wait --for=condition=Ready pod/backup-controller pod/backup-worker --timeout=5m
  for part in controller worker; do
    kubectl -n factory exec "backup-$part" -- find /data -mindepth 1 -not -name lost+found -delete
    kubectl -n factory exec -i "backup-$part" -- tar -C /data -xzpf - < "$part.tar.gz"
  done
  kubectl -n factory delete -f ../../backup-pods.yaml
  kubectl -n factory scale deploy/controller deploy/worker --replicas=1
)
```

## Upgrade

1. [Back up](#back-up) first. A newer Factory changes the database, and an older one may not be able to read it.
2. Get the new version of this repository.
3. Set `FACTORY_VERSION` in `settings.env` to the new tag, and run `kubectl apply -k .`. Use a dated tag such as `nightly-20261226`: with the same `dev` or `nightly` as before, nothing changes, because a node keeps an image it already has.

To go back, set the old version, apply, and [restore](#restore) the backup you made with it.

## Remove

This deletes Factory **and all its data**, including the volumes, unless your storage class is set to keep them:

```sh
kubectl delete namespace factory
```

`kubectl delete -k .` does the same. To stop Factory and keep the data, scale `deploy/controller` and `deploy/worker` to 0 as above.

## Run the Worker on another machine

Agents then run there and not in the cluster. They can reach whatever that machine can reach, also on your home network. On Linux, confine them with the [host sandbox](../reference/host-sandbox.md).

**If a Worker already runs in the cluster**, let its work finish and [back up](#back-up) before you change anything. Projects and conversations do not move to the other machine by themselves. Flux and Argo CD can delete the old Worker and its `worker-data` volume as soon as they apply the change.

In your overlay:

1. In `kustomization.yaml`, uncomment `../../components/outside-worker` under `components`. From your own repository, add its address instead: `https://github.com/leehosanganson/factory//deploy/kubernetes/components/outside-worker?ref=COMMIT`.
2. In `settings.env`, set `FACTORY_WORKER_ADDRESSES` to the address of that machine, for example `192.168.1.20`. Separate several addresses or networks with spaces.
3. With ingress-nginx, raise `proxy-body-size` in `ingress.yaml` to `12m`.
4. Run `kubectl apply -k .`.

This opens `/v1/worker/` at the same `https://` address, for those addresses only. Everyone else gets error 403. The Worker secret is always required. Anyone who has it can take jobs and receives the keys that go with them.

The list goes by the address that the Ingress controller sees. If it sees the address of a node or a load balancer instead of the Worker's, do not put that one in the list, or everyone is let in. Fix it first, as under [If something is wrong](#if-something-is-wrong), or use [a certificate](#a-certificate-for-the-worker). A Pod in `FACTORY_INGRESS_ADDRESSES` can claim any address, so for other Pods in the cluster only the secret counts.

On the other machine, set up a [NixOS or Mac Worker](../guides/nix-worker.md), or [any other computer](../guides/add-a-computer.md#another-computer):

- `controller_base_url` is `https://` and your host name. The machine must trust the certificate.
- `shared_secret_file` holds the same value as `remote-worker-secret`. Copy the file over a safe connection, such as `scp`. Only the Worker's account may read it.
- `repositories` may list only `local`. Make that Git repository yourself.

`remote-worker.json` in your overlay is then unused: the coding agents and their logins are the ones on the other machine. While no Worker is connected, queued jobs wait and, after about 15 seconds, new ones are refused.

`kubectl apply` leaves an old Worker and its volume in the cluster, and then both Workers take jobs. Once you have a backup of its files, delete it yourself: `kubectl -n factory delete deploy/worker networkpolicy/worker pvc/worker-data`.

In every other command on this page, leave out the Worker: `deploy/worker`, `pod/backup-worker`, the `worker` part and `worker.tar.gz`. Also remove `backup-worker` from your copy of `backup-pods.yaml`. Back up the other machine's Worker folder there.

### A certificate for the Worker

The address list does not help when the cluster hides visitors' addresses. The Worker can then show a certificate of its own at a second host name. Whoever has no such certificate cannot even send a request there. The Worker secret is still required.

1. On the Worker's machine, make the pair. The key never leaves that machine:

   ```bash
   openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -noenc -keyout worker.key -out worker.crt \
     -days 365 -subj /CN=factory-worker -addext basicConstraints=critical,CA:FALSE -addext extendedKeyUsage=clientAuth
   ```

2. In the Ingress controller, make an entrance for the second host name that requires a client certificate and trusts `worker.crt` only. Send `POST` requests below `/v1/worker/`, and nothing else, to the Service `controller` on port 8080. In Traefik that is a `TLSOption` with `RequireAndVerifyClientCert` and an `IngressRoute`; do not name the option `default`, which applies to every application. In ingress-nginx, use the `auth-tls-secret` and `auth-tls-verify-client` annotations.
3. Add a NetworkPolicy that lets the Ingress controller's Pods reach the Controller on port 8080.
4. Set `FACTORY_WORKER_ADDRESSES` to `255.255.255.255/32`, which matches nobody, so the main address refuses every Worker.
5. In the Worker's settings, use the second host name in `controller_base_url`, and set `client_cert_file` and `client_key_file`. The key must belong to the Worker's account with mode `0600`.

Check it: without a certificate, `curl https://SECOND-HOST-NAME/v1/worker/claims` must fail before any answer arrives. To shut a Worker out, remove its certificate from the entrance. Write down when it expires; the Worker stops getting work on that day.

## Your own PostgreSQL

Remove the `components` lines from `kustomization.yaml`, and write your database URL into `secrets/database-url`, for example `postgres://factory:PASSWORD@db.example.com:5432/factory?sslmode=verify-full`. If the database is not there yet, the Controller stops and Kubernetes starts it again until it is. Back up that database your usual way.

## Something on your home network

The Worker in the cluster reaches the internet but no private address. To let agents use one, such as a model server, add this under `patches` in `kustomization.yaml`:

```yaml
  - target: {kind: NetworkPolicy, name: worker}
    patch: |-
      - op: add
        path: /spec/egress/-
        value: {to: [{ipBlock: {cidr: 192.168.1.20/32}}], ports: [{port: 11434}]}
```

If your Ingress controller uses the node's own network, the UI may refuse it. Add the nodes' addresses the same way: `name: ui`, `path: /spec/ingress/-` and `from` instead of `to`, with port 8080. Put them in `FACTORY_INGRESS_ADDRESSES` as well, separated by spaces.

## If something is wrong

- `kubectl -n factory get pods` shows what is not running, and `kubectl -n factory logs deploy/controller` says why.
- **The page says "This address is not secure":** it was opened at an `http://` address. Open the Ingress's `https://` address.
- **Sign-in says the proxy changes Factory's address, or the page says to open Factory at its own address:** the Ingress changed the `Host` header, or `FACTORY_UI_HOSTNAME` is not the address you typed.
- **One person's wrong passwords lock everyone out:** `FACTORY_INGRESS_ADDRESSES` does not include the Ingress controller, or the cluster hides visitors' addresses before the Ingress sees them. For the second, set `externalTrafficPolicy: Local` on the Ingress controller's Service.

## Limits

- One of each Pod. Do not raise `replicas`. Factory is away for a short time during upgrades and when a node fails.
- Traffic between the Pods is not encrypted: from the Ingress to the UI, and between the UI, the Controller, the Worker and PostgreSQL. Use a cluster whose network you trust, or a network plugin that encrypts it.
- Agents can use the internet freely, so they can also open Factory's public address, as any stranger can. They still need an account to sign in.
- The Worker in the cluster reaches the internet over IPv4 only. It looks up names through the cluster's own DNS in `kube-system`; if yours runs elsewhere, change that rule in `base/network-policies.yaml`.
- Kubernetes Secrets are readable by anyone who can read Secrets in this namespace.
- `factory server backup` and `make backup` do not work with this setup.
