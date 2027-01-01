# Evaluates the nix-darwin module for an Apple silicon Mac and the NixOS
# module, without a darwin builder: only the generated launchd plist, start
# script text and unit settings are inspected. It also checks that a secret in the
# Nix store fails the assertions on both platforms.
{
  self,
  pkgs,
  nix-darwin,
}:

let
  inherit (pkgs) lib;

  settings = secretFile: {
    controller_base_url = "https://factory.example";
    shared_secret_file = secretFile;
    worker_id = "mac-mini";
    repositories.widget = "/Users/Shared/checkouts/widget";
    harness_profiles.claude = {
      adapter = "claude";
      executable = "/opt/homebrew/bin/claude";
      repositories = [ "widget" ];
    };
    limits = {
      job_timeout = "30m";
      harness_output_bytes = 1048576;
    };
  };

  # The checks below show what the modules do. This is what the descriptions say about it.
  eachJob = folder: (lib.importJSON (../../workers + "/${folder}/worker.json")).sandbox.each_job;

  storeSecret = toString (pkgs.writeText "not-a-secret" "placeholder");

  darwinWith = secretFile: darwinWithSettings (settings secretFile);
  darwinWithSettings =
    workerSettings:
    nix-darwin.lib.darwinSystem {
      system = "aarch64-darwin";
      modules = [
        self.darwinModules.factory-worker
        {
          system.stateVersion = 6;
          services.factory-worker = {
            enable = true;
            instances.main = {
              settings = workerSettings;
              environment.DOCKER_HOST = "unix:///var/lib/factory-worker/.colima/default/docker.sock";
              environmentFiles = [ "/var/lib/factory-worker/secrets/env" ];
            };
          };
        }
      ];
    };

  nixosWith =
    secretFile:
    (pkgs.nixos {
      imports = [ self.nixosModules.factory-worker ];
      boot.loader.grub.enable = false;
      fileSystems."/" = {
        device = "/dev/null";
        fsType = "ext4";
      };
      system.stateVersion = "25.11";
      services.factory-worker = {
        enable = true;
        instances.main = {
          settings = settings secretFile;
          supplementaryGroups = [ "docker" ];
        };
      };
    }).config;

  failedAssertions = config: map (a: a.message) (lib.filter (a: !a.assertion) config.assertions);

  darwin = (darwinWith "/var/lib/factory-worker/secrets/shared").config;
  plist = darwin.environment.launchDaemons."org.nixos.factory-worker-main.plist".text;
  startScript = darwin.launchd.daemons.factory-worker-main.script;
  nixos = nixosWith "/run/agenix/factory-worker-shared";
  unit = nixos.systemd.services.factory-worker-main;

  serverWith = serverOn pkgs.stdenv.hostPlatform.system;
  serverOn =
    system: hostName: extra:
    (import (pkgs.path + "/nixos/lib/eval-config.nix") {
      inherit system;
      modules = [
        self.nixosModules.factory-server
        {
          system.stateVersion = "25.11";
          boot.loader.grub.enable = false;
          fileSystems."/" = {
            device = "/dev/null";
            fsType = "ext4";
          };
          services.factory-server = {
            enable = true;
            inherit hostName;
            adminPasswordFile = "/etc/factory-admin";
            repositories.widget = "/srv/widget";
          };
        }
        extra
      ];
    }).config;
  # A server whose Workers are all elsewhere, on a machine where any use of Pi fails.
  remoteOnly =
    system:
    serverOn system "factory.home.arpa" {
      nixpkgs.overlays = [ (_: _: { pi-coding-agent = throw "this server needs no Pi"; }) ];
      services.factory-server = {
        localWorker.enable = false;
        remoteWorkers.enable = true;
      };
    };
  remoteServer = remoteOnly pkgs.stdenv.hostPlatform.system;
  serverFailures =
    options:
    lib.filter (lib.hasPrefix "services.factory-server") (
      failedAssertions (serverWith "factory.home.arpa" { services.factory-server = options; })
    );
  allows =
    address:
    (builtins.tryEval (
      builtins.deepSeq
        (serverWith "factory.home.arpa" {
          services.factory-server.remoteWorkers.allowedAddresses = [ address ];
        }).services.factory-server.remoteWorkers.allowedAddresses
        true
    )).success;
  evaluates = config: lib.hasSuffix ".drv" config.system.build.toplevel.drvPath;

  hostSandbox.services.factory-worker.instances.local.settings.host_sandbox = {
    enabled = true;
    read_only = [ "/opt/tools" ];
  };

  settingsFor =
    extra: (serverWith "factory.home.arpa" extra).services.factory-worker.instances.local.settings;
  defaults = settingsFor { };
  overrides = settingsFor {
    services.factory-worker.instances.local.settings = {
      worker_id = "custom";
      former_worker_ids = [ "local-worker" ];
      projects_folder = "/srv/projects";
      limits = {
        job_timeout = "45m";
        harness_output_bytes = 4096;
      };
      harness_profiles.pi.executable = "/opt/bin/pi";
    };
  };
  claude = settingsFor (
    {
      config,
      lib,
      pkgs,
      ...
    }:
    {
      nixpkgs.config.allowUnfreePredicate = pkg: lib.getName pkg == "claude-code";
      services.factory-worker.instances.local.settings.harness_profiles = lib.mkForce {
        claude = {
          adapter = "claude";
          executable = lib.getExe pkgs.claude-code;
          repositories = builtins.attrNames config.services.factory-worker.instances.local.settings.repositories;
        };
      };
    }
  );

  concurrency = value: (settingsFor {
    services.factory-worker.instances.local.settings.max_concurrent_jobs = value;
  }).max_concurrent_jobs;

  checks = {
    "worker accepts one to eight jobs" = lib.all (value: concurrency value == value) [ 1 3 8 ];
    "worker rejects invalid job limits" = lib.all (value: !(builtins.tryEval (concurrency value)).success) [ 0 9 "3" ];
    "darwin plist runs as the worker user" = lib.hasInfix "<string>factory-worker</string>" plist;
    "darwin plist keeps the daemon alive" = lib.hasInfix "<key>KeepAlive</key>\n\t<true/>" plist;
    "darwin plist logs under the state dir" =
      lib.hasInfix "/var/lib/factory-worker/main/logs/worker.log" plist;
    "darwin plist sets DOCKER_HOST" = lib.hasInfix "docker.sock" plist;
    "darwin start script loads the environment file" =
      lib.hasInfix ". /var/lib/factory-worker/secrets/env" startScript;
    "darwin start script starts the remote worker" = lib.hasInfix "worker remote --config" startScript;
    "darwin creates a hidden user" =
      darwin.users.users.factory-worker.isHidden && lib.elem "factory-worker" darwin.users.knownUsers;
    "darwin assertions pass" = failedAssertions darwin == [ ];
    "darwin rejects a store secret" = failedAssertions (darwinWith storeSecret).config != [ ];
    "darwin rejects a store certificate key" =
      failedAssertions
        (darwinWithSettings (
          settings "/var/lib/factory-worker/secrets/shared"
          // {
            client_cert_file = "/etc/factory/worker.crt";
            client_key_file = storeSecret;
          }
        )).config != [ ];
    "nixos unit runs the remote worker" =
      lib.hasInfix "worker remote --config" unit.serviceConfig.ExecStart;
    "nixos unit joins the docker group" = unit.serviceConfig.SupplementaryGroups == [ "docker" ];
    "nixos unit writes the checkout" =
      lib.elem "-/Users/Shared/checkouts/widget" unit.serviceConfig.ReadWritePaths;
    "server refuses invalid host names" =
      lib.all
        (
          host:
          lib.any (lib.hasPrefix "services.factory-server.hostName") (failedAssertions (serverWith host { }))
        )
        [
          "Factory.home.arpa"
          "localhost"
          "127.0.0.1"
          "bad-.example"
        ];
    "server defaults include all repositories" =
      defaults.limits.job_timeout == "30m"
      && defaults.repositories.widget == "/srv/widget"
      &&
        defaults.harness_profiles.pi.repositories == [
          "local"
          "widget"
        ];
    "server defaults can be changed" =
      overrides.worker_id == "custom"
      && overrides.former_worker_ids == [ "local-worker" ]
      && overrides.projects_folder == "/srv/projects"
      &&
        overrides.limits == {
          job_timeout = "45m";
          harness_output_bytes = 4096;
        }
      && overrides.harness_profiles.pi.executable == "/opt/bin/pi";
    "a server without a local Worker evaluates without Pi" =
      evaluates remoteServer && evaluates (remoteOnly "aarch64-linux");
    "a server without a local Worker has no Worker unit or account" =
      !(remoteServer.systemd.services ? factory-worker-local)
      && !(remoteServer.users.users ? factory-worker);
    "a server can have both kinds of Worker" = serverFailures { remoteWorkers.enable = true; } == [ ];
    "a server without any Worker is refused" =
      lib.length (serverFailures {
        localWorker.enable = false;
      }) == 1;
    "remote Workers need an address list" =
      lib.length (serverFailures {
        remoteWorkers = {
          enable = true;
          allowedAddresses = [ ];
        };
      }) == 1;
    "the address list takes only addresses and networks" =
      lib.all allows [
        "192.168.1.20"
        "100.64.0.0/10"
        "0.0.0.0/0"
        "255.255.255.255/32"
        "fd00::1"
        "fc00::/7"
      ]
      && !lib.any allows [
        "private_ranges"
        "worker.home.arpa"
        "10.0.0.0/8 0.0.0.0/0"
        "10.0.0.0/8\n}"
        "300.1.1.1"
        "10.0.0.0/33"
        "fc00::/129"
        ""
      ];
    "Claude replaces Pi without building it" =
      lib.attrNames claude.harness_profiles == [ "claude" ]
      && lib.hasSuffix "/bin/claude" claude.harness_profiles.claude.executable
      &&
        claude.harness_profiles.claude.repositories == [
          "local"
          "widget"
        ];
    "nixos assertions pass" = failedAssertions nixos == [ ];
    "the host sandbox changes only what bubblewrap needs and adds it" =
      let
        before = (serverWith "factory.home.arpa" { }).systemd.services.factory-worker-local;
        after = (serverWith "factory.home.arpa" hostSandbox).systemd.services.factory-worker-local;
        changed = lib.filterAttrs (
          name: value: value != before.serviceConfig.${name} or null
        ) after.serviceConfig;
        hasBubblewrap = unit: lib.any (package: lib.getName package == "bubblewrap") unit.path;
      in
      removeAttrs changed [ "ExecStart" ] == {
        ProtectKernelTunables = false;
        ProtectKernelLogs = false;
        ProtectHostname = "private";
        SystemCallFilter = "~syslog:EPERM";
      }
      && hasBubblewrap after
      && !hasBubblewrap before;
    "the host sandbox evaluates on ARM Linux" = evaluates (
      serverOn "aarch64-linux" "factory.home.arpa" hostSandbox
    );
    "workers/linux/worker.json says that the sandbox is optional" = eachJob "linux" == "optional";
    "workers/mac/worker.json says that there is no sandbox" = eachJob "mac" == "no";
    "darwin refuses the host sandbox" =
      lib.length (
        failedAssertions
          (darwinWithSettings (
            settings "/var/lib/factory-worker/secrets/shared"
            // {
              host_sandbox.enabled = true;
            }
          )).config
      ) == 1;
    "nixos rejects a store secret" = failedAssertions (nixosWith storeSecret) != [ ];
  };
  failed = lib.attrNames (lib.filterAttrs (_: ok: !ok) checks);
in
assert lib.assertMsg (
  failed == [ ]
) "module evaluation checks failed: ${lib.concatStringsSep ", " failed}";
pkgs.writeText "factory-worker-module-eval" (
  builtins.unsafeDiscardStringContext (
    lib.concatStringsSep "\n" (lib.attrNames checks) + "\n\n" + plist
  )
)
