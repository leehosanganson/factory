import { Fragment, useEffect, useId, useRef, useState } from 'react';
import { IconButton } from './icons';
import { linkedPage, PageAnchor } from './page-links';
import type { ReactNode } from 'react';

// Markdown renders the small subset notebook pages use: headings, paragraphs, bullet and numbered
// lists, block quotes, rules, fenced code, pipe tables, emphasis, strong, inline code and links. It builds React
// elements only, so page text is escaped by React and never parsed as HTML. Every block carries the
// 1-based source lines it came from, in data-line-start and data-line-end, for later highlighting.

type ListItem = { text: string; start: number; end: number };
type Block =
  | { kind: 'heading'; level: number; text: string; start: number; end: number }
  | { kind: 'paragraph'; text: string; start: number; end: number }
  | { kind: 'list'; ordered: boolean; items: ListItem[]; start: number; end: number }
  | { kind: 'rule'; start: number; end: number }
  | { kind: 'quote'; blocks: Block[]; start: number; end: number }
  | { kind: 'code'; text: string; start: number; end: number }
  | { kind: 'table'; align: Align[]; header: string[]; rows: string[][]; start: number; end: number };
type Align = 'left' | 'center' | 'right' | undefined;

// Each line pattern matches only a short anchored prefix and never a rest-of-line run. The rest of the
// line is taken with slice and trim, so a long line of spaces or line-separator characters costs one pass.
const headingLine = /^[ \t]{0,3}(#{1,6})[ \t]/;
const maxQuoteDepth = 8;
const fenceLine = /^\s{0,3}(`{3,}|~{3,})/;
const quoteLine = /^\s{0,3}>/;
// A rule has its marks together, as in ---, and starts a block: right under a paragraph it stays that paragraph's text.
const ruleLine = /^ {0,3}(?:-{3,}|\*{3,}|_{3,})[ \t]*$/;
const itemLine = /^\s{0,3}([-*+]|\d{1,9}[.)])\s/;

function startsBlock(line: string, quotes: boolean): boolean {
  return headingLine.test(line) || fenceLine.test(line) || (quotes && quoteLine.test(line)) || itemLine.test(line);
}

// A pipe table is a header row, a delimiter row such as | --- | :---: |, and any rows after it, as GitHub
// writes them. Cells split on | that is not escaped as \|. A table has at most maxTableColumns columns;
// a wider one stays ordinary text. Each row is split by one pass over its characters.
const maxTableColumns = 20;
function tableCells(line: string): string[] {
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

// parseBlocks reads lines whose first line is numbered first (1-based) and returns the blocks.
// Block quotes nest at most maxQuoteDepth levels; a deeper > is ordinary text.
function parseBlocks(lines: string[], first: number, depth: number, breaks = false): Block[] {
  const quotes = depth < maxQuoteDepth;
  const blocks: Block[] = [];
  let i = 0;
  while (i < lines.length) {
    const raw = lines[i];
    const line = first + i;
    if (raw.trim() === '') {
      i++;
      continue;
    }
    const fence = fenceLine.exec(raw);
    if (fence) {
      const marker = fence[1];
      let j = i + 1;
      while (j < lines.length && lines[j].trim() !== marker) j++;
      const close = Math.min(j, lines.length - 1);
      blocks.push({ kind: 'code', text: lines.slice(i + 1, j).join('\n'), start: line, end: first + close });
      i = close + 1;
      continue;
    }
    const heading = headingLine.exec(raw);
    if (heading) {
      blocks.push({ kind: 'heading', level: heading[1].length, text: raw.slice(heading[0].length).trim(), start: line, end: line });
      i++;
      continue;
    }
    if (quotes && quoteLine.test(raw)) {
      const inner: string[] = [];
      let j = i;
      while (j < lines.length && quotes && quoteLine.test(lines[j])) {
        inner.push(lines[j].replace(/^\s{0,3}>\s?/, ''));
        j++;
      }
      blocks.push({ kind: 'quote', blocks: parseBlocks(inner, line, depth + 1, breaks), start: line, end: first + j - 1 });
      i = j;
      continue;
    }
    if (ruleLine.test(raw)) {
      blocks.push({ kind: 'rule', start: line, end: line });
      i++;
      continue;
    }
    const align = tableStart(lines, i);
    if (align) {
      // Each row has the header's number of cells: extra cells are dropped and missing ones are empty.
      const fit = (cells: string[]) => align.map((_, column) => cells[column] ?? '');
      const rows: string[][] = [];
      let j = i + 2;
      while (j < lines.length && lines[j].trim() !== '' && lines[j].includes('|') && !startsBlock(lines[j], quotes)) {
        rows.push(fit(tableCells(lines[j])));
        j++;
      }
      blocks.push({ kind: 'table', align, header: tableCells(raw), rows, start: line, end: first + j - 1 });
      i = j;
      continue;
    }
    const item = itemLine.exec(raw);
    if (item) {
      const ordered = /\d/.test(item[1]);
      const items: ListItem[] = [];
      let j = i;
      while (j < lines.length) {
        const next = itemLine.exec(lines[j]);
        if (!next || /\d/.test(next[1]) !== ordered) break;
        const itemStart = first + j;
        let text = lines[j].slice(next[0].length).trim();
        j++;
        // An indented line that is not a new item continues the item.
        while (j < lines.length && /^\s{2,}\S/.test(lines[j]) && !itemLine.test(lines[j].trimStart())) {
          text += ` ${lines[j].trim()}`;
          j++;
        }
        items.push({ text, start: itemStart, end: first + j - 1 });
      }
      blocks.push({ kind: 'list', ordered, items, start: line, end: first + j - 1 });
      i = j;
      continue;
    }
    const parts = [raw.trim()];
    let j = i + 1;
    while (j < lines.length && lines[j].trim() !== '' && !startsBlock(lines[j], quotes) && !tableStart(lines, j)) {
      parts.push(lines[j].trim());
      j++;
    }
    blocks.push({ kind: 'paragraph', text: parts.join(breaks ? '\n' : ' '), start: line, end: first + j - 1 });
    i = j;
  }
  return blocks;
}

// The alternatives are: inline code, a link, strong with ** or __, and emphasis with * or _.
// An underscore pair must not touch a word character, so names such as my_file stay as they are.
// Every span is capped, and a link label cannot contain a bracket, so an unmatched delimiter costs a bounded search.
const inlinePattern = /`([^`\n]{1,300})`|\[([^\][\n]{1,200})\]\(((?:[^()\s]|\([^()\s]{0,200}\)){1,300})\)|\*\*([^*\n]{1,300}?)\*\*|__([^_\n]{1,300}?)__|\*([^*\n]{1,300}?)\*|(?<!\w)_([^_\n]{1,300}?)_(?!\w)/g;

// safeHref accepts only an absolute http or https address. The // after the scheme is required,
// so http:foo and mixed-case javascript: schemes are never links.
export function safeHref(url: string): boolean {
  if (!/^https?:\/\//i.test(url)) return false;
  try {
    new URL(url);
    return true;
  } catch {
    return false;
  }
}

function renderInline(text: string, keyPrefix: string): ReactNode[] {
  const nodes: ReactNode[] = [];
  let last = 0;
  let count = 0;
  for (const match of text.matchAll(inlinePattern)) {
    const at = match.index ?? 0;
    if (at > last) nodes.push(text.slice(last, at));
    const key = `${keyPrefix}-${count++}`;
    if (match[1] !== undefined) {
      nodes.push(<code key={key}>{match[1]}</code>);
    } else if (match[2] !== undefined) {
      const label = renderInline(match[2], key);
      // A page's file name links to that page of the notebook the text is in. Any other address that is not http or https is shown as its text and address,
      // never as a link.
      const page = linkedPage(match[3]);
      nodes.push(page ? <PageAnchor key={key} file={page} address={match[3]}>{label}</PageAnchor> : safeHref(match[3]) ? (
        <a key={key} href={match[3]} target="_blank" rel="noopener noreferrer">{label}</a>
      ) : (
        <Fragment key={key}>{label} ({match[3]})</Fragment>
      ));
    } else if (match[4] !== undefined || match[5] !== undefined) {
      nodes.push(<strong key={key}>{renderInline(match[4] ?? match[5], key)}</strong>);
    } else {
      nodes.push(<em key={key}>{renderInline(match[6] ?? match[7], key)}</em>);
    }
    last = at + match[0].length;
  }
  if (last < text.length) nodes.push(text.slice(last));
  return nodes;
}

// plainInline is one line of Markdown as the words a reader sees, without its marks or link addresses.
export function plainInline(text: string): string {
  return text.replace(inlinePattern, (_, code, label, _address, ...rest) => code ?? plainInline(label ?? rest.slice(0, 4).find((words) => words !== undefined)));
}

const headingTags = ['h1', 'h2', 'h3', 'h4', 'h5', 'h6'] as const;

// TableDownload saves one rendered table. number counts the tables from 1 in page order.
export type TableDownload = (table: HTMLTableElement, number: number) => void;
// TableTools numbers the tables while one Markdown renders: count is how many there are, next the last number given.
type TableTools = { download: TableDownload; count: number; next: number };

function countTables(blocks: Block[]): number {
  return blocks.reduce((total, block) => total + (block.kind === 'table' ? 1 : block.kind === 'quote' ? countTables(block.blocks) : 0), 0);
}

function renderBlock(block: Block, index: number, shift: number, tables?: TableTools): ReactNode {
  const lines = { 'data-line-start': block.start, 'data-line-end': block.end };
  const key = `block-${index}`;
  switch (block.kind) {
    case 'heading': {
      const Tag = headingTags[Math.min(block.level + shift, 6) - 1];
      return <Tag key={key} {...lines}>{renderInline(block.text, key)}</Tag>;
    }
    case 'paragraph':
      return <p key={key} {...lines}>{block.text.split('\n').map((part, partIndex) => <Fragment key={`${key}-line-${partIndex}`}>{partIndex > 0 && <br />}{renderInline(part, `${key}-line-${partIndex}`)}</Fragment>)}</p>;
    case 'list': {
      const Tag = block.ordered ? 'ol' : 'ul';
      return (
        <Tag key={key} {...lines}>
          {block.items.map((item, itemIndex) => (
            <li key={`${key}-${itemIndex}`} data-line-start={item.start} data-line-end={item.end}>
              {renderInline(item.text, `${key}-${itemIndex}`)}
            </li>
          ))}
        </Tag>
      );
    }
    case 'rule':
      return <hr key={key} {...lines} />;
    case 'quote':
      return <blockquote key={key} {...lines}>{block.blocks.map((inner, innerIndex) => renderBlock(inner, innerIndex, shift, tables))}</blockquote>;
    case 'code':
      return <pre key={key} {...lines}><code>{block.text}</code></pre>;
    case 'table': {
      // A wide table scrolls inside its own frame, which a keyboard can focus, so the page never scrolls sideways.
      let download: TableDownloadButton | undefined;
      if (tables) {
        const number = ++tables.next;
        const save = tables.download;
        download = { label: tables.count > 1 ? `Download table ${number} as CSV` : 'Download as CSV', save: (table) => save(table, number) };
      }
      return (
        <MarkdownTable key={key} lines={lines} download={download}>
          <table>
            <thead><tr>{block.header.map((cell, column) => <th key={column} scope="col" style={{ textAlign: block.align[column] }}>{renderInline(cell, `${key}-h${column}`)}</th>)}</tr></thead>
            <tbody>{block.rows.map((row, rowIndex) => (
              <tr key={rowIndex}>{row.map((cell, column) => <td key={column} style={{ textAlign: block.align[column] }}>{renderInline(cell, `${key}-${rowIndex}-${column}`)}</td>)}</tr>
            ))}</tbody>
          </table>
        </MarkdownTable>
      );
    }
  }
}

type TableDownloadButton = { label: string; save: (table: HTMLTableElement) => void };

// MarkdownTable frames a pipe table so a wide one scrolls sideways inside its own frame. When the table is
// wider than the frame, a muted line under it says so. The frame stays focusable, so a keyboard can scroll it too.
// With download, a button under the table saves it; it is screen help, so copy and print leave it out.
function MarkdownTable({ lines, download, children }: { lines: { 'data-line-start': number; 'data-line-end': number }; download?: TableDownloadButton; children: ReactNode }) {
  const frame = useRef<HTMLDivElement>(null);
  const cueID = useId();
  const [overflowing, setOverflowing] = useState(false);
  useEffect(() => {
    const element = frame.current;
    if (!element) return;
    const measure = () => setOverflowing(element.scrollWidth > element.clientWidth);
    const observer = new ResizeObserver(measure);
    observer.observe(element);
    for (const child of Array.from(element.children)) observer.observe(child);
    measure();
    return () => observer.disconnect();
  }, []);
  return (
    <Fragment>
      <div ref={frame} className="markdown-table" role="region" aria-label="Table" tabIndex={0} aria-describedby={overflowing ? cueID : undefined} {...lines}>
        {children}
      </div>
      {overflowing && <div id={cueID} className="markdown-table-cue">Scroll sideways to see more columns</div>}
      {download && (
        <div className="markdown-table-tools">
          <IconButton icon="download" label={download.label} className="markdown-table-csv"
            onClick={() => {
              const table = frame.current?.querySelector('table');
              if (table) download.save(table);
            }}
          />
        </div>
      )}
    </Fragment>
  );
}

// shift moves every heading down that many levels, so a page with its own title keeps one h1.
// skipTitle hides a first level-1 heading with that text, since the page already shows it as its title.
// breaks keeps each line break inside a paragraph, for text such as an agent's reply that is often written as
// short plain lines; without it, lines next to each other join into one paragraph, as Markdown does.
// tableDownload adds a Download as CSV button under each table; only a saved page view passes it.
export function Markdown({ source, shift = 0, skipTitle, breaks = false, tableDownload }: { source: string; shift?: number; skipTitle?: string; breaks?: boolean; tableDownload?: TableDownload }) {
  const lines = source.split('\n').map((line) => line.replace(/\r$/, ''));
  const blocks = parseBlocks(lines, 1, 0, breaks);
  const first = blocks[0];
  const shown = skipTitle !== undefined && first?.kind === 'heading' && first.level === 1 && first.text === skipTitle.trim() ? blocks.slice(1) : blocks;
  const tables = tableDownload ? { download: tableDownload, count: countTables(shown), next: 0 } : undefined;
  return <div className="markdown">{shown.map((block, index) => renderBlock(block, index, shift, tables))}</div>;
}
