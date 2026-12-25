import { StateEffect, StateField, type EditorState, type Extension } from '@codemirror/state';
import { Decoration, EditorView, ViewPlugin } from '@codemirror/view';
import { ensureSyntaxTree, syntaxTree } from '@codemirror/language';
import { hiddenMarks } from './syntax';

// Finding words in the page editor. The editor draws only the part of a page that is on the screen, so the browser's
// own search misses the rest. Words are found as they read: Markdown marks, link addresses and pictures do not count.

type Match = { from: number; to: number };
type Found = { query: string; matches: Match[]; at: number };
export type FindStatus = { at: number; total: number };

const nothing: Found = { query: '', matches: [], at: -1 };
const setFound = StateEffect.define<Found>();

// hiddenIn are the parts of the text that the page does not show, in order.
function hiddenIn(state: EditorState): Match[] {
  const hidden: Match[] = [];
  const tree = ensureSyntaxTree(state, state.doc.length, 200) ?? syntaxTree(state);
  tree.iterate({
    enter(node) {
      const { name, from, to } = node;
      if (name !== 'Image' && !(name === 'URL' ? node.node.parent?.name === 'Link' : hiddenMarks.has(name))) return;
      hidden.push({ from, to });
      return false;
    },
  });
  return hidden;
}

function matchesOf(state: EditorState, query: string): Match[] {
  const text = state.doc.toString();
  // starts holds where each shown piece begins in shown and in the text.
  const starts: { shown: number; from: number }[] = [];
  let shown = '', from = 0;
  for (const { from: start, to } of [...hiddenIn(state), { from: text.length, to: text.length }]) {
    if (start > from) {
      starts.push({ shown: shown.length, from });
      shown += text.slice(from, start);
    }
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
  provide: (field) => EditorView.decorations.from(field, ({ matches, at }) => Decoration.set(
    matches.map(({ from, to }, index) => Decoration.mark({ class: index === at ? 'cm-find is-current' : 'cm-find' }).range(from, to)))),
});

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
      queueMicrotask(() => { if (this.query && this.view === view) this.look(this.query); });
      return {
        update: () => this.tell(view.state),
        destroy: () => { if (this.view === view) this.view = null; },
      };
    }),
  ];

  readonly subscribe = (listener: () => void) => {
    this.listeners.add(listener);
    return () => { this.listeners.delete(listener); };
  };
  readonly status = () => this.now;

  // look marks every match and shows the first one from the cursor on.
  look(query: string) {
    this.query = query;
    if (this.view) this.show(find(this.view.state, query, this.view.state.selection.main.from));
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
