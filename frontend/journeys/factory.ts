import { execFileSync, spawn, spawnSync, type ChildProcess } from 'node:child_process';
import { createHash, generateKeyPairSync, randomBytes, sign } from 'node:crypto';
import { existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { createServer as createPlainServer, request, type Server as PlainServer } from 'node:http';
import { createServer as createSecureServer, type Server } from 'node:https';
import { createServer } from 'node:net';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';

const binary = resolve(import.meta.dirname, '../../bin/factory');
export const owner = { username: 'owner', password: 'a-long-test-password' };

// Stands in for Claude Code. It answers the model test, and otherwise does the few things the journeys ask for.
// It works in a folder of notes (pages/) and in any other folder.
const agent = `#!/bin/sh
case " $* " in *' json '*)
  if [ "\${ANTHROPIC_API_KEY:-$CLAUDE_CODE_OAUTH_TOKEN}" = good-login ]; then echo '{"is_error":false}'; exit; fi
  echo '{"is_error":true,"api_error_status":401}'; exit 1 ;;
esac
prompt=$(cat)
asked() { printf '%s' "$prompt" | grep -qi "$1"; }
write() { if [ -d pages ]; then cd pages; fi; printf '%s\\n' "$2" > "$1.md"; }
sleep 1
# Like Claude Code, it reports each tool it uses and ends with its answer, one JSON object on each line.
if asked '^Count the stars'; then
  echo '{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Read","input":{}}]}}'
  exec sleep 40
fi
if asked 'Check the work read-only' && asked 'names bread'; then
  line=$(printf '%s' "$prompt" | awk -F: '/: "The (note|recipe) names bread"$/ {print $1;exit}')
  answer=needs_changes; passed=false; proof='Bread missing'
  # For notes that Factory keeps, the prompt names the folder with the change.
  change=$(printf '%s' "$prompt" | sed -n 's|.*Check the change in \\(.*\\)/: before/.*|\\1/after/|p')
  if asked 'The check asked for changes. What should we do next?' && asked 'Use the second option' && [ ! -f recipe.md ]; then
    answer=good; passed=true; proof='Checked the second option in a clean copy'
  elif [ -d pages ] && grep -q Bread "\${change}pages/recipe.md" && asked 'I wrote the recipe'; then
    answer=good; passed=true; proof='Bread in the proposed note'
    printf 'Checker edit' > pages/recipe.md
  elif grep -q 'Rye bread' recipe.md && asked 'I wrote the recipe'; then
    answer=good; passed=true; proof='Rye bread in recipe.md'
  elif grep -q 'Bread' recipe.md && asked 'I wrote the recipe'; then
    answer=good; passed=true; proof='Bread in recipe.md'
  fi
  printf '{"type":"result","subtype":"success","result":"{\\\\"answer\\\\":\\\\"%s\\\\",\\\\"results\\\\":[{\\\\"id\\\\":\\\\"%s\\\\",\\\\"passed\\\\":%s,\\\\"proof\\\\":\\\\"%s\\\\"}]}"}\\n' "$answer" "$line" "$passed" "$proof"
  exit
fi
answer=$(
if asked '^Your task: Find hotels$'; then
  echo 'Two hotels offer free cancellation: Maple House and The Lantern.'
elif asked '^Your task: Find restaurants$'; then
  asked '^Completed: Find hotels$' || exit 1
  echo 'Birch Kitchen and Plum both have tables for two.'
elif asked 'Add rye to the recipe'; then
  write recipe 'Rye bread'
  echo 'I wrote the recipe.'
elif asked 'Write the recipe'; then
  if asked 'slowly'; then sleep 8; fi
  if [ -d pages ]; then
    write recipe 'Bread'
  elif asked 'Bread missing'; then
    if ! asked 'without bread'; then write recipe 'Bread'
    elif asked 'Try a new plan'; then write recipe 'More toast with butter'
    else write recipe 'More toast'; fi
  else
    write recipe 'Toast'
  fi
  if asked 'without bread' && asked 'Try a new plan'; then echo 'I tried toast with butter.'
  elif asked 'without bread' && asked 'Bread missing'; then echo 'I added more toast.'
  else echo 'I wrote the recipe.'; fi
elif asked '^Count the ideas'; then
  if [ "\${0##*/}" = reviewer ] && asked 'Write three ideas' && asked 'I wrote a note with three ideas.' && grep -q 'Bake bread' hello.md; then
    echo 'I found three ideas in the same file.'
  else
    echo 'I lost the ticket history or file.'
  fi
elif asked 'Show the Factory icon on a phone'; then
  folder=$(printf '%s' "$prompt" | grep -o '/[^ ]*/hand-in' | head -n 1)
  cp "${resolve(import.meta.dirname, '../public/icon-192.png')}" "$folder/evidence/icon.png"
  echo '<svg/>' > "$folder/evidence/empty.png"
  write icons 'Use the Factory icon.'
  printf '%s' 'I checked the icon.\\n\\n| Screen | Picture | Film |\\n| --- | --- | --- |\\n| Phone | ![Factory icon](evidence/icon.png) | [Clip](evidence/empty.png) |'
elif asked 'Return the sign design'; then
  folder=$(printf '%s' "$prompt" | grep -o '/[^ ]*/hand-in' | head -n 1)
  cp "$(dirname "$0")/Sign.fig" "$folder/files/Sign.fig"
  echo 'Here is the sign.'
elif asked 'Write the decision down'; then
  folder=$(printf '%s' "$prompt" | grep -o '/[^ ]*/hand-in' | head -n 1)
  printf '%s\\n' '---' 'type: decision' '---' '# Start with one stall' '' 'One stall on Saturdays.' > "$folder/notes/decision.md"
  printf '%s\\n' 'Find a table' '' 'It must fold.' > "$folder/tickets/1.md"
  echo 'Paint the sign' > "$folder/tickets/2.md"
  echo 'I wrote it down and made two tickets.'
elif asked '^Plan: '; then
  folder=$(printf '%s' "$prompt" | grep -o '/[^ ]*/hand-in' | head -n 1)
  printf '%s\\n' 'Dig the beds' '' 'Two beds by the fence.' > "$folder/tickets/1.md"
  echo 'Buy the seeds' > "$folder/tickets/2.md"
  echo 'Rent a tractor' > "$folder/tickets/3.md"
  echo 'I proposed three tickets.'
elif asked '^Which finish'; then
  echo 'Use a matt finish.'
elif asked '^Find the plans for the beds'; then
  echo 'See pages/Raised beds.md.'
elif asked '^Choose a paint'; then
  echo 'The shed gets sage green.'
elif asked '^Order the paint'; then
  folder=$(printf '%s' "$prompt" | grep -o '/[^ ]*/project-notes-[0-9]*' | head -n 1)
  ticket=$(grep -l 'sage green' "$folder"/past_tickets/*.md)
  echo "I ordered $(grep -o 'sage green' "$ticket"), as ticket $(basename "$ticket" .md) says."
elif asked 'Triggering comment'; then
  echo 'The shop by the station.'
elif asked '^Add chives'; then
  sed -i 's/Tomatoes and basil/Tomatoes, basil and chives/' "$(grep -l Tomatoes pages/*.md)"
  echo 'I added chives.'
elif asked '^Prepare the sample settings'; then
  printf '%s\n%s%s\n' '# Sample' 'ghp' '_${randomBytes(27).toString('base64url').replace(/[-_]/g, 'a')}' > settings.txt
  echo 'I prepared the sample settings.'
elif asked '^Draft the menu and stop'; then
  echo 'Soup' > menu.txt
  exit 1
elif asked '^Print the menu' && [ ! -e "$0.failed" ]; then
  touch "$0.failed"
  echo 'The printer did not answer.' >&2
  exit 1
elif asked '^Print the menu'; then
  write menu '# Menu

Soup and bread.'
  echo 'The menu is printed.'
elif asked '^Write three planting notes'; then
  write peas '# Peas

Sow in March.'
  write beans '# Beans

Sow in May.'
  write corn '# Corn

Sow in June.'
  echo 'I wrote three planting notes.'
elif asked '^Write the sowing calendar'; then
  write calendar "# Calendar

$(for week in $(seq 60); do printf '%s\\n\\n' "Week $week: sow a row of beans."; done)"
  echo 'I wrote the sowing calendar.'
elif asked '^Paint the shed'; then
  echo "$(printf '%s' "$prompt" | sed -n 's/.*\\(FACTORY-ASK-[0-9a-f]*:\\).*/\\1/p') Which colour do you want?"
elif asked '^Blue'; then
  write shed '# Shed

The shed is blue.'
  echo 'I painted the shed blue.'
elif asked '^Review the bakery site'; then
  echo 'There is no home page yet.'
elif asked '^Why is the link broken'; then
  echo 'The prices page is missing.'
elif asked '^Make a page'; then
  printf '%s\\n' '<h1>Bakery</h1><a href="prices.html">Prices</a>' > index.html
  echo 'I made the page.'
elif asked '^Mend the link'; then
  printf '%s\\n' '<h1>Prices</h1><p>Bread: 3</p>' > prices.html
  echo 'I added the page with the prices.'
elif asked '^Make it shorter' || asked 'Only the first one'; then
  write hello '# Hello

Bake bread.'
  echo 'I kept one idea.'
else
  write hello '# Hello

Bake bread, build a fort, read together.'
  echo 'I wrote a note with three ideas.'
fi
) || exit
case "$*" in
*stream-json*) printf '{"type":"result","subtype":"success","modelUsage":{"garden-model":{}},"usage":{"input_tokens":21,"cache_read_input_tokens":0,"output_tokens":7},"result":"%s"}\\n' "$answer" ;;
*) printf '%s\\n' "$answer" ;;
esac
`;

function postgresBinary(name: string): string {
  const folders = [process.env.FACTORY_JOURNEYS_POSTGRES_BIN ?? '', ...(process.env.PATH ?? '').split(':')];
  const installed = '/usr/lib/postgresql';
  if (existsSync(installed)) folders.push(...readdirSync(installed).map((version) => join(installed, version, 'bin')));
  const found = folders.filter(Boolean).map((folder) => join(folder, name)).find(existsSync);
  if (!found) throw new Error(`The journeys need PostgreSQL's ${name}. Install PostgreSQL, or set FACTORY_JOURNEYS_POSTGRES_BIN to its bin folder.`);
  return found;
}

function freePort(): Promise<number> {
  return new Promise((done, fail) => {
    const server = createServer();
    server.once('error', fail);
    server.listen(0, '127.0.0.1', () => {
      const address = server.address();
      server.close(() => typeof address === 'object' && address ? done(address.port) : fail(new Error('no free port')));
    });
  });
}

async function until(what: string, check: () => Promise<boolean>, log: () => string) {
  let last = '';
  for (const end = Date.now() + 20_000; Date.now() < end;) {
    if (await check().catch((error: unknown) => { last = String(error); return false; })) return;
    await new Promise((next) => setTimeout(next, 100));
  }
  throw new Error([what, last, log()].join('\n'));
}

// Factory is a new installation of its own: database, server, and Workers that run on this compute.
export class Factory {
  url = '';
  private controller = '';
  private server?: ChildProcess;
  private readonly workerKey = randomBytes(32).toString('hex');
  private https?: Server;
  private reachable = true;
  private chat?: PlainServer;
  private identity?: PlainServer;
  private readonly root = mkdtempSync(join(tmpdir(), 'factory-journey-'));
  private readonly running: ChildProcess[] = [];

  private file(name: string, content: string, mode = 0o600) {
    const path = join(this.root, name);
    writeFileSync(path, content, { mode });
    return path;
  }

  private folder(name: string) {
    const path = join(this.root, name);
    mkdirSync(path, { recursive: true, mode: 0o700 });
    return path;
  }

  private log(name: string) {
    const path = join(this.root, `${name}.log`);
    return existsSync(path) ? `${name}: ${readFileSync(path, 'utf8').slice(-3000)}` : '';
  }

  private run(name: string, command: string, args: string[], env: Record<string, string> = {}) {
    const child = spawn('sh', ['-c', 'exec "$0" "$@" > "$FACTORY_JOURNEY_LOG" 2>&1', command, ...args], {
      cwd: this.root, stdio: 'ignore',
      env: { PATH: process.env.PATH, HOME: this.folder('home'), XDG_STATE_HOME: this.folder(`${name}-state`), FACTORY_JOURNEY_LOG: join(this.root, `${name}.log`), ...env },
    });
    this.running.push(child);
    return child;
  }

  private gitlab?: Server;
  private provider?: Record<string, unknown>;

  // Only the provider is a stand-in. Git makes a real HTTPS push and receives a refusal.
  private async refusePushes() {
    const key = join(this.root, 'provider.key');
    const cert = join(this.root, 'provider.crt');
    const made = spawnSync('openssl', ['req', '-x509', '-newkey', 'rsa:2048', '-nodes', '-keyout', key, '-out', cert, '-days', '1', '-subj', '/CN=localhost', '-addext', 'subjectAltName=IP:127.0.0.1'], { encoding: 'utf8' });
    if (made.status !== 0) throw new Error(made.stderr);
    this.gitlab = createSecureServer({ key: readFileSync(key), cert: readFileSync(cert) }, (req, res) => {
      if (req.url === '/api/v4/user') res.end('{"username":"journey"}');
      else res.writeHead(403).end();
    });
    const port = await freePort();
    await new Promise<void>((done) => this.gitlab?.listen(port, '127.0.0.1', done));
    this.provider = { backend: 'gitlab', base_url: 'https://127.0.0.1:' + port, ca_file: cert, token_file: this.file('provider-token', randomBytes(32).toString('hex')), base_branch: 'main', repositories: { local: 'journeys/code' } };
  }

  // A local OpenID service with one signed-in member of Design.
  private async teamService() {
    const { privateKey, publicKey } = generateKeyPairSync('rsa', { modulusLength: 2048 });
    const encode = (value: object) => Buffer.from(JSON.stringify(value)).toString('base64url');
    const port = await freePort();
    const issuer = 'http://127.0.0.1:' + port;
    const grants = new Map<string, string>();
    this.identity = createPlainServer(async (req, res) => {
      const { pathname, searchParams } = new URL(req.url!, issuer);
      res.setHeader('Content-Type', 'application/json');
      if (pathname === '/.well-known/openid-configuration') {
        res.end(JSON.stringify({ issuer, authorization_endpoint: issuer + '/authorize', token_endpoint: issuer + '/token', jwks_uri: issuer + '/keys' }));
      } else if (pathname === '/keys') {
        res.end(JSON.stringify({ keys: [publicKey.export({ format: 'jwk' })] }));
      } else if (pathname === '/authorize') {
        const code = randomBytes(16).toString('hex');
        grants.set(code, searchParams.get('nonce')!);
        const callback = new URL(searchParams.get('redirect_uri')!);
        callback.searchParams.set('code', code);
        callback.searchParams.set('state', searchParams.get('state')!);
        res.writeHead(302, { Location: callback.href }).end();
      } else if (pathname === '/token') {
        let body = '';
        for await (const chunk of req) body += chunk;
        const code = new URLSearchParams(body).get('code')!;
        const nonce = grants.get(code);
        if (!nonce) { res.writeHead(400).end(); return; }
        grants.delete(code);
        const iat = Math.floor(Date.now() / 1000);
        const claims = { iss: issuer, aud: 'factory-web', sub: 'member', name: 'Nina Park', groups: ['Design'], nonce, iat, exp: iat + 300 };
        const data = encode({ alg: 'RS256' }) + '.' + encode(claims);
        const signature = sign('sha256', Buffer.from(data), privateKey).toString('base64url');
        res.end(JSON.stringify({ access_token: 'fixture', id_token: data + '.' + signature }));
      } else res.writeHead(404).end();
    });
    await new Promise<void>(done => this.identity?.listen(port, '127.0.0.1', done));
    return { oidc: { name: 'Authentik', issuer, client_id: 'factory-web', client_secret_file: this.file('client-secret', randomBytes(32).toString('hex')) } };
  }

  private issues?: PlainServer;

  // Terminate the Controller's HTTPS requests locally. No proxy request is forwarded.
  private report?: { body: string; updated_at: string };

  // Stand in for the remote Worker in this private GitHub fixture. The Controller handles the answer.
  failIssueRun() {
    execFileSync(postgresBinary('psql'), ['-X', '-h', join(this.root, 'socket'), '-U', 'factory', '-d', 'postgres', '-c',
      "UPDATE factory_jobs SET status='failed', updated_at=clock_timestamp() WHERE status='queued'"]);
  }

  askAboutMonth() {
    execFileSync(postgresBinary('psql'), ['-X', '-h', join(this.root, 'socket'), '-U', 'factory', '-d', 'postgres', '-c',
      `WITH asked AS (UPDATE factory_jobs SET status='succeeded', updated_at=clock_timestamp() WHERE status='queued' RETURNING id)
       INSERT INTO factory_job_verification_evidence(job_id, evidence_json)
       SELECT id, '{"checks":[],"limitations":["Agent-reported completion is not an independent correctness verdict."],"awaiting_answer":{"question":"Which month?"}}' FROM asked`]);
  }

  queuedIssueReport() {
    return execFileSync(postgresBinary('psql'), ['-X', '-h', join(this.root, 'socket'), '-U', 'factory', '-d', 'postgres', '-Atc',
      `SELECT request_json::jsonb->>'_reviewed_task' FROM factory_jobs WHERE status='queued' AND request_json::jsonb->>'task'='Use the month in the report.'`], { encoding: 'utf8' });
  }

  editIssue(keepCriterion = false) {
    if (!this.report) throw new Error('No GitHub report');
    this.report.body = 'Use September for the date filter.' + (keepCriterion ? '\n\n- [ ] Restore it on reload' : '');
    this.report.updated_at = '2026-01-03T03:04:05Z';
    // Expire the read cooldown instead of waiting 30 seconds.
    execFileSync(postgresBinary('psql'), ['-X', '-h', join(this.root, 'socket'), '-U', 'factory', '-d', 'postgres', '-c', 'DELETE FROM factory_review_claims']);
  }

  private async githubIssues() {
    const key = join(this.root, 'issues.key');
    const cert = join(this.root, 'issues.crt');
    execFileSync('openssl', ['req', '-x509', '-newkey', 'rsa:2048', '-nodes', '-keyout', key, '-out', cert, '-days', '1', '-subj', '/CN=api.github.com', '-addext', 'subjectAltName=DNS:api.github.com'], { stdio: 'ignore' });
    const issue = { id: 101, number: 42, title: 'Restore the date filter', body: 'Keep the chosen month.\n\n- [ ] Restore it on reload', state: 'open', html_url: 'https://github.com/Octo/Gadgets/issues/42', updated_at: '2026-01-02T03:04:05Z' };
    this.report = issue;
    const replies = new Map<string, object>([
      ['/user', { login: 'octo', id: 1 }],
      ['/repos/octo/gadgets', { full_name: 'Octo/Gadgets', private: true, default_branch: 'main', permissions: { push: true } }],
      ['/repos/Octo/Gadgets/issues', [issue]],
      ['/repos/Octo/Gadgets/issues/42', issue],
    ]);
    const github = createSecureServer({ key: readFileSync(key), cert: readFileSync(cert) }, (req, res) => {
      const reply = req.method === 'GET' && replies.get(req.url?.split('?')[0] ?? '');
      res.writeHead(reply ? 200 : 404, { 'Content-Type': 'application/json' }).end(JSON.stringify(reply));
    });
    const port = await freePort();
    this.issues = createPlainServer().on('connect', (req, socket) => {
      if (req.url !== 'api.github.com:443') return socket.destroy();
      socket.write('HTTP/1.1 200 Connection Established\r\n\r\n');
      github.emit('connection', socket);
    });
    await new Promise<void>(done => this.issues?.listen(port, '127.0.0.1', done));
    return { HTTPS_PROXY: 'http://127.0.0.1:' + port, SSL_CERT_FILE: cert };
  }

  async start(tags: string[]) {
    const github = tags.includes('@githubIssues') ? await this.githubIssues() : undefined;
    if (tags.includes('@refused')) await this.refusePushes();
    const signIn = tags.includes('@oidc') ? await this.teamService() : undefined;
    const database = this.folder('database');
    const socket = this.folder('socket');
    const made = spawnSync(postgresBinary('initdb'), ['-D', database, '-U', 'factory', '-A', 'trust', '-E', 'UTF8', '--no-sync'], { encoding: 'utf8' });
    if (made.status !== 0) throw new Error(made.stderr);
    this.run('postgres', postgresBinary('postgres'), ['-D', database, '-k', socket, '-c', 'listen_addresses=', '-c', 'fsync=off']);
    const token = randomBytes(32).toString('hex');
    const repository = this.repository('controller-local');
    const settings = {
      mode: 'local_process', execution: { mode: 'local' },
      repositories: { local: repository, ...(tags.includes('@tripNotes') && { trails: this.repository('trip-local') }) }, provider: this.provider,
      harness: { executable: '/bin/false', args: ['{system_prompt}', '{task}'] },
      api_key_file: this.file('api-key', randomBytes(32).toString('hex')),
      principals: [{ id: 'local-operator', role: 'operator', enabled: true, token_file: this.file('verifier.json', JSON.stringify({ version: 1, principals: [{ id: 'local-operator', token_sha256: createHash('sha256').update(token).digest('hex') }] })) }],
      persistence: { backend: 'postgres', dsn: `postgres://factory@localhost/postgres?host=${socket}` },
      ...(tags.includes('@tripNotes') && { file_store: { kind: 'folder', path: this.folder('files') } }),
      workers_enabled: false,
      remote_worker_api: { enabled: true, secret_file: this.file('worker-secret', this.workerKey) },
      web_ui: { enabled: true, sign_in_providers: signIn, operator_id: 'local-operator', setup_directory: this.folder('setup'), model_key_secret_file: this.file('model-key-secret', randomBytes(32).toString('hex')) },
    };
    const environment = { ...github, FACTORY_ADMIN_USERNAME: owner.username, FACTORY_ADMIN_PASSWORD_FILE: this.file('admin-password', owner.password) };
    // A free port can be taken by another journey before the server binds it; then the server starts again on another.
    let port: number;
    for (let attempt = 1; ; attempt++) {
      port = await freePort();
      this.controller = `http://127.0.0.1:${port}`;
      const config = this.file('server.json', JSON.stringify({ ...settings, listen_address: `127.0.0.1:${port}` }));
      this.server = this.run('server', binary, ['server', '--config', config], environment);
      const server = this.server;
      const ended = () => server.exitCode !== null || server.signalCode !== null;
      const log = () => this.log('server') + this.log('postgres');
      await until('Factory did not start.', async () => ended() || (await fetch(`${this.controller}/readyz`, { signal: AbortSignal.timeout(1000) })).ok, log);
      if (!ended()) break;
      this.running.splice(this.running.indexOf(server), 1);
      if (attempt === 3 || !this.log('server').includes('address already in use')) throw new Error(['Factory did not start.', log()].join('\n'));
    }
    this.url = await this.front(port);
  }

  // The server trusts only pages opened over HTTPS, as they are behind the web proxy of an installation.
  async restartController() {
    const server = this.server!;
    const ended = new Promise(done => server.once('exit', done));
    server.kill('SIGINT');
    await ended;
    this.running.splice(this.running.indexOf(server), 1);
    this.server = this.run('server', binary, ['server', '--config', join(this.root, 'server.json')], {
      FACTORY_ADMIN_USERNAME: owner.username, FACTORY_ADMIN_PASSWORD_FILE: join(this.root, 'admin-password'),
    });
    await until('Controller did not restart.', async () => (await fetch(this.controller + '/readyz')).ok, () => this.log('server'));
  }

  tripNotes(edit = false) {
    const dsn = 'postgres://factory@localhost/postgres?host=' + join(this.root, 'socket');
    return execFileSync('go', ['run', './frontend/journeys/testdata/trip.go', dsn, ...(edit ? ['edit'] : [])],
      { cwd: resolve(import.meta.dirname, '../..'), encoding: 'utf8' });
  }

  expireWorkerCode() {
    this.sql("UPDATE factory_worker_codes SET expires_at=clock_timestamp()-interval '1 second' WHERE used_at IS NULL");
  }

  private readonly joined = new Map<string, string>();

  async joinCompute(name: string, code: string) {
    const key = 'fwk_' + randomBytes(32).toString('hex');
    const response = await fetch(this.controller + '/v1/worker/join', {
      method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ name, code, key }),
    });
    if (!response.ok || (await response.json()).worker_id !== name) throw new Error('Join failed: ' + response.status);
    this.joined.set(name, key);
  }

  async probeCompute(name: string) {
    const response = await fetch(this.controller + '/v1/worker/probe', { method: 'POST', headers: { Authorization: 'Bearer ' + this.joined.get(name) } });
    return response.status;
  }

  async workerCall(path: string, body: object, key = this.workerKey) {
    const response = await fetch(this.controller + '/v1/worker/' + path, {
      method: 'POST', headers: { Authorization: 'Bearer ' + key, 'Content-Type': 'application/json', 'Factory-Ticket-Tasks': '1', 'Factory-Working-Notes': '1', 'Factory-Notes-Hand-In': '1', 'Factory-No-Publish': '1' }, body: JSON.stringify(body),
    });
    if (!response.ok || response.status === 204 && path === 'claims' && key === this.workerKey) throw new Error(path + ': ' + response.status);
    return response;
  }

  async reportAgents(name: string) {
    const key = this.joined.get(name)!;
    const worker = { worker_id: name, boot_id: 'boot-one' };
    const agents = ['claude', 'pi'].map(adapter => ({ name: adapter, adapter, result: 'idle', revision: 0, validation: 0 }));
    const reply = await (await this.workerCall('harness', { ...worker, created_agents: true, agents }, key)).json();
    for (const agent of agents) {
      const asked = reply.agents[agent.name];
      agent.revision = asked.revision;
      agent.validation = asked.validation;
      if (asked.status === 'pending') agent.result = 'passed';
    }
    await this.workerCall('harness', { ...worker, created_agents: true, agents }, key);
    await this.workerCall('claims', { ...worker, claim_id: 'join', ready_agents: ['claude'], repositories: ['local'], agent_briefs: true, execution_ready: true }, key);
  }

  private front(port: number): Promise<string> {
    const key = join(this.root, 'front.key');
    const cert = join(this.root, 'front.crt');
    const made = spawnSync('openssl', ['req', '-x509', '-newkey', 'rsa:2048', '-nodes', '-keyout', key, '-out', cert, '-days', '1', '-subj', '/CN=localhost'], { encoding: 'utf8' });
    if (made.status !== 0) throw new Error(made.stderr);
    this.https = createSecureServer({ key: readFileSync(key), cert: readFileSync(cert) }, (incoming, outgoing) => {
      if (!this.reachable) { outgoing.destroy(); return; }
      const passed = request({ host: '127.0.0.1', port, path: incoming.url, method: incoming.method, headers: incoming.headers }, (answer) => {
        outgoing.writeHead(answer.statusCode ?? 502, answer.headers);
        answer.pipe(outgoing);
      });
      passed.on('error', () => outgoing.destroy());
      outgoing.on('close', () => passed.destroy());
      incoming.pipe(passed);
    });
    // Node closes an idle connection after 5 seconds, and a request sent at that moment fails.
    this.https.keepAliveTimeout = 0;
    return new Promise((done) => this.https?.listen(0, '127.0.0.1', () => {
      const address = this.https?.address();
      done(`https://localhost:${typeof address === 'object' && address ? address.port : 0}`);
    }));
  }

  // The browser reaches Factory, or it does not.
  connect(reachable: boolean) {
    this.reachable = reachable;
    if (!reachable) this.https?.closeAllConnections();
  }

  private repository(name: string) {
    const path = this.folder(name);
    const git = (...args: string[]) => {
      const done = spawnSync('git', ['-C', path, '-c', 'user.name=Journeys', '-c', 'user.email=journeys@example.invalid', ...args], { encoding: 'utf8' });
      if (done.status !== 0) throw new Error(done.stderr);
    };
    git('init', '-q', '-b', 'main');
    git('commit', '-q', '--allow-empty', '-m', 'Start');
    return path;
  }

  // A folder of code that its owner keeps in the projects folder of the compute.
  addCodeFolder(name: string) { this.repository(join('projects', name)); }

  commitCode(name: string) {
    const path = join(this.root, 'projects', name);
    writeFileSync(join(path, 'change.txt'), 'A change outside Factory');
    execFileSync('git', ['-C', path, 'add', 'change.txt']);
    execFileSync('git', ['-C', path, '-c', 'user.name=Journeys', '-c', 'user.email=journeys@example.invalid', 'commit', '-q', '-m', 'Change the code']);
    return execFileSync('git', ['-C', path, 'show', '-s', '--format=%cI', 'HEAD'], { encoding: 'utf8' }).trim();
  }

  // A folder like any other on that compute: Factory does not keep track of its changes yet.
  addPlainFolder(name: string) {
    this.folder(join('projects', name));
    this.file(join('projects', name, 'readme.md'), 'My own folder.\n');
  }

  // What a file in a folder of the compute says, or nothing when it is not there.
  fileOnCompute(folder: string, name: string) {
    const path = join(this.root, 'projects', folder, name);
    return existsSync(path) ? readFileSync(path, 'utf8') : '';
  }

  // A message server of their own that a person's phone listens to. It keeps what it was sent.
  readonly messages: string[] = [];
  startMessageServer(): Promise<string> {
    this.chat = createPlainServer((incoming, outgoing) => {
      // The title comes apart from the message, written so that it can hold any letter.
      let words = `${String(incoming.headers.title ?? '').replace(/=\?UTF-8\?b\?(.*?)\?=/gi, (_, part: string) => Buffer.from(part, 'base64').toString())} `;
      incoming.on('data', (part: Buffer) => { words += part.toString(); });
      incoming.on('end', () => { this.messages.push(words); outgoing.end('{}'); });
    });
    return new Promise((done) => this.chat?.listen(0, '127.0.0.1', () => {
      const address = this.chat?.address();
      done(`http://127.0.0.1:${typeof address === 'object' && address ? address.port : 0}`);
    }));
  }

  // A Worker's login is the one its owner set up on that compute. Factory never sees it.
  startWorker(login?: string, secondSetup = false) {
    const design = process.env.FACTORY_JOURNEYS_FIG;
    writeFileSync(join(this.root, 'Sign.fig'), design ? readFileSync(design) : 'fig-kiwi mock sign');
    const config = this.file('worker.json', JSON.stringify({
      controller_base_url: this.controller, shared_secret_file: join(this.root, 'worker-secret'), worker_id: 'studio',
      ...(this.provider && { provider: this.provider, commit_name: 'Journeys', commit_email: 'journeys@example.invalid' }),
      require_harness_credentials: true, repositories: { local: this.repository('worker-local') }, projects_folder: this.folder('projects'),
      harness_profiles: {
        claude: { adapter: 'claude', executable: this.file('claude', agent, 0o700), repositories: ['local'] },
        ...(secondSetup && { reviewer: { adapter: 'claude', executable: this.file('reviewer', agent, 0o700), repositories: ['local'], capabilities: [
          { id: 'review', kind: 'skill', label: 'Code review', check: 'declared' },
          { id: 'diff', kind: 'tool', label: 'Visual diff', check: 'executable', name: 'factory-journey-diff' },
        ] } }),
      },
      limits: { job_timeout: '1m', harness_output_bytes: 65536 },
    }));
    return this.run('worker', binary, ['worker', 'remote', '--config', config], {
      ...(login && { CLAUDE_CODE_OAUTH_TOKEN: login }),
      ...(secondSetup && { PATH: this.folder('tools') + ':' + process.env.PATH }),
    });
  }

  installDiff() {
    this.file('tools/factory-journey-diff', '#!/bin/sh\nexit 1\n', 0o700);
  }

  removeDiff() {
    rmSync(join(this.root, 'tools/factory-journey-diff'));
  }

  loseWorkspaces() {
    const threads = join(this.root, 'worker-state', 'factory', 'rest-server', createHash('sha256').update('local').digest('hex'), 'threads');
    const trees = readdirSync(threads).map((ticket) => execFileSync('git', ['-C', join(threads, ticket, 'worktree'), 'rev-parse', 'HEAD^{tree}'], { encoding: 'utf8' }).trim());
    rmSync(threads, { recursive: true });
    return trees;
  }

  restoreBundle(zip: string) {
    const clone = join(this.root, 'restored');
    execFileSync('git', ['clone', '-q', '--no-local', join(this.root, 'worker-local'), clone]);
    execFileSync('unzip', ['-q', zip, 'change.bundle', '-d', clone]);
    execFileSync('git', ['-C', clone, 'fetch', '-q', 'change.bundle', 'factory-change']);
    return execFileSync('git', ['-C', clone, 'rev-parse', 'FETCH_HEAD^{tree}'], { encoding: 'utf8' }).trim();
  }

  // sql changes this scenario's private database.
  private sql(statement: string) {
    execFileSync(postgresBinary('psql'), ['-X', '-v', 'ON_ERROR_STOP=1', '-h', join(this.root, 'socket'), '-U', 'factory', '-d', 'postgres', '-c', statement]);
  }

  // Expire the one active lease instead of waiting a minute.
  interruptRun() {
    this.sql("UPDATE factory_rest_worker_ownership SET lease_until=clock_timestamp()-interval '1 second' WHERE lease_until>clock_timestamp()");
  }

  logs() { return [this.log('server'), this.log('worker')].join('\n'); }

  async stop() {
    this.https?.closeAllConnections();
    this.https?.close();
    this.gitlab?.close();
    this.chat?.close();
    this.identity?.close();
    this.issues?.close();
    for (const child of this.running.reverse()) {
      if (child.exitCode !== null) continue;
      const ended = new Promise((done) => child.once('exit', done));
      child.kill('SIGINT');
      const timer = setTimeout(() => child.kill('SIGKILL'), 5000);
      await ended;
      clearTimeout(timer);
    }
    rmSync(this.root, { recursive: true, force: true });
  }
}
