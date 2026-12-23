import { fenceLine, headingLine, quoteLine, ruleLine, tableCells, tableEnd, tableStart, type Align } from './markdown-lines.js';

export type Piece = { kind: 'same' | 'added' | 'removed'; text: string };
export type Row = { kind: 'same' | 'changed' | 'added' | 'removed'; cells: Piece[][] };
// The first row of a table is its header.
export type TableChange = { kind: 'table'; align: Align[]; rows: Row[] };
// spacing says that blank lines, spaces or line endings changed, which no other change shows. alone is true when nothing else changed.
export type Change = { kind: 'context'; text: string } | { kind: 'hidden'; blocks: string[] } | { kind: 'edit'; pieces: Piece[] }
  | TableChange | { kind: 'spacing'; alone: boolean };

// Longest common subsequence. Callers cap the grid before allocating it. The final
// pair lets the same loop handle changes after the last match.
function matches(a: string[], b: string[]) {
  const lengths = Array.from({ length: a.length + 1 }, () => new Uint16Array(b.length + 1));
  for (let i = a.length - 1; i >= 0; i--) {
    for (let j = b.length - 1; j >= 0; j--) {
      lengths[i][j] = a[i] === b[j] ? lengths[i + 1][j + 1] + 1 : Math.max(lengths[i + 1][j], lengths[i][j + 1]);
    }
  }
  const pairs: [number, number][] = [];
  let i = 0, j = 0;
  while (i < a.length && j < b.length) {
    if (a[i] === b[j]) pairs.push([i++, j++]);
    else if (lengths[i + 1][j] >= lengths[i][j + 1]) i++;
    else j++;
  }
  pairs.push([a.length, b.length]);
  return pairs;
}

function whole(before: string, after: string): Change[] {
  const edits: Change[] = [];
  if (before) edits.push({ kind: 'edit', pieces: [{ kind: 'removed', text: before }] });
  if (after) edits.push({ kind: 'edit', pieces: [{ kind: 'added', text: after }] });
  return edits;
}

// words splits text into words, runs of space, and single characters as people see them, so a flag or a joined emoji is
// never cut. A browser that cannot tell characters apart compares everything between two spaces as one word.
const characters = typeof Intl.Segmenter === 'function' ? new Intl.Segmenter(undefined, { granularity: 'grapheme' }) : undefined;
function words(text: string) {
  if (!characters) return text.match(/\s+|\S+/g) ?? [];
  const result: string[] = [];
  let last = '';
  for (const { segment } of characters.segment(text)) {
    const kind = /^[\p{L}\p{N}]/u.test(segment) ? 'word' : /^\s/.test(segment) ? 'space' : '';
    if (kind && kind === last) result[result.length - 1] += segment;
    else result.push(segment);
    last = kind;
  }
  return result;
}

// listLine is a list item at any depth. lineMark is the start of a list item or heading, with its indent.
export const listLine = /^[ \t]*([-*+]|\d{1,9}[.)])[ \t]/;
const lineMark = (text: string) => (listLine.exec(text) ?? headingLine.exec(text))?.[0];

function inline(before: string, after: string, budget: { cells: number }): Change[] {
  if (before.length + after.length > 4096 || /[|`[\]~]/.test(before + after)) return whole(before, after);
  // Another heading level, list number or depth changes the whole line.
  if (lineMark(before) !== lineMark(after)) return whole(before, after);
  // Keep formatting-only edits readable as a pair rather than scattered marks.
  if (before.replace(/[*_]/g, '') === after.replace(/[*_]/g, '')) return whole(before, after);
  const a = words(before), b = words(after);
  const cells = a.length * b.length;
  if (cells > budget.cells) return whole(before, after);
  budget.cells -= cells;
  const pairs = matches(a, b);
  // Spaces and punctuation alone don't make two paragraphs similar.
  const word = (s: string) => /[\p{L}\p{N}]/u.test(s);
  const shared = pairs.filter(([i]) => i < a.length && word(a[i])).length;
  if (!shared || shared * 2 < Math.max(a.filter(word).length, b.filter(word).length)) return whole(before, after);
  const pieces: Piece[] = [];
  let x = 0, y = 0;
  for (const [i, j] of pairs) {
    if (x < i) pieces.push({ kind: 'removed', text: a.slice(x, i).join('') });
    if (y < j) pieces.push({ kind: 'added', text: b.slice(y, j).join('') });
    if (i < a.length) {
      const last = pieces.at(-1);
      if (last?.kind === 'same') last.text += a[i];
      else pieces.push({ kind: 'same', text: a[i] });
    }
    x = i + 1;
    y = j + 1;
  }
  return pieces.length > 48 ? whole(before, after) : [{ kind: 'edit', pieces }];
}

// readTable reads a table's cells, header first. A row has the header's number of cells, and one more when it holds text past the last
// column, which the page leaves out.
function readTable(text: string) {
  const lines = text.split('\n');
  const align = tableStart(lines, 0) ?? [];
  const rows = lines.filter((_, i) => i !== 1).map(line => {
    const cells = tableCells(line);
    const extra = cells.slice(align.length).join(' | ');
    return [...align.map((_, column) => cells[column] ?? ''), ...(extra ? [extra] : [])];
  });
  return { align, rows };
}

const oneCell = (kind: Piece['kind'], text: string): Piece[] => text ? [{ kind, text }] : [];

function row(kind: 'same' | 'added' | 'removed', cells: string[]): Row {
  // A row with no text still has to show that it came or went.
  if (kind !== 'same' && !cells.some(Boolean)) return { kind, cells: cells.map((_, i) => i ? [] : [{ kind, text: 'Empty row' }]) };
  return { kind, cells: cells.map(cell => oneCell(kind, cell)) };
}

// changedRow marks only the cells that differ.
function changedRow(before: string[], after: string[]): Row {
  const cells = Array.from({ length: Math.max(before.length, after.length) }, (_, i) => {
    const [was, now] = [before[i] ?? '', after[i] ?? ''];
    return was === now ? oneCell('same', now) : [...oneCell('removed', was), ...oneCell('added', now)];
  });
  return { kind: 'changed', cells };
}

// Two rows are one changed row when they start the same, or share at least half their cells.
function sameRow(before: string[], after: string[]) {
  if (before[0] && before[0] === after[0]) return true;
  const shared = before.filter((cell, i) => cell && cell === after[i]).length;
  return shared > 0 && shared * 2 >= Math.max(before.length, after.length);
}

function oneTable(kind: 'added' | 'removed', text: string): Change {
  const { align, rows } = readTable(text);
  return { kind: 'table', align, rows: rows.map(cells => row(kind, cells)) };
}

function tables(before: string, after: string, budget: { cells: number }): Change[] {
  const a = readTable(before), b = readTable(after);
  const size = a.rows.length * b.rows.length;
  // Other columns make another table, so the old one is followed by the new one.
  if (a.align.join() !== b.align.join() || size > budget.cells) return [oneTable('removed', before), oneTable('added', after)];
  budget.cells -= size;
  const [aHead, ...aRows] = a.rows, [bHead, ...bRows] = b.rows;
  const key = (cells: string[]) => cells.join('\n');
  const rows = [key(aHead) === key(bHead) ? row('same', bHead) : changedRow(aHead, bHead)];
  let x = 0, y = 0;
  for (const [i, j] of matches(aRows.map(key), bRows.map(key))) {
    for (; x < i; x++) {
      const pair = bRows.slice(y, j).findIndex(cells => sameRow(aRows[x], cells));
      if (pair < 0) {
        rows.push(row('removed', aRows[x]));
        continue;
      }
      for (const end = y + pair; y < end; y++) rows.push(row('added', bRows[y]));
      rows.push(changedRow(aRows[x], bRows[y++]));
    }
    while (y < j) rows.push(row('added', bRows[y++]));
    if (i < aRows.length) rows.push(row('same', bRows[j]));
    x = i + 1;
    y = j + 1;
  }
  return [{ kind: 'table', align: b.align, rows }];
}

// A block is one heading, list item, table, fenced code or paragraph. gap is the blank lines before it, and returns is
// true when its lines end the Windows way.
type Block = { text: string; table: boolean; gap: string; returns: boolean };

function blocks(source: string) {
  const raw = source.split('\n');
  const lines = raw.map(line => line.replace(/\r$/, ''));
  const result: Block[] = [];
  let gap: string[] = [];
  let i = 0;
  while (i < lines.length && result.length <= 1000) {
    if (!lines[i].trim()) {
      gap.push(raw[i++]);
      continue;
    }
    const start = i++;
    const fence = fenceLine.exec(lines[start])?.[1];
    const table = !fence && !!tableStart(lines, start);
    if (fence) {
      while (i < lines.length && !fenceLine.exec(lines[i])?.[1].startsWith(fence)) i++;
      if (i < lines.length) i++;
    } else if (table) i = tableEnd(lines, start);
    else if (!lineMark(lines[start])) {
      while (i < lines.length && lines[i].trim() && !lineMark(lines[i]) && !fenceLine.test(lines[i]) && !tableStart(lines, i)) i++;
    }
    result.push({ text: lines.slice(start, i).join('\n'), table, gap: gap.join('\n') + '/' + gap.length, returns: raw.slice(start, i).some(line => line.endsWith('\r')) });
    gap = [];
  }
  return { list: result, end: gap.join('\n') + '/' + gap.length };
}

// isParagraph is true for a block of ordinary text: not a heading, list item, quote, rule, table or code.
export function isParagraph(text: string) {
  return !lineMark(text) && !quoteLine.test(text) && !ruleLine.test(text) && !fenceLine.test(text) && !tableStart(text.split('\n'), 0);
}

// sameWords is true when two blocks differ only in spaces or line breaks that the page does not show.
function sameWords(a: Block, b: Block) {
  if (a.table !== b.table) return false;
  if (a.table) return JSON.stringify(readTable(a.text)) === JSON.stringify(readTable(b.text));
  if (fenceLine.test(a.text) || lineMark(a.text) !== lineMark(b.text)) return false;
  const plain = (text: string) => text.replace(/\s+/g, ' ').trim();
  return plain(a.text) === plain(b.text);
}

export function pageChanges(before: string, after: string): Change[] {
  if (before === after) return [];
  const { list: a, end: aEnd } = blocks(before), { list: b, end: bEnd } = blocks(after);
  // Bound both grids and the number of elements rendered, even on a 256 KB page.
  if (a.length > 1000 || b.length > 1000) return whole(before, after);
  const budget = { cells: 250000 };
  const changes: Change[] = [];
  let spacing = false;
  const empty = !a.length || !b.length;
  const one = (kind: 'added' | 'removed', { table, text }: Block): Change[] => [table ? oneTable(kind, text) : { kind: 'edit', pieces: [{ kind, text }] }];
  let x = 0, y = 0;
  for (const [i, j] of matches(a.map(block => block.text), b.map(block => block.text))) {
    // The blank lines before each block here, and before the text that stayed. A block that came or went brings its own.
    const aGaps = [...a.slice(x, i).map(block => block.gap), a[i]?.gap ?? aEnd];
    const bGaps = [...b.slice(y, j).map(block => block.gap), b[j]?.gap ?? bEnd];
    const [few, many] = aGaps.length < bGaps.length ? [aGaps, bGaps] : [bGaps, aGaps];
    if (few.length === many.length) spacing ||= few.some((gap, k) => gap !== many[k]);
    else if (few.length === 1) spacing ||= few[0] !== many[0] && few[0] !== many.at(-1);
    else spacing ||= few[0] !== many[0] || few.at(-1) !== many.at(-1);
    while (x < i || y < j) {
      const old = x < i ? a[x] : undefined, now = y < j ? b[y] : undefined;
      if (old && now && old.table === now.table) {
        if (sameWords(old, now)) {
          spacing = true;
          changes.push({ kind: 'context', text: now.text });
        } else changes.push(...(now.table ? tables : inline)(old.text, now.text, budget));
        spacing ||= old.returns !== now.returns;
        x++;
        y++;
        continue;
      }
      // A table is compared with a table, so the other side goes first until it reaches its own.
      const waits = !!old && !!now && (old.table ? b.slice(y, j) : a.slice(x, i)).some(block => block.table);
      if (now && (!old || old.table === waits)) {
        changes.push(...one('added', now));
        y++;
      } else if (old) {
        changes.push(...one('removed', old));
        x++;
      }
    }
    if (i < a.length) {
      changes.push({ kind: 'context', text: a[i].text });
      spacing ||= a[i].returns !== b[j].returns;
    }
    x = i + 1;
    y = j + 1;
  }
  const alone = changes.every(change => change.kind === 'context');
  const result: Change[] = spacing && !empty || alone ? [{ kind: 'spacing', alone }] : [];
  for (const [i, change] of changes.entries()) {
    const near = [changes[i - 1], changes[i + 1]].some(next => next && next.kind !== 'context');
    if (change.kind !== 'context' || near) result.push(change);
    else {
      const last = result.at(-1);
      if (last?.kind === 'hidden') last.blocks.push(change.text);
      else result.push({ kind: 'hidden', blocks: [change.text] });
    }
  }
  return result;
}
