{ self }:
{
  config,
  lib,
  pkgs,
  ...
}:
let
  inherit (lib) mkDefault mkOption types;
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
    repositories = cfg.repositories // {
      local = "/var/lib/factory-controller/local";
    };
    harness = {
      # The Controller needs a program here but never runs it.
      executable = if cfg.localWorker.enable then pi else lib.getExe' pkgs.coreutils "false";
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
  front = "127.0.0.2";
  proxyRules = ''
    chain output {
      type filter hook output priority filter; policy accept;
      ip saddr ${front} ip daddr 127.0.0.1 tcp dport 997 meta skuid != "factory-ui" drop
    }
  '';
  nativeNft = config.networking.nftables.enable;
  dependencies = [
    "factory-secrets.service"
    (if nativeNft then "nftables.service" else "factory-proxy-filter.service")
  ]
  ++ lib.optional localDB "postgresql-setup.service";
  octet = "(25[0-5]|2[0-4][0-9]|1[0-9][0-9]|[1-9]?[0-9])";
  upstream = ''
    127.0.0.1:997 {
          transport http {
            local_address ${front}
          }
        }'';
  # remote_ip is the address of the connection, never a header. The Controller must get the exact path that is
  # checked here, so a path with a dot, an escape or a query is refused.
  workerRoute = ''
    route {
      @remoteWorker {
        method POST
        remote_ip ${toString cfg.remoteWorkers.allowedAddresses}
        expression `{http.request.uri}.matches("^/v1/worker/[a-z0-9/-]+$")`
      }
      handle @remoteWorker {
        reverse_proxy ${upstream}
      }
      @refusedWorker path /v1/worker/*
      respond @refusedWorker 403'';
  template = builtins.readFile ../scripts/web-service.public.Caddyfile;
  replacements = {
    "admin off" = "admin off\nskip_install_trust";
    "controller:8080" = upstream;
    "/srv/factory" = "${self.packages.${pkgs.stdenv.hostPlatform.system}.dashboard}";
    "{$FACTORY_UI_HOSTNAME} {" =
      "${cfg.hostName} {\n${lib.optionalString cfg.internalTLS "tls internal"}";
  }
  // lib.optionalAttrs cfg.remoteWorkers.enable { "route {" = workerRoute; };
  markers = lib.attrNames replacements;
  caddyfile = pkgs.writeText "Caddyfile" (
    builtins.replaceStrings markers (lib.attrValues replacements) template
  );
  labels = lib.splitString "." cfg.hostName;
in
{
  imports = [ self.nixosModules.factory-worker ];
  options.services.factory-server = {
    enable = lib.mkEnableOption "Factory Controller, dashboard and local Worker";
    localWorker.enable = mkOption {
      type = types.bool;
      default = true;
      description = "Run a Worker on this machine. Without one, this machine needs no agents, and queued jobs wait for a Worker on another machine.";
    };
    remoteWorkers = {
      enable = lib.mkEnableOption "Workers on other machines, through the HTTPS address of the dashboard";
      allowedAddresses = mkOption {
        type = types.listOf (
          types.strMatching "(${octet}[.]){3}${octet}(/(3[0-2]|[12]?[0-9]))?|[0-9a-fA-F:]*:[0-9a-fA-F:.]*(/(12[0-8]|1[01][0-9]|[1-9]?[0-9]))?"
        );
        default = [
          "10.0.0.0/8"
          "172.16.0.0/12"
          "192.168.0.0/16"
          "fc00::/7"
        ];
        example = [ "192.168.1.20" ];
        description = "Addresses and networks that Workers may connect from. The default is private networks only.";
      };
    };
    hostName = mkOption {
      type = types.str;
      description = "DNS name of the HTTPS dashboard.";
    };
    repositories = mkOption {
      type = types.attrsOf (types.strMatching "/.+");
      default = { };
      description = "Additional repository names and absolute paths to Worker checkouts.";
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
    assertions = [
      {
        assertion =
          cfg.hostName != "localhost"
          && builtins.stringLength cfg.hostName <= 253
          && lib.all (label: builtins.match "[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?" label != null) labels
          && builtins.match "[0-9]+" (lib.last labels) == null;
        message = "services.factory-server.hostName must be a lowercase DNS name, not localhost or an IP address.";
      }
      {
        assertion = !(cfg.repositories ? local);
        message = "Factory reserves the repository name local.";
      }
      {
        assertion = cfg.remoteWorkers.enable -> cfg.remoteWorkers.allowedAddresses != [ ];
        message = "services.factory-server.remoteWorkers.allowedAddresses must not be empty.";
      }
      {
        assertion =
          cfg.localWorker.enable || cfg.remoteWorkers.enable || config.services.factory-worker.enable;
        message = "services.factory-server has no Worker. Turn on localWorker or remoteWorkers.";
      }
    ]
    ++ map (marker: {
      assertion = lib.hasInfix marker template;
      message = "Factory public Caddyfile is missing ${marker}";
    }) markers;

    # Include the guard in atomic ruleset reloads, even with flushRuleset.
    networking.nftables = lib.mkIf nativeNft {
      tables.factory-proxy = {
        family = "ip";
        content = proxyRules;
      };
      preCheckRuleset = ''sed -i 's/skuid != "factory-ui"/skuid != 0/g' ruleset.conf'';
    };
    # With iptables or no firewall, own just this table.
    systemd.services.factory-proxy-filter = lib.mkIf (!nativeNft) {
      serviceConfig = {
        Type = "oneshot";
        RemainAfterExit = true;
        ExecStop = "${pkgs.nftables}/bin/nft delete table ip factory-proxy";
      };
      script = ''
        ${pkgs.nftables}/bin/nft -f - <<'EOF'
        destroy table ip factory-proxy
        table ip factory-proxy {
        ${proxyRules}
        }
        EOF
      '';
    };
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
          if [ ! -e .initialized ] && [ ! -e "$name" ]; then
            if [ "$name" = operator-verifier.json ]; then
              hash=$(openssl rand -hex 32 | sha256sum | cut -d' ' -f1)
              printf '{"version":1,"principals":[{"id":"local-operator","token_sha256":"%s"}]}' "$hash" > "$name.new"
            else
              openssl rand -hex 32 | tr -d '\n' > "$name.new"
            fi
            sync "$name.new"
            mv "$name.new" "$name"
            sync .
          fi
          test -s "$name" || { echo "Missing or empty Factory secret: $name; restore it from backup" >&2; exit 1; }
        done
        touch .initialized
        sync .initialized .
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
        FACTORY_WEB_FRONT_HOST = front;
        FACTORY_ADMIN_USERNAME = "admin";
        FACTORY_ADMIN_PASSWORD_FILE = "${creds}/admin-password";
      };
      serviceConfig = hardening // {
        User = "factory-controller";
        # A Worker must not be able to impersonate the Controller during restarts.
        AmbientCapabilities = "CAP_NET_BIND_SERVICE";
        CapabilityBoundingSet = "CAP_NET_BIND_SERVICE";
        ExecStartPre = [
          (
            "+"
            + pkgs.writeShellScript "factory-check-password" ''
              case $(${pkgs.coreutils}/bin/stat -Lc '%u:%a' -- ${lib.escapeShellArg cfg.adminPasswordFile}) in
                0:400|0:600) ;;
                *) echo "Factory admin password file must belong to root with mode 0400 or 0600" >&2; exit 1 ;;
              esac
            ''
          )
          "${pkgs.coreutils}/bin/mkdir -p /var/lib/factory-controller/setup"
        ];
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
    services.factory-worker = lib.mkIf cfg.localWorker.enable {
      enable = true;
      instances.local = {
        environment.PI_CODING_AGENT_DIR = "${worker.stateDir}/pi";
        settings = {
          controller_base_url = "http://127.0.0.1:997";
          shared_secret_file = "/run/credentials/factory-worker-local.service/remote-worker-secret";
          worker_id = mkDefault "local-worker";
          require_harness_credentials = mkDefault true;
          repositories = cfg.repositories // {
            local = "${worker.stateDir}/checkouts/local";
          };
          projects_folder = mkDefault "${worker.stateDir}/projects";
          harness_profiles.pi = {
            adapter = mkDefault "pi";
            executable = mkDefault pi;
            repositories = mkDefault (lib.attrNames worker.settings.repositories);
          };
          limits = {
            job_timeout = mkDefault "30m";
            harness_output_bytes = mkDefault 1048576;
          };
        };
      };
    };
    systemd.services.factory-worker-local = lib.mkIf cfg.localWorker.enable {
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
