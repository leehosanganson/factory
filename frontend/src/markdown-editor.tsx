import { useEffect, useLayoutEffect, useRef } from 'react';
import { Annotation, Compartment, EditorState, Prec, RangeSetBuilder, type Range } from '@codemirror/state';
import { Decoration, EditorView, ViewPlugin, keymap, type DecorationSet, type ViewUpdate } from '@codemirror/view';
import { defaultKeymap, history, historyKeymap } from '@codemirror/commands';
import { Language, defineLanguageFacet, syntaxHighlighting, syntaxTree } from '@codemirror/language';
import { parser as markdownParser, Strikethrough, TaskList } from '@lezer/markdown';
import { tagHighlighter, tags } from '@lezer/highlight';

// The page stays plain Markdown. Tables and other syntax are parsed as plain text, so they are not styled.
const markdownLanguage = new Language(defineLanguageFacet(), markdownParser.configure([Strikethrough, TaskList]), [], 'markdown');

// external marks a change that came from the value prop, so it is not reported back through onChange.
const external = Annotation.define<boolean>();

// The editor is styled by plain classes in style.css. The server's Content-Security-Policy blocks the style element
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
const hiddenMarks = new Set(['HeaderMark', 'EmphasisMark', 'CodeMark', 'CodeInfo', 'QuoteMark', 'StrikethroughMark', 'LinkMark', 'URL']);
const headingLines: Record<string, string> = {
  ATXHeading1: 'cm-md-h1', ATXHeading2: 'cm-md-h2', ATXHeading3: 'cm-md-h3',
  ATXHeading4: 'cm-md-h4', ATXHeading5: 'cm-md-h5', ATXHeading6: 'cm-md-h6',
};
const hide = Decoration.replace({});

// activeLines are the lines holding the cursor or the selection while the editor has focus. Their marks stay visible.
function activeLines(view: EditorView) {
  const lines = new Set<number>();
  if (!view.hasFocus) return lines;
  for (const range of view.state.selection.ranges) {
    const first = view.state.doc.lineAt(range.from).number;
    const last = view.state.doc.lineAt(range.to).number;
    for (let line = first; line <= last; line++) lines.add(line);
  }
  return lines;
}

// livePreview styles headings, quotes, code and task lines, and hides Markdown marks off the active lines. It only adds
// decorations, so the text itself never changes.
function preview(view: EditorView): DecorationSet {
  const { doc } = view.state;
  const active = activeLines(view);
  const ranges: Range<Decoration>[] = [];
  const lineClass = (from: number, to: number, name: string) => {
    for (let line = doc.lineAt(from).number; line <= doc.lineAt(to).number; line++) {
      ranges.push(Decoration.line({ class: name }).range(doc.line(line).from));
    }
  };
  for (const { from, to } of view.visibleRanges) {
    syntaxTree(view.state).iterate({
      from, to,
      enter(node) {
        const name = node.name;
        if (headingLines[name]) lineClass(node.from, node.from, headingLines[name]);
        else if (name === 'Blockquote') lineClass(node.from, node.to, 'cm-md-quote');
        else if (name === 'FencedCode') lineClass(node.from, node.to, 'cm-md-fence');
        else if (name === 'InlineCode') ranges.push(Decoration.mark({ class: 'cm-md-code' }).range(node.from, node.to));
        else if (name === 'ListMark') ranges.push(Decoration.mark({ class: 'cm-md-list-mark' }).range(node.from, node.to));
        else if (name === 'TaskMarker') {
          ranges.push(Decoration.mark({ class: 'cm-md-task-mark' }).range(node.from, node.to));
          if (/x/i.test(doc.sliceString(node.from, node.to))) lineClass(node.from, node.from, 'cm-md-task-done');
        }
        if (!hiddenMarks.has(name) || node.from === node.to || active.has(doc.lineAt(node.from).number)) return;
        // A link's URL is hidden only inside a [text](url) link, not when it stands alone as an autolink.
        if (name === 'URL' && node.node.parent?.name !== 'Link') return;
        let end = node.to;
        if ((name === 'HeaderMark' || name === 'QuoteMark') && doc.sliceString(end, end + 1) === ' ') end++;
        if (doc.lineAt(node.from).number !== doc.lineAt(end).number) return;
        ranges.push(hide.range(node.from, end));
      },
    });
  }
  ranges.sort((a, b) => a.from - b.from || a.value.startSide - b.value.startSide);
  const builder = new RangeSetBuilder<Decoration>();
  let lastEnd = -1;
  for (const range of ranges) {
    // Replaced ranges never overlap, so a mark inside a hidden mark is dropped.
    if (range.value === hide) {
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
      || syntaxTree(update.startState) !== syntaxTree(update.state)) this.decorations = preview(update.view);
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
};

// MarkdownEditor edits Markdown as plain text with live styling. External value changes are applied as the smallest
// edit, so the cursor stays where it was.
export function MarkdownEditor({ value, onChange, readOnly = false, label, id, describedBy, autoFocus, onKeyDown, onSelectionChange, onView }: MarkdownEditorProps) {
  const host = useRef<HTMLDivElement>(null);
  const view = useRef<EditorView | null>(null);
  const callbacks = useRef({ onChange, onKeyDown, onSelectionChange });
  useLayoutEffect(() => {
    callbacks.current = { onChange, onKeyDown, onSelectionChange };
  });
  const settings = useRef(new Compartment());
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
    const editor = new EditorView({
      parent: host.current!,
      state: EditorState.create({
        doc: value,
        extensions: [
          Prec.highest(EditorView.domEventHandlers({
            keydown: (event, view) => callbacks.current.onKeyDown?.(event, view) ?? false,
          })),
          history(),
          keymap.of([...defaultKeymap, ...historyKeymap]),
          EditorView.lineWrapping,
          markdownLanguage,
          syntaxHighlighting(highlight),
          livePreview,
          // The sticky page tools above and the formatting bar below stay clear of the cursor line.
          EditorView.scrollMargins.of(() => ({ top: 72, bottom: 96 })),
          settings.current.of(attributes(readOnly)),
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
    if (autoFocus) editor.focus();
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

  useEffect(() => {
    view.current?.dispatch({ effects: settings.current.reconfigure(attributes(readOnly)) });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [readOnly, label, id, describedBy]);

  useEffect(() => {
    const editor = view.current;
    if (!editor) return;
    const current = editor.state.doc.toString();
    if (current === value) return;
    let start = 0;
    while (start < current.length && start < value.length && current[start] === value[start]) start++;
    let end = 0;
    while (end < current.length - start && end < value.length - start && current[current.length - 1 - end] === value[value.length - 1 - end]) end++;
    editor.dispatch({
      changes: { from: start, to: current.length - end, insert: value.slice(start, value.length - end) },
      annotations: external.of(true),
    });
  }, [value]);

  return <div className="markdown-editor" ref={host} />;
}
