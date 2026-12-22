import { isolateHistory } from '@codemirror/commands';
import { type ChangeSpec, EditorState, type Range } from '@codemirror/state';
import { BlockWrapper, Decoration, EditorView, ViewPlugin, WidgetType } from '@codemirror/view';
import { createRoot, type Root } from 'react-dom/client';
import { IconButton } from '../icons';
import { cellsOf, place, tableAt, type Table } from './tables';

const actions = [
  ['addRow', 'Add row'], ['addColumn', 'Add column'], ['removeRow', 'Delete row'],
  ['removeColumn', 'Delete column'], ['trash', 'Delete table'],
] as const;
type Action = typeof actions[number][0];

function edit(view: EditorView, header: number, action: Action) {
  const { state } = view;
  const { doc } = state;
  const table = tableAt(state, header);
  if (!table || state.readOnly) return;
  const { last, width } = table;
  const head = state.selection.main.head;
  const selected = doc.lineAt(head);
  const row = selected.number >= header && selected.number <= last ? selected : doc.line(header);
  const col = cellsOf(row.text).findIndex(c => head <= row.from + c.to);
  const column = col < 0 || row.number !== selected.number ? 0 : col;
  const changes: ChangeSpec[] = [];
  let target = row.number;
  let index = column;
  if (action === 'trash') {
    target = header;
    changes.push({ from: doc.line(header).from, to: Math.min(doc.length, doc.line(last).to + 1) });
  } else if (action === 'addRow') {
    target = Math.max(header + 1, row.number) + 1;
    changes.push({ from: doc.line(target - 1).to, insert: `\n|${'  |'.repeat(width)}` });
    index = 0;
  } else if (action === 'removeRow') {
    const remove = row.number <= header + 1 ? header + 2 : row.number;
    if (remove > last) return;
    changes.push({ from: doc.line(remove).from - 1, to: doc.line(remove).to });
    target = remove === last ? (remove === header + 2 ? header : remove - 1) : remove;
  } else {
    const add = action === 'addColumn';
    if (add ? width >= 20 : width <= 1) return;
    for (let n = header; n <= last; n++) {
      const line = doc.line(n);
      const cells = cellsOf(line.text);
      const { from, to } = cells[column];
      if (add) changes.push({ from: line.from + to, insert: n === header + 1 ? '| --- ' : '|  ' });
      else if (width === 2 && (!cells[0].from || cells[1].to === line.text.length)) {
        const keep = cells[1 - column];
        changes.push({ from: line.from, to: line.to, insert: `| ${line.text.slice(keep.from, keep.to).trim()} |` });
      } else changes.push({ from: line.from + from - Number(column > 0), to: line.from + to + Number(column === 0) });
    }
    index = add ? column + 1 : Math.min(column, width - 2);
  }
  const change = state.changes(changes);
  const next = change.apply(doc);
  const line = next.line(target);
  const anchor = action === 'trash' ? line.from : line.from + place(line.text, cellsOf(line.text)[index]);
  view.dispatch({ changes: change, selection: { anchor }, scrollIntoView: true, userEvent: 'input.table', annotations: isolateHistory.of('full') });
  view.focus();
}

class Tools extends WidgetType {
  private root?: Root;
  constructor(readonly table: Table) { super(); }
  eq(other: Tools) {
    return this.table.header === other.table.header && this.table.last === other.table.last && this.table.width === other.table.width;
  }
  toDOM(view: EditorView) {
    const host = document.createElement('span');
    host.className = 'cm-table-tools';
    const { header, last, width } = this.table;
    this.root = createRoot(host);
    this.root.render(<span onKeyDown={event => {
      if (event.key === 'Escape') view.focus();
    }}>
      {actions.map(([icon, label]) => <IconButton key={icon} icon={icon} label={label}
        disabled={icon === 'removeColumn' && width === 1 || icon === 'addColumn' && width === 20 || icon === 'removeRow' && last === header + 1}
        onMouseDown={event => event.preventDefault()} onClick={() => edit(view, header, icon)} />)}
    </span>);
    return host;
  }
  destroy() {
    const root = this.root;
    queueMicrotask(() => root?.unmount());
  }
}

// The scroll frame and cell spans wrap CodeMirror's own text, including selections, links and live marks.
const frame = BlockWrapper.create({ tagName: 'div', attributes: { class: 'cm-table' } });
const hidden = Decoration.replace({});
function grid(state: EditorState) {
  const { doc } = state;
  const frames: Range<BlockWrapper>[] = [];
  const rows: Range<Decoration>[] = [];
  const cells: Range<Decoration>[] = [];
  for (let n = 1; n < doc.lines; n++) {
    if (!doc.line(n).text.includes('|') || !doc.line(n + 1).text.includes('-')) continue;
    const table = tableAt(state, n);
    if (!table || table.header !== n) continue;
    const { header, last, align } = table;
    frames.push(frame.range(doc.line(header).from, doc.line(last).to));
    for (let i = header; i <= last; i++) {
      const { text, from, to } = doc.line(i);
      if (i === header + 1) {
        rows.push(Decoration.line({ class: 'cm-table-divider' }).range(from), hidden.range(from, to));
        continue;
      }
      const isHeader = i === header;
      const cursor = state.selection.main.head;
      rows.push(Decoration.line({ class: isHeader ? 'cm-table-row cm-table-head' : 'cm-table-row' }).range(from));
      if (isHeader && !state.readOnly) rows.push(Decoration.widget({ widget: new Tools(table), side: -1 }).range(from));
      let start = 0;
      cellsOf(text).forEach((cell, column) => {
        if (start < cell.from) rows.push(hidden.range(from + start, from + cell.from));
        const active = cursor >= from + cell.from && cursor <= from + cell.to;
        const cls = `cm-table-cell cm-table-${align[column] ?? 'left'}${active ? ' cm-table-active' : ''}`;
        if (cell.from < cell.to) {
          cells.push(Decoration.mark({ class: cls }).range(from + cell.from, from + cell.to));
          for (const pipe of text.slice(cell.from, cell.to).matchAll(/\\\|/g)) {
            const at = from + cell.from + pipe.index;
            rows.push(hidden.range(at, at + 1));
          }
        } else rows.push(Decoration.widget({ widget: new EmptyCell(cls) }).range(from + cell.from));
        start = cell.to;
      });
      if (start < text.length) rows.push(hidden.range(from + start, to));
    }
    n = last;
  }
  return { frames: BlockWrapper.set(frames), rows: Decoration.set(rows, true), cells: Decoration.set(cells, true) };
}

class EmptyCell extends WidgetType {
  constructor(readonly cls: string) { super(); }
  toDOM() {
    const span = document.createElement('span');
    span.className = this.cls;
    return span;
  }
  ignoreEvent() { return false; }
}

const tables = ViewPlugin.define(view => ({
  grid: grid(view.state),
  update(update) {
    if (update.docChanged || update.selectionSet || update.state.readOnly !== update.startState.readOnly) this.grid = grid(update.state);
  },
}), { decorations: plugin => plugin.grid.rows });

function cellInput(state: EditorState, from: number, to: number, text: string) {
  if (!/[|\r\n]/.test(text)) return text;
  const line = state.doc.lineAt(from);
  const table = tableAt(state, line.number);
  if (!table || line.number === table.header + 1 || !cellsOf(line.text).some(c => from >= line.from + c.from && to <= line.from + c.to)) return text;
  return text.replace(/\r\n?|\n/g, ' ').replace(/(?<!\\)\|/g, '\\|');
}

export const tableGrid = [
  tables,
  // Keep clicks on padding inside the cell's Markdown spaces, without intercepting drag selections.
  EditorState.transactionFilter.of(tr => {
    if (!tr.isUserEvent('select.pointer') || !tr.selection?.main.empty || tr.docChanged) return tr;
    const head = tr.selection.main.head;
    const line = tr.startState.doc.lineAt(head);
    const table = tableAt(tr.startState, line.number);
    if (!table || line.number === table.header + 1) return tr;
    const cells = cellsOf(line.text);
    const cell = cells.find(c => head <= line.from + c.to) ?? cells[cells.length - 1];
    const end = place(line.text, cell);
    const start = cell.from + Number(line.text[cell.from] === ' ');
    const anchor = line.from + Math.min(end, Math.max(start, head - line.from));
    return anchor === head ? tr : [tr, { selection: { anchor } }];
  }),
  // CodeMirror normally scrolls only ancestors of the editor, not a frame inside it.
  EditorView.updateListener.of(update => {
    if (!update.selectionSet || !update.state.selection.main.empty || !update.view.hasFocus) return;
    const cell = update.view.contentDOM.querySelector('.cm-table-active');
    const frame = cell?.closest('.cm-table');
    if (!cell || !frame) return;
    update.view.requestMeasure({
      read() {
        const box = cell.getBoundingClientRect();
        const bounds = frame.getBoundingClientRect();
        return Math.min(0, box.left - bounds.left) || Math.max(0, box.right - bounds.right);
      },
      write(offset) { if (offset) frame.scrollLeft += offset; },
    });
  }),
  EditorView.blockWrappers.of(view => view.plugin(tables)!.grid.frames),
  EditorView.outerDecorations.of(view => view.plugin(tables)!.grid.cells),
  EditorView.clipboardInputFilter.of((text, state) => cellInput(state, state.selection.main.from, state.selection.main.to, text)),
  EditorView.inputHandler.of((view, from, to, text) => {
    if (!text.includes('|')) return false;
    const insert = cellInput(view.state, from, to, text);
    if (insert === text) return false;
    view.dispatch({ changes: { from, to, insert }, selection: { anchor: from + insert.length }, userEvent: 'input.type' });
    return true;
  }),
];
