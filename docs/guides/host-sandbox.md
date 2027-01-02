# Turn on the host sandbox

Linux only. Agents still have network access; check [visible files and credentials](../reference/host-sandbox.md).

1. Install bubblewrap on the Worker PATH. On Debian or Ubuntu:

```sh
sudo apt install bubblewrap
command -v bwrap
```

2. Use a non-root account. Join and install enable confinement by default. With manual configuration add this field and restart:

```json
"host_sandbox": {"enabled": true}
```

3. Verify the Worker connects. On `host sandbox is not ready` it stops, never falls back. On Ubuntu 24.04+ if AppArmor blocks user namespaces, allow only bwrap in `/etc/apparmor.d/bwrap`:

```text
abi <abi/4.0>,
include <tunables/global>
profile bwrap /usr/bin/bwrap flags=(unconfined) {
  userns,
}
```

4. Reload and retry:

```sh
sudo apparmor_parser -r /etc/apparmor.d/bwrap
```
