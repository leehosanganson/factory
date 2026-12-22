import { isolateHistory } from '@codemirror/commands';
import { ChangeSet, type ChangeSpec, type EditorState, type Text } from '@codemirror/state';
import type { EditorView } from '@codemirror/view';
import { ensureSyntaxTree, syntaxTree } from '@codemirror/language';
import { mapRange, touchesInside } from '../live/tracked';
import { pageMarks, type PageMarks } from './marks';

// Moving a block of the page, such as a paragraph, a table or a list item with the items under it. Two neighbouring
// pieces of text trade places as one edit. That edit can leave either piece untouched and move the other, so the one
// is chosen that keeps suggestions and other people's cursors with their words, and otherwise the block itself moves.

// Block is one block as whole lines, from its first character to the end of its last line. list is where the list it
// is an item of starts, and lists holds the lists inside an item.
export type Block = { from: number; to: number; kind: string; list: number | null; ordered: boolean; lists: Block[][] };
export type Span = { from: number; to: number };
type SyntaxNode = ReturnType<typeof syntaxTree>['topNode'];

function blockOf(doc: Text, node: SyntaxNode, list: SyntaxNode | null): Block {
  const from = doc.lineAt(node.from).from;
  const last = doc.lineAt(node.to);
  const to = node.to === last.from && node.to > from ? last.from - 1 : last.to;
  const lists: Block[][] = [];
  if (list) {
    for (let child = node.firstChild; child; child = child.nextSibling) if (isList(child)) lists.push(itemsOf(doc, child));
  }
  return { from, to, kind: node.name, list: list ? list.from : null, ordered: list?.name === 'OrderedList', lists };
}

const isList = (node: SyntaxNode) => node.name === 'BulletList' || node.name === 'OrderedList';
const itemsOf = (doc: Text, list: SyntaxNode) => list.getChildren('ListItem').map((item) => blockOf(doc, item, list));

// blocksOf are the page's blocks in order, with each list as its items.
export function blocksOf(state: EditorState): Block[] {
  const tree = ensureSyntaxTree(state, state.doc.length, 200) ?? syntaxTree(state);
  const blocks: Block[] = [];
  for (let node = tree.topNode.firstChild; node; node = node.nextSibling) {
    if (isList(node)) blocks.push(...itemsOf(state.doc, node));
    else blocks.push(blockOf(state.doc, node, null));
  }
  return blocks;
}

type Group = { siblings: Block[]; first: number; last: number };

// groupAt is the innermost run of neighbouring blocks that holds from..to.
export function groupAt(state: EditorState, { from, to }: Span): Group | null {
  let siblings = blocksOf(state);
  let found: Group | null = null;
  for (;;) {
    const first = siblings.findIndex((block) => from <= block.to);
    let last = siblings.length - 1;
    while (last >= 0 && siblings[last].from > to) last--;
    if (first < 0 || last < first || siblings[first].from > from && from === to) return found;
    found = { siblings, first, last };
    if (first !== last) return found;
    const block = siblings[first];
    const inner: Block[] | undefined = block.lists.find((items) => items[0].from <= from && to <= items[items.length - 1].to);
    // An item written on its parent's line, as in "- - tea", has no lines of its own to move.
    if (!inner || inner[0].from === block.from) return found;
    siblings = inner;
  }
}

export const spanOf = ({ siblings, first, last }: Group): Span => ({ from: siblings[first].from, to: siblings[last].to });

const isItem = (block: Block) => block.list !== null;

// targets are the places the group can go: before a block, or after the last one. A list is entered only by an item.
export function targets(group: Group): { index: number; at: number }[] {
  const { siblings, first, last } = group;
  const items = siblings.slice(first, last + 1).every(isItem);
  const found: { index: number; at: number }[] = [];
  for (let index = 0; index <= siblings.length; index++) {
    const above = siblings[index - 1];
    const below = siblings[index];
    if (above && below && !items && above.list !== null && above.list === below.list) continue;
    if (index > first && index <= last) continue;
    found.push({ index, at: below ? below.from : above.to });
  }
  return found;
}

// apart is true when two blocks would run together, or read as something else, without a blank line between them.
function apart(above: Block, below: Block): boolean {
  if (above.list !== null && above.list === below.list) return false;
  const open = ['Paragraph', 'ListItem', 'Blockquote', 'HTMLBlock', 'CodeBlock', 'LinkReference'];
  const joins = ['Paragraph', 'ListItem', 'HTMLBlock', 'CodeBlock', 'LinkReference', 'HorizontalRule', 'SetextHeading1', 'SetextHeading2'];
  return open.includes(above.kind) && joins.includes(below.kind);
}

const blank = (gap: string) => /\n[ \t]*\n/.test(gap);

// numbers gives the numbers of a numbered list's items back in their old order after the items trade places.
function numbers(state: EditorState, upper: Block[], lower: Block[]): { from: number; to: number; insert: string }[] {
  const now = [...upper, ...lower];
  if (!now.every((block) => block.ordered && block.list === now[0].list)) return [];
  const mark = (block: Block) => {
    const [, space, digits] = /^(\s*)(\d+)/.exec(state.doc.lineAt(block.from).text) ?? ['', '', ''];
    return { from: block.from + space.length, to: block.from + space.length + digits.length, digits };
  };
  const marks = now.map(mark);
  return [...lower, ...upper].flatMap((block, index) => {
    const { from, to, digits } = mark(block);
    const insert = marks[index].digits;
    return digits && insert && digits !== insert ? [{ from, to, insert }] : [];
  }).sort((a, b) => a.from - b.from);
}

export type Move = { changes: ChangeSet; place: (position: number) => number; from: number; to: number };
// A refused move names the open suggestion it would break.
export type MoveResult = Move | { suggestion: string } | null;

// moveBlocks moves the group to before the block at index, or after the last one.
export function moveBlocks(state: EditorState, { siblings, first, last }: Group, index: number, marks: PageMarks): MoveResult {
  if (index >= first && index <= last + 1) return null;
  const up = index < first;
  const upper = up ? siblings.slice(index, first) : siblings.slice(first, last + 1);
  const lower = up ? siblings.slice(first, last + 1) : siblings.slice(last + 1, index);
  const { doc } = state;
  const a = { from: upper[0].from, to: upper[upper.length - 1].to };
  const b = { from: lower[0].from, to: lower[lower.length - 1].to };
  const before = siblings[(up ? index : first) - 1];
  const after = siblings[up ? last + 1 : index];
  if (a.to >= b.from) return null;

  const spare = (above: Block | undefined, below: Block | undefined, gap: string) => (above && below && apart(above, below) && !blank(gap) ? '\n' : '');
  const lead = before ? spare(before, lower[0], state.sliceDoc(before.to, a.from)) : '';
  const between = state.sliceDoc(a.to, b.from);
  const middle = between + spare(lower[lower.length - 1], upper[0], between);
  const tail = after ? spare(upper[upper.length - 1], after, state.sliceDoc(b.to, after.from)) : '';
  const edits = numbers(state, upper, lower);
  const text = (span: Span) => {
    const changes = ChangeSet.of(edits.filter((edit) => edit.from >= span.from && edit.to <= span.to), doc.length);
    return changes.apply(doc).sliceString(span.from, changes.mapPos(span.to, 1));
  };
  const textA = text(a);
  const textB = text(b);
  const inA = edits.filter((edit) => edit.to <= a.to);
  const inB = edits.filter((edit) => edit.from >= b.from);

  // The same new text, made by moving the upper piece or the lower one, with the line break taken from either end.
  const ways: { moves: 'upper' | 'lower'; way: ChangeSpec[] }[] = [
    { moves: 'upper', way: [{ from: a.from, to: b.from, insert: lead }, ...inB, { from: b.to, insert: middle + textA + tail }] },
    { moves: 'lower', way: [{ from: a.from, insert: lead + textB + middle }, ...inA, { from: a.to, to: b.to, insert: tail }] },
  ];
  if (doc.sliceString(b.to, b.to + 1) === '\n') {
    ways.push({ moves: 'upper', way: [{ from: a.from, to: b.from, insert: lead }, ...inB, { from: b.to + 1, insert: middle.slice(1) + textA + tail + '\n' }] });
  }
  if (a.from > 0) ways.push({ moves: 'lower', way: [{ from: a.from - 1, insert: '\n' + lead + textB + middle.slice(0, -1) }, ...inA, { from: a.to, to: b.to, insert: tail }] });

  // place is where a position belongs afterwards: with its own words.
  const newB = a.from + lead.length;
  const newA = newB + textB.length + middle.length;
  const shifted = (position: number, span: Span, start: number, own: typeof edits) => own.reduce(
    (at, edit) => (position >= edit.to ? at + edit.insert.length - (edit.to - edit.from) : at), start + position - span.from);
  const place = (position: number) => {
    if (position < a.from) return position;
    if (position <= a.to) return shifted(position, a, newA, inA);
    if (position < b.from) return newB + textB.length + Math.min(position - a.to, middle.length);
    if (position <= b.to) return shifted(position, b, newB, inB);
    return position + newA + textA.length + tail.length - b.to;
  };

  let best: { changes: ChangeSet; broken: string | null; cost: number[] } | null = null;
  for (const { moves, way } of ways) {
    const changes = ChangeSet.of(way, doc.length);
    const broken = marks.ranges.filter(({ from, to }) => touchesInside(changes, from, to));
    const lost = marks.ranges.filter(({ from, to }) => {
      const [start, end] = mapRange(changes, from, to);
      return start !== place(from) || end !== place(to);
    }).length + marks.places.filter((position) => changes.mapPos(position) !== place(position)).length;
    // Text put in at the end of a line with words would split them from what another person is typing there right now.
    let atEnd = 0;
    changes.iterChanges((from, to, start, end) => {
      const line = doc.lineAt(from);
      if (from === to && start < end && from === line.to && line.length) atEnd++;
    });
    const cost = [broken.length, lost, atEnd, (moves === 'upper') === up ? 1 : 0];
    if (!best || less(cost, best.cost)) best = { changes, broken: broken[0]?.id ?? null, cost };
  }
  if (!best) return null;
  if (best.broken) return { suggestion: best.broken };
  const moved = up ? { from: newB, to: newB + textB.length } : { from: newA, to: newA + textA.length };
  return { changes: best.changes, place, ...moved };
}

function less(a: number[], b: number[]): boolean {
  const at = a.findIndex((value, index) => value !== b[index]);
  return at >= 0 && a[at] < b[at];
}

// moveOutcome tells the page what a try to move a block did.
export type MoveOutcome = 'moved' | 'still' | { suggestion: string };

// runMove moves the group to index as one edit, with the selection kept on its own words.
export function runMove(view: EditorView, group: Group, index: number): MoveOutcome {
  const { state } = view;
  if (state.readOnly) return 'still';
  const marks = state.facet(pageMarks).map((read) => read());
  const result = moveBlocks(state, group, index, { ranges: marks.flatMap((mark) => mark.ranges), places: marks.flatMap((mark) => mark.places) });
  if (!result) return 'still';
  if ('suggestion' in result) return result;
  const { anchor, head } = state.selection.main;
  view.dispatch({
    changes: result.changes, selection: { anchor: result.place(anchor), head: result.place(head) },
    userEvent: 'move.block', annotations: isolateHistory.of('full'), scrollIntoView: true,
  });
  return 'moved';
}

// moveSelected moves the selected blocks, or the one the cursor is in, past the next one up or down.
export function moveSelected(view: EditorView, direction: 'up' | 'down'): MoveOutcome {
  const { from, to } = view.state.selection.main;
  const group = groupAt(view.state, { from, to });
  if (!group) return 'still';
  const places = targets(group).map((target) => target.index);
  const index = direction === 'up' ? places.filter((place) => place < group.first).pop() : places.find((place) => place > group.last + 1);
  return index === undefined ? 'still' : runMove(view, group, index);
}
