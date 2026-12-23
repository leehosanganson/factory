// The line patterns and pipe-table reading that the Markdown view and the version comparison share.

export type Align = 'left' | 'center' | 'right' | undefined;

// Each line pattern matches only a short anchored prefix and never a rest-of-line run. The rest of the
// line is taken with slice and trim, so a long line of spaces or line-separator characters costs one pass.
export const headingLine = /^[ \t]{0,3}(#{1,6})[ \t]/;
export const fenceLine = /^\s{0,3}(`{3,}|~{3,})/;
export const quoteLine = /^\s{0,3}>/;
// A rule has its marks together, as in ---, and starts a block: right under a paragraph it stays that paragraph's text.
export const ruleLine = /^ {0,3}(?:-{3,}|\*{3,}|_{3,})[ \t]*$/;
export const itemLine = /^\s{0,3}([-*+]|\d{1,9}[.)])\s/;

export function startsBlock(line: string, quotes: boolean): boolean {
  return headingLine.test(line) || fenceLine.test(line) || (quotes && quoteLine.test(line)) || itemLine.test(line);
}

// A pipe table is a header row, a delimiter row such as | --- | :---: |, and any rows after it, as GitHub
// writes them. Cells split on | that is not escaped as \|. A table has at most maxTableColumns columns;
// a wider one stays ordinary text. Each row is split by one pass over its characters.
const maxTableColumns = 20;
export function tableCells(line: string): string[] {
  let text = line.trim();
  if (text.startsWith('|')) text = text.slice(1);
  if (text.endsWith('|') && !text.endsWith('\\|')) text = text.slice(0, -1);
  const cells: string[] = [];
  let cell = '';
  for (let k = 0; k < text.length; k++) {
    if (text[k] === '\\' && text[k + 1] === '|') {
      cell += '|';
      k++;
    } else if (text[k] === '|') {
      cells.push(cell.trim());
      cell = '';
    } else {
      cell += text[k];
    }
  }
  cells.push(cell.trim());
  return cells;
}
// cellClass marks a table cell with only a word or two, which a phone keeps on one line.
export const cellClass = (text: string) => text.length < 14 ? 'is-short' : undefined;
function delimiterAlign(line: string | undefined): Align[] | undefined {
  if (line === undefined || !line.includes('-') || !line.includes('|')) return undefined;
  const cells = tableCells(line);
  if (cells.length > maxTableColumns || !cells.every((cell) => /^:?-+:?$/.test(cell))) return undefined;
  return cells.map((cell) => cell.startsWith(':') && cell.endsWith(':') ? 'center' : cell.endsWith(':') ? 'right' : cell.startsWith(':') ? 'left' : undefined);
}
// tableStart is the delimiter row's alignment when lines[i] starts a table, with a header of the same width.
// A list item line stays a list item even when it holds a pipe.
export function tableStart(lines: string[], i: number): Align[] | undefined {
  if (!lines[i].includes('|') || itemLine.test(lines[i])) return undefined;
  const align = delimiterAlign(lines[i + 1]);
  return align && tableCells(lines[i]).length === align.length ? align : undefined;
}

// tableEnd is the line after the table that starts at lines[i]: its rows run to a blank line, a line with no pipe, or another block.
export function tableEnd(lines: string[], i: number, quotes = true): number {
  let j = i + 2;
  while (j < lines.length && lines[j].trim() !== '' && lines[j].includes('|') && !startsBlock(lines[j], quotes)) j++;
  return j;
}

// fenceClose is the line that closes the fenced code opened by marker at lines[i]: the same marks alone. It is lines.length when none does.
export function fenceClose(lines: string[], i: number, marker: string): number {
  let j = i + 1;
  while (j < lines.length && lines[j].trim() !== marker) j++;
  return j;
}

// continuesItem is true for an indented line under a list item that is not an item itself.
export function continuesItem(line: string | undefined): boolean {
  return line !== undefined && /^\s{2,}\S/.test(line) && !itemLine.test(line.trimStart());
}

// paragraphEnd is the line after the paragraph that starts at lines[i].
export function paragraphEnd(lines: string[], i: number, quotes = true): number {
  let j = i + 1;
  while (j < lines.length && lines[j].trim() !== '' && !startsBlock(lines[j], quotes) && !tableStart(lines, j)) j++;
  return j;
}
