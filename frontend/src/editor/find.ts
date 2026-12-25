import { StateEffect, StateField, type EditorState, type Extension } from '@codemirror/state';
import { Decoration, EditorView, ViewPlugin, type DecorationSet, type ViewUpdate } from '@codemirror/view';
import { ensureSyntaxTree, syntaxTree } from '@codemirror/language';
import { hiddenMarks } from './syntax';
import { tableStart } from '../markdown-lines';
import { cellsOf, tableAt } from './tables';

// Finding words in the page editor. The editor draws only the part of a page that is on the screen, so the browser's
// own search misses the rest. Words are found as they read: Markdown marks, link addresses and pictures do not count.

type Match = { from: number; to: number };
type Found = { query: string; matches: Match[]; at: number };
export type FindStatus = { at: number; total: number };

const nothing: Found = { query: '', matches: [], at: -1 };
const setFound = StateEffect.define<Found>();

// A part of the text that the page does not show. A gap also keeps the words around it apart, as a picture does.
type Hidden = Match & { gap: boolean };

// gaps are what the page draws as something else than words. A bullet and the lines of a table are gaps too.
const gaps = new Set(['Image', 'HorizontalRule', 'TaskMarker']);

// tableLines are the pipes of the tables in a paragraph, and the row under each header.
function tableLines(state: EditorState, from: number, to: number): Hidden[] {
  const lines: Hidden[] = [], { doc } = state;
  const last = doc.lineAt(to).number;
  for (let number = doc.lineAt(from).number; number <= last; number++) {
    // Only a header row starts a table, so tableAt is not asked for every line of a long paragraph.
    const table = number < last && tableStart([doc.line(number).text, doc.line(number + 1).text], 0) && tableAt(state, number);
    if (!table) continue;
    for (; number <= table.last; number++) {
      const line = doc.line(number);
      let at = 0;
      for (const cell of number === table.header + 1 ? [] : cellsOf(line.text)) {
        if (cell.from > at) lines.push({ from: line.from + at, to: line.from + cell.from, gap: true });
        at = cell.to;
      }
      if (at < line.length) lines.push({ from: line.from + at, to: line.to, gap: true });
    }
    number--;
  }
  return lines;
}

function hiddenIn(state: EditorState): Hidden[] {
  const hidden: Hidden[] = [];
  const tree = ensureSyntaxTree(state, state.doc.length, 200) ?? syntaxTree(state);
  tree.iterate({
    enter(node) {
      const { name, from, to } = node;
      if (name === 'Paragraph') hidden.push(...tableLines(state, from, to));
      const gap = gaps.has(name) || (name === 'ListMark' && node.node.parent?.parent?.name === 'BulletList');
      if (!gap && !(name === 'URL' ? node.node.parent?.name === 'Link' : hiddenMarks.has(name))) return;
      const space = (name === 'HeaderMark' || name === 'QuoteMark') && state.sliceDoc(to, to + 1) === ' ';
      hidden.push({ from, to: space ? to + 1 : to, gap });
      return false;
    },
  });
  return hidden.sort((a, b) => a.from - b.from);
}

function matchesOf(state: EditorState, query: string): Match[] {
  const text = state.doc.toString();
  // starts holds where each shown piece begins in shown and in the text.
  const starts: { shown: number; from: number }[] = [];
  let shown = '', from = 0;
  for (const { from: start, to, gap } of [...hiddenIn(state), { from: text.length, to: text.length, gap: false }]) {
    if (start > from) {
      starts.push({ shown: shown.length, from });
      shown += text.slice(from, start);
    }
    // The words to find are one line, so nothing is found across a line end.
    if (gap) shown += '\n';
    from = Math.max(from, to);
  }
  let piece = 0;
  const place = (offset: number) => {
    while (starts[piece + 1]?.shown <= offset) piece++;
    return starts[piece].from + offset - starts[piece].shown;
  };
  const words = new RegExp(query.replace(/[\\^$.*+?()[\]{}|/]/g, '\\$&'), 'giu');
  return Array.from(shown.matchAll(words), (match) => ({ from: place(match.index), to: place(match.index + match[0].length - 1) + 1 }));
}

// find looks for query, and starts at the first match from a position on, or at the top when there is none.
function find(state: EditorState, query: string, start: number): Found {
  if (!query) return nothing;
  const matches = matchesOf(state, query);
  const next = matches.findIndex((match) => match.from >= start);
  return { query, matches, at: next < 0 && matches.length ? 0 : next };
}

const found = StateField.define<Found>({
  create: () => nothing,
  update(value, tr) {
    for (const effect of tr.effects) if (effect.is(setFound)) return effect.value;
    if (!tr.docChanged || !value.query) return value;
    return find(tr.state, value.query, value.at < 0 ? 0 : tr.changes.mapPos(value.matches[value.at].from));
  },
});

// Only the matches in the part that is drawn are marked: a long page can hold thousands.
function marksOf(view: EditorView): DecorationSet {
  const { matches, at } = view.state.field(found);
  const { from: top, to: bottom } = view.viewport;
  return Decoration.set(matches.flatMap(({ from, to }, index) => to <= top || from >= bottom ? []
    : [Decoration.mark({ class: index === at ? 'cm-find is-current' : 'cm-find' }).range(from, to)]));
}

// EditorFind is the search of one page's editor. It keeps its words when the editor is made again.
export class EditorFind {
  private view: EditorView | null = null;
  private query = '';
  private now: FindStatus = { at: 0, total: 0 };
  private listeners = new Set<() => void>();
  readonly extension: Extension = [
    found,
    ViewPlugin.define((view) => {
      this.view = view;
      // An editor that was made again keeps the match that was shown, and does not scroll.
      const { at } = this.now;
      queueMicrotask(() => {
        if (!this.query || this.view !== view) return;
        const value = find(view.state, this.query, 0);
        view.dispatch({ effects: setFound.of({ ...value, at: Math.min(Math.max(at - 1, 0), value.matches.length - 1) }) });
      });
      const plugin = {
        marks: marksOf(view),
        update: (update: ViewUpdate) => {
          if (update.viewportChanged || update.startState.field(found) !== update.state.field(found)) plugin.marks = marksOf(view);
          this.tell(update.state);
        },
        destroy: () => { if (this.view === view) this.view = null; },
      };
      return plugin;
    }, { decorations: (plugin) => plugin.marks }),
  ];

  readonly subscribe = (listener: () => void) => {
    this.listeners.add(listener);
    return () => { this.listeners.delete(listener); };
  };
  readonly status = () => this.now;

  // look marks every match and shows the first one from the match that was shown on, or else from the cursor on.
  look(query: string) {
    this.query = query;
    if (!this.view) return;
    const { matches, at } = this.view.state.field(found);
    this.show(find(this.view.state, query, at < 0 ? this.view.state.selection.main.from : matches[at].from));
  }

  step(by: 1 | -1) {
    const value = this.view?.state.field(found);
    if (value?.matches.length) this.show({ ...value, at: (value.at + by + value.matches.length) % value.matches.length });
  }

  // close takes the marks away and leaves the cursor behind the match that was shown.
  close(focus: boolean) {
    const { view } = this;
    this.query = '';
    if (!view) return;
    const { matches, at } = view.state.field(found);
    view.dispatch({ effects: setFound.of(nothing), ...(at < 0 ? {} : { selection: { anchor: matches[at].to } }) });
    if (focus) view.focus();
  }

  private show(value: Found) {
    const match = value.matches[value.at];
    this.view?.dispatch({ effects: [setFound.of(value), ...(match ? [EditorView.scrollIntoView(match.from, { y: 'nearest', yMargin: 24 })] : [])] });
  }

  private tell(state: EditorState) {
    const { at, matches } = state.field(found);
    if (this.now.at === at + 1 && this.now.total === matches.length) return;
    this.now = { at: at + 1, total: matches.length };
    this.listeners.forEach((listener) => listener());
  }
}
