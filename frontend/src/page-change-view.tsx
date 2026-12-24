import { Fragment, type ReactNode } from 'react';
import { headingTag, markdownBlocks, MarkdownTable, renderInline, takeTask } from './markdown';
import { cellClass } from './markdown-lines';
import { listLine, type Change, type Piece, type TableChange } from './page-changes';

// How one changed part of a page is drawn, in a page's History and in an agent's result. shift moves its headings down that many levels.

// ListItem is one list item on its own, with its own number and depth.
function ListItem({ mark, children }: { mark: string; children: ReactNode }) {
  const [, indent, sign] = /^([ \t]*)(\S+)/.exec(mark)!;
  const depth = Math.min(Math.floor(indent.replace(/\t/g, '    ').length / 2), 5);
  const style = depth ? { marginInlineStart: depth * 22 } : undefined;
  return /^\d/.test(sign) ? <ol start={parseInt(sign, 10)} style={style}><li>{children}</li></ol> : <ul style={style}><li>{children}</li></ul>;
}

// SameBlock is a block that did not change, drawn as the page draws it.
export function SameBlock({ text, shift }: { text: string; shift: number }) {
  const mark = listLine.exec(text)?.[0];
  if (mark) {
    const { task, rest } = takeTask(text.slice(mark.length).trim());
    return <ListItem mark={mark}>{task}{renderInline(rest, 'item')}</ListItem>;
  }
  return <>{markdownBlocks(text, shift)}</>;
}

// Marks draws added and removed text as tracked changes. The space around a mark stays plain.
function Marks({ pieces }: { pieces: Piece[] }) {
  return <>{pieces.map(({ kind, text }, i) => {
    if (kind === 'same') return text.includes('![') ? renderInline(text, String(i)) : text;
    const Tag = kind === 'added' ? 'ins' : 'del';
    const words = text.trim() || text;
    const at = text.indexOf(words);
    const before = i > 0 && pieces[i - 1].kind === 'removed' ? pieces[i - 1].text : '';
    const apart = kind === 'added' && !!before && !/\s$/.test(before) && !/^\s/.test(text);
    return <Fragment key={i}>
      {text.slice(0, at)}
      <Tag className={apart ? 'apart' : undefined}><span className="sr-only">{kind === 'added' ? 'Added: ' : 'Removed: '}</span>{words.includes('![') ? renderInline(words, String(i)) : words}</Tag>
      {text.slice(at + words.length)}
    </Fragment>;
  })}</>;
}

function EditedBlock({ pieces, shift }: { pieces: Piece[]; shift: number }) {
  const [first, ...rest] = pieces;
  // A text that came or went, or that starts the same, can be a heading or a list item.
  const text = rest.length === 0 || first.kind === 'same' ? first.text : '';
  const heading = /^[ \t]{0,3}(#{1,6})[ \t]+/.exec(text);
  const mark = heading?.[0] ?? listLine.exec(text)?.[0];
  if (!mark) return <p className="edited-text"><Marks pieces={pieces} /></p>;
  const words = text.slice(mark.length);
  const draw = (start: string) => <Marks pieces={[{ ...first, text: start }, ...rest]} />;
  if (!heading) {
    const { task, rest: start } = takeTask(words);
    return <ListItem mark={mark}>{task}{draw(start)}</ListItem>;
  }
  const Tag = headingTag(heading[1].length, shift);
  return <Tag>{draw(words)}</Tag>;
}

// ChangedTable is one table with its changed columns, rows and cells marked. A table that came or went is marked throughout.
function ChangedTable({ align, columns, rows }: TableChange) {
  const [header, ...body] = rows;
  const label = header.kind === 'added' ? 'Added table' : header.kind === 'removed' ? 'Removed table' : 'Changed table';
  const looks = (pieces: Piece[], added = false) => [added && 'is-added', cellClass(pieces.map(({ text }) => text).join(' '))].filter(Boolean).join(' ') || undefined;
  const cell = (pieces: Piece[], key: string) => pieces.length === 1 && pieces[0].kind === 'same' ? renderInline(pieces[0].text, key) : <Marks pieces={pieces} />;
  return <MarkdownTable label={label}>
    <table>
      <thead><tr>{header.cells.map((pieces, column) => <th key={column} className={looks(pieces)} scope="col" style={{ textAlign: align[column] }}>{cell(pieces, `h${column}`)}</th>)}</tr></thead>
      <tbody>{body.map((row, i) => (
        <tr key={i} className={row.kind === 'added' ? 'is-added' : undefined}>{row.cells.map((pieces, column) => <td key={column} className={looks(pieces, columns[column] === 'added' && row.kind !== 'removed')} style={{ textAlign: align[column] }}>{cell(pieces, `${i}-${column}`)}</td>)}</tr>
      ))}</tbody>
    </table>
  </MarkdownTable>;
}

export function PageChange({ change, shift }: { change: Exclude<Change, { kind: 'hidden' }>; shift: number }) {
  switch (change.kind) {
    case 'spacing': return <p className="muted">{change.alone ? 'Only spacing or line breaks changed.' : 'Spacing or line breaks also changed.'}</p>;
    case 'alignment': return <p className="muted">The alignment of a table column changed.</p>;
    case 'edit': return <EditedBlock pieces={change.pieces} shift={shift} />;
    case 'table': return <ChangedTable {...change} />;
    case 'context': return <SameBlock text={change.text} shift={shift} />;
  }
}
