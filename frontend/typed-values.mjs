// Keeps hand-typed sizes and colours from growing (#1243). Run by `make frontend-check`.
// typed-values.json holds how often each file types each value. A new one fails with its place: use a name from src/styles/base.css.
// `npm run typed-values` writes the list again after values are gone, or moved to another file. It refuses when there are more.
import { readdirSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const length = /(?<![\w.#-])-?\d*\.?\d+(?:px|rem)\b/g;
const typedColour = /#[\da-f]{3,8}\b|\b(?:rgba?|hsla?|hwb|lab|lch|oklab|oklch|color)\([^)]*\)/gi;
const lengths = (value, smallest) => (value.match(length) ?? []).filter(one => Math.abs(parseFloat(one)) * (one.endsWith('rem') ? 16 : 1) > smallest);

// typedValues lists what one style file types by hand: its line, its kind and the value.
// Fine lines of 1 and 2 pixels, shares such as 50%, and sizes that follow the text (em) are fine. base.css gives the names, print.css is black and white.
export function typedValues(file, css) {
  const plain = css.replace(/\/\*[\s\S]*?\*\/|"(?:\\.|[^"\\\n])*"|'(?:\\.|[^'\\\n])*'|url\([^)]*\)/g, text => text.replace(/[^\n]/g, ' '));
  const found = [];
  const add = (index, kind, values) => { for (const value of values) found.push({ line: plain.slice(0, index).split('\n').length, kind, value: value.replace(/\s+/g, ' ').trim().toLowerCase() }); };
  for (const { index, 0: text } of plain.matchAll(/@(?:media|container)[^{]*/g)) if (/width/.test(text)) add(index, 'window', text.match(length) ?? []);
  for (const { index, 1: name, 2: value } of plain.matchAll(/(?<![\w-])(-?-?[a-z][\w-]*)\s*:\s*([^;{}]+)(?=[;}])/gi)) {
    if (!/^(?:base|print)\.css$/.test(file.split('/').at(-1))) add(index, 'colour', value.match(typedColour) ?? []);
    if (name.startsWith('--')) continue;
    if (/^(?:(?:row-|column-)?gap|(?:scroll-)?(?:padding|margin)(?:-[\w-]+)?)$/.test(name)) add(index, 'space', lengths(value, 2));
    else if (/^font(?:-size)?$/.test(name)) add(index, 'text', lengths(value.split('/')[0], 0));
    else if (/^border(?:-[a-z]+)*-radius$/.test(name)) add(index, 'corner', lengths(value, 0));
    else if (name === 'box-shadow' && lengths(value, 0).length) add(index, 'shadow', [value]);
  }
  return found;
}

// compare names each value that is typed more often than the list allows, and each that is typed less often.
export function compare(allowed, files) {
  const more = [], fewer = [];
  for (const file of new Set([...Object.keys(allowed), ...Object.keys(files)])) {
    const now = Map.groupBy(files[file] ?? [], one => `${one.kind} ${one.value}`), old = allowed[file] ?? {};
    for (const key of new Set([...Object.keys(old), ...now.keys()])) {
      const places = now.get(key) ?? [], before = old[key] ?? 0;
      if (places.length > before) more.push(`${file}:${places.map(one => one.line).join(',')} ${key} (${before} allowed)`);
      if (places.length < before) fewer.push(`${file} ${key}: ${places.length}, not ${before}`);
    }
  }
  return { more, fewer };
}

function main() {
  const here = dirname(fileURLToPath(import.meta.url)), src = join(here, 'src'), list = join(here, 'typed-values.json');
  const names = readdirSync(src, { recursive: true }).map(file => file.replaceAll('\\', '/')).filter(file => file.endsWith('.css')).sort();
  const files = Object.fromEntries(names.map(file => [file, typedValues(file, readFileSync(join(src, file), 'utf8'))]));
  const allowed = JSON.parse(readFileSync(list, 'utf8')), { more, fewer } = compare(allowed, files);
  const total = Object.values(files).flat().length, before = Object.values(allowed).flatMap(one => Object.values(one)).reduce((a, b) => a + b, 0);
  if (process.argv.includes('--write')) {
    if (total > before) { console.error(`There are ${total} typed values and only ${before} are allowed.\n${more.join('\n')}`); return 1; }
    const counts = Object.entries(files).filter(([, found]) => found.length).map(([file, found]) => [file, Object.fromEntries([...Map.groupBy(found, one => `${one.kind} ${one.value}`)].map(([key, places]) => [key, places.length]).sort(([a], [b]) => a < b ? -1 : 1))]);
    writeFileSync(list, JSON.stringify(Object.fromEntries(counts), null, 1) + '\n');
    console.log(`${total} typed values, before ${before}.`);
    return 0;
  }
  if (more.length) console.error(`Typed by hand. Use a name from src/styles/base.css, as docs/ux/taste.md says:\n${more.join('\n')}`);
  if (fewer.length) console.error(`Fewer typed values than listed. Run \`npm run typed-values --prefix frontend\` to keep it so:\n${fewer.join('\n')}`);
  return more.length || fewer.length ? 1 : 0;
}

if (import.meta.main) process.exitCode = main();
