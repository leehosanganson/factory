# NixOS module: one systemd service per standalone HTTP Worker instance,
# running `factory worker remote --config <file>` as a dedicated system user.
{ self }:
{
  config,
  lib,
  pkgs,
  ...
}:

let
  inherit (lib) mkOption types;
  cfg = config.services.factory-worker;
  common = import ./common.nix { inherit lib pkgs; };
  option = "services.factory-worker";

  instanceModule =
    { name, ... }:
    common.instanceOptions {
      inherit name;
      extraOptions = {
        supplementaryGroups = mkOption {
          type = types.listOf types.str;
          default = [ ];
          example = [ "docker" ];
          description = ''
            Extra groups for the service. Add "docker" when the sandbox uses
            the local /run/docker.sock; that group can control the Docker
            daemon, which is root-equivalent on this host.
          '';
        };

        readWritePaths = mkOption {
          type = types.listOf types.str;
          default = [ ];
          description = ''
            Extra paths the service may write. The state directory, the
            configured repository roots and the projects folder are writable
            already when `settings` is used; list them here with `configFile`.
          '';
        };
      };
    };

  unitName = name: "factory-worker-${name}";

  serviceFor = name: instance: {
    description = "Factory standalone HTTP Worker (${name})";
    wantedBy = [ "multi-user.target" ];
    after = [
      "network-online.target"
    ]
    ++ lib.optional (lib.elem "docker" instance.supplementaryGroups) "docker.service";
    wants = [ "network-online.target" ];
    startLimitIntervalSec = 300;
    startLimitBurst = 5;
    path = common.workerPath instance;
    environment = common.baseEnvironment instance // instance.environment;
    serviceConfig = {
      Type = "simple";
      ExecStart = "${lib.getExe cfg.package} worker remote --config ${common.configPath name instance}";
      User = cfg.user;
      Group = cfg.group;
      SupplementaryGroups = instance.supplementaryGroups;
      EnvironmentFile = instance.environmentFiles;
      WorkingDirectory = instance.stateDir;
      UMask = "0077";
      Restart = "on-failure";
      RestartSec = "10s";
      # The Worker stops its jobs within 15 seconds of SIGTERM.
      TimeoutStopSec = "30s";
      KillSignal = "SIGTERM";

      NoNewPrivileges = true;
      ProtectSystem = "strict";
      ProtectHome = "read-only";
      ReadWritePaths = [
        instance.stateDir
      ]
      # Optional so a checkout that is missing at boot fails the job, not the unit.
      ++ map (path: "-${path}") (common.writablePaths instance)
      ++ instance.readWritePaths;
      PrivateTmp = true;
      PrivateDevices = true;
      ProtectKernelTunables = true;
      ProtectKernelModules = true;
      ProtectKernelLogs = true;
      ProtectControlGroups = true;
      ProtectClock = true;
      ProtectHostname = true;
      RestrictSUIDSGID = true;
      RestrictRealtime = true;
      LockPersonality = true;
      CapabilityBoundingSet = "";
      AmbientCapabilities = "";
      SystemCallArchitectures = "native";
      RestrictAddressFamilies = [
        "AF_UNIX"
        "AF_INET"
        "AF_INET6"
        "AF_NETLINK"
      ];
    };
  };
in
{
  options.services.factory-worker = {
    enable = lib.mkEnableOption "Factory standalone HTTP Workers";

    package = mkOption {
      type = types.package;
      default = self.packages.${pkgs.stdenv.hostPlatform.system}.factory;
      defaultText = lib.literalExpression "factory.packages.\${system}.factory";
      description = "The factory package.";
    };

    user = mkOption {
      type = types.str;
      default = "factory-worker";
      description = ''
        Account the Workers run as. It is created when left at the default.
        Secret files must be owned by it with mode 0400 or 0600, or be owned
        by root and not group or other writable.
      '';
    };

    group = mkOption {
      type = types.str;
      default = "factory-worker";
      description = "Primary group of the Worker account.";
    };

    instances = mkOption {
      type = types.attrsOf (types.submodule instanceModule);
      default = { };
      description = ''
        Worker instances, each a `factory-worker-<name>` unit with its own
        config and state directory.
      '';
    };
  };

  config = lib.mkIf cfg.enable {
    assertions = lib.concatLists (lib.mapAttrsToList (common.assertions option) cfg.instances);

    users.users = lib.mkIf (cfg.user == "factory-worker") {
      factory-worker = {
        isSystemUser = true;
        group = cfg.group;
        home = "/var/lib/factory-worker";
        description = "Factory Worker";
      };
    };
    users.groups = lib.mkIf (cfg.group == "factory-worker") { factory-worker = { }; };

    systemd.tmpfiles.settings."10-factory-worker" = lib.mapAttrs' (
      _: instance:
      lib.nameValuePair instance.stateDir {
        d = {
          user = cfg.user;
          group = cfg.group;
          mode = "0700";
        };
      }
    ) cfg.instances;

    systemd.services = lib.mapAttrs' (
      name: instance: lib.nameValuePair (unitName name) (serviceFor name instance)
    ) cfg.instances;
  };
}
