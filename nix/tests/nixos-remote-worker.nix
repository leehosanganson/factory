# A server without a local Worker, and a Worker on a second machine that reaches it over HTTPS.
# The Worker runs its agent without the host sandbox first, then with it.
{ self, pkgs }:
let
  inherit (pkgs) lib;
  # Run the actual commands from the guides, not a second copy.
  command =
    guide: n:
    let
      blocks = lib.splitString "```sh\n" (builtins.readFile guide);
    in
    builtins.toJSON (builtins.head (lib.splitString "```" (builtins.elemAt blocks n)));
  worker = command ../../docs/guides/nixos-worker.md;
  backup = command ../../docs/guides/nixos-backup.md;

  # Test fixture only. Caddy uses an authority that is already in its folder, so both machines can know it early.
  ca = pkgs.runCommand "factory-test-ca" { nativeBuildInputs = [ pkgs.openssl ]; } ''
    mkdir $out
    openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 3650 \
      -subj "/CN=Factory test authority" -keyout $out/root.key -out $out/root.crt
  '';

  # Stands in for Claude Code.
  agent = pkgs.writeShellScript "claude" ''
    case " $* " in *' json '*) echo '{"is_error":false}'; exit ;; esac
    cat > task.txt
    for file in /var/lib/factory-worker-secret/shared /var/lib/factory-worker/main/state/factory/rest-server/*/threads/*/worktree/task.txt; do
      if cat "$file" > /dev/null; then echo "$file"; fi
    done > readable.txt
    if ${pkgs.util-linux}/bin/dmesg > /dev/null; then echo kernel-log >> readable.txt; fi
    echo '{"type":"result","subtype":"success","result":"Created task.txt."}'
  '';
in
pkgs.testers.runNixOSTest {
  name = "factory-remote-worker";

  nodes.server = {
    imports = [ self.nixosModules.factory-server ];
    services.factory-server = {
      enable = true;
      hostName = "factory.home.arpa";
      internalTLS = true;
      adminPasswordFile = "/etc/factory-admin";
      openFirewall = true;
      localWorker.enable = false;
      remoteWorkers.enable = true;
    };
    systemd.tmpfiles.rules = [ "f /etc/factory-admin 0400 root root - test-only-long-password" ];
    systemd.services.factory-ui.preStart = "install -Dm600 -t $HOME/caddy/pki/authorities/local ${ca}/root.*";
    virtualisation.memorySize = 2048;
  };

  nodes.worker =
    { nodes, config, ... }:
    let
      stateDir = config.services.factory-worker.instances.main.stateDir;
    in
    {
      imports = [ self.nixosModules.factory-worker ];
      networking.hosts.${nodes.server.networking.primaryIPAddress} = [ "factory.home.arpa" ];
      environment.systemPackages = [ pkgs.git ];
      # Only the unit then keeps an agent from the kernel log.
      boot.kernel.sysctl."kernel.dmesg_restrict" = 0;
      specialisation.sandbox.configuration.services.factory-worker.instances.main.settings.host_sandbox.enabled =
        true;
      # Today's program as a later version of the Worker.
      specialisation.newer.configuration.services.factory-worker.package =
        self.packages.${pkgs.stdenv.hostPlatform.system}.factory.overrideAttrs
          { postPatch = ''sed -i 's/^  "version": .*/  "version": "77.0.0",/' workers/linux/worker.json''; };
      security.pki.certificateFiles = [ "${ca}/root.crt" ];
      services.factory-worker = {
        enable = true;
        instances.main.settings = {
          controller_base_url = "https://factory.home.arpa";
          shared_secret_file = "/var/lib/factory-worker-secret/shared";
          worker_id = "second-machine";
          require_harness_credentials = true;
          repositories.local = "${stateDir}/checkouts/local";
          projects_folder = "${stateDir}/projects";
          harness_profiles.claude = {
            adapter = "claude";
            executable = "${agent}";
            repositories = [ "local" ];
          };
          limits = {
            job_timeout = "5m";
            harness_output_bytes = 65536;
          };
        };
      };
    };

  testScript = ''
    import json
    import shlex

    url = 'https://factory.home.arpa'
    secret = '/var/lib/factory-worker-secret/shared'
    state = '/var/lib/factory-worker/main'
    version = '${(lib.importJSON ../../workers/linux/worker.json).version}'

    def status(path, options="", command='curl -sS'):
        # The body tells whether the Controller answered. Caddy refuses with an empty one.
        body, code = worker.succeed(f"{command} -w '\\n%{{http_code}}' {options} '{url}{path}'").rsplit('\n', 1)
        return int(code), body

    def probe(options="", token=f'$(cat {secret})', **kwargs):
        return status('/v1/worker/probe', f'-X POST -H "Authorization: Bearer {token}" {options}', **kwargs)

    def run_task(task, path='/threads'):
        body = json.dumps(dict(repository='local', task=task))
        # Refused until the Worker has reported that its agent is ready.
        ticket = json.loads(worker.wait_until_succeeds(f"{api}{path} -H 'Idempotency-Key: {len(task)}' --json {shlex.quote(body)}", timeout=60))
        return ticket['job']['id'], f"{state}/state/factory/rest-server/*/threads/{ticket['thread']['id']}/worktree"

    def wait_for(job):
        worker.wait_until_succeeds(f'{api}/jobs/{job} | grep -q status.:.succeeded', timeout=90)

    start_all()
    with subtest('the server starts without a Worker and without Pi'):
        server.wait_for_unit('factory-controller.service', timeout=90)
        server.wait_for_unit('factory-ui.service')
        server.fail('systemctl cat factory-worker-local')
        server.fail('id factory-worker')
        server.succeed('nix-store -qR /run/current-system | grep -q caddy')
        server.fail('nix-store -qR /run/current-system | grep -q pi-coding-agent')

    with subtest('copy the secret as in the guide'):
        worker.wait_for_unit('multi-user.target')
        # Without its secret the Worker uses up its starts, as it does for anyone who follows the guide.
        worker.wait_until_succeeds('systemctl is-failed factory-worker-main', timeout=120)
        value = server.succeed('cat /var/lib/factory-secrets/remote-worker-secret')
        source, install = ${worker 1}.split(' | sudo ', 1)
        assert source == 'ssh root@factory.home.arpa cat /var/lib/factory-secrets/remote-worker-secret'
        worker.succeed(f'printf %s {value} | {install}')
        assert worker.succeed(f'stat -c "%U %a" {secret} /var/lib/factory-worker-secret').split() == ['factory-worker', '600', 'root', '755']
        worker.succeed(f'su -s /bin/sh factory-worker -c "mkdir -p {state}/projects && git init -q -b main {state}/checkouts/local && cd {state}/checkouts/local && git -c user.name=Test -c user.email=test@example.com commit -q --allow-empty -m First"')
        worker.fail('systemctl restart factory-worker-main')
        worker.succeed(${worker 2}.replace('sudo ', ""))

    with subtest('only the Worker secret opens the Worker routes'):
        worker.wait_until_succeeds(f'curl -sSf {url}/ui/', timeout=40)
        assert probe() == (204, "")
        for refused in [probe(token='0' * 64), status('/v1/worker/probe', '-X POST')]:
            assert refused[0] == 401 and 'unauthenticated' in refused[1], refused

    with subtest('every other path stays closed'):
        assert status('/v1/worker/probe', f'-H "Authorization: Bearer $(cat {secret})"') == (403, "")
        for path in ['/v1/jobs', '/V1/WORKER/probe', '/v1/worker/PROBE', '/v1/worker-sessions', '/v1/worker', '/v1/worker/../jobs', '/v1/worker/%2e%2e/jobs', '/v1/worker/x/../../jobs', '/v1/jobs/../worker/probe', '//v1/worker/probe', '/v1/worker/probe?x=1', '/healthz', '/readyz']:
            for method in ['GET', 'POST']:
                code, body = status(path, f'--path-as-is -X {method} -H "Authorization: Bearer $(cat {secret})"')
                assert code in (400, 403, 404, 405) and body == "", (method, path, code, body)

    with subtest('an address outside the list is refused, whatever it claims'):
        server.succeed('ip addr add 203.0.113.1/24 dev eth1')
        worker.succeed('ip addr add 203.0.113.2/24 dev eth1')
        outside = 'curl -sS --resolve factory.home.arpa:443:203.0.113.1 --interface 203.0.113.2'
        assert status('/ui/', command=outside)[0] == 200
        for header in ["", '-H "X-Forwarded-For: 192.168.1.2" -H "X-Real-IP: 192.168.1.2" -H "Forwarded: for=192.168.1.2"']:
            assert probe(header, command=outside) == (403, "")

    with subtest('Caddy passes on the largest Worker request'):
        # The Controller answers both: it read a whole 8 MiB download that is no zip, or stopped at its own limit.
        for size, code, reason in [(8, 400, 'invalid_request'), (9, 413, 'body_too_large')]:
            worker.succeed(f"(printf '{{\"zip\":\"'; head -c {size}M /dev/zero | base64 -w0; printf '\"}}') > /tmp/body")
            answer = status('/v1/worker/attempts/00000000-0000-4000-8000-000000000000/download', f'-H "Authorization: Bearer $(cat {secret})" -H Content-Type:application/json --data-binary @/tmp/body')
            assert answer[0] == code and reason in answer[1], answer

    with subtest('the Worker finishes a job, which waits while the Worker is away'):
        session = json.loads(worker.succeed(f'curl -sSf -c /tmp/cookies -d username=admin -d password=test-only-long-password -H Origin:{url} {url}/ui/login'))
        api = f"curl -sS --fail-with-body -b /tmp/cookies -H Origin:{url} -H X-CSRF-Token:{session['csrf']} {url}/ui/api/v1"
        worker.wait_until_succeeds(f'{api}/harness | grep -q worker_online.:true', timeout=60)
        for action, fields in [('save', dict(provider='anthropic', model='sonnet', api_key='fake-key')), ('validate', {}), ('confirm', {})]:
            current = json.loads(worker.succeed(f'{api}/harness'))['settings']
            body = dict(action=action, revision=current['revision'], validation=current['validation'], **fields)
            worker.succeed(f'{api}/harness --json {shlex.quote(json.dumps(body))}')
            if action == 'validate':
                worker.wait_until_succeeds(f'{api}/harness | grep -q status.:.passed', timeout=60)
        # A Worker that stops before it reports that its agent is ready leaves the server refusing work.
        worker.wait_until_succeeds(f'curl -sSf {url}/ui/session | grep -q execution_ready.:true', timeout=60)
        worker.succeed('systemctl stop factory-worker-main')
        job, files = run_task('note-one')
        worker.sleep(16)
        worker.succeed(f'{api}/jobs/{job} | grep -q status.:.queued')
        worker.succeed(f"({api}/threads -H Idempotency-Key:late --json '{{\"repository\":\"local\",\"task\":\"late\"}}' || true) | grep -q execution_not_ready")
        worker.succeed('systemctl start factory-worker-main')
        wait_for(job)
        worker.succeed(f'grep -q note-one {files}/task.txt')

    with subtest('the host sandbox hides the secret and other jobs from an agent'):
        # Without it, an agent reads both. Neither way can it read the kernel log, which other users here can.
        worker.succeed('su -s /bin/sh nobody -c dmesg > /dev/null')
        second, second_files = run_task('note-two!')
        wait_for(second)
        readable = worker.succeed(f'cat {second_files}/readable.txt').split()
        assert len(readable) == 3 and secret in readable, readable
        worker.succeed('/run/current-system/specialisation/sandbox/bin/switch-to-configuration test >&2')
        third, third_files = run_task('note-three')
        wait_for(third)
        worker.succeed(f'grep -q note-three {third_files}/task.txt')
        readable = worker.succeed(f'cat {third_files}/readable.txt').split()
        assert readable == worker.succeed(f'echo {third_files}/task.txt').split(), readable
        server.fail('test -e /var/lib/factory-worker')

    with subtest('an upgrade and the way back keep the files of a ticket, and each run its version'):
        thread = '/threads/' + second_files.split('/')[-2]
        system = '/run/booted-system'
        worker.succeed(f'cd {second_files} && echo unfinished > kept.txt')
        did = []
        for task, program in [('then-newer', f'{system}/specialisation/newer'), ('then-older.', system)]:
            worker.succeed(f'{program}/bin/switch-to-configuration test >&2')
            did.append(run_task(task, thread + '/jobs')[0])
            wait_for(did[-1])
            worker.succeed(f'cd {second_files} && grep -q {task} task.txt && grep -q unfinished kept.txt')
        runs = {run['id']: run['run']['worker_profile_version'] for run in json.loads(worker.succeed(f'{api}{thread}'))['jobs']}
        assert [runs[job] for job in did] == ['77.0.0', version], runs

    with subtest('back up and restore a server without a local Worker'):
        for block in [${backup 1}, ${backup 2}]:
            server.succeed(block.replace('factory-worker-local ', "").replace(' factory-worker-local', "").replace('factory-worker/local ', ""))
        server.wait_for_unit('factory-controller.service')
        worker.wait_until_succeeds(f'{api}/jobs/{job} | grep -q status.:.succeeded', timeout=60)
  '';
}
