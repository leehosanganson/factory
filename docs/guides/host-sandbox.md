# Turn on the host sandbox

Confine agents that run directly on your Linux computer. They keep full network access: read [what an agent can reach](../reference/host-sandbox.md#what-an-agent-can-reach) first.

1. Install bubblewrap. On Debian or Ubuntu:

   ```sh
   sudo apt install bubblewrap
   command -v bwrap
   ```

   The second command prints the path. `bwrap` must be on the Worker's PATH.

2. Run the Worker as an ordinary user. It refuses to start as root.
3. `factory worker join` and `factory worker install` turn the sandbox on by themselves. In a config you wrote yourself, add this field and restart the Worker:

   ```json
   "host_sandbox": {"enabled": true}
   ```

4. Check that the computer is connected in **Settings → Compute**.

If the Worker stops with `host sandbox is not ready`, the rest of the line gives the reason. Ubuntu 24.04 and later block user namespaces through AppArmor. Allow them for `bwrap` only, in `/etc/apparmor.d/bwrap`:

```text
abi <abi/4.0>,
include <tunables/global>
profile bwrap /usr/bin/bwrap flags=(unconfined) {
  userns,
}
```

Load the profile and start the Worker again:

```sh
sudo apparmor_parser -r /etc/apparmor.d/bwrap
```

On NixOS, set `host_sandbox` in the [Worker module](nix-worker.md).
