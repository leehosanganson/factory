import { continuesItem, fenceClose, fenceLine, headingLine, paragraphEnd, quoteLine, ruleLine, tableCells, tableEnd, tableStart, type Align } from './markdown-lines.js';

export type Piece = { kind: 'same' | 'added' | 'removed'; text: string };
// A same row is in both tables, and its changed cells are marked.
export type Row = { kind: 'same' | 'added' | 'removed'; cells: Piece[][] };
// The first row of a table is its header. columns says which columns came or went.
export type TableChange = { kind: 'table'; align: Align[]; columns: Piece['kind'][]; rows: Row[] };
// spacing says that blank lines, spaces or line endings changed, which no other change shows. alone is true when nothing else changed.
// alignment says that a column of the table after it is aligned another way.
export type Change = { kind: 'context'; text: string } | { kind: 'hidden'; blocks: string[] } | { kind: 'edit'; pieces: Piece[] }
  | TableChange | { kind: 'alignment' } | { kind: 'spacing'; alone: boolean };

// Work is shared by the parts of one comparison: how many cells their grids may still use, and whether any of them saw a change of spacing.
type Work = { cells: number; spacing: boolean };

// middle is what is left of two lists without the equal items at their start and end.
function middle(a: string[], b: string[]) {
  let start = 0, aEnd = a.length, bEnd = b.length;
  while (start < aEnd && start < bEnd && a[start] === b[start]) start++;
  while (aEnd > start && bEnd > start && a[aEnd - 1] === b[bEnd - 1]) {
    aEnd--;
    bEnd--;
  }
  return { start, aEnd, bEnd };
}

// matches pairs the items of the longest common subsequence. Equal items at the start and end need no grid, so only the
// middle counts against the limit, and a middle over the limit gives no answer. The final pair lets the same loop handle
// changes after the last match.
function matches(a: string[], b: string[], work: Work) {
  const { start, aEnd, bEnd } = middle(a, b);
  const height = aEnd - start, width = bEnd - start;
  if (height * width > work.cells) return undefined;
  work.cells -= height * width;
  const lengths = Array.from({ length: height + 1 }, () => new Uint16Array(width + 1));
  for (let i = height - 1; i >= 0; i--) {
    for (let j = width - 1; j >= 0; j--) {
      lengths[i][j] = a[start + i] === b[start + j] ? lengths[i + 1][j + 1] + 1 : Math.max(lengths[i + 1][j], lengths[i][j + 1]);
    }
  }
  const pairs: [number, number][] = Array.from({ length: start }, (_, i) => [i, i]);
  let i = 0, j = 0;
  while (i < height && j < width) {
    if (a[start + i] === b[start + j]) pairs.push([start + i++, start + j++]);
    else if (lengths[i + 1][j] >= lengths[i][j + 1]) i++;
    else j++;
  }
  for (let k = 0; aEnd + k <= a.length; k++) pairs.push([aEnd + k, bEnd + k]);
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

function inline(before: string, after: string, work: Work): Change[] {
  if (before.length + after.length > 4096 || /[|`[\]~]/.test(before + after)) return whole(before, after);
  // Another heading level, list number or depth changes the whole line.
  if (lineMark(before) !== lineMark(after)) return whole(before, after);
  // Keep formatting-only edits readable as a pair rather than scattered marks.
  if (before.replace(/[*_]/g, '') === after.replace(/[*_]/g, '')) return whole(before, after);
  const a = words(before), b = words(after);
  const pairs = matches(a, b, work);
  if (!pairs) return whole(before, after);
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

// plain is text with each run of spaces and line breaks as one space, as the page shows it.
const plain = (text: string) => text.replace(/\s+/g, ' ').trim();

type Table = { align: Align[]; rows: string[][] };

// readTable reads a table's cells, header first. A row has the header's number of cells, and one more when it holds text past the last
// column, which the page leaves out.
function readTable(text: string): Table {
  const lines = text.split('\n');
  const align = tableStart(lines, 0) ?? [];
  const rows = lines.filter((_, i) => i !== 1).map(line => {
    const cells = tableCells(line);
    const extra = cells.slice(align.length).join(' | ');
    return [...align.map((_, column) => cells[column] ?? ''), ...(extra ? [extra] : [])];
  });
  return { align, rows };
}

// A column is its place in the old table and in the new one, and -1 where it is missing.
type Column = [number, number];

// pairColumns matches the columns of two tables by their names, in order. A renamed column keeps at least half its cells.
// It is undefined when the names cannot say which column is which: repeated or empty names, another order, or none in common.
function pairColumns(a: Table, b: Table): Column[] | undefined {
  const was = a.rows[0].slice(0, a.align.length).map(plain), now = b.rows[0].slice(0, b.align.length).map(plain);
  const renamed = (x: number, y: number) => a.rows.slice(1).filter((cells, i) => b.rows[i + 1] && plain(cells[x]) === plain(b.rows[i + 1][y])).length * 2 >= a.rows.length - 1;
  if (![was, now].every(names => names.every(Boolean) && new Set(names).size === names.length)) {
    return was.length === now.length && was.every((name, i) => name === now[i] || renamed(i, i)) ? was.map((_, i) => [i, i]) : undefined;
  }
  const shared = was.map(name => now.indexOf(name)).filter(at => at >= 0);
  if (!shared.length || shared.some((at, i) => i > 0 && at < shared[i - 1])) return undefined;
  const columns: Column[] = [];
  let y = 0;
  for (const [x, name] of was.entries()) {
    const at = now.indexOf(name);
    while (y < at) columns.push([-1, y++]);
    if (at >= 0 || y < now.length && !was.includes(now[y]) && renamed(x, y)) columns.push([x, y++]);
    else columns.push([x, -1]);
  }
  while (y < now.length) columns.push([-1, y++]);
  return columns;
}

// drawTable draws rows of the old table, the new one or both, and marks only what differs.
function drawTable(columns: Column[], a: Table, b: Table, work: Work) {
  const cell = (was: string, now: string): Piece[] => {
    if (plain(was) === plain(now)) {
      work.spacing ||= was !== now;
      return now ? [{ kind: 'same', text: now }] : [];
    }
    return [...(was ? [{ kind: 'removed' as const, text: was }] : []), ...(now ? [{ kind: 'added' as const, text: now }] : [])];
  };
  const row = (was: string[] = [], now: string[] = []): Row => {
    const kind = !was.length ? 'added' : !now.length ? 'removed' : 'same';
    const cells = columns.map(([x, y]) => cell(was[x] ?? '', now[y] ?? ''));
    const extra = cell(was[a.align.length] ?? '', now[b.align.length] ?? '');
    if (extra.length) cells.push(extra);
    // A row with no text still has to show that it came or went.
    if (kind !== 'same' && !cells.some(pieces => pieces.length)) cells[0] = [{ kind, text: 'Empty row' }];
    return { kind, cells };
  };
  const table = (rows: Row[]): TableChange => ({
    kind: 'table', rows,
    align: columns.map(([x, y]) => y < 0 ? a.align[x] : b.align[y]),
    columns: columns.map(([x, y]) => x < 0 ? 'added' : y < 0 ? 'removed' : 'same'),
  });
  return { row, table };
}

function oneTable(kind: 'added' | 'removed', text: string, work: Work): Change {
  const only = readTable(text);
  const { row, table } = drawTable(only.align.map((_, i) => [i, i]), only, only, work);
  return table(only.rows.map(cells => kind === 'added' ? row(undefined, cells) : row(cells)));
}

// Two rows are one changed row when they start the same, or share at least half their cells.
function sameRow(before: string[], after: string[]) {
  if (before[0] && before[0] === after[0]) return true;
  const shared = before.filter((cell, i) => cell && cell === after[i]).length;
  return shared > 0 && shared * 2 >= Math.max(before.length, after.length);
}

function tables(before: string, after: string, work: Work): Change[] {
  const a = readTable(before), b = readTable(after);
  const apart = () => [oneTable('removed', before, work), oneTable('added', after, work)];
  const columns = pairColumns(a, b);
  if (!columns) return apart();
  // Rows are matched on the columns that both tables have, and on any text past the last one.
  const shared = columns.filter(([x, y]) => x >= 0 && y >= 0);
  const [aHead, ...aRows] = a.rows, [bHead, ...bRows] = b.rows;
  const was = aRows.map(cells => [...shared.map(([x]) => cells[x]), ...cells.slice(a.align.length)].map(plain));
  const now = bRows.map(cells => [...shared.map(([, y]) => cells[y]), ...cells.slice(b.align.length)].map(plain));
  const pairs = matches(was.map(cells => cells.join('\n')), now.map(cells => cells.join('\n')), work);
  if (!pairs) return apart();
  const { row, table } = drawTable(columns, a, b, work);
  const rows = [row(aHead, bHead)];
  let x = 0, y = 0;
  for (const [i, j] of pairs) {
    for (; x < i; x++) {
      const pair = now.slice(y, j).findIndex(cells => sameRow(was[x], cells));
      if (pair < 0) {
        rows.push(row(aRows[x]));
        continue;
      }
      for (const end = y + pair; y < end; y++) rows.push(row(undefined, bRows[y]));
      rows.push(row(aRows[x], bRows[y++]));
    }
    while (y < j) rows.push(row(undefined, bRows[y++]));
    if (i < aRows.length) rows.push(row(aRows[i], bRows[j]));
    x = i + 1;
    y = j + 1;
  }
  return [...(shared.some(([x, y]) => a.align[x] !== b.align[y]) ? [{ kind: 'alignment' as const }] : []), table(rows)];
}

// A block is one heading, list item, quote, rule, table, fenced code or paragraph, read as the page reads it. gap is the
// blank lines before it, and returns is true when its lines end the Windows way.
type Block = { text: string; table: boolean; gap: string; returns: boolean; span: Span };
// A span is a block's first line and the line after its last, counted from 0.
export type Span = [start: number, end: number];
// PlacedChange also says which lines of the old and the new text a change draws.
export type PlacedChange = { change: Change; was?: Span; now?: Span };

function blocks(source: string) {
  const raw = source.split('\n');
  const lines = raw.map(line => line.replace(/\r$/, ''));
  const result: Block[] = [];
  let gap: string[] = [];
  let i = 0;
  while (i < lines.length) {
    if (!lines[i].trim()) {
      gap.push(raw[i++]);
      continue;
    }
    const start = i;
    const fence = fenceLine.exec(lines[i])?.[1];
    const simple = headingLine.test(lines[i]) || quoteLine.test(lines[i]) || ruleLine.test(lines[i]);
    const table = !fence && !simple && !!tableStart(lines, i);
    if (fence) i = Math.min(fenceClose(lines, i, fence) + 1, lines.length);
    else if (table) i = tableEnd(lines, i);
    else if (quoteLine.test(lines[i])) while (i < lines.length && quoteLine.test(lines[i])) i++;
    else if (simple) i++;
    // The page puts a list item more than three spaces in on one line with its text, and here it stays an item.
    else if (listLine.test(lines[i])) do i++; while (continuesItem(lines[i]));
    else i = paragraphEnd(lines, i);
    result.push({ text: lines.slice(start, i).join('\n'), table, gap: gap.join('\n') + '/' + gap.length, returns: raw.slice(start, i).some(line => line.endsWith('\r')), span: [start, i] });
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
  if (a.table) {
    const shown = ({ align, rows }: Table) => JSON.stringify([align.map(side => side ?? ''), rows.map(cells => cells.map(plain))]);
    return shown(readTable(a.text)) === shown(readTable(b.text));
  }
  if (fenceLine.test(a.text) || lineMark(a.text) !== lineMark(b.text)) return false;
  // A quote holds blocks of its own, so its lines stay apart, and spaces matter in its code.
  if (quoteLine.test(a.text)) return !/`{3}|~{3}/.test(a.text) && a.text.split('\n').map(plain).join('\n') === b.text.split('\n').map(plain).join('\n');
  return plain(a.text) === plain(b.text);
}

// Each side may have this many blocks between the first change and the last, which bounds the grid and the number of elements.
const maxBlocks = 1000;

// placedChanges is every block of two versions of a page in reading order, with what changed marked, or undefined when that is too much to show.
export function placedChanges(before: string, after: string): PlacedChange[] | undefined {
  const { list: a, end: aEnd } = blocks(before), { list: b, end: bEnd } = blocks(after);
  const aTexts = a.map(block => block.text), bTexts = b.map(block => block.text);
  const left = middle(aTexts, bTexts);
  if (left.aEnd - left.start > maxBlocks || left.bEnd - left.start > maxBlocks) return undefined;
  const pairs = matches(aTexts, bTexts, { cells: maxBlocks * maxBlocks, spacing: false })!;
  const work: Work = { cells: 250000, spacing: false };
  const changes: PlacedChange[] = [];
  const empty = !a.length || !b.length;
  const one = (kind: 'added' | 'removed', { table, text }: Block): Change[] => [table ? oneTable(kind, text, work) : { kind: 'edit', pieces: [{ kind, text }] }];
  let x = 0, y = 0;
  for (const [i, j] of pairs) {
    // The blank lines before each block here, and before the text that stayed. A block that came or went brings its own.
    const aGaps = [...a.slice(x, i).map(block => block.gap), a[i]?.gap ?? aEnd];
    const bGaps = [...b.slice(y, j).map(block => block.gap), b[j]?.gap ?? bEnd];
    const [few, many] = aGaps.length < bGaps.length ? [aGaps, bGaps] : [bGaps, aGaps];
    if (few.length === many.length) work.spacing ||= few.some((gap, k) => gap !== many[k]);
    else if (few.length === 1) work.spacing ||= few[0] !== many[0] && few[0] !== many.at(-1);
    else work.spacing ||= few[0] !== many[0] || few.at(-1) !== many.at(-1);
    while (x < i || y < j) {
      const old = x < i ? a[x] : undefined, now = y < j ? b[y] : undefined;
      if (old && now && old.table === now.table) {
        if (sameWords(old, now)) {
          work.spacing = true;
          changes.push({ change: { kind: 'context', text: now.text }, was: old.span, now: now.span });
        } else {
          // One change draws both blocks. Two draw the old one, then the new one.
          const drawn = (now.table ? tables : inline)(old.text, now.text, work);
          const [first, second] = drawn.filter(change => change.kind !== 'alignment');
          changes.push(...drawn.map(change => ({ change, ...(change === first && { was: old.span }), ...(change === (second ?? first) && { now: now.span }) })));
        }
        work.spacing ||= old.returns !== now.returns;
        x++;
        y++;
        continue;
      }
      // A table is compared with a table, so the other side goes first until it reaches its own.
      const waits = !!old && !!now && (old.table ? b.slice(y, j) : a.slice(x, i)).some(block => block.table);
      if (now && (!old || old.table === waits)) {
        changes.push(...one('added', now).map(change => ({ change, now: now.span })));
        y++;
      } else if (old) {
        changes.push(...one('removed', old).map(change => ({ change, was: old.span })));
        x++;
      }
    }
    if (i < a.length) {
      changes.push({ change: { kind: 'context', text: a[i].text }, was: a[i].span, now: b[j].span });
      work.spacing ||= a[i].returns !== b[j].returns;
    }
    x = i + 1;
    y = j + 1;
  }
  if (before === after) return changes;
  const alone = changes.every(({ change }) => change.kind === 'context');
  return work.spacing && !empty || alone ? [{ change: { kind: 'spacing', alone } }, ...changes] : changes;
}

// pageChanges is what changed between two versions of a page, or undefined when that is too much to show. Blocks away from a change are folded.
export function pageChanges(before: string, after: string): Change[] | undefined {
  if (before === after) return [];
  const changes = placedChanges(before, after)?.map(({ change }) => change);
  if (!changes) return undefined;
  const result: Change[] = [];
  for (const [i, change] of changes.entries()) {
    const near = [changes[i - 1], changes[i + 1]].some(next => next && next.kind !== 'context' && next.kind !== 'spacing');
    if (change.kind !== 'context' || near) result.push(change);
    else {
      const last = result.at(-1);
      if (last?.kind === 'hidden') last.blocks.push(change.text);
      else result.push({ kind: 'hidden', blocks: [change.text] });
    }
  }
  return result;
}
