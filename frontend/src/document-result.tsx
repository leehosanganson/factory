import { Fragment, useEffect, useId, useMemo, useState, type ReactNode, type RefObject } from 'react';
import { changedParts, type DocumentPart } from './document-parts';
import { IconButton } from './icons';
import { diffLines, lineName, useNoteRows, type DiffLine, type NotePlaces, type NoteScope } from './line-notes';
import { blockStarts, Markdown, plainInline } from './markdown';
import { PageChange } from './page-change-view';
import type { ChangedFile } from './request-review';
import { showWhole } from './whole-documents';
import './document-result.css';

// A document an agent wrote, drawn as a page in the ticket's result. Its text is not trusted, so only the notebook renderer draws it.

export const isDocument = (file: ChangedFile) => !!file.preview && /\.(md|markdown)$/i.test(file.path);
const isNew = (preview = '') => /^@@ -0,0 /.test(preview);
export const isRemovedDocument = (file: ChangedFile) => isDocument(file) && /^@@ -\S+ \+0,0 @@/.test(file.preview ?? '');

// A file past either limit is too much to draw at once, so its recorded start stays.
const mostCharacters = 100_000, mostLines = 2000;

// useFileLines is a file's recorded lines. For a new document whose record was cut short, it reads the finished file of a run that kept
// its files, once place is on screen. cut is true while something is still missing.
export function useFileLines(file: ChangedFile, place: RefObject<HTMLElement | null>, jobID?: string) {
  const [finished, setFinished] = useState<{ address: string; text: string }>();
  const { path, preview = '', preview_truncated: short } = file;
  const address = jobID && short && isDocument(file) && isNew(preview) ? `/ui/api/v1/jobs/${encodeURIComponent(jobID)}/files?path=${encodeURIComponent(path)}` : '';
  // A newer run of the ticket has its own file.
  const whole = finished?.address === address ? finished.text : undefined;
  useEffect(() => {
    if (!address || !place.current) return;
    const controller = new AbortController();
    async function read() {
      const response = await fetch(address, { credentials: 'same-origin', cache: 'no-store', signal: controller.signal });
      const text = response.ok ? await response.text() : '';
      const lines = text.replace(/\n$/, '').split('\n');
      if (!text || text.length > mostCharacters || lines.length > mostLines || controller.signal.aborted) return;
      setFinished({ address, text: '@@ -0,0 +1 @@\n' + lines.map((line) => '+' + line).join('\n') + (text.endsWith('\n') ? '' : '\n\\ No newline at end of file') });
    }
    const seen = new IntersectionObserver((entries) => {
      if (!entries.some((entry) => entry.isIntersecting)) return;
      seen.disconnect();
      // Without the file, the page keeps saying that the rest is not shown.
      read().catch(() => undefined);
    });
    seen.observe(place.current);
    return () => { seen.disconnect(); controller.abort(); };
  }, [address, place]);
  const isWhole = whole !== undefined;
  useEffect(() => (isWhole && jobID ? showWhole(jobID, path) : undefined), [isWhole, jobID, path]);
  const lines = useMemo(() => diffLines(whole ?? preview), [whole, preview]);
  return { lines, cut: !!short && !isWhole };
}

type Parts = { page: string } | { changes: DocumentPart[] };

// documentParts is what the page draws: a new document's text, or the changed parts of an earlier one. It is undefined when only the lines can show the change.
export function documentParts(file: ChangedFile, lines: DiffLine[]): Parts | undefined {
  if (!isDocument(file)) return undefined;
  // The first line of a new document's text is the recorded line with index 1, after the head of its part.
  if (isNew(file.preview)) return { page: lines.filter(({ kind }) => kind === 'added').map(({ text }) => text).join('\n') };
  const changes = changedParts(lines);
  return changes && { changes };
}

export function ViewSwitch({ place, path, asLines, choose }: { place: RefObject<HTMLDivElement | null>; path: string; asLines: boolean; choose: (lines: boolean) => void }) {
  return (
    <div ref={place} className="view-switch" role="group" aria-label={`View of ${path}`}>
      <IconButton icon="page" label="Document" aria-pressed={!asLines} onClick={() => choose(false)} />
      <IconButton icon="diff" label="Lines" aria-pressed={asLines} onClick={() => choose(true)} />
    </div>
  );
}

// blockName names a note by the words it is on. A line without words of its own, such as a table's, keeps its number.
function blockName(line: Parameters<NotePlaces['name']>[0]) {
  const words = [...plainInline(line.text.replace(/^\s*(?:(?:[>*+-]|#{1,6}|\d{1,9}[.)])\s+)*(?:\[[ xX]\]\s+)?/, '')).trim()];
  if (/^\s*(?:\||`{3}|~{3})/.test(line.text) || !words.some((letter) => /[\p{L}\p{N}]/u.test(letter))) return lineName(line);
  const start = words.length > 40 ? words.slice(0, 40).join('').replace(/\s+\S*$/, '') + '…' : words.join('');
  return `${line.side === 'old' ? 'removed ' : ''}“${start}”`;
}

// notePlaces gives every line to the block that draws it. A line no block draws, such as an empty one, goes with the block before it.
// When there is no block at all, the first line stands for the page.
function notePlaces(lines: DiffLine[], parts: Parts): NotePlaces {
  const blocks = 'page' in parts ? blockStarts(parts.page).map((stop) => ({ stop, lines: [stop] })) : parts.changes.flatMap((part) => ('gap' in part || part.stop === undefined ? [] : [{ stop: part.stop, lines: part.lines }]));
  const owner: number[] = [];
  for (const { stop, lines: own } of blocks) for (const index of own) owner[index] = stop;
  let last = blocks[0]?.stop ?? 0;
  for (const index of lines.keys()) last = owner[index] ??= last;
  return { stops: blocks.map(({ stop }) => stop), owner, name: blockName };
}

// The ticket's own headings end at level 3.
const headingShift = 3;

export function DocumentPreview({ file, lines, parts, cut, notes }: { file: ChangedFile; lines: DiffLine[]; parts: Parts; cut: boolean; notes?: NoteScope }) {
  const hint = useId();
  const places = useMemo(() => notePlaces(lines, parts), [lines, parts]);
  const { rows, onKeyDown, tap, control, under } = useNoteRows(file.path, lines, notes, places);
  const block = (stop: number, drawn: ReactNode) => (
    <>
      <div className="document-block" onClick={(event) => tap(event, stop)}>{drawn}{control(stop)}</div>
      {under(stop)}
    </>
  );
  return (
    <div ref={rows} className="document-result" data-notes={notes?.canAdd || undefined} role="group" aria-label={`Change to ${file.path}`} aria-describedby={notes?.canAdd ? hint : undefined} onKeyDown={onKeyDown}>
      {notes?.canAdd && <span id={hint} className="visually-hidden">To add a note, move between paragraphs with the arrow keys and press Enter.</span>}
      {'page' in parts ? <Markdown source={parts.page} shift={headingShift} around={block} /> : (
        <div className="markdown page-changes">
          {parts.changes.map((part, index) => 'gap' in part
            ? <div key={index} className="diff-hunk" data-gap><span className="visually-hidden">{part.gap}</span></div>
            : <Fragment key={index}>{part.stop === undefined ? <PageChange change={part.change} shift={headingShift} /> : block(part.stop, <PageChange change={part.change} shift={headingShift} />)}</Fragment>)}
        </div>
      )}
      {!places.stops.length && under(0)}
      {cut && <div className="diff-marker">The rest of this file's change is not shown here.</div>}
    </div>
  );
}
