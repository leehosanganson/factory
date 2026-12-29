// Keeps the borders inside the web app. Run by `make frontend-check`; Go's borders are in internal/borders.
//   1. Files must not import each other in a loop. `loopLinks` lists the links that still make one.
//   2. The shared parts, editor/ and live/ must not import a screen. `extra` lists what they use beside `shared`.
// Remove links from both lists where you can. A link that is gone must leave its list.
//   3. The tokens and values docs/ux/taste.md names must match src/styles/base.css, the way the code decides.
import { existsSync, readdirSync, readFileSync } from 'node:fs';
import { dirname, join, relative, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import ts from 'typescript';

const root = resolve(process.argv[2] ?? join(dirname(fileURLToPath(import.meta.url)), 'src'));

const shared = [
  'actions', 'announcer', 'asset-links', 'dates', 'face', 'face-initials', 'icons', 'layer', 'layout', 'markdown', 'markdown-lines', 'motion', 'page',
  'notebook-links', 'page-names', 'page-types', 'picture', 'project-look', 'reply-text', 'route', 'user-mentions', 'shortcuts', 'status', 'ticket-status',
];
const extra = {
  shared: ['markdown -> page-links', 'picture -> page-links'],
  editor: [
    'editor/blocks -> live/tracked', 'editor/insert -> agent-field',
    'editor/links -> page-links', 'editor/pictures -> notebook-api',
  ],
  live: [
    'live/comments -> card-popover', 'live/delegate -> agent-field', 'live/live-people -> card-popover',
    'live/session -> editor/marks',
  ],
};
const loopLinks = [
  'alerts -> thread-card', 'app-shell -> command-results', 'card-fit -> thread-card', 'given-notes -> request-review',
  'goals -> everything', 'project-parts -> everything', 'thread-card -> assignee-picker', 'ticket-fields -> thread-card',
];

const files = readdirSync(root, { recursive: true }).map((file) => file.replaceAll('\\', '/')).filter((file) => /\.tsx?$/.test(file));
const nameOf = (file) => file.replace(/\.tsx?$/, '');
const partOf = (name) => shared.includes(name) ? 'shared' : name.includes('/') ? name.split('/')[0] : 'screens';

// links lists every import between two files of the web app; `types` marks one that leaves nothing in the build.
const links = files.flatMap((file) => {
  const source = ts.createSourceFile(file, readFileSync(join(root, file), 'utf8'), ts.ScriptTarget.Latest, false);
  const found = [];
  const add = (specifier, types) => {
    if (!specifier?.startsWith('.')) return;
    const target = relative(root, resolve(root, dirname(file), specifier)).replaceAll('\\', '/');
    const match = files.find((other) => other === target || nameOf(other) === target.replace(/\.js$/, ''));
    if (match) found.push({ from: nameOf(file), to: nameOf(match), types });
    else if (!existsSync(join(root, target))) throw new Error(`${file}: cannot find ${specifier}`);
  };
  const visit = (node) => {
    if (ts.isImportDeclaration(node)) {
      const clause = node.importClause;
      const names = clause?.namedBindings;
      add(node.moduleSpecifier.text, !!clause && (clause.isTypeOnly || !clause.name && !!names && ts.isNamedImports(names) && names.elements.length > 0 && names.elements.every((name) => name.isTypeOnly)));
    } else if (ts.isExportDeclaration(node) && node.moduleSpecifier) add(node.moduleSpecifier.text, node.isTypeOnly);
    else if (ts.isCallExpression(node) && node.expression.kind === ts.SyntaxKind.ImportKeyword) add(node.arguments[0]?.text, false);
    ts.forEachChild(node, visit);
  };
  visit(source);
  return found;
});

const problems = [];

// Every `--token` in taste.md must exist. A table row that starts with one gives its value, or its light and dark values, and must equal base.css.
const css = readFileSync(join(root, 'styles/base.css'), 'utf8').replace(/\/\*[\s\S]*?\*\//g, '');
// The first :root block is the page's own; later ones are a phone's or a theme's override.
const tokens = new Map([...css.match(/:root\s*\{([^}]*)\}/)[1].matchAll(/(--[a-z0-9-]+)\s*:\s*([^;]+);/g)].map(([, name, value]) => [name, value.trim().replace(/\s+/g, ' ')]));
const taste = readFileSync(join(root, '../../docs/ux/taste.md'), 'utf8');
for (const name of new Set(taste.match(/`--[a-z0-9-]+`/g)?.map((token) => token.slice(1, -1)))) if (!tokens.has(name)) problems.push(`taste.md: ${name} is not in base.css`);
for (const [row] of taste.matchAll(/^[ \t]*\|\s*`?--[a-z].*$/gm)) {
  const [first, ...values] = row.split('|').slice(1, -1).map((cell) => cell.trim());
  const name = first.match(/--[a-z0-9-]+/)[0];
  const [light, dark] = values.map((value) => value.replace(/^`|`$/g, ''));
  const wanted = dark ? `light-dark(${light}, ${dark})` : light;
  const value = tokens.get(name);
  if (value?.toLowerCase() !== wanted?.toLowerCase()) problems.push(`taste.md: ${name} is ${wanted}, base.css has ${value ?? 'no such token'}`);
}

const key = (link) => `${link.from} -> ${link.to}`;

for (const [part, names] of Object.entries(extra)) {
  const outside = links.filter((link) => partOf(link.from) === part && ![part, 'shared'].includes(partOf(link.to)));
  for (const link of outside) if (!names.includes(key(link))) problems.push(`${key(link)}: ${part} must not import this`);
  for (const name of names) if (!outside.some((link) => key(link) === name)) problems.push(`${name}: gone, remove it from extra.${part}`);
}

const running = links.filter((link) => !link.types);
for (const name of loopLinks) if (!running.some((link) => key(link) === name)) problems.push(`${name}: gone, remove it from loopLinks`);
const loops = [];
const uses = Map.groupBy(running.filter((link) => !loopLinks.includes(key(link))), (link) => link.from);
const done = new Set();
const walk = (name, path) => {
  if (path.includes(name)) return loops.push([...path.slice(path.indexOf(name)), name]);
  if (done.has(name)) return;
  for (const link of uses.get(name) ?? []) walk(link.to, [...path, name]);
  done.add(name);
};
for (const file of files) walk(nameOf(file), []);
// One wrong link can close many loops. The shortest ones show it best.
loops.sort((a, b) => a.length - b.length);
problems.push(...loops.slice(0, 3).map((loop) => `loop: ${loop.join(' -> ')}`));
if (loops.length > 3) problems.push(`and ${loops.length - 3} more loops`);

if (problems.length) {
  console.error(`Import rules (frontend/import-rules.mjs):\n${problems.map((problem) => `  ${problem}`).join('\n')}`);
  process.exit(1);
}
