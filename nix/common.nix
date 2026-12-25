# Options and helpers shared by the NixOS and nix-darwin Worker modules.
{ lib, pkgs }:

let
  inherit (lib) mkOption types;

  settingsType = import ./settings.nix { inherit lib; };

  # Null means "not set"; the strict JSON must not contain it.
  stripNulls =
    value:
    if builtins.isAttrs value then
      lib.mapAttrs (_: stripNulls) (lib.filterAttrs (_: v: v != null) value)
    else if builtins.isList value then
      map stripNulls value
    else
      value;

  isStorePath = path: lib.hasPrefix "${builtins.storeDir}/" path;
in
rec {
  instanceOptions =
    { name, extraOptions }:
    {
      options = {
        configFile = mkOption {
          type = types.nullOr types.str;
          default = null;
          example = "/etc/factory/remote-worker.json";
          description = ''
            Absolute path of an existing strict Worker JSON file. Set this or
            `settings`, not both. The file holds secret file paths, never secret
            values, so it may live in the Nix store.
          '';
        };

        settings = mkOption {
          type = types.nullOr settingsType;
          default = null;
          description = ''
            Worker JSON as Nix values, rendered to the strict schema of
            `factory worker remote --config`. Option names are the JSON keys.
            Secret file options take absolute paths outside the Nix store.
          '';
        };

        stateDir = mkOption {
          type = types.str;
          default = "/var/lib/factory-worker/${name}";
          description = ''
            Private state directory. It is the Worker's HOME and holds
            XDG_STATE_HOME (job worktrees, agent sessions), XDG_CONFIG_HOME and
            XDG_CACHE_HOME. Each instance needs its own.
          '';
        };

        environment = mkOption {
          type = types.attrsOf types.str;
          default = { };
          example = {
            DOCKER_HOST = "ssh://factory@docker-host.lan";
          };
          description = ''
            Extra environment variables, such as DOCKER_HOST for a separate
            sandbox host. They end up in the Nix store: never put a secret here,
            use `environmentFiles`.
          '';
        };

        environmentFiles = mkOption {
          type = types.listOf types.str;
          default = [ ];
          example = [ "/run/agenix/factory-worker-env" ];
          description = ''
            Absolute paths of files with `NAME=value` lines loaded into the
            Worker's environment, such as ANTHROPIC_API_KEY or
            CLAUDE_CODE_OAUTH_TOKEN. Keep them private to root or the Worker
            user and outside the Nix store.
          '';
        };

        extraPackages = mkOption {
          type = types.listOf types.package;
          default = [ ];
          example = lib.literalExpression "[ pkgs.go pkgs.nodejs ]";
          description = ''
            Packages on the Worker's PATH besides bash and git (and the docker
            CLI when `settings.sandbox.enabled`), such as tools that
            verification checks run.
          '';
        };
      }
      // extraOptions;
    };

  # The rendered or given config path of one instance.
  configPath =
    name: instance:
    if instance.configFile != null then
      instance.configFile
    else
      toString (
        (pkgs.formats.json { }).generate "factory-worker-${name}.json" (stripNulls instance.settings)
      );

  sandboxEnabled =
    instance:
    instance.settings != null && instance.settings.sandbox != null && instance.settings.sandbox.enabled;

  hostSandboxEnabled =
    instance:
    instance.settings != null
    && instance.settings.host_sandbox != null
    && instance.settings.host_sandbox.enabled;

  workerPath =
    instance:
    # Claude Code runs commands only with bash.
    [
      pkgs.bash
      pkgs.git
    ]
    # The docker CLI runs ssh for an ssh:// DOCKER_HOST.
    ++ lib.optionals (sandboxEnabled instance) [
      pkgs.docker-client
      pkgs.openssh
    ]
    ++ lib.optional (hostSandboxEnabled instance) pkgs.bubblewrap
    ++ instance.extraPackages;

  # Paths the Worker writes besides its state: the configured checkouts
  # (job worktrees) and the projects folder.
  writablePaths =
    instance:
    lib.optionals (instance.settings != null) (
      lib.attrValues instance.settings.repositories
      ++ lib.optional (instance.settings.projects_folder != null) instance.settings.projects_folder
    );

  baseEnvironment = instance: {
    HOME = instance.stateDir;
    XDG_STATE_HOME = "${instance.stateDir}/state";
    XDG_CONFIG_HOME = "${instance.stateDir}/config";
    XDG_CACHE_HOME = "${instance.stateDir}/cache";
  };

  secretPaths =
    instance:
    let
      s = instance.settings;
    in
    instance.environmentFiles
    ++ lib.optionals (s != null) (
      [ s.shared_secret_file ]
      ++ lib.optional (s.client_key_file != null) s.client_key_file
      ++ lib.optional (s.provider != null) s.provider.token_file
      ++ lib.optional (s.sandbox != null) s.sandbox.gateway.admin_secret_file
    );

  assertions =
    option: name: instance:
    [
      {
        assertion = (instance.configFile == null) != (instance.settings == null);
        message = "${option}.instances.${name}: set exactly one of configFile or settings.";
      }
      {
        assertion = lib.hasPrefix "/" instance.stateDir;
        message = "${option}.instances.${name}.stateDir must be an absolute path.";
      }
    ]
    ++ map (path: {
      assertion = lib.hasPrefix "/" path && !isStorePath path;
      message = "${option}.instances.${name}: secret file ${path} must be an absolute path outside the Nix store, which every local user can read. Use agenix, sops-nix or a file you install yourself.";
    }) (secretPaths instance);
}
