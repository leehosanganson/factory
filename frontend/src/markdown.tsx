import { Fragment, useEffect, useId, useRef, useState } from 'react';
import { IconButton } from './icons';
import { cellClass, continuesItem, fenceClose, fenceLine, headingLine, itemLine, paragraphEnd, quoteLine, ruleLine, tableCells, tableEnd, tableStart, type Align } from './markdown-lines';
import { announce } from './announcer';
import { AssetPicture, Picture } from './picture';
import { AssetAnchor, assetAddress, assetWords } from './asset-links';
import { ReplyText } from './reply-text';
import { PageAnchor } from './page-links';
import { linkedPage, linkedPicture } from './page-names';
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
  | { kind: 'code'; language: string; text: string; start: number; end: number }
  | { kind: 'table'; align: Align[]; header: string[]; rows: string[][]; start: number; end: number };

const maxQuoteDepth = 8;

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
      const j = fenceClose(lines, i, fence[1]);
      const close = Math.min(j, lines.length - 1);
      blocks.push({ kind: 'code', language: raw.slice(fence[0].length).trim().split(/\s/)[0].toLowerCase(), text: lines.slice(i + 1, j).join('\n'), start: line, end: first + close });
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
      const j = tableEnd(lines, i, quotes);
      const rows = lines.slice(i + 2, j).map((row) => fit(tableCells(row)));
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
        while (continuesItem(lines[j])) {
          text += ` ${lines[j].trim()}`;
          j++;
        }
        items.push({ text, start: itemStart, end: first + j - 1 });
      }
      blocks.push({ kind: 'list', ordered, items, start: line, end: first + j - 1 });
      i = j;
      continue;
    }
    const j = paragraphEnd(lines, i, quotes);
    const parts = lines.slice(i, j).map((part) => part.trim());
    blocks.push({ kind: 'paragraph', text: parts.join(breaks ? '\n' : ' '), start: line, end: first + j - 1 });
    i = j;
  }
  return blocks;
}

// The alternatives are: inline code, a link, strong with ** or __, and emphasis with * or _.
// An underscore pair must not touch a word character, so names such as my_file stay as they are.
// An address in angle brackets may hold spaces.
// A link label can contain only escaped brackets. Cap each span to bound the search for an unmatched delimiter.
const inlinePattern = /`([^`\n]{1,300})`|!?\[((?:[^\][\\\n]|\\[^\n]){0,4000})\]\((<[^<>\n]{1,700}>|(?:[^()\s]|\([^()\s]{0,200}\)){1,700})\)|\*\*([^*\n]{1,300}?)\*\*|__([^_\n]{1,300}?)__|\*([^*\n]{1,300}?)\*|(?<!\w)_([^_\n]{1,300}?)_(?!\w)/g;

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

// A link to another place in Factory opens in place, like every other link between its pages.
function inThisApp(address: string): boolean {
  return typeof location !== 'undefined' && address.startsWith(location.origin + location.pathname + '#');
}

export function renderInline(text: string, keyPrefix: string, links = true): ReactNode[] {
  const words = (value: string, key: string) => links && /pages\/|https?:\/\/|A-|#|@/i.test(value) ? <ReplyText key={key} text={value} prose/> : value;
  const nodes: ReactNode[] = [];
  let last = 0;
  let count = 0;
  for (const match of text.matchAll(inlinePattern)) {
    const at = match.index ?? 0;
    if (at > last) nodes.push(words(text.slice(last, at), keyPrefix + '-text-' + last));
    const key = `${keyPrefix}-${count++}`;
    if (match[1] !== undefined) {
      nodes.push(<code key={key}>{links && match[1].includes('pages/') ? <ReplyText text={match[1]}/> : match[1]}</code>);
    } else if (match[2] !== undefined) {
      const label = renderInline(match[2], key, false);
      const address = match[3].replace(/^<(.*)>$/, '$1');
      const page = linkedPage(address);
      const id = assetAddress.exec(address)?.[1];
      if (id) nodes.push(<AssetPicture key={key} id={id} label={assetWords(match[2])} fallback={<AssetAnchor id={id} label={match[2]}/>}/>);
      else if (match[0].startsWith('!')) nodes.push(<Picture key={key} address={address} alt={match[2]} />);
      else if (safeHref(address)) nodes.push(<a key={key} href={address} {...(!inThisApp(address) && { target: '_blank', rel: 'noopener noreferrer' })}>{match[2] ? label : address}</a>);
      else if (page) nodes.push(<PageAnchor key={key} file={page} address={address}>{match[2] ? label : null}</PageAnchor>);
      else {
        const fallback = match[2] ? <>{label} ({address})</> : address;
        nodes.push(links && address.startsWith('pages/') ? <ReplyText key={key} text={address} fallback={fallback}/> : <Fragment key={key}>{fallback}</Fragment>);
      }
    } else if (match[4] !== undefined || match[5] !== undefined) {
      nodes.push(<strong key={key}>{renderInline(match[4] ?? match[5], key, links)}</strong>);
    } else {
      nodes.push(<em key={key}>{renderInline(match[6] ?? match[7], key, links)}</em>);
    }
    last = at + match[0].length;
  }
  if (last < text.length) nodes.push(words(text.slice(last), keyPrefix + '-tail'));
  return nodes;
}

// A file link can publish a picture even when it isn't an inline image.
export function pictureLinks(source: string, imagesOnly = false) {
  const files = new Map<string, string>();
  const lines = source.split('\n');
  function collect(blocks: Block[]) {
    for (const block of blocks) {
      if (block.kind === 'code') continue;
      if (block.kind === 'quote') { collect(block.blocks); continue; }
      for (const line of lines.slice(block.start - 1, block.end)) {
        for (const match of line.matchAll(inlinePattern)) {
          if (!match[3] || (imagesOnly && !match[0].startsWith('!'))) continue;
          const file = linkedPicture(match[3].replace(/^<(.*)>$/, '$1'));
          if (file) files.set(file, match[2] || file);
        }
      }
    }
  }
  collect(parseBlocks(lines, 1, 0));
  return files;
}

// plainInline is one line of Markdown as the words a reader sees, without its marks or link addresses.
export function plainInline(text: string): string {
  return text.replace(inlinePattern, (_, code, label, _address, ...rest) => code ?? (assetAddress.test(_address) ? assetWords(label) : plainInline(label ?? rest.slice(0, 4).find((words) => words !== undefined))));
}

// takeTask reads the box off the start of a list item's text, as in "[ ] Call" or "[x] Call". task is the box as a picture, which nobody can press.
export function takeTask(text: string): { task?: ReactNode; rest: string } {
  const mark = /^\s*\[([ xX])\](?:\s+|$)/.exec(text);
  if (!mark) return { rest: text };
  const done = mark[1] !== ' ';
  return { task: <span className="task-box" role="img" aria-label={done ? 'Done' : 'Not done'} data-done={done || undefined} />, rest: text.slice(mark[0].length) };
}

// Keep very large logs as one text node, not thousands of syntax spans.
function highlighted(text: string, language: string) {
  if (text.length > 32000 || !/^(?:js|jsx|typescript|javascript|ts|tsx|json|go|rust|rs|python|py|bash|sh|shell|java|c|cpp|css|sql|yaml|yml)$/.test(language)) return text;
  const hash = /^(?:py|python|bash|sh|shell|yaml|yml)$/.test(language);
  const tokens = /"(?:[^"\\\n]|\\.)*"|'(?:[^'\\\n]|\\.)*'|`[^`\n]*`|\/\/[^\n]*|#[^\n]*|\b(?:const|let|var|if|else|return|function|func|def|package|import|export|from|type|interface|class|for|in|range|while|do|done|fi|go|async|await|public|new|fn|match|select|where|as|true|false|nil|null|none|\d+(?:\.\d+)?)\b/gi;
  const parts: ReactNode[] = [];
  let start = 0;
  for (const match of text.matchAll(tokens)) {
    const token = match[0];
    if (token.startsWith('#') && !hash || token.startsWith('/') && hash) continue;
    const kind = /^[#/]/.test(token) ? 'code-comment' : /^["'`]/.test(token) ? 'code-string' : /^\d/.test(token) ? 'code-number' : 'code-keyword';
    parts.push(text.slice(start, match.index), <span key={match.index} className={kind}>{token}</span>);
    start = match.index + token.length;
  }
  return <>{parts}{text.slice(start)}</>;
}

function CodeBlock({ text, language, start, end }: Extract<Block, { kind: 'code' }>) {
  const code = useRef<HTMLElement>(null);
  async function copy() {
    try {
      await navigator.clipboard.writeText(text);
      announce('Copied');
    } catch {
      if (code.current) window.getSelection()?.selectAllChildren(code.current);
      announce('Could not copy. The code is selected.', 'assertive');
    }
  }
  return <div className="markdown-code">
    <pre tabIndex={0} dir="ltr" data-line-start={start} data-line-end={end}><code ref={code}>{highlighted(text, language)}</code></pre>
    <IconButton icon="copy" label="Copy code" onClick={() => void copy()} />
  </div>;
}

const headingTags = ['h1', 'h2', 'h3', 'h4', 'h5', 'h6'] as const;

// TableDownload saves one rendered table. number counts the tables from 1 in page order.
export type TableDownload = (table: HTMLTableElement, number: number) => void;
// TableTools numbers the tables while one Markdown renders: count is how many there are, next the last number given.
type TableTools = { download: TableDownload; count: number; next: number };

function countTables(blocks: Block[]): number {
  return blocks.reduce((total, block) => total + (block.kind === 'table' ? 1 : block.kind === 'quote' ? countTables(block.blocks) : 0), 0);
}

// Around wraps what a block draws, or a list item inside its list. start is the block's first source line, from 1.
type Around = (start: number, drawn: ReactNode) => ReactNode;

// blockStarts gives the first source line of every block that an Around wraps, in page order.
export const blockStarts = (source: string) => parseBlocks(source.split('\n'), 1, 0).flatMap((block) => (block.kind === 'list' ? block.items : [block]).map(({ start }) => start));

function renderBlock(block: Block, index: number, shift: number, tables?: TableTools, around: Around = (_, drawn) => drawn): ReactNode {
  const lines = { 'data-line-start': block.start, 'data-line-end': block.end };
  const key = `block-${index}`;
  switch (block.kind) {
    case 'heading': {
      const Tag = headingTag(block.level, shift);
      return <Tag key={key} {...lines}>{renderInline(block.text, key)}</Tag>;
    }
    case 'paragraph':
      return <p key={key} {...lines}>{block.text.split('\n').map((part, partIndex) => <Fragment key={`${key}-line-${partIndex}`}>{partIndex > 0 && <br />}{renderInline(part, `${key}-line-${partIndex}`)}</Fragment>)}</p>;
    case 'list': {
      const Tag = block.ordered ? 'ol' : 'ul';
      return (
        <Tag key={key} {...lines}>
          {block.items.map((item, itemIndex) => {
            const { task, rest } = takeTask(item.text);
            return (
              <li key={`${key}-${itemIndex}`} data-line-start={item.start} data-line-end={item.end}>
                {around(item.start, <>{task}{renderInline(rest, `${key}-${itemIndex}`)}</>)}
              </li>
            );
          })}
        </Tag>
      );
    }
    case 'rule':
      return <hr key={key} {...lines} />;
    case 'quote':
      return <blockquote key={key} {...lines}>{block.blocks.map((inner, innerIndex) => renderBlock(inner, innerIndex, shift, tables))}</blockquote>;
    case 'code':
      return <CodeBlock key={key} {...block} />;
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
            <thead><tr>{block.header.map((cell, column) => <th key={column} className={cellClass(cell)} scope="col" style={{ textAlign: block.align[column] }}>{renderInline(cell, `${key}-h${column}`)}</th>)}</tr></thead>
            <tbody>{block.rows.map((row, rowIndex) => (
              <tr key={rowIndex}>{row.map((cell, column) => <td key={column} className={cellClass(cell)} style={{ textAlign: block.align[column] }}>{renderInline(cell, `${key}-${rowIndex}-${column}`)}</td>)}</tr>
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
export function MarkdownTable({ label = 'Table', lines, download, children }: { label?: string; lines?: { 'data-line-start': number; 'data-line-end': number }; download?: TableDownloadButton; children: ReactNode }) {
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
      <div ref={frame} className="markdown-table" role="region" aria-label={label} tabIndex={0} aria-describedby={overflowing ? cueID : undefined} {...lines}>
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

// markdownBlocks is Markdown's blocks alone, for text that joins blocks already on the page.
export function markdownBlocks(source: string, shift: number): ReactNode[] {
  return parseBlocks(source.split('\n'), 1, 0).map((block, index) => renderBlock(block, index, shift));
}

// headingTag is the element for a heading level moved down by shift levels.
export const headingTag = (level: number, shift: number) => headingTags[Math.min(level + shift, 6) - 1];

// shift moves every heading down that many levels, so a page with its own title keeps one h1.
// skipTitle hides a first level-1 heading with that text, since the page already shows it as its title.
// breaks keeps each line break inside a paragraph, for text such as an agent's reply that is often written as
// short plain lines; without it, lines next to each other join into one paragraph, as Markdown does.
// tableDownload adds a Download as CSV button under each table; only a saved page view passes it.
// around puts something beside each block, such as a note.
export function Markdown({ source, shift = 0, skipTitle, breaks = false, tableDownload, around }: { source: string; shift?: number; skipTitle?: string; breaks?: boolean; tableDownload?: TableDownload; around?: Around }) {
  const lines = source.split('\n').map((line) => line.replace(/\r$/, ''));
  const blocks = parseBlocks(lines, 1, 0, breaks);
  const first = blocks[0];
  const shown = skipTitle !== undefined && first?.kind === 'heading' && first.level === 1 && first.text === skipTitle.trim() ? blocks.slice(1) : blocks;
  const tables = tableDownload ? { download: tableDownload, count: countTables(shown), next: 0 } : undefined;
  return <div className="markdown" onClickCapture={event => {
    const selection = window.getSelection();
    if (event.detail && event.target instanceof Element && event.target.closest('a') && selection && !selection.isCollapsed && selection.containsNode(event.target, true)) event.preventDefault();
  }}>{shown.map((block, index) => {
    const drawn = renderBlock(block, index, shift, tables, around);
    return around && block.kind !== 'list' ? <Fragment key={`block-${index}`}>{around(block.start, drawn)}</Fragment> : drawn;
  })}</div>;
}
