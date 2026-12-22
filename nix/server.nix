{ self }:
{
  config,
  lib,
  pkgs,
  ...
}:
let
  inherit (lib) mkOption types;
  cfg = config.services.factory-server;
  localDB = cfg.databaseURLFile == null;
  worker = config.services.factory-worker.instances.local;
  hardening = import ./hardening.nix;
  privateFile = types.addCheck types.str (p: lib.hasPrefix "/" p && !lib.hasPrefix "/nix/store/" p);
  fileOption =
    description:
    mkOption {
      type = types.nullOr privateFile;
      default = null;
      inherit description;
    };
  secrets = {
    api-key = cfg.apiKeyFile;
    model-key-secret = cfg.modelKeySecretFile;
    remote-worker-secret = cfg.workerSecretFile;
    "operator-verifier.json" = cfg.operatorVerifierFile;
  };
  credential =
    name: path: name + ":" + (if path == null then "/var/lib/factory-secrets/${name}" else path);
  creds = "/run/credentials/factory-controller.service";
  pi = lib.getExe pkgs.pi-coding-agent;
  controller = (pkgs.formats.json { }).generate "factory-server.json" {
    mode = "local_process";
    execution.mode = "local";
    listen_address = "127.0.0.1:997";
    repositories.local = "/var/lib/factory-controller/local";
    harness = {
      executable = pi;
      args = [
        "-p"
        "--append-system-prompt"
        "{system_prompt}"
        "{task}"
      ];
    };
    api_key_file = "${creds}/api-key";
    principals = [
      {
        id = "local-operator";
        role = "operator";
        token_file = "${creds}/operator-verifier.json";
        enabled = true;
      }
    ];
    persistence = {
      backend = "postgres";
    }
    // (
      if localDB then
        {
          # Factory requires a URL host; pgx uses the query parameter for the socket.
          dsn = "postgres://factory-controller@localhost/factory-controller?host=/run/postgresql";
        }
      else
        { dsn_file = "${creds}/database-url"; }
    );
    workers_enabled = false;
    remote_worker_api = {
      enabled = true;
      secret_file = "${creds}/remote-worker-secret";
    };
    web_ui = {
      enabled = true;
      operator_id = "local-operator";
      setup_directory = "/var/lib/factory-controller/setup";
      model_key_secret_file = "${creds}/model-key-secret";
    };
  };
  caddyfile = pkgs.writeText "Caddyfile" (
    builtins.replaceStrings
      [ "admin off" "controller:8080" "/srv/factory" "{$FACTORY_UI_HOSTNAME} {" ]
      [
        "admin off\nskip_install_trust"
        "127.0.0.1:997"
        "${../internal/web/assets}"
        "${cfg.hostName} {\n${lib.optionalString cfg.internalTLS "tls internal"}"
      ]
      (builtins.readFile ../scripts/web-service.public.Caddyfile)
  );
  dependencies = [ "factory-secrets.service" ] ++ lib.optional localDB "postgresql-setup.service";
in
{
  imports = [ self.nixosModules.factory-worker ];
  options.services.factory-server = {
    enable = lib.mkEnableOption "Factory Controller, dashboard and local Worker";
    hostName = mkOption {
      type = types.strMatching "[a-zA-Z0-9.-]+";
      description = "DNS name of the HTTPS dashboard.";
    };
    adminPasswordFile = mkOption {
      type = privateFile;
      description = "Password file for the initial admin account.";
    };
    openFirewall = lib.mkEnableOption "incoming HTTP and HTTPS on ports 80 and 443";
    internalTLS = lib.mkEnableOption "certificates signed by Caddy's local authority instead of a public authority";
    databaseURLFile = fileOption "PostgreSQL URL file instead of the local PostgreSQL service.";
    apiKeyFile = fileOption "Existing API key file.";
    workerSecretFile = fileOption "Existing shared Worker secret file.";
    modelKeySecretFile = fileOption "Existing model key encryption secret file.";
    operatorVerifierFile = fileOption "Existing verifier JSON for local-operator.";
  };
  config = lib.mkIf cfg.enable {
    networking.firewall.allowedTCPPorts = lib.optionals cfg.openFirewall [
      80
      443
    ];
    services.postgresql = lib.mkIf localDB {
      enable = true;
      ensureDatabases = [ "factory-controller" ];
      ensureUsers = [
        {
          name = "factory-controller";
          ensureDBOwnership = true;
        }
      ];
    };
    users.groups.factory-controller = { };
    users.groups.factory-ui = { };
    users.users.factory-ui = {
      isSystemUser = true;
      group = "factory-ui";
    };
    users.users.factory-controller = {
      isSystemUser = true;
      group = "factory-controller";
    };

    systemd.services.factory-secrets = {
      description = "Initialize private Factory credentials";
      serviceConfig = hardening // {
        Type = "oneshot";
        RemainAfterExit = true;
        UMask = "0077";
        StateDirectory = "factory-secrets";
        StateDirectoryMode = "0700";
        WorkingDirectory = "/var/lib/factory-secrets";
      };
      path = [ pkgs.openssl ];
      script = ''
        set -o pipefail
        for name in ${
          lib.concatStringsSep " " (lib.attrNames (lib.filterAttrs (_: path: path == null) secrets))
        }; do
          if [ ! -e "$name" ]; then
            if [ "$name" = operator-verifier.json ]; then
              hash=$(openssl rand -hex 32 | sha256sum | cut -d' ' -f1)
              printf '{"version":1,"principals":[{"id":"local-operator","token_sha256":"%s"}]}' "$hash" > "$name.new"
            else
              openssl rand -hex 32 | tr -d '\n' > "$name.new"
            fi
            mv "$name.new" "$name"
          fi
        done
      '';
    };
    systemd.services.factory-controller = {
      description = "Factory Controller";
      wantedBy = [ "multi-user.target" ];
      after = dependencies;
      requires = dependencies;
      environment = {
        FACTORY_PUBLIC = "1";
        FACTORY_UI_HOSTNAME = cfg.hostName;
        FACTORY_WEB_FRONT_HOST = "127.0.0.1";
        FACTORY_ADMIN_USERNAME = "admin";
        FACTORY_ADMIN_PASSWORD_FILE = "${creds}/admin-password";
      };
      serviceConfig = hardening // {
        User = "factory-controller";
        # A Worker must not be able to impersonate the Controller during restarts.
        AmbientCapabilities = "CAP_NET_BIND_SERVICE";
        CapabilityBoundingSet = "CAP_NET_BIND_SERVICE";
        ExecStartPre = "${pkgs.coreutils}/bin/mkdir -p /var/lib/factory-controller/setup";
        StateDirectory = "factory-controller";
        StateDirectoryMode = "0700";
        UMask = "0077";
        LoadCredential =
          lib.mapAttrsToList credential secrets
          ++ [ "admin-password:${cfg.adminPasswordFile}" ]
          ++ lib.optional (!localDB) "database-url:${cfg.databaseURLFile}";
        ExecStart = "${lib.getExe config.services.factory-worker.package} server --config ${controller}";
        Restart = "on-failure";
        RestartSec = "10s";
      };
    };
    systemd.services.factory-ui = {
      description = "Factory HTTPS dashboard";
      wantedBy = [ "multi-user.target" ];
      environment = {
        HOME = "/var/lib/factory-ui";
        XDG_DATA_HOME = "/var/lib/factory-ui";
        XDG_CONFIG_HOME = "/var/lib/factory-ui";
      };
      serviceConfig = hardening // {
        User = "factory-ui";
        StateDirectory = "factory-ui";
        StateDirectoryMode = "0700";
        AmbientCapabilities = "CAP_NET_BIND_SERVICE";
        CapabilityBoundingSet = "CAP_NET_BIND_SERVICE";
        ExecStart = "${lib.getExe pkgs.caddy} run --adapter caddyfile --config ${caddyfile}";
        Restart = "on-failure";
      };
    };
    services.factory-worker = {
      enable = true;
      instances.local = {
        environment.PI_CODING_AGENT_DIR = "${worker.stateDir}/pi";
        settings = {
          controller_base_url = "http://127.0.0.1:997";
          shared_secret_file = "/run/credentials/factory-worker-local.service/remote-worker-secret";
          worker_id = "local-worker";
          require_harness_credentials = true;
          repositories.local = "${worker.stateDir}/checkouts/local";
          projects_folder = "${worker.stateDir}/projects";
          harness_profiles.pi = {
            adapter = "pi";
            executable = pi;
            repositories = [ "local" ];
          };
          limits = {
            job_timeout = "5m";
            harness_output_bytes = 1048576;
          };
        };
      };
    };
    systemd.services.factory-worker-local = {
      requires = [ "factory-secrets.service" ];
      after = [
        "factory-secrets.service"
        "factory-controller.service"
      ];
      serviceConfig.LoadCredential = [ (credential "remote-worker-secret" cfg.workerSecretFile) ];
      preStart = builtins.replaceStrings [ "cd /var/lib/factory" ] [ "cd \"$HOME\"" ] (
        builtins.readFile ../deploy/kubernetes/base/worker-prepare.sh
      );
    };
  };
}
