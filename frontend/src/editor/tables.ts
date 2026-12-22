import type { EditorView } from '@codemirror/view';
import type { Text } from '@codemirror/state';
import { tableStart } from '../markdown';
import { isVerbatim } from './syntax';

// Moving through a pipe table with the keyboard. A table is found as the preview finds it: a header row, a delimiter
// row with as many cells, and the rows after it.

type Table = { header: number; last: number; width: number };
type Cell = { from: number; to: number };

// A list item, quote or heading is never a row, even when it holds a pipe.
const otherBlock = /^\s*(?:[-*+]|\d{1,9}[.)]|#{1,6})\s+(?![-:|])|^\s*>/;
const isRow = (doc: Text, number: number) => number >= 1 && number <= doc.lines && doc.line(number).text.includes('|') && !otherBlock.test(doc.line(number).text);

// tableAt is the table that holds a line, by line numbers, or null.
function tableAt(doc: Text, number: number): Table | null {
  if (!isRow(doc, number)) return null;
  let first = number;
  while (isRow(doc, first - 1)) first--;
  let last = number;
  while (isRow(doc, last + 1)) last++;
  for (let header = first; header <= number && header < last; header++) {
    const align = tableStart([doc.line(header).text, doc.line(header + 1).text], 0);
    if (align) return { header, last, width: align.length };
  }
  return null;
}

// cellsOf are the cells of a row, as offsets in its line between the pipes.
function cellsOf(text: string): Cell[] {
  const cells: Cell[] = [];
  let from = text.length - text.trimStart().length;
  if (text[from] === '|') from++;
  for (let at = from; at < text.length; at++) {
    if (text[at] === '\\') at++;
    else if (text[at] === '|') {
      cells.push({ from, to: at });
      from = at + 1;
    }
  }
  if (text.slice(from).trim() || !cells.length) cells.push({ from, to: text.length });
  return cells;
}

// place is where typing goes on in a cell: after its text, or one space in when it is empty.
function place(text: string, { from, to }: Cell): number {
  const words = text.slice(from, to).trimEnd();
  return words ? from + words.length : Math.min(from + 1, to);
}

// tableKey handles Tab, Shift+Tab and Enter in a table. Tab and Shift+Tab go to the next and previous cell, and leave
// the text from the last and first one, as anywhere else in it. Enter goes to the cell below and adds a row in the last
// row; in an added row that is still empty it takes the row back and goes on below the table.
export function tableKey(event: KeyboardEvent, view: EditorView): boolean {
  if ((event.key !== 'Tab' && event.key !== 'Enter') || event.isComposing || event.ctrlKey || event.metaKey || event.altKey) return false;
  if (event.key === 'Enter' && event.shiftKey) return false;
  const { state } = view;
  const { doc } = state;
  const { main } = state.selection;
  if (state.readOnly || !main.empty) return false;
  const line = doc.lineAt(main.head);
  const table = tableAt(doc, line.number);
  if (!table || isVerbatim(state, main.head)) return false;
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
