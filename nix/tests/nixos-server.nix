{ self, pkgs }:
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
    specialisation.upgrade.configuration.services.factory-worker.instances.local.environment.TEST_GENERATION =
      "2";
  };
  testScript = ''
    import json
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

    machine.start(allow_reboot=True)
    check()
    with subtest('the Worker cannot read Controller state or connect as the database owner'):
        for path in ['/var/lib/factory-controller/setup/web-passwords.json', '/run/credentials/factory-controller.service/model-key-secret', '/var/lib/factory-secrets/api-key']:
            machine.succeed(f'test -s {path}')
            machine.fail(f'su -s /bin/sh factory-worker -c "test -r {path}"')
        machine.fail("su -s /bin/sh factory-worker -c 'psql -U factory-controller -d factory-controller -c \"SELECT 1\"'")

    with subtest('reboot keeps accounts, keys and data'):
        machine.succeed('sha256sum /var/lib/factory-secrets/* /var/lib/factory-controller/setup/web-passwords.json > /root/checks')
        machine.succeed('touch /var/lib/factory-worker/local/marker')
        machine.succeed("su -s /bin/sh factory-controller -c 'psql -c \"CREATE TABLE backup_test (id integer)\"'")
        machine.reboot()
        check()
        machine.succeed('sha256sum -c /root/checks')

    with subtest('switching system generations keeps Factory running'):
        machine.succeed('/run/current-system/specialisation/upgrade/bin/switch-to-configuration test')
        machine.succeed('systemctl show -P Environment factory-worker-local | grep -q TEST_GENERATION=2')
        machine.succeed('systemctl is-active factory-ui factory-controller factory-worker-local postgresql')
        check()

    with subtest('offline backup and restore'):
        machine.succeed('umask 077; mkdir /root/backup')
        stop = 'systemctl stop factory-worker-local factory-controller factory-ui'
        start = 'systemctl start factory-ui factory-controller factory-worker-local'
        machine.succeed(stop)
        machine.succeed('su -s /bin/sh factory-controller -c "pg_dump -Fc factory-controller" > /root/backup/db.dump')
        machine.succeed('tar -C /var/lib -czf /root/backup/state.tar.gz factory-controller factory-worker/local factory-secrets factory-ui')
        machine.succeed(start)
        check()
        machine.succeed(stop)
        machine.succeed("su -s /bin/sh factory-controller -c 'psql -c \"DROP TABLE backup_test\"'")
        machine.succeed('cd /var/lib && mkdir -m 700 factory-old && mv factory-controller factory-worker/local factory-secrets factory-ui factory-old/')
        machine.succeed('su -s /bin/sh postgres -c "pg_restore --clean --if-exists --create --exit-on-error -d postgres" < /root/backup/db.dump')
        machine.succeed('tar -C /var/lib -xzf /root/backup/state.tar.gz')
        machine.succeed(start)
        check()
        machine.succeed('sha256sum -c /root/checks && test -e /var/lib/factory-worker/local/marker')
        machine.succeed("su -s /bin/sh factory-controller -c 'psql -c \"SELECT * FROM backup_test\"'")
  '';
}
