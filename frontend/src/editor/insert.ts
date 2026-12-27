import { isolateHistory } from '@codemirror/commands';
import type { ChangeSpec, Text } from '@codemirror/state';
import type { EditorView } from '@codemirror/view';
import { assetLink, matchingAssets, type LinkedAsset } from '../asset-links';
import type { AgentChoice } from '../agent-field';
import { pageLink } from '../page-names';
import { pickPictures } from './pictures';
import { openMenu, type MenuOption } from './menu';

// What the "/" menu inserts. Each choice replaces the typed "/words" and changes as little text as it can, as one
// edit, so undo takes it back at once and other people's cursors and suggestions stay where they are.

type InsertEdit = { changes: ChangeSpec; cursor: number };

// The mark a line can already start with, which another kind of line replaces: a heading, a list, a task or a quote.
const lineMark = /^(\s*)(#{1,6}\s+|(?:[-*+]|\d{1,9}[.)])\s+(?:\[[ xX]\]\s+)?|>\s?)?/;

// lineEdit gives the line at from the mark, keeping its words. A list keeps the line's indent.
function lineEdit(doc: Text, from: number, to: number, mark: string, keepIndent: boolean): InsertEdit {
  const line = doc.lineAt(from);
  const before = line.text.slice(0, from - line.from);
  const found = lineMark.exec(before)!;
  const start = line.from + (keepIndent ? found[1].length : 0);
  const end = line.from + found[0].length;
  return { changes: [{ from: start, to: end, insert: mark }, { from, to }], cursor: from - (end - start) + mark.length };
}

// listNumber is the number after the item above, at the same indent, or 1.
function listNumber(doc: Text, from: number): number {
  const line = doc.lineAt(from);
  if (line.number === 1) return 1;
  const indent = /^\s*/.exec(line.text)![0];
  const above = /^(\s*)(\d{1,8})[.)]\s/.exec(doc.line(line.number - 1).text);
  return above && above[1] === indent ? Number(above[2]) + 1 : 1;
}

// blockEdit puts a block of lines in place of a line with no words, or after a line that has some, with a blank line
// between it and the text around it. cursor is where the cursor goes in the block.
function blockEdit(doc: Text, from: number, to: number, block: string, cursor: number): InsertEdit {
  const line = doc.lineAt(from);
  const before = line.text.slice(0, from - line.from);
  const after = line.text.slice(to - line.from);
  const blank = (number: number) => number < 1 || number > doc.lines || !doc.line(number).text.trim();
  // Text goes on after the block, so there is always a line there.
  const tail = line.number < doc.lines && blank(line.number + 1) ? '' : '\n';
  if (!before.slice(lineMark.exec(before)![0].length).trim() && !after.trim()) {
    const lead = blank(line.number - 1) ? '' : '\n';
    return { changes: { from: line.from, to: line.to, insert: lead + block + tail }, cursor: line.from + lead.length + cursor };
  }
  const start = from - (after.trim() ? 0 : before.length - before.trimEnd().length);
  return { changes: [{ from: start, to }, { from: line.to, insert: `\n\n${block}${tail}` }], cursor: line.to - (to - start) + 2 + cursor };
}

function today(): string {
  const now = new Date();
  const two = (value: number) => String(value).padStart(2, '0');
  return `@${now.getFullYear()}-${two(now.getMonth() + 1)}-${two(now.getDate())} `;
}

const kinds: { id: string; label: string; words?: string; edit: (doc: Text, from: number, to: number) => InsertEdit }[] = [
  { id: 'h1', label: 'Heading 1', words: 'h1 title', edit: (doc, from, to) => lineEdit(doc, from, to, '# ', false) },
  { id: 'h2', label: 'Heading 2', words: 'h2', edit: (doc, from, to) => lineEdit(doc, from, to, '## ', false) },
  { id: 'h3', label: 'Heading 3', words: 'h3', edit: (doc, from, to) => lineEdit(doc, from, to, '### ', false) },
  { id: 'bullet', label: 'Bulleted list', words: 'bullets ul unordered', edit: (doc, from, to) => lineEdit(doc, from, to, '- ', true) },
  { id: 'numbered', label: 'Numbered list', words: 'numbers ol ordered', edit: (doc, from, to) => lineEdit(doc, from, to, `${listNumber(doc, from)}. `, true) },
  { id: 'checklist', label: 'Checklist', words: 'check todo to-do task', edit: (doc, from, to) => lineEdit(doc, from, to, '- [ ] ', true) },
  { id: 'quote', label: 'Quote', words: 'blockquote', edit: (doc, from, to) => lineEdit(doc, from, to, '> ', false) },
  { id: 'code', label: 'Code', words: 'block fence', edit: (doc, from, to) => blockEdit(doc, from, to, '```\n\n```', 4) },
  { id: 'table', label: 'Table', words: 'grid', edit: (doc, from, to) => blockEdit(doc, from, to, '|  |  |\n| --- | --- |\n|  |  |', 2) },
  { id: 'divider', label: 'Divider', words: 'line rule hr separator', edit: (doc, from, to) => blockEdit(doc, from, to, '---', 4) },
  { id: 'date', label: 'Date', words: 'today', edit: (_, from, to) => ({ changes: { from, to, insert: today() }, cursor: from + today().length }) },
];

function apply(view: EditorView, edit: InsertEdit) {
  view.dispatch({ changes: edit.changes, selection: { anchor: edit.cursor }, userEvent: 'input.insert', annotations: isolateHistory.of('full'), scrollIntoView: true });
}

// insertOptions are the rows of the "/" menu. A table's cell holds words only, so there the menu leaves out headings,
// lists and other blocks. assign starts the hand-off of the section the cursor is in, after the
// typed words are gone; agent is null when no agent is named.
export function insertOptions(agents: AgentChoice[], assign: (view: EditorView, agent: AgentChoice | null) => void, inCell: boolean): MenuOption[] {
  const remove = (view: EditorView, from: number, to: number) => {
    const line = view.state.doc.lineAt(from);
    // The space typed before "/" goes too when nothing comes after it.
    const start = to === line.to && view.state.sliceDoc(from - 1, from) === ' ' && line.text.slice(0, from - line.from).trim() ? from - 1 : from;
    view.dispatch({ changes: { from: start, to }, userEvent: 'delete' });
  };
  return [
    ...kinds.filter(({ id }) => !inCell || id === 'date').map(({ id, label, words, edit }): MenuOption => ({ id, label, words, run: (view, from, to) => apply(view, edit(view.state.doc, from, to)) })),
    ...inCell ? [] : [{ id: 'picture', label: 'Picture', words: 'image photo', run: pickPictures }],
    {
      id: 'page', label: 'Link to a page', words: 'page',
      run: (view, from, to) => view.dispatch({ changes: { from, to, insert: '[[' }, selection: { anchor: from + 2 }, effects: openMenu.of({ kind: 'page', from }), userEvent: 'input.insert' }),
    },
    ...(agents.length ? agents : [null]).map((agent): MenuOption => ({
      id: `assign-${agent?.name ?? ''}`, label: agent ? `Assign to ${agent.label}` : 'Assign to an agent', words: `agent ${agent?.label ?? ''}`, note: agent && !agent.ready ? 'not ready' : undefined,
      run: (view, from, to) => { remove(view, from, to); assign(view, agent); },
    })),
  ];
}

export function assetOptions(assets: LinkedAsset[], agents: AgentChoice[], query: string): MenuOption[] {
  const word = query.toLowerCase();
  const option = (id: string, label: string, text: string, asset?: LinkedAsset): MenuOption => ({
    id, label, asset, note: asset?.asset_id,
    run: (view, from, to) => apply(view, { changes: { from, to, insert: text }, cursor: from + text.length }),
  });
  return [
    ...matchingAssets(assets, query).map(asset => option(asset.asset_id, asset.title, assetLink(asset), asset)),
    ...agents.filter(agent => [agent.label, agent.name].some(name => name.toLowerCase().startsWith(word)))
      .map(agent => option('agent-' + agent.name, agent.label, '@' + agent.name + ' ')),
    ...('date'.startsWith(word) || 'today'.startsWith(word) ? [option('date', 'Date', today())] : []),
  ];
}

// pageOptions are the rows of the "[[" menu: the notebook's other pages. A pick writes an ordinary Markdown link.
export function pageOptions(pages: { file: string; title: string }[]): MenuOption[] {
  return pages.map((page) => ({
    id: page.file, label: page.title || page.file, words: page.file,
    run: (view, from, to) => {
      const link = pageLink(page);
      // Closing brackets that are already there belong to the typed "[[".
      const end = view.state.sliceDoc(to, to + 2) === ']]' ? to + 2 : to;
      view.dispatch({ changes: { from, to: end, insert: link }, selection: { anchor: from + link.length }, userEvent: 'input.insert', annotations: isolateHistory.of('full'), scrollIntoView: true });
    },
  }));
}
