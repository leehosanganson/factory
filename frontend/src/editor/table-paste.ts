import { isolateHistory } from '@codemirror/commands';
import type { ChangeSpec, EditorState } from '@codemirror/state';
import type { EditorView } from '@codemirror/view';
import { announce } from '../announcer';
import { tableStart } from '../markdown-lines';
import { cellAt, cellsOf, cellStart, place } from './tables';

// Copying and pasting cells. Cells leave a grid as tab-separated text, which spreadsheets read too, and tab-separated
// text or a Markdown table pasted in a cell fills cells to the right and down from it.

const widest = 20;

// copied is the last selection across cells copied here. It started in column skip, so its other rows start before it.
let copied: { text: string; skip: number } | null = null;

// copyCells is a selection across cells of one table as tab-separated text, or null for any other selection.
export function copyCells(state: EditorState): string | null {
  const { from, to, empty } = state.selection.main;
  const first = empty ? null : cellAt(state, from);
  const last = first && cellAt(state, to);
  if (!first || !last || first.table.header !== last.table.header || first.row === last.row && first.index === last.index) return null;
  const { doc } = state;
  const { header, last: end } = first.table;
  // A whole table stays Markdown, so it can go anywhere on a page.
  if (from === doc.line(header).from && to === doc.line(end).to) return null;
  const rows: string[] = [];
  for (let n = first.row; n <= last.row; n++) {
    if (n === header + 1) continue;
    const line = doc.line(n);
    const cells = cellsOf(line.text).slice(0, n === last.row ? last.index + 1 : undefined);
    rows.push(cells.map((cell) => {
      const left = Math.max(from, line.from + cellStart(line.text, cell));
      const right = Math.min(to, line.from + place(line.text, cell));
      return left < right ? doc.sliceString(left, right).replace(/\\\|/g, '|') : '';
    }).slice(first.row === last.row ? first.index : 0).join('\t'));
  }
  copied = { text: rows.join('\n'), skip: first.row === last.row ? 0 : first.index };
  return copied.text;
}

// cellsIn reads pasted text as rows of Markdown cells, or gives null when it is ordinary text.
function cellsIn(text: string): string[][] | null {
  const body = text.replace(/\r\n?/g, '\n').replace(/\n$/, '');
  if (body.includes('\t')) {
    const rows: string[][] = [[]];
    // A spreadsheet puts a cell with a line break, a tab or a quote in quotes.
    for (const [, value, end] of body.matchAll(/("(?:[^"]|"")*"|[^\t\n]*)(\t|\n|$)/g)) {
      const plain = /^".*"$/s.test(value) && /[\n\t]|""/.test(value) ? value.slice(1, -1).replace(/""/g, '"') : value;
      rows.at(-1)!.push(plain.trim().replace(/[\n\t]/g, ' ').replace(/\|/g, '\\|'));
      if (end === '\n') rows.push([]);
      if (!end) break;
    }
    return rows;
  }
  const lines = body.trim().split('\n').map((line) => line.trim());
  const table = !!tableStart([lines[0], lines[1] ?? ''], 0);
  if (!lines.every((line) => table ? line.includes('|') : /^\|.*\|$/.test(line) && cellsOf(line).length > 1)) return null;
  return lines.filter((_, index) => !table || index !== 1).map((line) => cellsOf(line).map((cell) => line.slice(cell.from, cell.to).trim()));
}

// pasteCells puts pasted cells in the table from the cursor's cell on, adding rows, and columns up to the widest table.
export function pasteCells(view: EditorView, text: string): boolean {
  const { state } = view;
  const { doc } = state;
  const { from, to } = state.selection.main;
  const at = state.readOnly ? null : cellAt(state, from);
  if (!at) return false;
  const { header, last, width } = at.table;
  if (to > doc.line(last).to || from === doc.line(header).from && to === doc.line(last).to) return false;
  const rows = cellsIn(text);
  if (!rows) return false;
  const skip = copied?.text === text.replace(/\r\n?/g, '\n') ? copied.skip : 0;
  const left = Math.max(0, at.index - skip);
  const wanted = left + Math.max(...rows.map((row) => row.length));
  const wide = Math.max(width, Math.min(widest, wanted));
  // Rows are counted without the row of dashes.
  const top = at.row === header ? 0 : at.row - header - 1;
  const value = (row: number, column: number) => (row === top && column < left + skip ? undefined : rows[row - top]?.[column - left]);
  const changes: ChangeSpec[] = [];
  const bottom = Math.max(last, header + top + rows.length);
  for (let n = header; n <= bottom; n++) {
    const row = n === header ? 0 : n - header - 1;
    const fresh = (column: number) => ` ${n === header + 1 ? '---' : value(row, column) ?? ''} |`;
    const added = (start: number) => Array.from({ length: wide - start }, (_, index) => fresh(start + index)).join('');
    if (n > last) {
      changes.push({ from: doc.line(last).to, insert: `\n|${added(0)}` });
      continue;
    }
    const line = doc.line(n);
    const cells = cellsOf(line.text);
    const open = cells[width - 1].to === line.length;
    cells.forEach((cell, column) => {
      const words = n === header + 1 ? undefined : value(row, column);
      if (words === undefined || words === line.text.slice(cell.from, cell.to).trim()) return;
      const bare = column === 0 && line.text[cell.from - 1] !== '|';
      changes.push({ from: line.from + cell.from, to: line.from + cell.to, insert: `${bare ? '|' : ''} ${words} ${open && !words && column === width - 1 && wide === width ? '|' : ''}` });
    });
    if (wide > width) changes.push({ from: line.to, insert: (open ? ' |' : '') + added(width) });
  }
  const change = state.changes(changes);
  const next = change.apply(doc);
  const end = top + rows.length - 1;
  const line = next.line(end === 0 ? header : header + 1 + end);
  const cell = cellsOf(line.text)[Math.min(wide, left + rows.at(-1)!.length) - 1];
  view.dispatch({ changes: change, selection: { anchor: line.from + place(line.text, cell) }, scrollIntoView: true, userEvent: 'input.table', annotations: isolateHistory.of('full') });
  if (wanted > widest) announce(`A table has at most ${widest} columns. The rest was left out.`);
  return true;
}
