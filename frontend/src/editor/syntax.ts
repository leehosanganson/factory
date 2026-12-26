import { StateField, type EditorState } from '@codemirror/state';
import { EditorView } from '@codemirror/view';
import { ensureSyntaxTree, syntaxTree } from '@codemirror/language';

// Questions about the Markdown around a position, answered from the editor's own syntax tree.

const verbatim = new Set(['FencedCode', 'CodeBlock', 'InlineCode', 'CodeText', 'URL', 'Autolink', 'HTMLBlock']);

// isVerbatim is true inside code, a web address or HTML, where typed characters are only characters.
export function isVerbatim(state: EditorState, pos: number): boolean {
  const tree = ensureSyntaxTree(state, pos, 50) ?? syntaxTree(state);
  for (let node = tree.resolveInner(pos, -1) as ReturnType<typeof tree.resolveInner> | null; node; node = node.parent) {
    if (verbatim.has(node.name)) return true;
  }
  // Code or an address still being typed has no node yet: an open backtick, or a word with a scheme.
  const line = state.doc.lineAt(pos);
  const before = line.text.slice(0, pos - line.from);
  return (before.split('`').length - 1) % 2 === 1 || /[a-z][a-z0-9+.-]*:\/\/\S*$/i.test(before);
}

// hiddenMarks are the Markdown marks the editor hides off the cursor line. A URL hides only inside a [text](url) link.
export const hiddenMarks = new Set(['HeaderMark', 'EmphasisMark', 'CodeMark', 'CodeInfo', 'QuoteMark', 'StrikethroughMark', 'LinkMark', 'URL']);

// caretPlaced tells a cursor someone put somewhere from the one at the start of a page that has only just opened.
export const caretPlaced = StateField.define<boolean>({
  create: ({ selection: { main } }) => main.head > 0 || !main.empty,
  update: (placed, change) => placed || !!change.selection,
  // A click where the cursor already stands moves nothing, so the editor would not hear of it.
  provide: (placed) => EditorView.domEventHandlers({
    mouseup(_, view) {
      if (!view.state.field(placed)) view.dispatch({ selection: view.state.selection });
    },
  }),
});

// activeLines are the lines holding the cursor or the selection while the editor has focus. Their marks stay visible.
// A page that opened with focus has none until its cursor is placed, so its first heading reads as a heading.
export function activeLines(view: EditorView) {
  const lines = new Set<number>();
  if (!view.hasFocus || !view.state.field(caretPlaced, false)) return lines;
  for (const range of view.state.selection.ranges) {
    const first = view.state.doc.lineAt(range.from).number;
    const last = view.state.doc.lineAt(range.to).number;
    for (let line = first; line <= last; line++) lines.add(line);
  }
  return lines;
}
