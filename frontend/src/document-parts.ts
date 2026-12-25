import { fenceLine, tableCells, tableStart } from './markdown-lines.js';
import { placedChanges, type Change, type Span } from './page-changes.js';
import type { ChangedFile } from './request-review';

export type DiffLine = { kind: 'hunk' | 'marker' | 'added' | 'deleted' | 'context'; text: string; side?: 'new' | 'old'; line?: number };

// diffLines numbers the lines of a recorded diff: an added or unchanged line by the new file, a removed line by the old one.
export function diffLines(preview: string): DiffLine[] {
  let old = 0;
  let next = 0;
  let numbered = false;
  return preview.replace(/\n$/, '').split('\n').map((raw): DiffLine => {
    const hunk = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/.exec(raw);
    if (hunk) {
      old = Number(hunk[1]);
      next = Number(hunk[2]);
      numbered = true;
      return { kind: 'hunk', text: `Starting at line ${Math.max(1, next)}` };
    }
    // Git's "\ No newline at end of file" marker; other text after "\" is kept as sent.
    if (raw.startsWith('\\')) return { kind: 'marker', text: raw === '\\ No newline at end of file' ? 'The file has no line break at the end.' : raw.slice(1).trim() };
    const kind = raw.startsWith('+') ? 'added' : raw.startsWith('-') ? 'deleted' : 'context';
    // A CRLF file keeps its carriage return in the diff; it is not part of what the line says.
    const text = raw.slice(1).replace(/\r$/, '');
    if (!numbered) return { kind, text };
    if (kind === 'deleted') return { kind, text, side: 'old', line: old++ };
    if (kind === 'context') old++;
    return { kind, text, side: 'new', line: next++ };
  });
}

const isDocument = (file: ChangedFile) => !file.binary && !!file.preview && /\.(md|markdown)$/i.test(file.path);
export const isNew = (preview = '') => /^@@ -0,0 /.test(preview);
export const isRemovedDocument = (file: ChangedFile) => isDocument(file) && /^@@ -\S+ \+0,0 @@/.test(file.preview ?? '');

export type Parts = { page: string } | { changes: DocumentPart[] };

export function documentParts(file: ChangedFile, lines?: DiffLine[]): Parts | undefined {
  if (!isDocument(file)) return undefined;
  const recorded = lines ?? diffLines(file.preview!);
  if (!recorded.some((line) => line.side)) return undefined;
  if (isNew(file.preview)) return { page: recorded.filter(({ kind }) => kind === 'added').map(({ text }) => text).join('\n') };
  const changes = changedParts(recorded);
  return changes?.length ? { changes } : undefined;
}

// A part is one block of a document's change. lines are the recorded lines it draws, by their index, and stop is the one a note on the
// block is kept on. It has none when the recorded lines hold nothing of its own. A gap is where lines were left out.
type Drawn = Exclude<Change, { kind: 'hidden' }>;
type DocumentPart = { change: Drawn; lines: number[]; stop?: number } | { gap: string };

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
function changedParts(lines: DiffLine[]): DocumentPart[] | undefined {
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
