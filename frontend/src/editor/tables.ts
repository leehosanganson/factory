import type { EditorView } from '@codemirror/view';
import type { EditorState, Text } from '@codemirror/state';
import { tableStart } from '../markdown';
import { ensureSyntaxTree, syntaxTree } from '@codemirror/language';

// Moving through a pipe table with the keyboard. A table is found as the preview finds it: a header row, a delimiter
// row with as many cells, and the rows after it.

export type Table = { header: number; last: number; width: number; align: NonNullable<ReturnType<typeof tableStart>> };
type Cell = { from: number; to: number };

// A list item, quote or heading is never a row, even when it holds a pipe.
const otherBlock = /^\s*(?:[-*+]|\d{1,9}[.)]|#{1,6})\s+(?![-:|])|^\s*>/;
const isRow = (doc: Text, number: number) => number >= 1 && number <= doc.lines && doc.line(number).text.includes('|') && !otherBlock.test(doc.line(number).text);

// tableAt is the table that holds a line, by line numbers, or null.
export function tableAt(state: EditorState, number: number): Table | null {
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
    const tree = ensureSyntaxTree(state, top.to, 50) ?? syntaxTree(state);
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

// tableKey handles Tab, Shift+Tab and Enter in a table. Tab and Shift+Tab go to the next and previous cell, and leave
// the text from the last and first one, as anywhere else in it. Enter goes to the cell below and adds a row in the last
// row; in an added row that is still empty it takes the row back and goes on below the table.
export function tableKey(event: KeyboardEvent, view: EditorView): boolean {
  const key = event.key;
  if (!['Tab', 'Enter', 'Home', 'End', 'ArrowUp', 'ArrowDown', 'ArrowRight', 'ArrowLeft', 'Backspace', 'Delete', 'Escape', 'F10'].includes(key)
    || event.isComposing || event.ctrlKey || event.metaKey || event.altKey) return false;
  if (event.shiftKey && key !== 'Tab' && key !== 'F10' && key !== 'Home' && key !== 'End') return false;
  const { state } = view;
  const { doc } = state;
  const { main } = state.selection;
  if (state.readOnly || !main.empty) return false;
  const line = doc.lineAt(main.head);
  const table = tableAt(state, line.number);
  if (!table) {
    const up = key === 'ArrowUp' || key === 'ArrowLeft' && main.head === line.from;
    const down = key === 'ArrowDown' || key === 'ArrowRight' && main.head === line.to;
    if (!up && !down) return false;
    const target = line.number + (up ? -1 : 1);
    const next = tableAt(state, target);
    if (!next) return false;
    const row = doc.line(up && target === next.header + 1 ? next.header : target);
    const cells = cellsOf(row.text);
    const cell = cells[up ? cells.length - 1 : 0];
    view.dispatch({ selection: { anchor: row.from + place(row.text, cell) }, scrollIntoView: true });
    return true;
  }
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
  // Enter before the table's first character still opens a line above it.
  if (event.key === 'Enter' && line.number === table.header && main.head === line.from) return false;

  const cells = cellsOf(line.text);
  const column = Math.max(0, cells.findIndex((cell) => main.head - line.from <= cell.to));
  const inLast = main.head - line.from > cells[cells.length - 1].to;
  const current = inLast ? cells.length - 1 : column;
  const go = (number: number, cell: number) => {
    const row = doc.line(number);
    const rowCells = cellsOf(row.text);
    const at = cell < 0 ? rowCells.length - 1 : Math.min(cell, rowCells.length - 1);
    view.dispatch({ selection: { anchor: row.from + place(row.text, rowCells[at]) }, scrollIntoView: true, userEvent: 'select' });
  };
  // The delimiter row has no cells to type in, so it is stepped over.
  const below = line.number === table.header ? table.header + 2 : line.number + 1;
  const above = line.number === table.header + 2 ? table.header : line.number - 1;
  const leave = () => view.dispatch({
    changes: { from: line.from, to: line.to }, selection: { anchor: line.from }, scrollIntoView: true, userEvent: 'delete.table',
  });
  const addRow = () => {
    const last = doc.line(table.last);
    const indent = /^\s*/.exec(last.text)![0];
    view.dispatch({
      changes: { from: last.to, insert: `\n${indent}|${'  |'.repeat(table.width)}` },
      selection: { anchor: last.to + 1 + indent.length + 2 },
      scrollIntoView: true, userEvent: 'input.table',
    });
  };

  const cell = cells[current];
  const pos = main.head - line.from;
  if (key === 'Home' || key === 'End') {
    const head = line.from + (key === 'Home' ? cellStart(line.text, cell) : place(line.text, cell));
    view.dispatch({ selection: { anchor: event.shiftKey ? main.anchor : head, head }, scrollIntoView: true });
    return true;
  }
  if (key === 'Backspace') {
    if (line.text.slice(pos - 2, pos) === '\\|') {
      view.dispatch({ changes: { from: main.head - 2, to: main.head }, userEvent: 'delete.backward' });
      return true;
    }
    return pos <= cell.from;
  }
  if (key === 'Delete') {
    if (line.text.slice(pos, pos + 2) === '\\|') {
      view.dispatch({ changes: { from: main.head, to: main.head + 2 }, userEvent: 'delete.forward' });
      return true;
    }
    return pos >= cell.to;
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
    }
    const target = back ? above : below;
    if (target >= table.header && target <= table.last) go(target, horizontal ? (back ? -1 : 0) : current);
    else if (target > 0 && target <= doc.lines) {
      const outside = doc.line(target);
      view.dispatch({ selection: { anchor: back ? outside.to : outside.from }, scrollIntoView: true });
    } else if (key === 'ArrowDown') {
      view.dispatch({ changes: { from: doc.length, insert: '\n' }, selection: { anchor: doc.length + 1 }, scrollIntoView: true, userEvent: 'input.table' });
    }
    return true;
  }
  if (event.key === 'Enter') {
    if (below <= table.last) go(below, current);
    else if (line.number > table.header + 2 && !/[^|\s]/.test(line.text)) leave();
    else addRow();
  } else if (event.shiftKey) {
    if (current > 0 && line.number !== table.header + 1) go(line.number, current - 1);
    else if (line.number > table.header) go(above, -1);
    else return false;
  } else if (current < cells.length - 1 && line.number !== table.header + 1) go(line.number, current + 1);
  else if (below <= table.last) go(below, 0);
  else return false;
  event.preventDefault();
  return true;
}
