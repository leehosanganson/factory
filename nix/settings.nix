# Typed options for the strict standalone Worker JSON that
# `factory worker remote --config` reads (internal/server/remote_worker_config.go).
# Option names are the JSON keys. No submodule is freeform, so a misspelt key
# fails evaluation instead of the Worker rejecting it at start. Optional
# settings default to null and are left out of the rendered JSON, because
# some blocks (web_research) refuse JSON null. Factory still validates the
# values when the Worker starts.
{ lib }:

let
  inherit (lib) mkOption types;

  opt =
    type: description:
    mkOption {
      type = types.nullOr type;
      default = null;
      inherit description;
    };

  req = type: description: mkOption { inherit type description; };

  strict = options: types.submodule { inherit options; };

  harnessProfile = strict {
    adapter =
      opt
        (types.enum [
          "pi"
          "a2a-pi"
          "claude"
          "codex"
          "opencode"
          "gemini"
        ])
        "Native agent adapter. Null runs a generic argv harness, whose args must contain {task} and {system_prompt}.";
    executable = req types.str "Absolute path of the harness executable.";
    args = mkOption {
      type = types.listOf types.str;
      default = [ ];
      description = "Argument vector for a generic harness. Native adapters take none.";
    };
    repositories = req (types.listOf types.str) "Repository aliases this profile may work on.";
  };

  provider = strict {
    backend = req (types.enum [
      "github"
      "gitlab"
    ]) "Code host that receives pull or merge requests.";
    token_file = req types.str "Absolute path of the provider token file. Never a Nix store path.";
    base_url = opt types.str "GitLab server origin. Null means https://gitlab.com.";
    ca_file = opt types.str "PEM bundle for a GitLab server with a private certificate authority.";
    base_branch = req types.str "Branch that pull requests target.";
    repositories = req (types.attrsOf types.str) "Repository alias to owner/name on the code host.";
  };

  sandbox = strict {
    enabled = req types.bool "Run each attempt in a Docker sandbox container.";
    image = req types.str "Agent image pinned as name@sha256:<digest> or sha256:<id>.";
    docker_binary = opt types.str "Absolute path of the docker CLI. Null uses docker on PATH.";
    runtime = opt (types.enum [
      "auto"
      "runsc"
      "runc"
    ]) "Container runtime. Null means auto (gVisor when the daemon has it).";
    require_gvisor = opt types.bool "Refuse to start without gVisor.";
    limits = opt (strict {
      memory_bytes = opt types.ints.unsigned "Memory limit per container.";
      scratch_bytes = opt types.ints.unsigned "Scratch space per container.";
      cpus = opt types.number "CPU limit per container.";
      pids = opt types.ints.unsigned "Process limit per container.";
      run_timeout = opt types.str "Container run timeout, no longer than limits.job_timeout.";
    }) "Per-container limits.";
    gateway = req (strict {
      admin_url = req types.str "Origin of the model gateway's admin API.";
      admin_secret_file = req types.str "Absolute path of the gateway admin secret. Never a Nix store path.";
      url = req types.str "Gateway origin on attempt networks; its host is container.";
      container = req types.str "Gateway container name.";
      max_requests = opt types.ints.unsigned "Request budget per attempt.";
      max_bytes = opt types.ints.unsigned "Byte budget per attempt.";
    }) "Model gateway the sandboxes reach.";
    logins = opt (types.attrsOf (strict {
      env = req (types.listOf types.str) "Names of Worker environment variables that hold the login.";
    })) "Agent adapters that use the operator's own login, by variable name.";
  };

  hostSandbox = strict {
    enabled = req types.bool "Confine each agent run and project check with bubblewrap. Linux only.";
    read_only = opt (types.listOf types.str) "Absolute paths of more folders or files that agents may read.";
  };

  webResearch = strict {
    enabled = req types.bool "Let the Worker search the web for notebook hand-offs.";
    kind = opt (types.enum [ "searxng" ]) "Search service kind.";
    search_url = opt types.str "SearXNG search URL.";
    max_searches = opt (types.ints.between 1 5) "Searches per hand-off.";
    max_pages = opt (types.ints.between 1 10) "Pages read per hand-off.";
  };
in
strict {
  controller_base_url = req types.str "HTTPS origin of the Controller (HTTP only for loopback or with allow_insecure_http).";
  shared_secret_file = req types.str "Absolute path of the Worker API shared secret. Never a Nix store path.";
  client_cert_file = opt types.str "Absolute path of the certificate this Worker shows to a Controller entrance that asks for one.";
  client_key_file = opt types.str "Absolute path of the private key for client_cert_file. Never a Nix store path.";
  allow_insecure_http = opt types.bool "Allow a non-loopback HTTP Controller URL. Only on a trusted network.";
  worker_id = req types.str "Worker identity, 1-128 characters of [A-Za-z0-9._:-].";
  former_worker_ids = opt (types.listOf types.str) "Up to 16 IDs this Worker had before, oldest first. It still gets the next runs of the tickets whose files it has.";
  workspace_retention = opt types.str "How long the files of a finished ticket stay (default 24h, 0 for no wait).";
  max_concurrent_jobs = opt (types.ints.between 1 8) "Jobs run at once (1 to 8, default 1). Generic harnesses require 1.";
  commit_name = opt types.str "Human commit author name, required with a provider.";
  commit_email = opt types.str "Human commit author email, required with a provider.";
  require_harness_credentials = opt types.bool "Report the Worker unready until its agents have credentials.";
  repositories = req (types.attrsOf types.str) "Repository alias to absolute checkout root.";
  harness_profiles = req (types.attrsOf harnessProfile) "Agents this Worker runs, by name.";
  verification_checks = opt (types.listOf (types.listOf types.str)) "Operator check commands as argv arrays.";
  auto_checks = opt types.bool "Detect advisory checks from project files when no verification_checks are set.";
  projects_folder = opt types.str "Absolute path of the projects folder this Worker offers.";
  provider = opt provider "Code host publication.";
  sandbox = opt sandbox "Docker sandbox for agent runs.";
  host_sandbox = opt hostSandbox "Bubblewrap sandbox for agents that run directly on this machine.";
  web_research = opt webResearch "Web research for notebook hand-offs.";
  limits = req (strict {
    job_timeout = req types.str "Positive duration up to 24h, such as 30m.";
    harness_output_bytes = req (types.ints.between 1 16777216) "Harness output bound in bytes.";
  }) "Execution limits.";
}
