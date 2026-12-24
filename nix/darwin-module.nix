# nix-darwin module: one launchd daemon per standalone HTTP Worker instance,
# running `factory worker remote --config <file>` as a dedicated hidden user.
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
  manageUser = cfg.user == "factory-worker";
  manageGroup = cfg.group == "factory-worker";

  instanceModule =
    { name, ... }:
    common.instanceOptions {
      inherit name;
      extraOptions = { };
    };

  label = name: "factory-worker-${name}";

  # launchd has no EnvironmentFile; the start script loads the files as
  # shell `NAME=value` assignments before it starts the Worker.
  startScript =
    name: instance:
    lib.concatMapStrings (file: ''
      set -a
      . ${lib.escapeShellArg file}
      set +a
    '') instance.environmentFiles
    + ''
      exec ${lib.getExe cfg.package} worker remote --config ${lib.escapeShellArg (common.configPath name instance)}
    '';

  daemonFor = name: instance: {
    script = startScript name instance;
    environment =
      common.baseEnvironment instance
      // {
        PATH = "${lib.makeBinPath (common.workerPath instance)}:/usr/bin:/bin:/usr/sbin:/sbin";
      }
      // instance.environment;
    serviceConfig = {
      UserName = cfg.user;
      GroupName = cfg.group;
      WorkingDirectory = instance.stateDir;
      RunAtLoad = true;
      KeepAlive = true;
      # Restart no faster than every 10 seconds, also while the state
      # directory is still being created on first activation.
      ThrottleInterval = 10;
      ExitTimeOut = 30;
      Umask = 63; # 0077
      StandardOutPath = "${instance.stateDir}/logs/worker.log";
      StandardErrorPath = "${instance.stateDir}/logs/worker.log";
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
        Account the Workers run as. It is created as a hidden user when left
        at the default. Secret files must be owned by it with mode 0400 or
        0600, or be owned by root and not group or other writable.
      '';
    };

    group = mkOption {
      type = types.str;
      default = "factory-worker";
      description = "Primary group of the Worker account.";
    };

    uid = mkOption {
      type = types.int;
      default = 461;
      description = "UID of the created account. Pick one that is free on the Mac (`dscl . -list /Users UniqueID`).";
    };

    gid = mkOption {
      type = types.int;
      default = 461;
      description = "GID of the created group. Pick one that is free on the Mac (`dscl . -list /Groups PrimaryGroupID`).";
    };

    instances = mkOption {
      type = types.attrsOf (types.submodule instanceModule);
      default = { };
      description = ''
        Worker instances, each an `org.nixos.factory-worker-<name>` launchd
        daemon with its own config, state directory and log at
        `<stateDir>/logs/worker.log`.
      '';
    };
  };

  config = lib.mkIf cfg.enable {
    assertions =
      lib.concatLists (lib.mapAttrsToList (common.assertions option) cfg.instances)
      ++ lib.mapAttrsToList (name: instance: {
        assertion = !common.hostSandboxEnabled instance;
        message = "${option}.instances.${name}: host_sandbox works only on Linux.";
      }) cfg.instances;

    users.knownUsers = lib.optional manageUser cfg.user;
    users.knownGroups = lib.optional manageGroup cfg.group;
    users.users = lib.mkIf manageUser {
      factory-worker = {
        uid = cfg.uid;
        gid = cfg.gid;
        home = "/var/lib/factory-worker";
        shell = "/usr/bin/false";
        isHidden = true;
        description = "Factory Worker";
      };
    };
    users.groups = lib.mkIf manageGroup {
      factory-worker = {
        gid = cfg.gid;
        description = "Factory Worker";
      };
    };

    # After users are created, so the directories get the right owner.
    system.activationScripts.postActivation.text = lib.concatStrings (
      lib.mapAttrsToList (_: instance: ''
        mkdir -p ${lib.escapeShellArg instance.stateDir}/logs
        chown ${lib.escapeShellArg "${cfg.user}:${cfg.group}"} ${lib.escapeShellArg instance.stateDir} ${lib.escapeShellArg instance.stateDir}/logs
        chmod 0700 ${lib.escapeShellArg instance.stateDir}
      '') cfg.instances
    );

    launchd.daemons = lib.mapAttrs' (
      name: instance: lib.nameValuePair (label name) (daemonFor name instance)
    ) cfg.instances;
  };
}
