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

  storeSecret = toString (pkgs.writeText "not-a-secret" "placeholder");

  darwinWith =
    secretFile:
    nix-darwin.lib.darwinSystem {
      system = "aarch64-darwin";
      modules = [
        self.darwinModules.factory-worker
        {
          system.stateVersion = 6;
          services.factory-worker = {
            enable = true;
            instances.main = {
              settings = settings secretFile;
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

  checks = {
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
    "nixos unit runs the remote worker" =
      lib.hasInfix "worker remote --config" unit.serviceConfig.ExecStart;
    "nixos unit joins the docker group" = unit.serviceConfig.SupplementaryGroups == [ "docker" ];
    "nixos unit writes the checkout" =
      lib.elem "-/Users/Shared/checkouts/widget" unit.serviceConfig.ReadWritePaths;
    "nixos assertions pass" = failedAssertions nixos == [ ];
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
