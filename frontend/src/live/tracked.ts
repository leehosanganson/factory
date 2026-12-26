// Tracked changes and presence in the live page editor: how a suggestion's range and a cursor move through a change,
// as the server moves them (docs/roadmap/live-editing-contract.md, "Suggestions"), and the editor decorations that
// draw them. Colours come from classes in styles/notebook-editor.css, because the Content-Security-Policy refuses style attributes.

import { createElement } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { Face } from '../face';
import { faceInitials } from '../face-initials';
import type { ChangeSet, Text } from '@codemirror/state';
import { Decoration, WidgetType, type EditorView } from '@codemirror/view';
import type { Suggestion, User } from './contract';

// mapRange moves a suggestion's range through a change: from with assoc 1 and to with assoc -1, both with assoc 1
// when the range is empty, so text typed at either edge stays outside.
export function mapRange(changes: ChangeSet, from: number, to: number): [number, number] {
  if (from === to) {
    const at = changes.mapPos(from, 1);
    return [at, at];
  }
  const start = changes.mapPos(from, 1);
  return [start, Math.max(start, changes.mapPos(to, -1))];
}

// touchesInside is true when a change edits text strictly inside from..to: an insertion between the edges, or a
// deletion that overlaps the range. An empty range is touched only by a deletion that spans its point.
export function touchesInside(changes: ChangeSet, from: number, to: number): boolean {
  let touched = false;
  changes.iterChanges((fromA, toA, fromB, toB) => {
    if (fromA === toA) touched ||= fromB < toB && fromA > from && fromA < to;
    else touched ||= fromA < to && toA > from;
  });
  return touched;
}

// The server's participant palette (internal/livepage), in order. Each has a class with readable label colours.
const palette = ['#5e6ad2', '#d9730d', '#0f7b6c', '#e03e3e', '#9065b0', '#2f80ed', '#c4554d', '#448361'];

// whoClass is the colour class for a participant's colour: its place in the palette, or one picked from the user's id
// for a colour the palette does not have.
export function whoClass(color: string, userID: string): string {
  let index = palette.indexOf(color.toLowerCase());
  if (index < 0) index = Array.from(userID).reduce((sum, char) => (sum * 31 + char.charCodeAt(0)) >>> 0, 7) % palette.length;
  return `live-who-${index}`;
}

const quoted = (text: string) => `“${text.length > 80 ? text.slice(0, 79) + '…' : text}”`;

// listMark is the list or task mark a line starts with: its indent, its bullet or number, and its box if it has one.
const listMark = /^(\s*)([-*+]|\d{1,9}[.)])(?: +\[([ xX])\](?= |$))?(?: +|$)/;
// taskBox is a box after a list mark that stays, as when a list line becomes a task.
const taskBox = /^\[([ xX])\](?: +|$)/;

// spoken is suggested text with its list and task marks as words, since a screen reader reads "- [ ]" sign by sign.
function spoken(text: string): string {
  const words = text.split('\n').map((line) => line
    .replace(listMark, (_, _indent, mark: string, box?: string) => `${/\d/.test(mark) ? `${mark} ` : ''}${box ? boxWords(box) : ''}`)
    .replace(taskBox, (_, box: string) => boxWords(box))).join('\n');
  return words !== text && words.trim() || text;
}

const boxWords = (box: string) => (box === ' ' ? 'to do: ' : 'done: ');

// describeSuggestion says what a suggestion does in a few words, for its popover and screen readers.
export function describeSuggestion(suggestion: Pick<Suggestion, 'insert' | 'deleted'>): string {
  const [insert, deleted] = [spoken(suggestion.insert), spoken(suggestion.deleted)];
  if (insert && deleted) return `replace ${quoted(deleted)} with ${quoted(insert)}`;
  if (insert) return `insert ${quoted(insert)}`;
  return `delete ${quoted(deleted)}`;
}

// whoLabel names a suggestion's author, marked as an agent when it is one and its name does not say so already.
export function whoLabel(user: User): string {
  return user.kind === 'agent' && !/\bagent\b/i.test(user.name) ? `${user.name} (agent)` : user.name;
}

// outdatedWords explain an outdated suggestion, which can only be dropped.
export const outdatedWords = 'The text changed after this was suggested';

export function suggestionLabel(suggestion: Suggestion, outdated = false): string {
  return `Suggested by ${whoLabel(suggestion.author)}: ${describeSuggestion(suggestion)}${outdated ? `. Outdated: ${outdatedWords.toLowerCase()}` : ''}`;
}


// ShownSuggestion is a suggestion where the editor shows it: from and to in the editor's text.
export type ShownSuggestion = { suggestion: Suggestion; from: number; to: number; outdated: boolean; active: boolean };

// ShownCursor is another participant's cursor in the editor's text.
// moves counts the cursor's moves, so its name shows again for a moment after each one.
export type ShownCursor = { name: string; colorClass: string; moves: number; anchor: number; head: number };

// ShownComment is a comment on the page's text where the editor shows it: from and to in the editor's text. One still
// being written has no author, and no pin.
export type ShownComment = { id: string; from: number; to: number; author: string; active: boolean };

type Activate = (id: string) => void;
// OpenComment opens a comment. entered is true when the keyboard opened it, so focus moves into it.
type OpenComment = (id: string, entered: boolean) => void;

// SuggestionChip marks where a suggestion starts with its author's initial, named for screen readers and in a tooltip;
// an agent has its own face. An outdated suggestion's chip adds an Outdated tag.
class SuggestionChip extends WidgetType {
  private root?: Root;
  destroy() {
    const root = this.root;
    if (root) queueMicrotask(() => root.unmount());
  }
  constructor(readonly id: string, readonly author: User, readonly outdated: boolean, readonly active: boolean, readonly activate: Activate) {
    super();
  }
  eq(other: SuggestionChip) {
    return other.id === this.id && other.author.name === this.author.name && other.outdated === this.outdated && other.active === this.active;
  }
  toDOM() {
    const wrap = document.createElement('span');
    wrap.className = 'live-suggest-mark';
    wrap.dataset.suggestion = this.id;
    const chip = document.createElement('span');
    chip.className = `live-suggest-chip${this.outdated ? ' is-outdated' : ''}${this.active ? ' is-active' : ''}`;
    chip.dataset.kind = this.author.kind;
    chip.setAttribute('aria-label', `Suggested by ${whoLabel(this.author)}`);
    chip.title = `Suggested by ${whoLabel(this.author)}`;
    if (this.author.kind === 'agent') {
      this.root = createRoot(chip);
      this.root.render(createElement(Face, { name: this.author.name, agent: true, captioned: true, className: 'inline-agent' }));
    } else chip.textContent = faceInitials(this.author.name);
    chip.setAttribute('role', 'button');
    // When the caret already opened the offer, Tab goes directly to Keep.
    chip.tabIndex = this.active ? -1 : 0;
    chip.addEventListener('keydown', event => {
      if (event.key !== 'Enter' && event.key !== ' ') return;
      event.preventDefault();
      event.stopPropagation();
      this.activate(this.id);
    });
    wrap.append(chip);
    if (this.outdated) {
      const tag = document.createElement('span');
      tag.className = 'live-suggest-tag';
      tag.title = outdatedWords;
      const why = document.createElement('span');
      why.className = 'sr-only';
      why.textContent = `: ${outdatedWords.toLowerCase()}`;
      tag.append('Outdated', why);
      wrap.append(tag);
    }
    wrap.addEventListener('mousedown', (event) => {
      event.preventDefault();
      this.activate(this.id);
    });
    return wrap;
  }
  ignoreEvent() {
    return true;
  }
}

// CommentPin stands after commented text, so the keyboard and screen readers reach the comment too.
class CommentPin extends WidgetType {
  constructor(readonly id: string, readonly author: string, readonly active: boolean, readonly open: OpenComment) {
    super();
  }
  eq(other: CommentPin) {
    return other.id === this.id && other.author === this.author && other.active === this.active;
  }
  toDOM() {
    const pin = document.createElement('span');
    pin.className = `live-comment-pin${this.active ? ' is-active' : ''}`;
    pin.dataset.comment = this.id;
    pin.tabIndex = 0;
    pin.setAttribute('role', 'button');
    pin.setAttribute('aria-label', `Comment by ${this.author}`);
    pin.title = `Comment by ${this.author}`;
    pin.textContent = faceInitials(this.author);
    pin.addEventListener('keydown', (event) => {
      if (event.key !== 'Enter' && event.key !== ' ') return;
      event.preventDefault();
      event.stopPropagation();
      this.open(this.id, true);
    });
    pin.addEventListener('mousedown', (event) => {
      event.preventDefault();
      this.open(this.id, false);
    });
    return pin;
  }
  ignoreEvent() {
    return true;
  }
}

// Drawn is a suggestion as it is drawn: where the replaced text is, the new text, and the text before it on its line,
// or null in fenced code, where a list mark is plain text. below is true when it replaces the rest of its line, so new
// list lines stand under it.
type Drawn = { from: number; to: number; insert: string; before: string | null; below: boolean };

const fences = /^ {0,3}(`{3,}|~{3,})/gm;

// drawn places a suggestion among its line's list mark. The page draws the mark as a bullet or box, so a change inside
// it, such as a tick, is shown after it with the whole new mark. New lines stand below the line they replace or follow.
function drawn({ suggestion, from, to }: ShownSuggestion, doc: Text): Drawn {
  let { insert } = suggestion;
  const line = doc.lineAt(from);
  const before = line.text.slice(0, from - line.from);
  const mark = /^\s*([-*+]|\d{1,9}[.)])(?: +\[[ xX]\])?(?: |$)/.exec(line.text);
  if (!mark && !insert.split('\n').some((entry) => listMark.test(entry))) return { from, to, insert, before, below: false };
  if ((doc.sliceString(0, line.from).match(fences)?.length ?? 0) % 2) return { from, to, insert, before: null, below: false };
  if (insert.endsWith('\n') && to > from && doc.sliceString(to - 1, to) === '\n') {
    to--;
    insert = insert.slice(0, -1);
  } else if (insert.endsWith('\n') && to === from && !before && line.number > 1) {
    return { from: from - 1, to: from - 1, insert: `\n${insert.slice(0, -1)}`, before: doc.line(line.number - 1).text, below: false };
  }
  const below = to > from && doc.lineAt(to).to === to;
  const end = line.from + (mark?.[0].length ?? 0);
  if (from >= end || (from === line.from && to === from)) return { from, to, insert, before, below };
  if (from === line.from && to >= end) return { from: end, to, insert, before, below };
  return { from: end, to: Math.max(end, to), insert: before + insert + doc.sliceString(to, Math.max(end, to)), before: '', below };
}

// lineWords draws one line of new text: a bullet or box in place of its list mark, as the page draws them, and its
// words. A box is only a picture here; it can be ticked once the suggestion is kept.
function lineWords(line: string, before: string | null): { nodes: Node[]; level: number } {
  const mark = before === '' ? listMark.exec(line) : null;
  const box = mark ? mark[3] : before && /^\s*([-*+]|\d{1,9}[.)]) +$/.test(before) ? taskBox.exec(line)?.[1] : undefined;
  if (!mark && box === undefined) return { nodes: line ? [document.createTextNode(line)] : [], level: 0 };
  const shown = document.createElement('span');
  if (box !== undefined) {
    shown.className = 'live-suggest-box';
    shown.dataset.done = String(box !== ' ');
    shown.setAttribute('role', 'img');
    shown.setAttribute('aria-label', box === ' ' ? 'To do' : 'Done');
  } else {
    shown.className = 'cm-md-bullet';
    shown.textContent = /\d/.test(mark![2]) ? mark![2] : '\u2022';
  }
  const words = document.createElement('span');
  words.className = 'live-suggest-words';
  words.textContent = line.slice((mark ?? taskBox.exec(line)!)[0].length);
  return { nodes: [shown, words], level: mark ? Math.floor(mark[1].length / 2) + 1 : 0 };
}

// SuggestionInsert shows a suggestion's new text after the text it replaces, underlined. The page itself never holds
// it; the chip before it names who suggested it. A new list line stands on a line of its own.
class SuggestionInsert extends WidgetType {
  constructor(readonly suggestion: Suggestion, readonly shown: Drawn, readonly outdated: boolean, readonly active: boolean, readonly activate: Activate) {
    super();
  }
  eq(other: SuggestionInsert) {
    return other.suggestion.id === this.suggestion.id && other.shown.insert === this.shown.insert && other.shown.before === this.shown.before && other.shown.below === this.shown.below && other.outdated === this.outdated && other.active === this.active;
  }
  toDOM() {
    const inserted = document.createElement('ins');
    inserted.className = `live-suggest-insert${this.outdated ? ' is-outdated' : ''}${this.active ? ' is-active' : ''}`;
    inserted.dataset.suggestion = this.suggestion.id;
    const { insert, before, below } = this.shown;
    for (const [index, line] of insert.split('\n').entries()) {
      const { nodes, level } = lineWords(line, index && before !== null ? '' : before);
      if (level && (index || below)) {
        const own = document.createElement('span');
        own.className = 'live-suggest-line';
        own.style.setProperty('--line-level', `${Math.min(level - 1, 5) * 24}px`);
        own.append(...nodes);
        inserted.append(own);
      } else {
        if (index && !(inserted.lastChild instanceof HTMLElement && inserted.lastChild.className === 'live-suggest-line')) inserted.append('\n');
        inserted.append(...nodes);
      }
    }
    inserted.addEventListener('mousedown', (event) => {
      event.preventDefault();
      this.activate(this.suggestion.id);
    });
    return inserted;
  }
  ignoreEvent() {
    return true;
  }
}

// RemoteCaret is another participant's cursor: a thin caret with a small flag. Their name shows above it for a moment
// after each move (a new widget restarts its fade), and while the pointer is on the flag.
class RemoteCaret extends WidgetType {
  constructor(readonly name: string, readonly colorClass: string, readonly moves: number) {
    super();
  }
  eq(other: RemoteCaret) {
    return other.name === this.name && other.colorClass === this.colorClass && other.moves === this.moves;
  }
  toDOM() {
    const caret = document.createElement('span');
    caret.className = `live-caret ${this.colorClass}`;
    caret.setAttribute('aria-hidden', 'true');
    const flag = document.createElement('span');
    flag.className = 'live-caret-flag';
    const name = document.createElement('span');
    name.className = 'live-caret-name';
    name.textContent = this.name;
    caret.append(flag, name);
    return caret;
  }
  ignoreEvent() {
    return true;
  }
}

class WorkingAgent extends WidgetType {
  private root?: Root;
  constructor(readonly name: string) { super(); }
  eq(other: WorkingAgent) { return this.name === other.name; }
  toDOM() {
    const host = document.createElement('span');
    host.className = 'writing-agent';
    this.root = createRoot(host);
    this.root.render(createElement(Face, { name: this.name, agent: true, mood: 'working', className: 'inline-agent' }));
    return host;
  }
  destroy() {
    const root = this.root;
    if (root) queueMicrotask(() => root.unmount());
  }
}

// trackedDecorations draws the comments, the suggestions and the other participants' cursors, in the editor's positions.
export function trackedDecorations(doc: Text, comments: ShownComment[], suggestions: ShownSuggestion[], cursors: ShownCursor[], agents: Map<number, string>, openComment: OpenComment, activate: Activate) {
  const ranges = [];
  for (const { id, from, to, author, active } of comments) {
    ranges.push(Decoration.mark({ class: `live-comment-text${active ? ' is-active' : ''}`, attributes: { 'data-comment': id } }).range(from, to));
    // A comment on whole lines ends at the start of the next one; its pin stays with the last line it is about.
    const end = to > from + 1 && doc.lineAt(to).from === to ? to - 1 : to;
    if (author) ranges.push(Decoration.widget({ widget: new CommentPin(id, author, active, openComment), side: 1 }).range(end));
  }
  for (const entry of suggestions) {
    const { suggestion, outdated, active } = entry;
    const shown = drawn(entry, doc);
    const { from, to } = shown;
    const state = `${outdated ? ' is-outdated' : ''}${active ? ' is-active' : ''}`;
    ranges.push(Decoration.widget({ widget: new SuggestionChip(suggestion.id, suggestion.author, outdated, active, activate), side: -1 }).range(from));
    if (to > from) ranges.push(Decoration.mark({ class: `live-suggest-deleted${state}`, attributes: { 'data-suggestion': suggestion.id } }).range(from, to));
    if (shown.insert) ranges.push(Decoration.widget({ widget: new SuggestionInsert(suggestion, shown, outdated, active, activate), side: 1 }).range(to));
  }
  for (const [at, name] of agents) {
    ranges.push(Decoration.widget({ widget: new WorkingAgent(name), side: -1 }).range(at));
  }
  for (const cursor of cursors) {
    const from = Math.min(cursor.anchor, cursor.head);
    const to = Math.max(cursor.anchor, cursor.head);
    if (to > from) ranges.push(Decoration.mark({ class: `live-remote-selection ${cursor.colorClass}` }).range(from, to));
    ranges.push(Decoration.widget({ widget: new RemoteCaret(cursor.name, cursor.colorClass, cursor.moves), side: 2 }).range(cursor.head));
  }
  return ranges;
}

type Box = { left: number; right: number; top: number; bottom: number };
const overlap = (a: Box, b: Box) => a.left < b.right && b.left < a.right && a.top < b.bottom && b.top < a.bottom;

// textBoxes are where the text of a caret's line and the lines around it is drawn, without the name labels.
function textBoxes(caret: HTMLElement): Box[] {
  const line = caret.closest('.cm-line');
  const boxes: Box[] = [];
  for (const block of [line?.previousElementSibling, line, line?.nextElementSibling]) {
    if (!block) continue;
    const texts = document.createTreeWalker(block, NodeFilter.SHOW_TEXT, (node) => (node.parentElement?.closest('.live-caret') ? NodeFilter.FILTER_REJECT : NodeFilter.FILTER_ACCEPT));
    while (texts.nextNode()) {
      const range = document.createRange();
      range.selectNodeContents(texts.currentNode);
      boxes.push(...range.getClientRects());
    }
  }
  return boxes;
}

type CaretFit = { spot: 'above' | 'beside' | 'below' | 'hidden'; flip: boolean; beside: number };

// Below this width the lines fill the screen, so a name label with text all around would always cover words.
const narrowPage = 600;

// caretFit picks where a name label covers no text: above its cursor, after the end of its line, or below. With text
// all around it stays above on a wide page, and a narrow one shows only the cursor. It never covers the line this
// person types on; with nowhere else to go it is hidden.
function caretFit(caret: HTMLElement, name: HTMLElement, edge: { top: number; left: number; right: number }, typing: Box | null): CaretFit {
  const at = caret.getBoundingClientRect();
  const [width, height] = [name.offsetWidth, name.offsetHeight];
  const flip = at.left + width > edge.right;
  const left = flip ? at.right - width : at.left;
  const texts = textBoxes(caret);
  const lineEnd = Math.max(at.right, ...texts.filter((box) => box.top < at.bottom && at.top < box.bottom).map((box) => box.right)) + 8;
  const middle = (at.top + at.bottom - height) / 2;
  const spots = [
    { spot: 'above' as const, box: { left, right: left + width, top: at.top - height - 1, bottom: at.top - 1 } },
    { spot: 'beside' as const, box: { left: lineEnd, right: lineEnd + width, top: middle, bottom: middle + height } },
    { spot: 'below' as const, box: { left, right: left + width, top: at.bottom + 1, bottom: at.bottom + height + 1 } },
  ].filter(({ spot, box }) => (spot === 'beside' ? box.right <= edge.right : spot === 'below' || box.top >= edge.top || at.top < edge.top)
    && !(typing && box.top < typing.bottom && typing.top < box.bottom));
  const free = spots.find(({ box }) => !texts.some((text) => overlap(box, text)));
  const over = edge.right - edge.left < narrowPage ? undefined : spots.find((entry) => entry.spot !== 'beside');
  const spot = (free ?? over)?.spot ?? 'hidden';
  return { spot, flip, beside: Math.round(lineEnd - at.left) };
}

// fitCaretNames places every name label. One that would run past the editor's right edge turns to the caret's left, so
// a cursor at the end of a line never widens the page.
export function fitCaretNames(view: EditorView) {
  view.requestMeasure({
    read: () => {
      const carets = Array.from(view.contentDOM.querySelectorAll<HTMLElement>('.live-caret'));
      if (!carets.length) return [];
      const header = view.dom.closest('.writing-page')?.querySelector('.page-tools');
      const { left, right } = view.contentDOM.getBoundingClientRect();
      const edge = { top: header?.getBoundingClientRect().bottom ?? 0, left, right };
      const typing = view.hasFocus ? view.coordsAtPos(view.state.selection.main.head) : null;
      return carets.map((caret) => ({ caret, fit: caretFit(caret, caret.querySelector<HTMLElement>('.live-caret-name')!, edge, typing) }));
    },
    write: (carets) => {
      for (const { caret, fit } of carets) {
        caret.dataset.spot = fit.spot;
        caret.classList.toggle('is-flipped', fit.flip);
        caret.style.setProperty('--beside', `${fit.beside}px`);
      }
    },
  });
}

// SuggestionSpot is where a suggestion's or a comment's text is, relative to a container's box: the top of its first line, the bottom
// of its last line, and its left edge.
export type SuggestionSpot = { top: number; bottom: number; left: number };

export function trackedSpot(view: EditorView, kind: 'suggestion' | 'comment', id: string, container: HTMLElement): SuggestionSpot | null {
  const rects = Array.from(view.contentDOM.querySelectorAll(`[data-${kind}="${CSS.escape(id)}"]`), (node) => Array.from(node.getClientRects())).flat()
    .filter((rect) => rect.width > 0 || rect.height > 0);
  if (!rects.length) return null;
  const box = container.getBoundingClientRect();
  return { top: Math.min(...rects.map((rect) => rect.top)) - box.top, bottom: Math.max(...rects.map((rect) => rect.bottom)) - box.top, left: rects[0].left - box.left };
}
