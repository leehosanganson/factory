# Run Factory on Kubernetes

Install one Controller, Worker, UI and PostgreSQL from a Kustomize overlay, on a cluster such as k3s.

**Agents run inside the Worker's Pod, without a sandbox.** An agent can read everything that Pod can: every project, the coding agents' logins, the AI key it works with and the secret that connects the Worker to the Controller. Use only repositories and people you trust.

See also [backup, restore and upgrade](kubernetes-backup.md), [GitOps, S3, PostgreSQL and network options](kubernetes-options.md) and [a Worker on another machine](kubernetes-worker.md).

## What you need

- `kubectl` 1.27 or later, `git` and `openssl` on your computer.
- An Ingress controller, a default storage class, and a host name with a TLS certificate.
- A network plugin that enforces NetworkPolicy, such as the one in k3s, Calico or Cilium. **Without one, nothing keeps agents away from the database and your home network.**
- About 1 GB of free memory, and up to 4 GB more while an agent works.

## Install

1. Copy the example. Git ignores the copy.

   ```sh
   git clone https://github.com/leehosanganson/factory.git &&
   cd factory/deploy/kubernetes/overlays &&
   cp -r example my-factory &&
   cd my-factory
   ```

2. Edit these files:

   | File | What to set |
   | --- | --- |
   | `settings.env` | `FACTORY_UI_HOSTNAME`; `FACTORY_VERSION`, a [tag](../reference/images.md); `FACTORY_INGRESS_ADDRESSES`, the cluster's Pod addresses (`10.42.0.0/16` on k3s) |
   | `ingress.yaml` | The Ingress class, and the issuer if you use cert-manager |
   | `remote-worker.json` | The [coding agents](#connect-an-agent), if not Claude Code |
   | `kustomization.yaml` | Volume sizes (Worker 20 Gi, Controller 5 Gi, PostgreSQL 10 Gi) and storage class |

3. Make the secrets once, in the same folder. This stops if they already exist.

```sh
(
  set -eu
  umask 077
  mkdir secrets
  cd secrets
  random() { value=$(openssl rand -hex 32); printf %s "$value"; }
  printf admin > admin-username
  random > admin-password
  random > api-key
  random > model-key-secret
  random > remote-worker-secret
  random > postgres-password
  password=$(cat postgres-password)
  printf 'postgres://factory:%s@postgres:5432/factory?sslmode=disable' "$password" > database-url
  token=$(openssl rand -hex 32)
  digest=$(printf %s "$token" | openssl dgst -sha256 -r)
  printf '{"version":1,"principals":[{"id":"local-operator","token_sha256":"%s"}]}' "${digest%% *}" > operator-verifier.json
)
```

   Keep a private copy of `secrets/`. Without `model-key-secret`, saved AI keys cannot be read again.

4. Without cert-manager, add your certificate:

   ```sh
   kubectl create namespace factory &&
   kubectl -n factory create secret tls factory-tls --cert=fullchain.pem --key=privkey.pem
   ```

5. Start Factory. The first start can take a few minutes.

```sh
kubectl apply -k . &&
kubectl -n factory rollout status deploy/controller --timeout=10m &&
kubectl -n factory rollout status deploy/worker --timeout=10m
```

6. Open `https://` and your host name. Sign in as `admin` with the password in `secrets/admin-password`. Changing that file later does not change the password; change it in Factory.

## Connect an agent

For Claude Code, sign in inside the Worker with `/login`, then activate the agent in **Users**. The login stays on the Worker's volume.

```sh
kubectl -n factory exec -it deploy/worker -- claude
```

For other agents, edit `harness_profiles` in `remote-worker.json` and run `kubectl apply -k .` again. Keep only the agents you use:

```json
"harness_profiles": {
  "claude": {"adapter": "claude", "executable": "/usr/local/bin/claude", "repositories": ["local"]},
  "codex": {"adapter": "codex", "executable": "/usr/local/bin/codex", "repositories": ["local"]},
  "gemini": {"adapter": "gemini", "executable": "/usr/local/bin/gemini", "repositories": ["local"]},
  "opencode": {"adapter": "opencode", "executable": "/usr/local/bin/opencode", "repositories": ["local"]},
  "pi": {"adapter": "a2a-pi", "executable": "/usr/local/bin/pi", "repositories": ["local"]}
}
```

A task stops after five minutes. Raise `job_timeout` in the same file to allow more.

## If something is wrong

`kubectl -n factory get pods` shows what is not running; `kubectl -n factory logs deploy/controller` says why.

| Problem | Cause and fix |
| --- | --- |
| "This address is not secure" | Open the `https://` address |
| Sign-in says the proxy changes Factory's address, or to open Factory at its own address | The Ingress changed the `Host` header, or `FACTORY_UI_HOSTNAME` is not the address you typed |
| One person's wrong passwords lock everyone out | Add the Ingress controller to `FACTORY_INGRESS_ADDRESSES`. If the cluster hides visitors' addresses, set `externalTrafficPolicy: Local` on the Ingress controller's Service |
| The UI refuses an Ingress controller on the node's own network | [Let the nodes in](kubernetes-options.md#home-network-and-node-network) |

## Limits

- Run one of each Pod; do not raise `replicas`. Factory is unavailable during upgrades and when a node fails.
- Traffic between Pods is not encrypted. Use a cluster network you trust, or a plugin that encrypts it.
- Agents can reach the whole internet over IPv4, and so Factory's public address, but no private address. DNS goes through `kube-system`; change `base/network-policies.yaml` if yours runs elsewhere.
- Anyone who can read Secrets in the namespace can read Factory's.
- `factory server backup` and `make backup` do not work here.

## Remove

This deletes Factory **and all its data**, unless the storage class retains volumes. `kubectl delete -k .` does the same.

```sh
kubectl delete namespace factory
```

To stop Factory and keep the data, scale `deploy/controller` and `deploy/worker` to 0.
