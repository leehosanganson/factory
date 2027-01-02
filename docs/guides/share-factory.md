# Share Factory with others

Let other people open a [stack from a checkout](checkout-stack.md), on a network you trust or on the internet.

**A member with an account can start agents on this computer.** Until you [limit who can open a project](../reference/project-access.md), everyone can open every project. Add only people you trust.

## On a network you trust

```sh
make up SHARE=factory.home.arpa
```

1. Use a lower-case DNS name that leads to this computer from each member's computer, such as a router's DNS name or a Tailscale name. An IP address, `localhost`, a port and a wildcard are refused. Factory runs no DNS.
2. Allow the UI port, normally 8443, only from your members' network, never from the internet.
3. Sign in at the printed address, normally `https://factory.home.arpa:8443/ui`. Without an account or admin settings, Factory makes `admin` with a random password in `.local/factory-runtime/setup/admin-password`.
4. [Trust the certificate](#trust-the-certificate) on each computer.
5. At the shared address, make an invite link for each person in **Users → People**. It works once, for 7 days unless you choose 1 to 14 (a member: at most 7), and uses the address where you made it.

Factory saves the name in `.env` and listens on `0.0.0.0`, unless `.env` already names another non-loopback address in `FACTORY_UI_BIND`. Variables in your shell override `.env`: unset those that conflict. Admin settings given only in the shell are not saved.

## Trust the certificate

The stack signs its own certificate. Sharing copies the public root certificate to `.local/factory-runtime/factory-root-ca.crt`. To copy it yourself:

```sh
docker compose cp ui:/data/caddy/pki/authorities/local/root.crt factory-root-ca.crt
```

For a stack of the desktop launcher, find the UI container with `docker ps` and use `docker cp <container>:/data/caddy/pki/authorities/local/root.crt factory-root-ca.crt`.

Send the file through a channel you trust, so that nobody can swap it. **Never copy `root.key`**, the private key beside it. Members need a new file only if the `task-board-tls` volume is deleted.

| System | Trust it |
| --- | --- |
| macOS | `sudo security add-trusted-cert -d -r trustRoot -k /Library/Keychains/System.keychain factory-root-ca.crt` |
| Windows, as administrator in PowerShell | `Import-Certificate -FilePath factory-root-ca.crt -CertStoreLocation Cert:\LocalMachine\Root` |
| Debian, Ubuntu | `sudo cp factory-root-ca.crt /usr/local/share/ca-certificates/ && sudo update-ca-certificates` |
| Fedora, RHEL | `sudo cp factory-root-ca.crt /etc/pki/ca-trust/source/anchors/ && sudo update-ca-trust` |
| Firefox, on any system | **Settings → Privacy & Security → View Certificates → Authorities → Import**, and trust it for websites |

## Put Factory on the internet

You need a server with a public address, Docker Compose 2.24.4 or later, a DNS `A` or `AAAA` record for your name, and ports 80 and 443 open.

1. On a new stack, skip to step 3. Factory creates the admin settings and password file. Do not create `.env` first: without `FACTORY_SANDBOX` it turns the sandbox off.
2. For an existing account without admin settings, save a password of 16 to 1024 characters in `.local/factory-runtime/setup/admin-password` with mode `0600`. Set `FACTORY_ADMIN_USERNAME` and `FACTORY_ADMIN_PASSWORD_FILE=/var/lib/factory/setup/admin-password` in `.env`. This does not reset your password.
3. Start Factory. Caddy can take a minute to get a certificate from Let's Encrypt.

   ```sh
   FACTORY_PUBLIC=1 make up SHARE=factory.example.com
   ```

4. Open `https://factory.example.com/ui` and sign in. Turn on [two-step sign-in](../features/rest-web-ui.md#two-step-sign-in) under **Account**.

`FACTORY_PUBLIC` takes only `0`, `1` or nothing. It stays in `.env`; add `FACTORY_PUBLIC=0` to share privately again. `FACTORY_ACME_EMAIL` is optional, for certificate notices. Public mode ignores `FACTORY_UI_PORT`.

To offer Google or GitHub sign-in, see [sign-in providers](../features/rest-web-ui.md#sign-in-with-google-or-github). The client secret goes in a `0600` file in `.local/factory-runtime/controller/`, which the Controller sees as `/etc/factory/`. Run `docker compose restart controller` afterwards.

### What public mode protects

- The Controller refuses to start without a valid name or the admin settings, and refuses a password in `FACTORY_ADMIN_PASSWORD`, so no stranger reaches first-run setup.
- Sign-in is always required.
- Browsers keep to `https://` for a year (`Strict-Transport-Security`).
- Only the web proxy publishes ports.

### What it does not protect

- Password checks are limited per address, per username and to 30 a minute for everyone together. Behind some proxies all visitors count as one address. Add rate limits in front of Factory if that matters.
- The desktop launcher does not offer public mode.

## Stop sharing

Unset conflicting shell variables, then run `make up SHARE=off`. It removes `FACTORY_PUBLIC`, `FACTORY_UI_HOSTNAME` and `FACTORY_UI_BIND` from `.env` and keeps accounts and data.
