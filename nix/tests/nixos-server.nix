{ self, pkgs }:
let
  # Run the actual commands from the guide, not a second copy.
  blocks = pkgs.lib.splitString "```sh\n" (builtins.readFile ../../docs/features/nixos-server.md);
  command =
    n: builtins.toJSON (builtins.head (pkgs.lib.splitString "```" (builtins.elemAt blocks n)));
  upgrade = {
    networking.nftables.enable = true;
    networking.nftables.flushRuleset = true;
    services.factory-server.repositories.extra = "/var/lib/factory-worker/local/checkouts/extra";
    services.factory-worker.instances.local = {
      environment.OPENCODE_BASE_URL = "http://127.0.0.1:8080/v1";
      settings.harness_profiles = pkgs.lib.mkForce {
        opencode = {
          adapter = "opencode";
          executable = pkgs.lib.getExe pkgs.opencode;
          repositories = [
            "local"
            "extra"
          ];
        };
      };
    };
  };
in
pkgs.testers.runNixOSTest {
  name = "factory-server";
  nodes.machine = {
    imports = [ self.nixosModules.factory-server ];
    services.factory-server = {
      enable = true;
      hostName = "factory.home.arpa";
      internalTLS = true;
      adminPasswordFile = "/etc/factory-admin";
      openFirewall = true;
    };
    systemd.tmpfiles.rules = [ "f /etc/factory-admin 0400 root root - test-only-long-password" ];
    networking.hosts."127.0.0.1" = [ "factory.home.arpa" ];
    virtualisation.memorySize = 2048;
    system.switch.enable = true;
    systemd.services.postgresql-setup.preStart = "test -e /var/lib/allow-setup";
    systemd.services.fake-model = {
      wantedBy = [ "multi-user.target" ];
      serviceConfig = {
        DynamicUser = true;
        ExecStart = "${pkgs.nodejs}/bin/node ${../../e2e/fake-model.mjs}";
      };
    };
    specialisation.off.configuration.networking.firewall.enable = false;
    specialisation.sandbox.configuration = {
      imports = [ upgrade ];
      services.factory-worker.instances.local.settings.host_sandbox.enabled = true;
    };
    specialisation.upgrade.configuration = upgrade;
  };
  testScript = ''
    import json
    import shlex
    url = 'https://factory.home.arpa'
    curl = 'curl -sS --cacert /var/lib/factory-ui/caddy/pki/authorities/local/root.crt'
    login = f'{curl} -c /tmp/cookies -d username=admin -d password=test-only-long-password {url}/ui/login'

    def check():
        machine.wait_for_unit('factory-controller.service', timeout=45)
        machine.wait_for_unit('factory-worker-local.service')
        machine.wait_for_unit('factory-ui.service')
        machine.wait_until_succeeds(f'{curl} -f {url}/ui/ | grep -q dashboard.js', timeout=40)
        machine.succeed(f'{curl} -f {url}/ui/assets/dashboard.js -o /dev/null')
        machine.wait_until_succeeds(f'{curl} -f {url}/ui/setup | grep -q required.:false', timeout=40)
        assert not json.loads(machine.succeed(f'{curl} -f {url}/ui/session'))['authenticated']
        machine.succeed(f'{curl} -o /dev/null -w %{{http_code}} -d x {url}/ui/setup | grep -qx 409')
        machine.succeed(f'{login} -H Origin:https://other.example -o /dev/null -w %{{http_code}} | grep -qx 400')
        session = json.loads(machine.succeed(f'{login} -f -H Origin:{url}'))
        assert session['authenticated'] and session['role'] == 'operator'
        machine.wait_until_succeeds(f'{curl} -fb /tmp/cookies {url}/ui/api/v1/harness | grep -q worker_online.:true', timeout=40)

        # Closed unless the operator turns on remote Workers, also for the right secret.
        probe = "curl -sS -o /dev/null -w %{http_code} -X POST -H \"Authorization: Bearer $(cat /var/lib/factory-secrets/remote-worker-secret)\""
        assert machine.succeed(f'{probe} http://127.0.0.1:997/v1/worker/probe') == '204'
        assert machine.succeed(f'{probe} {curl.removeprefix("curl -sS")} {url}/v1/worker/probe') == '405'
        return session

    def check_proxy():
        # Wrong passwords from an earlier call still count until the Controller restarts.
        machine.succeed('systemctl restart factory-controller')
        machine.wait_until_succeeds(f'{curl} -f {url}/ui/session', timeout=40)
        direct = 'curl -sS --max-time 2 -H Host:factory.home.arpa http://127.0.0.1:997/ui/login'
        worker = 'su -s /bin/sh factory-worker -c'
        machine.fail(f"{worker} '{direct} --interface 127.0.0.2'")
        for endpoint in [f"{worker} '{direct} OPTIONS'", f'{curl} --interface 127.0.0.3 {url}/ui/login OPTIONS']:
            for i in range(6):
                opts = f'-d username=admin -d password=wrong -H Origin:{url} -H X-Forwarded-For:192.0.2.{i} -o /dev/null -w %{{http_code}}'
                assert machine.succeed(endpoint.replace('OPTIONS', opts)) == ('401' if i < 5 else '429')
        machine.succeed(f'{login} -c /dev/null --interface 127.0.0.4 -f -H Origin:{url}')

    machine.start(allow_reboot=True)
    with subtest('recover from failed PostgreSQL setup'):
        machine.wait_until_succeeds('systemctl is-failed postgresql-setup', timeout=45)
        machine.fail('systemctl is-active factory-controller')
        machine.succeed('touch /var/lib/allow-setup')
        machine.succeed('systemctl start postgresql-setup factory-controller factory-worker-local')
        check()
    with subtest('the Worker cannot read Controller state or connect as the database owner'):
        for path in ['/var/lib/factory-controller/setup/web-passwords.json', '/run/credentials/factory-controller.service/model-key-secret', '/var/lib/factory-secrets/api-key']:
            machine.succeed(f'test -s {path}')
            machine.fail(f'su -s /bin/sh factory-worker -c "test -r {path}"')
        machine.fail("su -s /bin/sh factory-worker -c 'psql -U factory-controller -d factory-controller -c \"SELECT 1\"'")

    with subtest('only the UI may forward client addresses'):
        machine.succeed('systemctl stop factory-proxy-filter')
        machine.fail('systemctl is-active factory-controller')
        machine.succeed('systemctl start factory-controller && systemctl reload firewall')
        check_proxy()

    with subtest('reboot keeps accounts, keys and data'):
        machine.succeed('sha256sum /var/lib/factory-secrets/* /var/lib/factory-controller/setup/web-passwords.json > /root/checks')
        machine.succeed('touch /var/lib/factory-worker/local/marker')
        machine.succeed("su -s /bin/sh factory-controller -c 'psql -c \"CREATE TABLE backup_test (id integer)\"'")
        machine.reboot()
        check()
        machine.succeed('sha256sum -c /root/checks')

    with subtest('switching system generations keeps Factory running'):
        machine.succeed('cd /var/lib/factory-worker/local/checkouts && su -s /bin/sh factory-worker -c "cp -a local extra"')
        machine.succeed('/run/booted-system/specialisation/off/bin/switch-to-configuration test')
        machine.fail('systemctl is-active firewall')
        check_proxy()
        machine.succeed('/run/booted-system/specialisation/upgrade/bin/switch-to-configuration test')
        machine.succeed('systemctl reload nftables')
        machine.succeed('systemctl is-active factory-ui factory-controller factory-worker-local postgresql')
        session = check()
        assert set(session['repositories']) == {'local', 'extra'}
        check_proxy()

    with subtest('save a model key and run a real agent against the local fake'):
        api = f"{curl} --fail-with-body -b /tmp/cookies -H Origin:{url} -H X-CSRF-Token:{session['csrf']} {url}/ui/api/v1"
        machine.wait_until_succeeds(f'{api}/harness | grep -q opencode', timeout=45)
        def configure(action, **fields):
            current = json.loads(machine.succeed(f'{api}/harness'))['settings']
            body = dict(action=action, revision=current['revision'], validation=current['validation'], **fields)
            machine.succeed(f'{api}/harness --json {shlex.quote(json.dumps(body))}')

        configure('save', provider='anthropic', model='claude-sonnet-5', api_key='fake-key')
        configure('validate')
        machine.wait_until_succeeds(f'{api}/harness | grep -q status.:.passed', timeout=60)
        configure('confirm')
        def run_task(key):
            task = json.dumps(dict(repository='local', task='Create proof.txt containing "done"'))
            ticket = json.loads(machine.wait_until_succeeds(f'{api}/threads -H Idempotency-Key:{key} --json {shlex.quote(task)}', timeout=60))
            job = ticket['job']['id']
            machine.wait_until_succeeds(f'{api}/jobs/{job} | grep -q status.:.succeeded', timeout=90)
            machine.succeed(f"grep -qx done /var/lib/factory-worker/local/state/factory/rest-server/*/threads/{ticket['thread']['id']}/worktree/proof.txt")

        run_task('vm-task')

    with subtest('run the same agent in the host sandbox'):
        machine.succeed('/run/booted-system/specialisation/sandbox/bin/switch-to-configuration test')
        machine.succeed('systemctl show -p ExecStart factory-worker-local | grep -o "/nix/store/[^ ]*json" | xargs grep host_sandbox')
        run_task('vm-sandbox-task')

    with subtest('reject a public admin file and refuse an empty secret'):
        machine.succeed('systemctl stop factory-controller && chmod 644 /etc/factory-admin')
        machine.fail('systemctl start factory-controller')
        machine.succeed('systemctl stop factory-controller factory-worker-local factory-secrets && chmod 400 /etc/factory-admin')
        machine.succeed('cd /var/lib/factory-secrets && mv api-key saved && touch api-key')
        machine.fail('systemctl start factory-controller')
        machine.succeed('cd /var/lib/factory-secrets && mv saved api-key && mv model-key-secret saved')
        machine.fail('systemctl start factory-controller')
        machine.succeed('cd /var/lib/factory-secrets && test ! -e model-key-secret && mv saved model-key-secret')
        machine.succeed('systemctl start factory-controller factory-worker-local')
        check()

    with subtest('offline backup and restore'):
        backup = ${command 2}
        restore = ${command 3}
        machine.succeed(backup)
        check()
        machine.succeed("su -s /bin/sh factory-controller -c 'psql -c \"DROP TABLE backup_test\"'")
        machine.succeed('touch /var/lib/factory-worker/local/original')
        machine.succeed(backup.replace('/root/backup', '/root/original'))
        check()
        for name in ['db.dump', 'state.tar.gz']:
            machine.succeed(f'cd /root/backup && cp {name} whole && truncate -s "$(( $(stat -c %s whole) / 2 ))" {name}')
            machine.fail(restore)
            machine.succeed('systemctl is-active factory-controller && test -f /var/lib/factory-worker/local/original && sha256sum -c /root/checks')
            machine.succeed(f'cd /root/backup && mv whole {name}')
        machine.fail(restore.replace('  for dir in', '  exit 1\n  for dir in'))
        machine.fail('systemctl is-active factory-controller')
        machine.succeed("su -s /bin/sh factory-controller -c 'psql -c \"SELECT * FROM backup_test\"'")
        machine.succeed(restore)
        check()
        machine.fail('test -f /var/lib/factory-worker/local/original')
        machine.succeed('cd /root/original && sha256sum -c SHA256SUMS')
        machine.succeed('sha256sum -c /root/checks && test -e /var/lib/factory-worker/local/marker')
        machine.succeed("su -s /bin/sh factory-controller -c 'psql -c \"SELECT * FROM backup_test\"'")
  '';
}
