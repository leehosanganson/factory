import type { EditorView } from '@codemirror/view';
import { findClusterBreak, type EditorState, type Text, type TransactionSpec } from '@codemirror/state';
import { tableStart } from '../markdown-lines';
import { ensureSyntaxTree, syntaxTree } from '@codemirror/language';

// Moving through a pipe table with the keyboard. A table is found as the preview finds it: a header row, a delimiter
// row with as many cells, and the rows after it.

export type Table = { header: number; last: number; width: number; align: NonNullable<ReturnType<typeof tableStart>> };
type Cell = { from: number; to: number };

// A list item, quote or heading is never a row, even when it holds a pipe.
const otherBlock = /^\s*(?:[-*+]|\d{1,9}[.)]|#{1,6})\s+(?![-:|])|^\s*>/;
const isRow = (doc: Text, number: number) => number >= 1 && number <= doc.lines && doc.line(number).text.includes('|') && !otherBlock.test(doc.line(number).text);

// tableAt is the table that holds a line, by line numbers, or null. Only a key may wait for the parser: drawing and
// checking an edit use what is parsed, and the grid is drawn again when parsing goes on.
export function tableAt(state: EditorState, number: number, wait = false): Table | null {
  const { doc } = state;
  if (!isRow(doc, number)) return null;
  let first = number;
  while (isRow(doc, first - 1)) first--;
  let last = number;
  while (isRow(doc, last + 1)) last++;
  for (let header = first; header <= number && header < last; header++) {
    const align = tableStart([doc.line(header).text, doc.line(header + 1).text], 0);
    if (!align) continue;
    const top = doc.line(header);
    const tree = (wait && ensureSyntaxTree(state, top.to, 50)) || syntaxTree(state);
    const block = tree.topNode.childAfter(top.from);
    if (!block || block.name !== 'Paragraph') return null;
    for (let row = header; row <= last; row++) {
      if (cellsOf(doc.line(row).text).length !== align.length) return null;
    }
    return { header, last, width: align.length, align };
  }
  return null;
}

// cellsOf are the cells of a row, as offsets in its line between the pipes.
export function cellsOf(text: string): Cell[] {
  const cells: Cell[] = [];
  let from = text.length - text.trimStart().length;
  if (text[from] === '|') from++;
  for (let at = from; at < text.length; at++) {
    if (text[at] === '\\' && text[at + 1] === '|') at++;
    else if (text[at] === '|') {
      cells.push({ from, to: at });
      from = at + 1;
    }
  }
  if (text.slice(from).trim() || !cells.length) cells.push({ from, to: text.length });
  return cells;
}

// place is where typing goes on in a cell: after its text, or one space in when it is empty.
export function place(text: string, { from, to }: Cell): number {
  const words = text.slice(from, to).trimEnd();
  return words ? from + words.length : Math.min(from + 1, to);
}

export function cellStart(text: string, cell: Cell) {
  const value = text.slice(cell.from, cell.to);
  return value.trim() ? cell.to - value.trimStart().length : place(text, cell);
}

export type TableCell = Cell & { table: Table; row: number; index: number; start: number; end: number };

// cellAt is the cell at a position in a row, or the nearest one on the hidden edges, as page offsets. start and end are
// those of its text.
export function cellAt(state: EditorState, pos: number): TableCell | null {
  const line = state.doc.lineAt(pos);
  const table = tableAt(state, line.number);
  if (!table || line.number === table.header + 1) return null;
  const cells = cellsOf(line.text);
  const found = cells.findIndex((cell) => pos <= line.from + cell.to);
  const index = found < 0 ? cells.length - 1 : found;
  const cell = cells[index];
  return {
    table, row: line.number, index, from: line.from + cell.from, to: line.from + cell.to,
    start: line.from + cellStart(line.text, cell), end: line.from + place(line.text, cell),
  };
}

// cellForFormat is the range to format when a selection touches a table: its part inside one cell's text, false when
// it is not in one cell, and undefined away from tables.
export function cellForFormat(state: EditorState, from: number, to: number) {
  const { doc } = state;
  const last = doc.lineAt(to).number;
  let number = doc.lineAt(from).number;
  while (number <= last && !tableAt(state, number)) number++;
  if (number > last) return undefined;
  const cell = cellAt(state, from);
  if (!cell || to > cell.to && from !== to) return false;
  const inside = (pos: number) => Math.min(cell.end, Math.max(cell.start, pos));
  return { from: inside(from), to: inside(to) };
}

const goTo = (doc: Text, number: number, cell: number): TransactionSpec => {
  const row = doc.line(number);
  const cells = cellsOf(row.text);
  const at = cell < 0 ? cells.length - 1 : Math.min(cell, cells.length - 1);
  return { selection: { anchor: row.from + place(row.text, cells[at]) }, scrollIntoView: true, userEvent: 'select' };
};

// enterAt is what Enter does in a table, or null where it opens an ordinary new line: at the very end of the last line,
// which is where typing a table by hand goes on.
export function enterAt(state: EditorState, pos: number, wait = false): TransactionSpec | null {
  const { doc } = state;
  const line = doc.lineAt(pos);
  const table = tableAt(state, line.number, wait);
  if (!table || line.number === table.last && pos === line.to) return null;
  if (line.number === table.header && pos === line.from) return lineAbove(pos);
  const below = line.number === table.header ? table.header + 2 : line.number + 1;
  const index = cellsOf(line.text).findIndex((cell) => pos - line.from <= cell.to);
  if (below <= table.last) return goTo(doc, below, index);
  if (line.number > table.header + 2 && !/[^|\s]/.test(line.text)) {
    return { changes: { from: line.from, to: line.to }, selection: { anchor: line.from }, scrollIntoView: true, userEvent: 'delete.table' };
  }
  const last = doc.line(table.last);
  const indent = /^\s*/.exec(last.text)![0];
  return {
    changes: { from: last.to, insert: `\n${indent}|${'  |'.repeat(table.width)}` },
    selection: { anchor: last.to + 1 + indent.length + 2 },
    scrollIntoView: true, userEvent: 'input.table',
  };
}

const lineAbove = (from: number): TransactionSpec => ({ changes: { from, insert: '\n' }, selection: { anchor: from }, scrollIntoView: true, userEvent: 'input.table' });

// besideTable handles Backspace at the start of the line after a table and Delete at the end of the line before one, also
// with one empty line between them. An empty line goes away, unless it keeps words on its other side from being read as a
// row. Either way the cursor steps into the nearest cell.
function besideTable(view: EditorView, back: boolean): boolean {
  const { state } = view;
  const { doc } = state;
  const line = doc.lineAt(state.selection.main.head);
  if (state.selection.main.head !== (back ? line.from : line.to)) return false;
  const step = back ? -1 : 1;
  const blank = (number: number) => number < 1 || number > doc.lines || !doc.line(number).text.trim();
  const beside = line.number + (blank(line.number + step) && !blank(line.number) ? 2 * step : step);
  if (!tableAt(state, beside, true)) return false;
  const row = doc.line(beside);
  const remove = blank(line.number) && blank(line.number - step);
  const cell = cellAt(state, back ? row.to : row.from);
  const anchor = !cell ? row.to : back ? cell.end : cell.start - (remove ? line.length + 1 : 0);
  view.dispatch({
    changes: remove ? { from: back ? row.to : line.from, to: back ? line.to : row.from } : undefined,
    selection: { anchor }, scrollIntoView: true, userEvent: remove ? `delete.${back ? 'backward' : 'forward'}` : 'select',
  });
  return true;
}

// moreLines says that wrapped text goes on above or below the cursor, up to edge, so an arrow stays in that text.
function moreLines(view: EditorView, edge: number, up: boolean): boolean {
  const { head, assoc } = view.state.selection.main;
  const at = view.coordsAtPos(head, assoc < 0 ? -1 : 1);
  const end = view.coordsAtPos(edge, up ? 1 : -1);
  return !!at && !!end && (up ? end.bottom <= at.top : end.top >= at.bottom);
}

// tableKey handles Tab, Shift+Tab and Enter in a table. Tab and Shift+Tab go to the next and previous cell, and leave
// the text from the last and first one, as anywhere else in it. Enter goes to the cell below and adds a row in the last
// row; in an added row that is still empty it takes the row back and goes on below the table (enterAt).
export function tableKey(event: KeyboardEvent, view: EditorView): boolean {
  const key = event.key;
  if (!['Tab', 'Enter', 'Home', 'End', 'ArrowUp', 'ArrowDown', 'ArrowRight', 'ArrowLeft', 'Backspace', 'Delete', 'Escape', 'F10'].includes(key)
    || event.isComposing) return false;
  const erase = key === 'Backspace' || key === 'Delete';
  const modified = event.ctrlKey || event.metaKey || event.altKey;
  if (modified && !erase) return false;
  if (event.shiftKey && key !== 'Tab' && key !== 'F10' && key !== 'Home' && key !== 'End') return false;
  const { state } = view;
  const { doc } = state;
  const { main } = state.selection;
  if (state.readOnly || !main.empty) return false;
  const line = doc.lineAt(main.head);
  const table = tableAt(state, line.number, true);
  if (!table) {
    if (erase) return besideTable(view, key === 'Backspace');
    const up = key === 'ArrowUp' || key === 'ArrowLeft' && main.head === line.from;
    const down = key === 'ArrowDown' || key === 'ArrowRight' && main.head === line.to;
    if (!up && !down) return false;
    const target = line.number + (up ? -1 : 1);
    const next = tableAt(state, target, true);
    if (!next || (key === 'ArrowUp' || key === 'ArrowDown') && moreLines(view, up ? line.from : line.to, up)) return false;
    const row = doc.line(up && target === next.header + 1 ? next.header : target);
    const cells = cellsOf(row.text);
    const cell = cells[up ? cells.length - 1 : 0];
    view.dispatch({ selection: { anchor: row.from + place(row.text, cell) }, scrollIntoView: true });
    return true;
  }
  if (modified) return false;
  if (key === 'F10') {
    if (!event.shiftKey) return false;
    const node = view.domAtPos(main.head).node;
    const frame = (node instanceof Element ? node : node.parentElement)?.closest('.cm-table');
    frame?.querySelector('button')?.focus();
    return true;
  }
  if (key === 'Escape') {
    view.contentDOM.blur();
    return true;
  }
  if (key === 'Enter') {
    const spec = enterAt(state, main.head, true);
    if (!spec) return false;
    view.dispatch(spec);
    event.preventDefault();
    return true;
  }

  const cells = cellsOf(line.text);
  const column = Math.max(0, cells.findIndex((cell) => main.head - line.from <= cell.to));
  const inLast = main.head - line.from > cells[cells.length - 1].to;
  const current = inLast ? cells.length - 1 : column;
  const go = (number: number, cell: number) => view.dispatch(goTo(doc, number, cell));
  // The delimiter row has no cells to type in, so it is stepped over.
  const below = line.number === table.header ? table.header + 2 : line.number + 1;
  const above = line.number === table.header + 2 ? table.header : line.number - 1;

  const cell = cells[current];
  const pos = main.head - line.from;
  if (key === 'Home' || key === 'End') {
    const head = line.from + (key === 'Home' ? cellStart(line.text, cell) : place(line.text, cell));
    view.dispatch({ selection: { anchor: event.shiftKey ? main.anchor : head, head }, scrollIntoView: true });
    return true;
  }
  if (key === 'Backspace' || key === 'Delete') {
    const back = key === 'Backspace';
    // The divider shows as text while the cursor is in it, so its characters go one by one.
    if (line.number === table.header + 1) return pos === (back ? 0 : line.length);
    // On a hidden edge the cursor shows at the nearest cell's text, so that text is what goes.
    const at = pos > cell.to ? place(line.text, cell) : pos < cell.from ? cellStart(line.text, cell) : pos;
    if (back ? at <= cell.from : at >= cell.to) return true;
    const pair = line.text.slice(back ? at - 2 : at, back ? at : at + 2) === '\\|';
    if (!pair && at === pos) return false;
    const other = pair ? at + (back ? -2 : 2) : findClusterBreak(line.text, at, !back);
    view.dispatch({
      changes: { from: line.from + Math.min(at, other), to: line.from + Math.max(at, other) },
      scrollIntoView: true, userEvent: back ? 'delete.backward' : 'delete.forward',
    });
    return true;
  }
  if (key.startsWith('Arrow')) {
    const back = key === 'ArrowLeft' || key === 'ArrowUp';
    const horizontal = key === 'ArrowLeft' || key === 'ArrowRight';
    if (horizontal) {
      const end = place(line.text, cell);
      const start = cellStart(line.text, cell);
      if (back ? pos > start : pos < end) return false;
      const next = current + (back ? -1 : 1);
      if (cells[next]) {
        go(line.number, next);
        return true;
      }
    } else if (line.number !== table.header + 1
      && moreLines(view, line.from + (back ? cellStart(line.text, cell) : place(line.text, cell)), back)) return false;
    const target = back ? above : below;
    if (target >= table.header && target <= table.last) go(target, horizontal ? (back ? -1 : 0) : current);
    else if (target > 0 && target <= doc.lines) {
      const outside = doc.line(target);
      view.dispatch({ selection: { anchor: back ? outside.to : outside.from }, scrollIntoView: true });
    } else if (key === 'ArrowDown') {
      view.dispatch({ changes: { from: doc.length, insert: '\n' }, selection: { anchor: doc.length + 1 }, scrollIntoView: true, userEvent: 'input.table' });
    } else if (key === 'ArrowUp') view.dispatch(lineAbove(0));
    return true;
  }
  if (event.shiftKey) {
    if (current > 0 && line.number !== table.header + 1) go(line.number, current - 1);
    else if (line.number > table.header) go(above, -1);
    else return false;
  } else if (current < cells.length - 1 && line.number !== table.header + 1) go(line.number, current + 1);
  else if (below <= table.last) go(below, 0);
  else return false;
  event.preventDefault();
  return true;
}
