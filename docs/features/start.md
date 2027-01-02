# Start with Factory

Factory runs on your own server. Pick one way to run it, follow its steps, then [add a computer](#add-a-computer) if you want agents to work somewhere else too.

| You have | Follow |
| --- | --- |
| A Linux computer with Docker. The shortest way | [Docker](#docker) |
| A Kubernetes cluster | [Kubernetes](#kubernetes) |
| A NixOS machine, without Docker | [NixOS](#nixos) |

There is no numbered release yet. These steps run the newest build. Agents change files and run programs, so let in only people you trust. [Workers](../../workers/README.md) shows for each setup where agents run, what they can reach there, and which versions they have.

## Docker

You need a Linux computer with [Docker Engine](https://docs.docker.com/engine/install/) and its Compose plugin. For Claude Code, you also need an API key from Anthropic. A Claude subscription alone is not enough here.

1. Start Factory and show its password. The first start takes a few minutes. If a command fails, for example because there is already a folder `factory`, the rest does not run.

```sh
mkdir factory && cd factory &&
curl -fsSLO https://raw.githubusercontent.com/leehosanganson/factory/main/deploy/compose/compose.yaml &&
printf 'FACTORY_UI_HOSTNAME=localhost\nFACTORY_UI_BIND=127.0.0.1\nFACTORY_VERSION=dev\n' > .env &&
printf 'FACTORY_UID=%s\nFACTORY_GID=%s\n' "$(id -u)" "$(id -g)" >> .env &&
docker compose up -d &&
docker compose run --rm --no-deps --entrypoint cat prepare /data/setup/admin-password
```

2. Open `https://localhost:8443`. Your browser warns you, because Factory made its own certificate. You can continue.
3. Sign in as `admin` with the password that the last command printed.
4. In **Users → Agents**, open the Claude Code agent. Under **Model**, choose a model, enter your key when asked and select **Save and test**.
5. Write your first ticket and assign it to the agent.

Factory runs as your own user, and its `data` and `projects` folders belong to you. Use an ordinary user that may run Docker. If you are root, put the numbers of an ordinary user, such as `1000`, in place of `$(id -u)` and `$(id -g)`, or Factory itself runs as root.

These commands open Factory on this computer only. To open it from other computers, use a name that points at this one, such as `factory.home.arpa`, instead of `localhost`, and leave out `FACTORY_UI_BIND=127.0.0.1\n`. An IP address does not work. Then open `https://factory.home.arpa:8443`.

More: [your own proxy, updates, backups and other settings](docker-compose.md), or [let `factory install` manage a Docker server for you](../guides/server-install.md).

## Kubernetes

You need a cluster you control, such as k3s, with an Ingress controller and a default storage class. You also need a host name that points at it, and `git`, `kubectl` 1.27 or later and `openssl` on your computer. Agents run in the Worker's Pod without a sandbox. [The full list](kubernetes.md#what-you-need) says what else to check.

1. Copy the example folder:

```sh
git clone https://github.com/leehosanganson/factory.git
cd factory/deploy/kubernetes/overlays
cp -r example my-factory
cd my-factory
```

2. In `settings.env`, set your host name and the addresses your cluster gives to Pods. In `ingress.yaml`, set your Ingress class.
3. In the same folder, make the secrets and add your certificate. The commands for both are under [Install](kubernetes.md#install).
4. Start Factory and wait until it is ready:

```sh
kubectl apply -k .
kubectl -n factory rollout status deploy/controller --timeout=10m
kubectl -n factory rollout status deploy/worker --timeout=10m
```

5. Open `https://` and your host name. Sign in as `admin` with the password in `secrets/admin-password`. Then [connect your agent](kubernetes.md#connect-an-agent) and assign it a ticket.

More: [updates, backups, GitOps and other settings](kubernetes.md).

## NixOS

You need a machine that you manage with a NixOS flake, a nixpkgs that has `pkgs.pi-coding-agent`, and a key for an AI service. The machine runs the Pi agent without a sandbox unless you [turn one on](../guides/nixos-server.md).

1. Add `inputs.factory.url = "github:leehosanganson/factory";` to your flake, and pass `specialArgs = { inherit inputs; };` to `nixpkgs.lib.nixosSystem`.
2. In a root shell on the machine, make two private files. After each command, type one line, press Enter, then Ctrl+D. The first line is the password you will sign in with, 16 characters or more. The second is the key for your AI service, such as `ANTHROPIC_API_KEY=` and the key.

```sh
(umask 077; cat > /etc/factory-admin)
(umask 077; cat > /var/lib/factory-agent.env)
```

3. Add this module to the machine's `modules` list, with your own host name, in lower case. It must lead to this machine on your network. An IP address does not work.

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

4. Rebuild with `sudo nixos-rebuild switch --flake .#your-machine`, using your machine's name.
5. Open `https://factory.home.arpa/ui/` and sign in as `admin`. Your browser warns you until you [trust Factory's certificate](../guides/nixos-server.md#install). On the Board, select **Use Pi**, then write a ticket and assign it to the agent.

More: [a public domain, other agents, backups and updates](../guides/nixos-server.md).

## Add a computer

Each setup above already has one place where agents run. You need this step only to let them work on another computer, and you repeat it for each one: follow [Add a computer](../guides/add-a-computer.md).

**A server from the Docker steps cannot take another computer yet.** It can run agents directly on its own Linux computer instead, outside the containers. The same page shows how.
