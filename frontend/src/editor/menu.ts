import { StateEffect, StateField, type EditorState, type Extension } from '@codemirror/state';
import { EditorView } from '@codemirror/view';
import type { LinkedAsset } from '../asset-links';
import { isVerbatim } from './syntax';

// The editor's menu at the cursor. Typing "/" at the start of a line or after a space opens the list of things to
// insert, "[[" opens the list of pages, and "@" opens assets. The words typed after it filter the list. Whether it is open, and
// where, is editor state, so another person's change moves it with the text; what it offers comes from the page.

export type MenuKind = 'insert' | 'page' | 'asset';
export const menuMark: Record<MenuKind, string> = { insert: '/', page: '[[', asset: '@' };

// run replaces the typed mark and the words after it.
export type MenuOption = { id: string; label: string; asset?: LinkedAsset; note?: string; words?: string; run: (view: EditorView, from: number, to: number) => void };

type Trigger = { kind: MenuKind; from: number; active: number };

export const openMenu = StateEffect.define<{ kind: MenuKind; from: number }>();
const moveMenu = StateEffect.define<number>();
const closeMenu = StateEffect.define<null>();
const refreshMenu = StateEffect.define<null>();

const longestQuery = 60;

// queryOf is the text typed after the mark, or null once the cursor or the mark is gone from its place.
function queryOf(state: EditorState, trigger: Trigger): string | null {
  const { main } = state.selection;
  const start = trigger.from + menuMark[trigger.kind].length;
  if (!main.empty || main.head < start || main.head > state.doc.lineAt(trigger.from).to) return null;
  if (state.sliceDoc(trigger.from, start) !== menuMark[trigger.kind]) return null;
  const query = state.sliceDoc(start, main.head);
  return query.startsWith(' ') || query.includes(']') || query.length > longestQuery ? null : query;
}

// typedTrigger is the menu a just typed character opens.
function typedTrigger(state: EditorState): Trigger | null {
  const { main } = state.selection;
  if (!main.empty || state.readOnly) return null;
  const line = state.doc.lineAt(main.head);
  const before = line.text.slice(0, main.head - line.from);
  const kind = /(^|\s)\/$/.test(before) ? 'insert' : before.endsWith('[[') ? 'page' : /(^|[\s([{"'])@$/.test(before) ? 'asset' : null;
  if (!kind) return null;
  const from = main.head - menuMark[kind].length;
  return isVerbatim(state, from) ? null : { kind, from, active: 0 };
}

const trigger = StateField.define<Trigger | null>({
  create: () => null,
  update(value, transaction) {
    let next = value;
    if (next && transaction.docChanged) next = { ...next, from: transaction.changes.mapPos(next.from, 1) };
    for (const effect of transaction.effects) {
      if (effect.is(closeMenu)) next = null;
      else if (effect.is(openMenu)) next = { ...effect.value, active: 0 };
      else if (effect.is(moveMenu) && next) next = { ...next, active: effect.value };
    }
    if (next && (transaction.docChanged || transaction.selection)) {
      const query = queryOf(transaction.state, next);
      if (query === null) next = null;
      else if (value && query !== queryOf(transaction.startState, value)) next = { ...next, active: 0 };
    }
    if ((!next || next.kind === 'asset') && transaction.docChanged && transaction.isUserEvent('input.type')) next = typedTrigger(transaction.state) ?? next;
    return next;
  },
});

// matching are the options whose words the query starts, those whose label starts with it first.
function matching(options: MenuOption[], query: string): MenuOption[] {
  const wanted = query.trim().toLowerCase();
  if (!wanted) return options;
  const starts = (text: string) => ` ${text.toLowerCase()}`.includes(` ${wanted}`);
  const first = options.filter((option) => option.label.toLowerCase().startsWith(wanted));
  return [...first, ...options.filter((option) => !first.includes(option) && (starts(option.label) || starts(option.words ?? '')))];
}

// ShownMenu is the open menu as it is drawn.
export type ShownMenu = { kind: MenuKind; from: number; active: number; options: MenuOption[] };

// EditorMenu connects one editor's menu to the page that draws it.
export class EditorMenu {
  assets: (query: string, lineStart: boolean) => MenuOption[] = () => [];
  onAssetQuery: (query?: string) => void = () => {};
  options: (kind: MenuKind, state: EditorState) => MenuOption[] = () => [];
  // onOpen runs when a menu opens, so the page can load what it lists.
  onOpen: (kind: MenuKind) => void = () => {};
  private view: EditorView | null = null;
  private shown: ShownMenu | null = null;
  private listeners = new Set<() => void>();

  readonly extension: Extension = [
    trigger,
    EditorView.focusChangeEffect.of((_, focusing) => (focusing ? null : closeMenu.of(null))),
    EditorView.contentAttributes.of((view): Record<string, string> => {
      const menu = this.read(view.state);
      // A text box may name its popup but not say it is expanded: aria-expanded is not allowed on that role.
      return menu ? { 'aria-haspopup': 'listbox', 'aria-autocomplete': 'list', 'aria-controls': 'page-menu', 'aria-activedescendant': `page-menu-${menu.active}` } : {};
    }),
    EditorView.updateListener.of((update) => {
      this.view = update.view;
      const before = update.startState.field(trigger, false);
      const now = update.state.field(trigger, false);
      if (before === now && !update.docChanged && !update.transactions.some((transaction) => transaction.effects.some((effect) => effect.is(refreshMenu)))) return;
      if (now && before?.kind !== now.kind) this.onOpen(now.kind);
      if (now?.kind === 'asset' || before?.kind === 'asset') this.onAssetQuery(now?.kind === 'asset' ? queryOf(update.state, now) ?? undefined : undefined);
      this.show(this.read(update.state));
    }),
  ];

  subscribe = (listener: () => void) => {
    this.listeners.add(listener);
    return () => { this.listeners.delete(listener); };
  };

  current = () => this.shown;

  // editor is the view the open menu belongs to.
  editor = () => this.view;

  // refresh reads the options again, as after the page list has loaded.
  refresh() {
    if (this.shown || (this.view?.state.field(trigger, false) ?? null)) this.view?.dispatch({ effects: refreshMenu.of(null) });
  }

  // point chooses the row under the mouse, so that only one row is ever marked.
  point(index: number) {
    if (this.shown && this.shown.active !== index) this.view?.dispatch({ effects: moveMenu.of(index) });
  }

  pick(option: MenuOption) {
    const view = this.view;
    const open = view?.state.field(trigger, false);
    if (!view || !open || view.state.readOnly) return;
    const to = view.state.selection.main.head;
    view.dispatch({ effects: closeMenu.of(null) });
    option.run(view, open.from, to);
  }

  // key handles the menu's keys while it is open. It reads the text as it is now, so Enter right after a fast word
  // picks what that word names.
  key(event: KeyboardEvent, view: EditorView): boolean {
    if (event.isComposing || event.ctrlKey || event.metaKey || event.altKey || event.shiftKey) return false;
    const menu = this.read(view.state);
    if (!menu) return false;
    const { options, active } = menu;
    if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
      view.dispatch({ effects: moveMenu.of((active + (event.key === 'ArrowDown' ? 1 : options.length - 1)) % options.length) });
    } else if (event.key === 'Enter' || event.key === 'Tab') this.pick(options[active]);
    else if (event.key === 'Escape') {
      const bare = menu.kind === 'insert' && view.state.selection.main.head === menu.from + 1;
      view.dispatch({
        effects: closeMenu.of(null),
        changes: bare && !view.state.readOnly ? { from: menu.from, to: menu.from + 1 } : undefined,
        userEvent: 'delete.backward',
      });
    }
    else return false;
    event.preventDefault();
    return true;
  }

  private read(state: EditorState): ShownMenu | null {
    const open = state.field(trigger, false);
    const query = open && queryOf(state, open);
    if (!open || query === null || query === undefined) return null;
    const options = open.kind === 'asset' ? this.assets(query, state.doc.lineAt(open.from).from === open.from) : matching(this.options(open.kind, state), query);
    return options.length ? { kind: open.kind, from: open.from, active: Math.min(open.active, options.length - 1), options } : null;
  }

  private show(menu: ShownMenu | null) {
    if (!menu && !this.shown) return;
    this.shown = menu;
    for (const listener of this.listeners) listener();
  }
}
