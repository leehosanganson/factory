import { fenceLine, tableCells, tableStart } from './markdown-lines.js';
import { placedChanges, type Change, type Span } from './page-changes.js';
import type { DiffLine } from './line-notes';

// A part is one block of a document's change. lines are the recorded lines it draws, by their index, and stop is the one a note on the
// block is kept on. It has none when the recorded lines hold nothing of its own. A gap is where lines were left out.
type Drawn = Exclude<Change, { kind: 'hidden' }>;
export type DocumentPart = { change: Drawn; lines: number[]; stop?: number } | { gap: string };

const divider = (line: string) => tableCells(line).every((cell) => /^:?-+:?$/.test(cell));

// opening is what a part that starts inside a table or fenced code is missing, so that its first lines are still drawn as one.
function opening(texts: string[]): string[] {
  if (/^\s{0,3}\|/.test(texts[0] ?? '') && !tableStart(texts, 0)) {
    const { length } = tableCells(texts[0]);
    const header = '|' + ' |'.repeat(length);
    return divider(texts[0]) ? [header] : [header, '|' + ' --- |'.repeat(length)];
  }
  const fences = texts.flatMap((text, i) => (fenceLine.test(text) ? [i] : []));
  const [first] = fences;
  // A bare mark right under text, with nothing after it, closes code that began earlier.
  const closes = fences.length % 2 === 1 && /^\s*[`~]+\s*$/.test(texts[first]) && !texts[first + 1]?.trim() && (first === 0 || !!texts[first - 1].trim());
  return closes ? [texts[first].trim()] : [];
}

// changedParts compares the old and the new text of each recorded part of a changed document. It is undefined when that is too much to show, or nothing says which part of the file the lines are from.
export function changedParts(lines: DiffLine[]): DocumentPart[] | undefined {
  const parts: DocumentPart[] = [];
  const hunks: { text: string; own: number[] }[] = [];
  lines.forEach(({ kind, text, line }, index) => {
    if (kind === 'hunk') hunks.push({ text, own: [] });
    else if (line !== undefined) hunks.at(-1)?.own.push(index);
  });
  if (!hunks.length) return undefined;
  for (const [number, { text, own }] of hunks.entries()) {
    if (number) parts.push({ gap: text });
    const side = (without: DiffLine['kind']) => {
      const at = own.filter((index) => lines[index].kind !== without);
      const texts = at.map((index) => lines[index].text);
      const missing = lines[at[0]]?.line === 1 ? [] : opening(texts);
      return { text: [...missing, ...texts].join('\n'), at: (span?: Span) => (span ? at.slice(Math.max(0, span[0] - missing.length), Math.max(0, span[1] - missing.length)) : []) };
    };
    const before = side('added'), after = side('deleted');
    const changes = placedChanges(before.text, after.text);
    if (!changes) return undefined;
    // Only the line ends differ, which the recorded lines do not show.
    if (before.text === after.text && own.some((index) => lines[index].kind !== 'context')) parts.push({ change: { kind: 'spacing', alone: true }, lines: [] });
    for (const { change, was, now } of changes) {
      if (change.kind === 'hidden') continue;
      const removed = before.at(was).filter((index) => lines[index].kind === 'deleted'), kept = after.at(now);
      parts.push({ change, lines: [...removed, ...kept], stop: kept[0] ?? removed[0] });
    }
  }
  return parts;
}
