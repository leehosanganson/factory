import { useEffect, useLayoutEffect, useRef } from 'react';
import { Annotation, Compartment, EditorState, Prec, RangeSetBuilder, Transaction, type Extension, type Range } from '@codemirror/state';
import { Decoration, EditorView, ViewPlugin, WidgetType, drawSelection, keymap, type DecorationSet, type ViewUpdate } from '@codemirror/view';
import { defaultKeymap, history, historyKeymap } from '@codemirror/commands';
import { Language, defineLanguageFacet, syntaxHighlighting, syntaxTree } from '@codemirror/language';
import { parser as markdownParser, Strikethrough, TaskList } from '@lezer/markdown';
import { tagHighlighter, tags } from '@lezer/highlight';
import { notebookName, PictureWidget } from './editor/pictures';
import { assetAddress } from './asset-links';
import { activeLines, caretPlaced, hiddenMarks } from './editor/syntax';
import { cellAt } from './editor/tables';

// Pipe rows stay paragraphs in the syntax tree. The notebook wraps their text in a grid.
const markdownLanguage = new Language(defineLanguageFacet(), markdownParser.configure([Strikethrough, TaskList]), [], 'markdown');

// external marks a change that came from the value prop, so it is not reported back through onChange.
const external = Annotation.define<boolean>();

// The editor is styled by plain classes in styles/notebook-editor.css. The server's Content-Security-Policy blocks the style element
// CodeMirror would otherwise inject, so no CodeMirror theme or highlight style is used.
const highlight = tagHighlighter([
  { tag: tags.strong, class: 'cm-md-strong' },
  { tag: tags.emphasis, class: 'cm-md-em' },
  { tag: tags.strikethrough, class: 'cm-md-strike' },
  { tag: tags.link, class: 'cm-md-link' },
  { tag: [tags.url, tags.processingInstruction, tags.contentSeparator, tags.labelName, tags.atom], class: 'cm-md-mark' },
  { tag: tags.monospace, class: 'cm-md-mono' },
]);

// Marks hidden off the active lines. A heading or quote mark also hides the space after it.
const headingLines: Record<string, string> = {
  ATXHeading1: 'cm-md-h1', ATXHeading2: 'cm-md-h2', ATXHeading3: 'cm-md-h3',
  ATXHeading4: 'cm-md-h4', ATXHeading5: 'cm-md-h5', ATXHeading6: 'cm-md-h6',
};
const hide = Decoration.replace({});

// ListBullet shows a list item's mark off the cursor line: a bullet for "-", "*" and "+", the number for a numbered list.
class ListBullet extends WidgetType {
  constructor(readonly text: string) {
    super();
  }
  eq(other: ListBullet) {
    return other.text === this.text;
  }
  toDOM() {
    const mark = document.createElement('span');
    mark.className = 'cm-md-bullet';
    mark.textContent = this.text;
    return mark;
  }
}

// toggleTask flips the task box on the line at pos between "[ ]" and "[x]" as one undoable edit.
function toggleTask(view: EditorView, pos: number) {
  const line = view.state.doc.lineAt(pos);
  const found = /\[([ xX])\]/.exec(line.text.slice(pos - line.from));
  if (!found || view.state.readOnly) return;
  const at = pos + found.index + 1;
  view.dispatch({ changes: { from: at, to: at + 1, insert: found[1] === ' ' ? 'x' : ' ' }, userEvent: 'input.toggle' });
}

// TaskBox is a task line's checkbox off the cursor line. Its name is the task's text.
class TaskBox extends WidgetType {
  constructor(readonly done: boolean, readonly label: string, readonly readOnly: boolean) {
    super();
  }
  eq(other: TaskBox) {
    return other.done === this.done && other.label === this.label && other.readOnly === this.readOnly;
  }
  toDOM(view: EditorView) {
    const box = document.createElement('input');
    box.type = 'checkbox';
    box.className = 'cm-md-task-box';
    box.addEventListener('change', () => toggleTask(view, view.posAtDOM(box)));
    this.updateDOM(box);
    return box;
  }
  // The same checkbox is kept when the task changes, so it keeps keyboard focus after a toggle.
  updateDOM(dom: HTMLElement) {
    const box = dom as HTMLInputElement;
    box.checked = this.done;
    box.disabled = this.readOnly;
    box.setAttribute('aria-label', this.label);
    return true;
  }
}

// livePreview styles headings, quotes, code, lists and task lines, and hides Markdown marks off the active lines. It
// only adds decorations, so the text itself never changes.
function preview(view: EditorView): DecorationSet {
  const { doc } = view.state;
  const active = activeLines(view);
  const { main } = view.state.selection;
  const cell = main.empty ? cellAt(view.state, main.head) : null;
  const isActive = (pos: number) => active.has(doc.lineAt(pos).number)
    && (!cell || pos >= cell.from && pos < cell.to);
  const ranges: Range<Decoration>[] = [];
  const fences: { from: number; to: number }[] = [];
  const lineClass = (from: number, to: number, name: string) => {
    for (let line = doc.lineAt(from).number; line <= doc.lineAt(to).number; line++) {
      ranges.push(Decoration.line({ class: name }).range(doc.line(line).from));
    }
  };
  // markStart is where a list mark's indent begins on its line, so the indent hides with the mark.
  const markStart = (pos: number) => {
    const line = doc.lineAt(pos);
    let start = pos;
    while (start > line.from && doc.sliceString(start - 1, start) === ' ') start--;
    return start;
  };
  const afterSpace = (pos: number) => (doc.sliceString(pos, pos + 1) === ' ' ? pos + 1 : pos);
  for (const { from, to } of view.visibleRanges) {
    syntaxTree(view.state).iterate({
      from, to,
      enter(node) {
        const name = node.name;
        // The asset widget replaces the whole link. Hiding the brackets separately can mask it.
        if (name === 'Link' && view.state.facet(notebookName)[0]) {
          const url = node.node.getChild('URL');
          if (url && assetAddress.test(doc.sliceString(url.from, url.to))) return false;
        }
        if (name === 'Image' && !isActive(node.from)) {
          const notebook = view.state.facet(notebookName)[0];
          const image = /^!\[([^\]\n]*)\]\((.+)\)$/.exec(doc.sliceString(node.from, node.to));
          if (notebook && image) {
            const widget = new PictureWidget(notebook, image[2].replace(/^<(.*)>$/, '$1'), image[1]);
            ranges.push(Decoration.replace({ widget }).range(node.from, node.to));
            return false;
          }
        }
        if (headingLines[name]) lineClass(node.from, node.from, headingLines[name]);
        else if (name === 'Blockquote') lineClass(node.from, node.to, 'cm-md-quote');
        else if (name === 'FencedCode') {
          fences.push({ from: node.from, to: node.to });
          lineClass(node.from, node.to, 'cm-md-fence');
          // Off the cursor line the fence lines hold only hidden marks, so they shrink to the block's padding.
          const first = doc.lineAt(node.from);
          const last = doc.lineAt(node.to);
          if (!isActive(first.from)) ranges.push(Decoration.line({ class: 'cm-md-fence-edge' }).range(first.from));
          if (last.number !== first.number && /^\s*(`{3,}|~{3,})\s*$/.test(last.text) && !isActive(last.from)) {
            ranges.push(Decoration.line({ class: 'cm-md-fence-edge' }).range(last.from));
          }
        } else if (name === 'InlineCode') ranges.push(Decoration.mark({ class: 'cm-md-code' }).range(node.from, node.to));
        else if (name === 'ListMark') {
          let depth = 0;
          for (let parent = node.node.parent; parent; parent = parent.parent) {
            if (parent.name === 'BulletList' || parent.name === 'OrderedList') depth++;
          }
          const task = node.node.nextSibling?.name === 'Task' ? node.node.nextSibling.getChild('TaskMarker') : null;
          // A hanging indent keeps wrapped lines under the text, not under the bullet; nested lists indent by level.
          lineClass(node.from, node.from, `cm-md-li cm-md-li-${Math.min(depth, 6)}`);
          const prefix = { from: markStart(node.from), to: afterSpace(task ? task.to : node.to) };
          if (isActive(node.from)) {
            ranges.push(Decoration.mark({ class: 'cm-md-list-prefix' }).range(prefix.from, prefix.to));
            ranges.push(Decoration.mark({ class: 'cm-md-list-mark' }).range(node.from, node.to));
          } else {
            const mark = doc.sliceString(node.from, node.to);
            const widget = task
              ? new TaskBox(/x/i.test(doc.sliceString(task.from, task.to)), doc.sliceString(afterSpace(task.to), doc.lineAt(task.to).to).trim() || 'Task', view.state.readOnly)
              : new ListBullet(/^[-*+]$/.test(mark) ? '\u2022' : mark);
            ranges.push(Decoration.replace({ widget }).range(prefix.from, prefix.to));
          }
        } else if (name === 'HorizontalRule' && !isActive(node.from)) {
          lineClass(node.from, node.from, 'cm-md-rule');
          ranges.push(hide.range(node.from, node.to));
        } else if (name === 'TaskMarker') {
          ranges.push(Decoration.mark({ class: 'cm-md-task-mark' }).range(node.from, node.to));
          const text = afterSpace(node.to);
          const end = doc.lineAt(node.to).to;
          if (/x/i.test(doc.sliceString(node.from, node.to)) && text < end) {
            ranges.push(Decoration.mark({ class: 'cm-md-task-done' }).range(text, end));
          }
        }
        if (!hiddenMarks.has(name) || node.from === node.to) return;
        // Selecting prose should not expand every link. Reveal the target for editing only at the caret
        // or when the selection itself starts or ends in the target.
        const link = node.node.parent;
        if (isActive(node.from)) {
          if (link?.name !== 'Link') return;
          const url = link.getChild('URL');
          if (!url) return;
          const inTarget = (pos: number) => pos >= url.from && pos <= url.to;
          if (main.empty ? main.head >= link.from && main.head <= link.to : inTarget(main.from) || inTarget(main.to)) return;
        }
        // A link's URL is hidden only inside a [text](url) link, not when it stands alone as an autolink.
        if (name === 'URL' && node.node.parent?.name !== 'Link') return;
        let end = node.to;
        if ((name === 'HeaderMark' || name === 'QuoteMark') && doc.sliceString(end, end + 1) === ' ') end++;
        if (doc.lineAt(node.from).number !== doc.lineAt(end).number) return;
        ranges.push(hide.range(node.from, end));
      },
    });
    // Blank lines between blocks shrink to one gap, the same between paragraphs, quotes, lists and code.
    for (let pos = from; pos <= to;) {
      const line = doc.lineAt(pos);
      if (!line.text.trim() && !active.has(line.number) && !fences.some((fence) => line.from > fence.from && line.from < fence.to)) {
        ranges.push(Decoration.line({ class: 'cm-md-gap' }).range(line.from));
      }
      pos = line.to + 1;
    }
  }
  ranges.sort((a, b) => a.from - b.from || a.value.startSide - b.value.startSide);
  const builder = new RangeSetBuilder<Decoration>();
  let lastEnd = -1;
  for (const range of ranges) {
    // Replaced ranges never overlap, so a later replaced range inside an earlier one is dropped.
    if (range.value.point && range.from < range.to) {
      if (range.from < lastEnd) continue;
      lastEnd = range.to;
    }
    builder.add(range.from, range.to, range.value);
  }
  return builder.finish();
}

const livePreview = ViewPlugin.fromClass(class {
  decorations: DecorationSet;
  constructor(view: EditorView) {
    this.decorations = preview(view);
  }
  update(update: ViewUpdate) {
    if (update.docChanged || update.selectionSet || update.viewportChanged || update.focusChanged
      || update.startState.readOnly !== update.state.readOnly || syntaxTree(update.startState) !== syntaxTree(update.state)) this.decorations = preview(update.view);
  }
}, { decorations: (plugin) => plugin.decorations });

export type MarkdownEditorProps = {
  value: string;
  onChange: (value: string) => void;
  readOnly?: boolean;
  label: string;
  id?: string;
  describedBy?: string;
  autoFocus?: boolean;
  // onKeyDown runs before the editor's own keys. Returning true marks the key handled.
  onKeyDown?: (event: KeyboardEvent, view: EditorView) => boolean;
  onSelectionChange?: (view: EditorView) => void;
  // onView receives the editor once it is mounted and null when it unmounts, for callers that change the text directly.
  onView?: (view: EditorView | null) => void;
  // live is given for a live page, and is called once, when the editor is made. Its extensions make every outside change
  // in the editor themselves, so the editor never takes value: value follows the editor a moment late, and applying it
  // would undo letters typed, or received from someone else, since it was read.
  live?: () => EditorStart;
  // extensions are added when the editor is made. Later changes are not applied.
  extensions?: Extension;
};

// EditorStart is what a live page's editor starts from. An editor that replaces another has its selection, and focus
// says whether that one had focus; otherwise autoFocus decides.
export type EditorStart = { text: string; extensions: Extension; selection?: { anchor: number; head: number }; focus?: boolean };

// keepHeading puts words typed in front of a heading's marks after them, so the line stays a heading. The syntax tree
// tells a heading from a # line in a code block, which takes what is typed where it is typed.
const keepHeading = EditorView.inputHandler.of((view, from, to, text) => {
  const line = view.state.doc.lineAt(from);
  const marks = /^#{1,6}[ \t]+/.exec(line.text);
  if (view.state.readOnly || view.composing || from !== to || from !== line.from || !marks || !/^[\p{L}\p{N}]/u.test(text)) return false;
  if (!headingLines[syntaxTree(view.state).resolveInner(from, 1).parent?.name ?? '']) return false;
  const at = from + marks[0].length;
  view.dispatch({ changes: { from: at, insert: text }, selection: { anchor: at + text.length }, userEvent: 'input.type', scrollIntoView: true });
  return true;
});

// MarkdownEditor edits Markdown as plain text with live styling. External value changes are applied as the smallest
// edit, so the cursor stays where it was.
export function MarkdownEditor({ value, onChange, readOnly = false, label, id, describedBy, autoFocus, onKeyDown, onSelectionChange, onView, live, extensions = [] }: MarkdownEditorProps) {
  const host = useRef<HTMLDivElement>(null);
  const view = useRef<EditorView | null>(null);
  const callbacks = useRef({ onChange, onKeyDown, onSelectionChange });
  useLayoutEffect(() => {
    callbacks.current = { onChange, onKeyDown, onSelectionChange };
  });
  const settings = useRef(new Compartment());
  const openLive = useRef(live);
  const attributes = (readOnly: boolean) => [
    EditorState.readOnly.of(readOnly),
    EditorView.contentAttributes.of({
      'aria-label': label,
      ...(id ? { id } : {}),
      ...(describedBy ? { 'aria-describedby': describedBy } : {}),
      spellcheck: 'true', autocorrect: 'on', autocapitalize: 'sentences', writingsuggestions: 'true', translate: 'yes',
    }),
  ];

  useEffect(() => {
    const start = openLive.current?.();
    const editor = new EditorView({
      parent: host.current!,
      state: EditorState.create({
        doc: start?.text ?? value,
        selection: start?.selection,
        extensions: [
          Prec.highest(EditorView.domEventHandlers({
            keydown: (event, view) => callbacks.current.onKeyDown?.(event, view) ?? false,
          })),
          history(),
          // The cursor is drawn by the editor so it can use the accent ink at 2 px; its style is in styles/notebook-editor.css.
          drawSelection(),
          keymap.of([...defaultKeymap, ...historyKeymap]),
          EditorView.lineWrapping,
          markdownLanguage,
          syntaxHighlighting(highlight),
          caretPlaced,
          livePreview,
          keepHeading,
          // The sticky page tools above and the formatting bar below stay clear of the cursor line.
          // The page's title stays on top, one to three rows tall, and so does the bar of suggestions when there is one.
          // An open form under the title makes that box much taller, which must not push the text away.
          EditorView.scrollMargins.of(() => ({ top: Math.min(document.querySelector<HTMLElement>('.writing-page .page-tools')?.offsetHeight ?? 52, 120) + (document.querySelector('.live-suggest-bar') ? 72 : 20) + (document.querySelector('.find-bar') ? 56 : 0), bottom: 96 })),
          settings.current.of(attributes(readOnly)),
          extensions,
          start?.extensions ?? [],
          EditorView.updateListener.of((update) => {
            if (update.docChanged && !update.transactions.some((transaction) => transaction.annotation(external))) {
              callbacks.current.onChange(update.state.doc.toString());
            }
            if (update.docChanged || update.selectionSet) callbacks.current.onSelectionChange?.(update.view);
          }),
        ],
      }),
    });
    view.current = editor;
    onView?.(editor);
    if (start?.focus ?? autoFocus) editor.focus();
    if (start?.selection) callbacks.current.onSelectionChange?.(editor);
    // On a phone the on-screen keyboard shrinks the visual viewport. The cursor line is scrolled back into view.
    const viewport = window.visualViewport;
    const keepCursor = () => {
      if (editor.hasFocus) editor.dispatch({ effects: EditorView.scrollIntoView(editor.state.selection.main.head, { y: 'nearest', yMargin: 96 }) });
    };
    viewport?.addEventListener('resize', keepCursor);
    return () => {
      viewport?.removeEventListener('resize', keepCursor);
      onView?.(null);
      view.current = null;
      editor.destroy();
    };
    // The editor is created once. Later prop changes are applied by the effects below.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // Apply readOnly and attributes before paint and the next keystroke, so finishing a save unlocks
  // editing and Undo as soon as the Save button clears.
  useLayoutEffect(() => {
    view.current?.dispatch({ effects: settings.current.reconfigure(attributes(readOnly)) });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [readOnly, label, id, describedBy]);

  // Sync before the next keystroke. A delayed echo of the previous value can otherwise replace
  // newer typing as an external edit, leaving it out of undo history.
  useLayoutEffect(() => {
    const editor = view.current;
    if (!editor || openLive.current) return;
    const current = editor.state.doc.toString();
    if (current === value) return;
    let start = 0;
    while (start < current.length && start < value.length && current[start] === value[start]) start++;
    let end = 0;
    while (end < current.length - start && end < value.length - start && current[current.length - 1 - end] === value[value.length - 1 - end]) end++;
    editor.dispatch({
      changes: { from: start, to: current.length - end, insert: value.slice(start, value.length - end) },
      // A change from outside, such as a restored draft or a review update, is not typing, so Ctrl+Z never reverts it.
      annotations: [external.of(true), Transaction.addToHistory.of(false)],
    });
  }, [value]);

  return <div className="markdown-editor" ref={host} />;
}
