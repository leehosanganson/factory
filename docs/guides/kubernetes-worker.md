# Kubernetes with a Worker on another machine

Agents then run on that machine, not in the cluster, and can reach whatever it reaches, your home network included. On Linux, confine them with the [host sandbox](../features/rest-worker.md#host-sandbox).

**If a Worker already runs in the cluster, let its work finish and [back up](kubernetes-backup.md#back-up) first.** Projects and conversations do not move to the other machine, and Flux or Argo CD can delete the old Worker and its `worker-data` volume as soon as they apply the change.

## In the cluster

1. In `kustomization.yaml`, uncomment `../../components/outside-worker` under `components`. From your own repository, add `https://github.com/leehosanganson/factory//deploy/kubernetes/components/outside-worker?ref=COMMIT` instead.
2. In `settings.env`, set `FACTORY_WORKER_ADDRESSES` to the machine's address, such as `192.168.1.20`. Separate several addresses or networks with spaces.
3. With ingress-nginx, raise `proxy-body-size` in `ingress.yaml` to `12m`.
4. Run `kubectl apply -k .`.
5. `kubectl apply` leaves the old Worker running, and both then take jobs. Once its files are backed up, delete it **and its volume**: `kubectl -n factory delete deploy/worker networkpolicy/worker pvc/worker-data`.

`/v1/worker/` is now open at the same `https://` address, for those addresses only; others get `403`. The Worker secret is always required: whoever has it can take jobs and receives their keys.

**The list uses the address that the Ingress controller sees.** If that is a node or a load balancer, do not list it, or everyone is let in. [Fix the source address](kubernetes.md#if-something-is-wrong) or use a [client certificate](#client-certificate). A Pod in `FACTORY_INGRESS_ADDRESSES` can claim any address, so against other Pods only the secret protects.

## On the other machine

Set up a [NixOS or Mac Worker](nix-worker.md), or [any other computer](add-a-computer.md#another-computer), with these settings:

| Setting | Value |
| --- | --- |
| `controller_base_url` | `https://` and your host name. The machine must trust its certificate |
| `shared_secret_file` | A file with the value of `remote-worker-secret`, readable only by the Worker's account. Copy it over a safe connection, such as `scp` |
| `repositories` | Only `local`, a Git repository that you make yourself |

The overlay's `remote-worker.json` is unused: this machine's coding agents and logins count. While no Worker is connected, queued jobs wait, and after about 15 seconds new ones are refused.

## Client certificate

Use this when the cluster hides visitors' addresses. The Worker connects to a second host name that admits only its certificate; the Worker secret is still required.

1. On the Worker's machine, make the pair. The key stays there.

   ```bash
   openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -noenc -keyout worker.key -out worker.crt \
     -days 365 -subj /CN=factory-worker -addext basicConstraints=critical,CA:FALSE -addext extendedKeyUsage=clientAuth
   ```

2. In the Ingress controller, make an entrance for the second host name that requires a client certificate and trusts only `worker.crt`. Forward `POST` requests below `/v1/worker/`, and nothing else, to the Service `controller` on port 8080.
   - Traefik: a `TLSOption` with `RequireAndVerifyClientCert` and an `IngressRoute`. Do not name the option `default`: it would apply to every application.
   - ingress-nginx: the `auth-tls-secret` and `auth-tls-verify-client` annotations.
3. Add a NetworkPolicy that lets the Ingress controller's Pods reach the Controller on port 8080.
4. Set `FACTORY_WORKER_ADDRESSES` to `255.255.255.255/32`, which matches nobody, so the main address refuses every Worker.
5. In the Worker's settings, use the second host name in `controller_base_url`, and set `client_cert_file` and `client_key_file`. The key must belong to the Worker's account with mode `0600`.
6. Check that `curl https://SECOND-HOST-NAME/v1/worker/claims` fails without a certificate, before any answer arrives.

To shut a Worker out, remove its certificate from the entrance. The Worker stops getting work on the day the certificate expires.
