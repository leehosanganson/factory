// Type-checks every live editing fixture (docs/roadmap/live-editing-fixtures) against
// src/live/contract.ts, and applies the emoji fixture's ChangeSet with JavaScript's own UTF-16
// strings. Each fixture is written into a TypeScript file as `<json> satisfies <Type>`, so
// literal unions, tuples and unknown fields are all checked. Run by `make frontend-check`.
import { spawnSync } from 'node:child_process';
import { mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const frontend = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const fixtures = resolve(frontend, '../docs/roadmap/live-editing-fixtures');
const contract = join(frontend, 'src/live/contract.ts');

const types = {
  'request-steps.json': 'StepsRequest',
  'response-steps.json': 'StepsResponse',
  'request-presence.json': 'PresenceRequest',
  'response-open.json': 'Snapshot',
  'request-suggestion-decision.json': 'SuggestionDecisionRequest',
  'request-suggestions-batch.json': 'SuggestionBatchRequest',
  'response-suggestion-decision.json': 'SuggestionDecisionResponse',
  'request-comment.json': 'CommentRequest',
  'request-comment-reply.json': 'CommentReplyRequest',
  'response-comment.json': 'PageComment',
  'request-save.json': 'SaveRequest',
  'response-save.json': 'SaveResponse',
  'request-delegation-selection.json': 'DelegationRequest',
  'request-delegation-section.json': 'DelegationRequest',
  'request-delegation-card.json': 'DelegationRequest',
  'request-delegation-send-back.json': 'DelegationRequest',
  'response-delegation.json': 'Delegation',
  'example-emoji-step.json': 'EmojiExample',
  'example-suggestions.json': 'SuggestionsExample',
};

function typeFor(name) {
  if (name.startsWith('event-')) return 'C.LiveEvent';
  if (name.startsWith('error-')) return 'C.ErrorResponse';
  const type = types[name];
  if (!type) throw new Error(`${name}: add its type to e2e/live-contract-fixtures.mjs`);
  return type.endsWith('Example') ? type : `C.${type}`;
}

const names = readdirSync(fixtures).filter((name) => name.endsWith('.json')).sort();
for (const name of Object.keys(types)) {
  if (!names.includes(name)) throw new Error(`${name} is listed but missing`);
}

let source = `import type * as C from ${JSON.stringify(contract)};\n`;
source += 'type EmojiExample = { base_text: string; request: C.StepsRequest; expected_text: string };\n';
source += "type SuggestionsExample = { base_text: string; result_text: string; suggestions: Pick<C.Suggestion, 'from' | 'to' | 'insert'>[] };\n";
names.forEach((name, index) => {
  source += `// ${name}\nexport const fixture${index} = ${readFileSync(join(fixtures, name), 'utf8').trim()} satisfies ${typeFor(name)};\n`;
});

const dir = mkdtempSync(join(tmpdir(), 'live-contract-'));
let status;
try {
  const file = join(dir, 'fixtures.ts');
  writeFileSync(file, source);
  const tsc = spawnSync(
    process.execPath,
    [join(frontend, 'node_modules/@typescript/native/bin/tsc'), '--ignoreConfig', '--noEmit', '--strict', '--target', 'ES2022', '--module', 'ESNext', '--moduleResolution', 'Bundler', '--allowImportingTsExtensions', '--skipLibCheck', file],
    { stdio: 'inherit' },
  );
  status = tsc.status ?? 1;
} finally {
  rmSync(dir, { recursive: true, force: true });
}
if (status !== 0) process.exit(status);

// ChangeSet.fromJSON semantics with JavaScript strings, which are UTF-16.
function apply(text, changes) {
  let out = '';
  let pos = 0;
  for (const section of changes) {
    if (typeof section === 'number') {
      out += text.slice(pos, pos + section);
      pos += section;
    } else {
      const [length, ...lines] = section;
      pos += length;
      out += lines.join('\n');
    }
  }
  if (pos !== text.length) throw new Error(`changes cover ${pos} units, text has ${text.length}`);
  return out;
}

const example = JSON.parse(readFileSync(join(fixtures, 'example-emoji-step.json'), 'utf8'));
const applied = apply(example.base_text, example.request.changes);
if (applied !== example.expected_text) {
  throw new Error(`example-emoji-step.json: applied ${JSON.stringify(applied)}, want ${JSON.stringify(example.expected_text)}`);
}
console.log(`live contract: ${names.length} fixtures match src/live/contract.ts`);
