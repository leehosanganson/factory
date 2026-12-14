// The formatting actions a page editor's toolbar offers. Each one works on plain text: it wraps the
// selection in a mark, or puts a mark at the start of each line the selection touches.
export type FormatAction = 'heading' | 'bold' | 'italic' | 'bullet' | 'numbered' | 'checklist' | 'link';

// FormatEdit replaces text from `from` to `to` with `insert`. The selection afterwards is `selectStart` to
// `selectEnd`, in the new text, so the person can type over a placeholder straight away.
export type FormatEdit = { from: number; to: number; insert: string; selectStart: number; selectEnd: number };

const placeholders: Record<FormatAction, string> = {
  heading: 'Heading',
  bold: 'bold text',
  italic: 'italic text',
  bullet: 'List item',
  numbered: 'List item',
  checklist: 'Checklist item',
  link: 'link text',
};
const linkTarget = 'https://';

// lineSpan returns the start of the line where the selection starts and the end of the line where it ends.
// A selection that ends just after a newline does not take in the next line.
function lineSpan(text: string, start: number, end: number): { from: number; to: number } {
  const from = start === 0 ? 0 : text.lastIndexOf('\n', start - 1) + 1;
  const last = end > start && text[end - 1] === '\n' ? end - 1 : end;
  const newline = text.indexOf('\n', last);
  return { from, to: newline === -1 ? text.length : newline };
}

// formatPage computes the edit for one toolbar action on the text, given the selection as start and end offsets.
export function formatPage(text: string, start: number, end: number, action: FormatAction): FormatEdit {
  if (action === 'bold' || action === 'italic' || action === 'link') return inlineEdit(text, start, end, action);
  return lineEdit(text, start, end, action);
}

function inlineEdit(text: string, start: number, rawEnd: number, action: 'bold' | 'italic' | 'link'): FormatEdit {
  // A mark cannot span a line break, so trailing line breaks in the selection stay outside it.
  let end = rawEnd;
  while (end > start && text[end - 1] === '\n') end -= 1;
  const selected = text.slice(start, end);
  const label = selected === '' ? placeholders[action] : selected;
  if (action === 'link') {
    const insert = `[${label}](${linkTarget})`;
    // With no text selected the label is selected, so typing names the link. With text selected, the address is selected.
    if (selected === '') return { from: start, to: end, insert, selectStart: start + 1, selectEnd: start + 1 + label.length };
    const targetStart = start + label.length + 3;
    return { from: start, to: end, insert, selectStart: targetStart, selectEnd: targetStart + linkTarget.length };
  }
  const mark = action === 'bold' ? '**' : '*';
  return { from: start, to: end, insert: `${mark}${label}${mark}`, selectStart: start + mark.length, selectEnd: start + mark.length + label.length };
}

function lineEdit(text: string, start: number, end: number, action: 'heading' | 'bullet' | 'numbered' | 'checklist'): FormatEdit {
  const span = lineSpan(text, start, end);
  const block = text.slice(span.from, span.to);
  if (block.trim() === '') {
    // Blank lines get the placeholder on the first one, selected, so typing replaces it. Any other blank lines stay.
    const prefix = action === 'heading' ? '# ' : action === 'checklist' ? '- [ ] ' : action === 'bullet' ? '- ' : '1. ';
    const label = placeholders[action];
    const firstEnd = block.indexOf('\n');
    const rest = firstEnd === -1 ? '' : block.slice(firstEnd);
    const selectStart = span.from + prefix.length;
    return { from: span.from, to: span.to, insert: prefix + label + rest, selectStart, selectEnd: selectStart + label.length };
  }
  const lines = block.split('\n');
  let insert: string;
  if (action === 'heading') {
    // A heading is one line, so only the first line with words gets the mark.
    const first = lines.findIndex((line) => line.trim() !== '');
    insert = lines.map((line, index) => (index === first && !line.startsWith('# ') ? `# ${line}` : line)).join('\n');
  } else {
    let number = 0;
    insert = lines.map((line) => {
      if (line.trim() === '') return line;
      number += 1;
      if (action === 'bullet') return `- ${line}`;
      if (action === 'checklist') return `- [ ] ${line}`;
      return `${number}. ${line}`;
    }).join('\n');
  }
  return { from: span.from, to: span.to, insert, selectStart: span.from, selectEnd: span.from + insert.length };
}
