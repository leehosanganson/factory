# Boots the NixOS module against a fake Controller that answers every claim
# with 204 (no work). It checks that the rendered config passes the Worker's
# strict validation, that the Worker reads its secret and polls with it, and
# that a secret file other users can read stops the Worker.
{ self, pkgs }:

let
  # Test fixture only: a throwaway value that guards nothing.
  secret = "test-only-worker-secret-0123456789abcdef";

  fakeController = pkgs.writers.writePython3 "fake-controller" { } ''
    from http.server import BaseHTTPRequestHandler, HTTPServer


    class Handler(BaseHTTPRequestHandler):
        def do_POST(self):
            length = int(self.headers.get("Content-Length", "0"))
            self.rfile.read(length)
            with open("/var/lib/fake-controller/requests", "a") as log:
                auth = self.headers.get("Authorization", "")
                log.write(self.path + " " + auth + "\n")
            self.send_response(204)
            self.end_headers()


    HTTPServer(("127.0.0.1", 18080), Handler).serve_forever()
  '';

  settings = secretFile: {
    controller_base_url = "http://127.0.0.1:18080";
    shared_secret_file = secretFile;
    worker_id = "nixos-test";
    repositories.widget = "/srv/checkouts/widget";
    harness_profiles.generic = {
      executable = "/run/current-system/sw/bin/true";
      args = [
        "{system_prompt}"
        "{task}"
      ];
      repositories = [ "widget" ];
    };
    limits = {
      job_timeout = "5m";
      harness_output_bytes = 65536;
    };
  };
in
pkgs.testers.runNixOSTest {
  name = "factory-worker";

  nodes.machine = {
    imports = [ self.nixosModules.factory-worker ];

    systemd.services.fake-controller = {
      wantedBy = [ "multi-user.target" ];
      before = [
        "factory-worker-main.service"
        "factory-worker-unsafe.service"
      ];
      serviceConfig = {
        ExecStart = fakeController;
        StateDirectory = "fake-controller";
      };
    };

    systemd.tmpfiles.rules = [
      "d /srv/checkouts/widget 0755 factory-worker factory-worker -"
      "f+ /run/factory-worker-secret 0400 factory-worker factory-worker - ${secret}"
      "f+ /run/factory-worker-unsafe-secret 0644 factory-worker factory-worker - ${secret}"
    ];

    services.factory-worker = {
      enable = true;
      instances.main.settings = settings "/run/factory-worker-secret";
      instances.unsafe.settings = settings "/run/factory-worker-unsafe-secret";
    };
  };

  testScript = ''
    machine.wait_for_unit("fake-controller.service")
    machine.wait_for_unit("factory-worker-main.service")

    with subtest("the Worker polls the Controller with its shared secret"):
        machine.wait_until_succeeds(
            "grep -qx '/v1/worker/claims Bearer ${secret}' /var/lib/fake-controller/requests",
            timeout=60,
        )
        machine.succeed("systemctl is-active factory-worker-main.service")

    with subtest("the service runs as the dedicated user with a private state directory"):
        machine.succeed("test \"$(systemctl show -P User factory-worker-main.service)\" = factory-worker")
        machine.succeed("test \"$(stat -c '%U %a' /var/lib/factory-worker/main)\" = 'factory-worker 700'")

    with subtest("the hardened sandbox keeps the rest of the system read-only"):
        machine.succeed("systemctl show -P ProtectSystem factory-worker-main.service | grep -qx strict")
        machine.succeed("systemctl show -P NoNewPrivileges factory-worker-main.service | grep -qx yes")
        pid = machine.succeed("systemctl show -P MainPID factory-worker-main.service").strip()
        mounts = machine.succeed(f"cat /proc/{pid}/mountinfo")
        assert any(f.split()[4] == "/srv/checkouts/widget" and f.split()[5].startswith("rw") for f in mounts.splitlines()), "the checkout is not writable"
        assert any(f.split()[4] == "/" and f.split()[5].startswith("ro") for f in mounts.splitlines()), "/ is writable"

    with subtest("a secret file other users can read stops the Worker"):
        machine.wait_until_succeeds(
            "journalctl -u factory-worker-unsafe.service | grep -q 'remote Worker API secret is unavailable'",
            timeout=60,
        )
        machine.fail("systemctl is-active factory-worker-unsafe.service")
  '';
}
