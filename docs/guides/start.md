# Start with Factory

Run Factory on your own server, then [add a computer](#add-a-computer) if agents must work elsewhere too.

| You have | Follow |
| --- | --- |
| A Linux computer with Docker. The shortest way | [Docker](#docker) |
| A Kubernetes cluster | [Kubernetes](#kubernetes) |
| A NixOS machine, without Docker | [NixOS](#nixos) |

These steps run the newest build; there is no numbered release yet. **Agents change files and run programs: let in only people you trust.** [Workers](../../workers/README.md) shows what agents can reach in each setup, and which versions they have.

## Docker

You need Linux with [Docker Engine](https://docs.docker.com/engine/install/) and its Compose plugin. For Claude Code you also need an Anthropic API key; a Claude subscription is not enough here.

1. Start Factory and show its password. The first start takes a few minutes. If a command fails, for example because the folder `factory` exists, the rest does not run.

```sh
mkdir factory && cd factory &&
curl -fsSLO https://raw.githubusercontent.com/leehosanganson/factory/main/deploy/compose/compose.yaml &&
printf 'FACTORY_UI_HOSTNAME=localhost\nFACTORY_UI_BIND=127.0.0.1\nFACTORY_VERSION=dev\n' > .env &&
printf 'FACTORY_UID=%s\nFACTORY_GID=%s\n' "$(id -u)" "$(id -g)" >> .env &&
docker compose up -d &&
docker compose run --rm --no-deps --entrypoint cat prepare /data/setup/admin-password
```

2. Open `https://localhost:8443`. The browser warns, because Factory made its own certificate.
3. Sign in as `admin` with the password that the last command printed.
4. Under **Users → Agents**, open the Claude Code agent, choose a model, enter your key and select **Save and test**.
5. Write a ticket and assign it to the agent.

Run the commands as an ordinary user that may use Docker. As root, put an ordinary user's numbers, such as `1000`, in place of `$(id -u)` and `$(id -g)`, or Factory runs as root.

To open Factory from other computers, use a name that points at this one, such as `factory.home.arpa`, instead of `localhost`, and leave out `FACTORY_UI_BIND=127.0.0.1\n`. Then open `https://factory.home.arpa:8443`. An IP address does not work.

Next: [proxy, updates, backups and settings](docker-compose.md), or [let `factory install` manage a Docker server](server-install.md).

## Kubernetes

On Kubernetes, agents run in the Worker's Pod without a sandbox. Check the [requirements](kubernetes.md#what-you-need), then [install Factory](kubernetes.md#install) and [connect an agent](kubernetes.md#connect-an-agent).

## NixOS

You need a machine managed with a NixOS flake, a nixpkgs that has `pkgs.pi-coding-agent`, and a key for an AI service. Pi runs without a sandbox unless you [turn one on](nixos-server.md#change-the-worker).

1. Add `inputs.factory.url = "github:leehosanganson/factory";` to your flake, and pass `specialArgs = { inherit inputs; };` to `nixpkgs.lib.nixosSystem`.
2. In a root shell on the machine, make two private files. Enter each line followed by Enter and Ctrl+D. First give the admin password (16 characters or more), then the AI key, such as `ANTHROPIC_API_KEY=` and the key.

```sh
(set -eC; umask 077; cat > /etc/factory-admin; cat > /var/lib/factory-agent.env)
```

3. Add this module to the machine's `modules`, with your own host name in lower case. It must lead to this machine; an IP address does not work.

```nix
{ inputs, ... }: {
  imports = [ inputs.factory.nixosModules.factory-server ];
  services.factory-server = {
    enable = true;
    hostName = "factory.home.arpa";
    internalTLS = true;
    adminPasswordFile = "/etc/factory-admin";
    openFirewall = true;
  };
  services.factory-worker.instances.local.environmentFiles = [ "/var/lib/factory-agent.env" ];
}
```

4. Run `sudo nixos-rebuild switch --flake .#your-machine`, with your machine's name.
5. Open `https://factory.home.arpa/ui/` and sign in as `admin`. The browser warns until you [trust the certificate](nixos-server.md#install).
6. On the Board, select **Use Pi**, then write a ticket and assign it to the agent.

Next: [a public domain, other agents and updates](nixos-server.md), [backups](nixos-backup.md).

## Add a computer

To let agents work on another computer too, follow [Add a computer](add-a-computer.md) on each one.

**A server from the Docker steps cannot take another computer yet.** It can [run agents on its own Linux computer](docker-host-worker.md), outside the containers.
