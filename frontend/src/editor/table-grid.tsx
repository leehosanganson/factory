import { isolateHistory } from '@codemirror/commands';
import { syntaxTree } from '@codemirror/language';
import { type ChangeSpec, EditorSelection, EditorState, MapMode, type Range, StateEffect, Transaction } from '@codemirror/state';
import { BlockWrapper, Decoration, EditorView, ViewPlugin, WidgetType } from '@codemirror/view';
import { createRoot, type Root } from 'react-dom/client';
import { IconButton } from '../icons';
import { copyCells, pasteCells } from './table-paste';
import { cellAt, cellsOf, cellStart, enterAt, place, tableAt, type Table } from './tables';

const actions = [
  ['addRow', 'Add row'], ['addColumn', 'Add column'], ['removeRow', 'Delete row'],
  ['removeColumn', 'Delete column'], ['trash', 'Delete table'],
] as const;
type Action = typeof actions[number][0];

function edit(view: EditorView, header: number, action: Action) {
  const { state } = view;
  const { doc } = state;
  const table = tableAt(state, header);
  if (!table || table.header !== header || state.readOnly) return;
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
      if (add) {
        const close = to === line.length;
        const gap = close && !/\s$/.test(line.text) ? ' ' : '';
        changes.push({ from: line.from + to, insert: gap + (n === header + 1 ? '| --- ' : '|  ') + (close ? '|' : '') });
      } else if (width === 2 && (!cells[0].from || cells[1].to === line.text.length)) {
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
        onMouseDown={event => event.preventDefault()} onClick={() => {
          if (view.contentDOM.contains(host)) edit(view, view.state.doc.lineAt(view.posAtDOM(host)).number, icon);
        }} />)}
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
function grid(view: EditorView) {
  const { state } = view;
  const { doc } = state;
  const cursor = state.selection.main.head;
  const top = doc.lineAt(view.viewport.from).number, bottom = doc.lineAt(view.viewport.to).number;
  const frames: Range<BlockWrapper>[] = [];
  const rows: Range<Decoration>[] = [];
  const cells: Range<Decoration>[] = [];
  const escapes: Range<Decoration>[] = [];
  for (let n = top; n <= bottom; n++) {
    const table = tableAt(state, n);
    if (!table) continue;
    const { header, last, align } = table;
    frames.push(frame.range(doc.line(header).from, doc.line(last).to));
    for (let i = Math.max(header, top); i <= Math.min(last, bottom); i++) {
      const { text, from, to } = doc.line(i);
      if (i === header + 1) {
        // Only typing a table by hand puts the cursor in the divider, and then its text shows.
        if (view.hasFocus && cursor >= from && cursor <= to) continue;
        rows.push(Decoration.line({ class: 'cm-table-divider' }).range(from), hidden.range(from, to));
        continue;
      }
      const isHeader = i === header;
      rows.push(Decoration.line({ class: isHeader ? 'cm-table-row cm-table-head' : 'cm-table-row' }).range(from));
      if (isHeader && !state.readOnly) rows.push(Decoration.widget({ widget: new Tools(table), side: -1 }).range(from));
      let start = 0;
      cellsOf(text).forEach((cell, column) => {
        if (start < cell.from) rows.push(hidden.range(from + start, from + cell.from));
        const active = cursor >= from + cell.from && cursor <= from + cell.to;
        const cls = `cm-table-cell cm-table-${align[column] ?? 'left'}${active ? ' cm-table-active' : ''}`;
        if (cell.from < cell.to) {
          cells.push(Decoration.mark({ class: cls, inclusive: true }).range(from + cell.from, from + cell.to));
          for (const pipe of text.slice(cell.from, cell.to).matchAll(/\\\|/g)) {
            const at = from + cell.from + pipe.index;
            rows.push(hidden.range(at, at + 1));
            escapes.push(hidden.range(at, at + 2));
          }
        } else rows.push(Decoration.widget({ widget: new EmptyCell(cls) }).range(from + cell.from));
        start = cell.to;
      });
      if (start < text.length) rows.push(hidden.range(from + start, to));
    }
    n = last;
  }
  return { frames: BlockWrapper.set(frames), rows: Decoration.set(rows, true), cells: Decoration.set(cells, true), escapes: Decoration.set(escapes) };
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

// An input method owns the text it is composing: a change to that text makes the browser put it in again. So composed
// pipes and backslashes go in as typed, typed holds where they are, and settle escapes them once the composition ends.
const tables = ViewPlugin.define(view => ({
  grid: grid(view),
  typed: [] as number[],
  timer: 0,
  update(update) {
    for (const tr of update.transactions) {
      if (!tr.docChanged) continue;
      const more = this.typed.length > 0;
      this.typed = this.typed.map(pos => tr.changes.mapPos(pos, 1, MapMode.TrackAfter)).filter(pos => pos !== null);
      const { from } = tr.startState.selection.main;
      const cell = more ? null : cellAt(tr.startState, from);
      if (!tr.isUserEvent(more ? 'input.type' : 'input.type.compose') || !more && !(cell && from >= cell.from && from <= cell.to)) continue;
      tr.changes.iterChanges((_fromA, _toA, fromB, _toB, text) => {
        for (const { index } of text.toString().matchAll(/[|\\]/g)) this.typed.push(fromB + index);
      });
    }
    if (this.typed.length) this.timer ||= window.setInterval(() => this.settle(), 20);
    // Until then the row may have a cell too many, and the grid stays as it was.
    if (this.typed.length && !tableAt(update.state, update.state.doc.lineAt(this.typed[0]).number)) {
      const { frames, rows, cells, escapes } = this.grid;
      this.grid = { frames: frames.map(update.changes), rows: rows.map(update.changes), cells: cells.map(update.changes), escapes: escapes.map(update.changes) };
    } else if (update.docChanged || update.selectionSet || update.viewportChanged || update.focusChanged || syntaxTree(update.startState) !== syntaxTree(update.state)
      || update.state.readOnly !== update.startState.readOnly) this.grid = grid(update.view);
  },
  // Not every browser tells the page that a composition ended, so this is asked again until it has.
  settle() {
    if (view.compositionStarted) return;
    clearInterval(this.timer);
    this.timer = 0;
    const { doc } = view.state;
    const typed = this.typed;
    this.typed = [];
    if (!typed.length) return;
    const line = doc.lineAt(typed[0]);
    const whole = !!tableAt(view.state, line.number, true);
    const char = (pos: number) => doc.sliceString(pos, pos + 1);
    const changes = typed.flatMap(pos => char(pos) === '|'
      // A pipe that closed an open row stays.
      ? whole && pos + 1 === line.to && char(pos - 1) !== '\\' ? [] : { from: pos, insert: '\\' }
      : char(pos + 1) === '|' && !typed.includes(pos + 1) ? { from: pos + 1, insert: ' ' } : []);
    // As part of the composition, it is one undo step with it.
    if (changes.length) view.dispatch({ changes, userEvent: 'input.type.compose' });
  },
  destroy() { clearInterval(this.timer); },
}), { decorations: plugin => plugin.grid.rows });

type Rewrite = { pieces: { from: number; to: number; insert: string }[]; lead: number; clean: (text: string) => string };

// keepRows gives the pieces of one edit that leave every row its cells, or null when the edit does that already. lead is
// how much is put before the typed text, and clean is what becomes of that text.
function keepRows(state: EditorState, from: number, to: number, text: string, paste: boolean, composing: boolean): Rewrite | null {
  const { doc } = state;
  const first = doc.lineAt(from), last = doc.lineAt(to);
  const oneLine = first.number === last.number;
  const start = tableAt(state, first.number);
  const end = oneLine ? start : tableAt(state, last.number);
  if (!start && !end || oneLine && first.number === start!.header + 1) return null;

  // An edit beside a table, or over a whole one, only needs its own line.
  const lines = !oneLine || text.includes('\n');
  const below = lines && !!start && from === doc.line(start.last).to;
  const above = lines && !!end && to === doc.line(end.header).from;
  const startWhole = !start || below || oneLine && above || from === doc.line(start.header).from && to >= doc.line(start.last).to;
  const endWhole = !end || above || oneLine && below || to === doc.line(end.last).to && from <= doc.line(end.header).from;
  if (startWhole && endWhole) {
    const before = below && !text.startsWith('\n') && !!(text + doc.sliceString(to, last.to)).trim();
    const after = above && !text.endsWith('\n') && !!(doc.sliceString(first.from, from) + text);
    if (!before && !after) return null;
    if (oneLine) return { pieces: [{ from, to, insert: before ? `\n${text}` : `${text}\n` }], lead: Number(before), clean: String };
    return { pieces: [{ from: from + Number(before), to: Math.max(from + Number(before), to - Number(after)), insert: text }], lead: 0, clean: String };
  }
  // Complete body rows can go, with the line break before or after them.
  if (!text && !oneLine && start && last.number <= start.last + 1 && (
    from === first.from && to === last.from && first.number > start.header + 1
    || from === first.to && to === last.to && first.number > start.header && last.number <= start.last)) return null;

  const clean = (value: string) => value.replace(/[\n\t]/g, ' ').replace(paste ? /(?<!\\)\|/g : /\|/g, '\\|');
  // An escaped pipe is one visible character, so an edit never leaves half of it.
  const splits = (pos: number) => doc.sliceString(pos - 1, pos + 1) === '\\|';
  const cell = oneLine && cellAt(state, from);
  if (cell && from >= cell.from && to <= cell.to && !splits(from) && !splits(to)) {
    if (composing && text) return null;
    const next = first.text.slice(0, from - first.from) + text + first.text.slice(to - first.from);
    const cells = cellsOf(next);
    // A pipe typed at the end of an open row closes it.
    if (cells.length === cell.table.width && (clean(text) === text || text === '|' && to === first.to && cells.at(-1)!.to === next.length - 1)) return null;
  }

  const pieces: Rewrite['pieces'] = [];
  let lead = 0;
  let insert = text;
  let table = start;
  for (let n = first.number; n <= last.number; n++) {
    const line = doc.line(n);
    if (n !== first.number && (!table || n > table.last)) table = tableAt(state, n);
    if (!table) {
      pieces.push({ from: Math.max(from, line.from), to: Math.min(to, line.to), insert });
      insert = '';
      continue;
    }
    if (n === table.header + 1) continue;
    const cells = cellsOf(line.text);
    for (const cell of cells) {
      const { from: a, to: b } = cell;
      if (from > line.from + b && cell !== cells.at(-1)) continue;
      if (to < line.from + a && cell !== cells[0]) break;
      const inside = from >= line.from + a && to <= line.from + b;
      const low = inside ? a : cellStart(line.text, cell);
      const high = inside ? b : place(line.text, cell);
      let left = Math.min(high, Math.max(low, from - line.from));
      let right = Math.min(high, Math.max(low, to - line.from));
      if (splits(line.from + left)) left--;
      if (splits(line.from + right)) right += from === to ? -1 : 1;
      insert = clean(insert);
      const next = line.text.slice(a, left) + insert + line.text.slice(right, b);
      // Empty edge cells need an outer pipe. A trailing backslash needs a gap before a separator.
      const open = cell === cells[0] && line.text[a - 1] !== '|' && !next.trim() ? '| ' : '';
      const close = b === line.length && !next.trim() ? ' |' : right === b && b < line.length && next.endsWith('\\') ? ' ' : '';
      if (!pieces.length) lead = open.length;
      pieces.push({ from: line.from + left, to: line.from + right, insert: open + insert + close });
      insert = '';
    }
  }
  return { pieces, lead, clean: start ? clean : String };
}

// protectRows steps in only when a person's typing, deleting, cutting, pasting or dropping would break a row. It keeps
// one edit with only the pieces that changed, so undo and other people's cells are left alone.
const events = ['input.type', 'input.insert', 'input.paste', 'input.drop', 'delete', 'move.drop'];
function protectRows(tr: Transaction) {
  const event = tr.annotation(Transaction.userEvent);
  if (!tr.docChanged || event === 'delete.table' || event !== 'input' && !events.some(name => tr.isUserEvent(name))) return tr;
  const state = tr.startState;
  const { main } = state.selection;
  const paste = tr.isUserEvent('input.paste') || tr.isUserEvent('input.drop') || tr.isUserEvent('move.drop');
  // Deleting a word or to the end of the line stops at the edge of the cursor's cell.
  const own = main.empty && (event === 'delete.backward' || event === 'delete.forward') ? cellAt(state, main.head) : null;
  const edits: (Rewrite & { fromB: number; toB: number; text: string })[] = [];
  let enter: ReturnType<typeof enterAt> = null;
  let changed = false;
  tr.changes.iterChanges((fromA, toA, fromB, toB, inserted) => {
    const from = own ? Math.min(own.to, Math.max(own.from, fromA)) : fromA;
    const to = own ? Math.min(own.to, Math.max(own.from, toA)) : toA;
    const text = inserted.toString();
    // An on-screen keyboard can send Enter as a line break.
    if (!paste && /^\n[ \t]*$/.test(text)) enter ??= enterAt(state, main.from);
    const kept = keepRows(state, from, to, text, paste, tr.isUserEvent('input.type.compose'));
    if (kept || from !== fromA || to !== toA) changed = true;
    edits.push({ ...(kept ?? { pieces: [{ from, to, insert: text }], lead: 0, clean: String }), fromB, toB, text });
  });
  if (enter) return enter;
  if (!changed) return tr;
  const changes = state.changes(edits.flatMap(edit => edit.pieces));
  const undone = tr.changes.invertedDesc;
  const move = (pos: number) => {
    const edit = edits.find(({ fromB, toB }) => pos >= fromB && pos <= toB);
    if (!edit) return changes.mapPos(undone.mapPos(pos), 1);
    return changes.mapPos(edit.pieces[0].from, -1) + edit.lead + edit.clean(edit.text.slice(0, pos - edit.fromB)).length;
  };
  const { anchor, head } = tr.newSelection.main;
  return {
    ...tr, changes, selection: EditorSelection.single(move(anchor), move(head)),
    effects: StateEffect.mapEffects(tr.effects, undone.composeDesc(changes)),
  };
}

export const tableGrid = [
  tables,
  EditorState.transactionFilter.of(protectRows),
  EditorView.clipboardOutputFilter.of((text, state) => copyCells(state) ?? text),
  // Native replacement across spans can move the next cell's DOM text into the first cell
  // before CodeMirror reads the change. Use the document selection instead.
  EditorView.domEventHandlers({
    paste: (event, view) => pasteCells(view, event.clipboardData?.getData('text/plain') ?? ''),
    // The browser takes over the text at the cursor, so before that a selection across cells is cleared and the cursor
    // is in a cell. CodeMirror has cleared a selection over several lines by now.
    compositionstart(_event, view) {
      const { state } = view;
      const { from, to } = state.selection.main;
      const cell = cellAt(state, from);
      if (state.readOnly || !cell || from >= cell.from && to <= cell.to) return false;
      view.dispatch(from === to ? { selection: { anchor: from < cell.from ? cell.start : cell.end } }
        : { ...state.replaceSelection(''), userEvent: 'delete.selection' });
      return false;
    },
    beforeinput(event, view) {
      const { state } = view;
      const { from, to } = state.selection.main;
      if (state.readOnly || event.isComposing || !event.cancelable || event.inputType !== 'insertText' || !event.data || from === to) return false;
      if (!tableAt(state, state.doc.lineAt(from).number) && !tableAt(state, state.doc.lineAt(to).number)) return false;
      view.dispatch({ ...state.replaceSelection(event.data), userEvent: 'input.type', scrollIntoView: true });
      return true;
    },
  }),
  // Keep clicks on padding inside the cell's Markdown spaces, without intercepting drag selections.
  EditorState.transactionFilter.of(tr => {
    if (!tr.isUserEvent('select.pointer') || !tr.selection?.main.empty || tr.docChanged) return tr;
    const head = tr.selection.main.head;
    const cell = cellAt(tr.startState, head);
    if (!cell) return tr;
    const anchor = Math.min(cell.end, Math.max(cell.start, head));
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
  // An escaped pipe is one character, so the cursor never stops inside it.
  EditorView.atomicRanges.of(view => view.plugin(tables)!.grid.escapes),
  EditorView.outerDecorations.of(view => view.plugin(tables)!.grid.cells),
];
