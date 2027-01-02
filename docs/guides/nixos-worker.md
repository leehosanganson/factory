# NixOS server with a Worker on another machine

Agents run on a second machine; the [NixOS server](nixos-server.md) then needs no Pi.

## On the server

```nix
services.factory-server = {
  localWorker.enable = false;
  remoteWorkers.enable = true;
};
```

Leave out `localWorker.enable = false` to keep a Worker here too. `remoteWorkers.enable` opens `/v1/worker/` on the server's HTTPS address.

| Control | Rule |
| --- | --- |
| Address | `remoteWorkers.allowedAddresses`, for example `[ "192.168.1.20" ]`. The default is private networks. Caddy checks the address of the connection, so a proxy or router that replaces it defeats the list |
| Worker secret | Always required. **Anyone who has it can take jobs and receives the keys that go with them** |

## On the other machine

These steps are for a Worker from the Nix module, on NixOS or a Mac. On any other computer, do steps 1 and 2, then continue at step 3 of [Another computer](add-a-computer.md#another-computer).

1. Make `factory.home.arpa` resolve to the server.
2. With `internalTLS`, trust the server's [`root.crt`](nixos-server.md#install) in the system's list:
   - NixOS: `security.pki.certificateFiles = [ ./root.crt ];`
   - Mac: `sudo security add-trusted-cert -d -r trustRoot -k /Library/Keychains/System.keychain root.crt`. The nix-darwin option does not reach the Worker.
3. Set up a [NixOS or Mac Worker](nix-worker.md) with its own `worker_id` and:

```nix
controller_base_url = "https://factory.home.arpa";
shared_secret_file = "/var/lib/factory-worker-secret/shared";
```

4. Copy the secret. With `workerSecretFile`, give both machines the same secret through agenix or sops-nix instead.

```sh
ssh root@factory.home.arpa cat /var/lib/factory-secrets/remote-worker-secret | sudo sh -c '
  umask 077
  mkdir -p -m 755 /var/lib/factory-worker-secret
  cat > /var/lib/factory-worker-secret/shared
  chown factory-worker /var/lib/factory-worker-secret/shared'
```

5. Restart the Worker. On NixOS, clear the count of failed starts first; systemd stops trying after five:

```sh
sudo systemctl reset-failed factory-worker-main
sudo systemctl restart factory-worker-main
```

The Worker may list only repositories that the server knows: `local` and the names in `services.factory-server.repositories`. Make each checkout yourself.

## Limits

- Nothing is copied from the server's `/var/lib/factory-worker/local`. A ticket that started on one machine cannot continue on the other.
- Without a connected Worker, queued jobs wait, and after about 15 seconds new ones are refused.
- `remote Worker Controller rejected request` means a wrong address, secret or repository name. Correct it and restart the Worker.
