import { useEffect, useId, useMemo, useRef, useState, useSyncExternalStore, type KeyboardEvent, type MouseEvent } from 'react';
import { loadLineNotes, saveLineNotes, type LineNote } from './draft-storage';
import { IconButton } from './icons';
import { useLayer } from './layer';
import { requestStatus } from './status';
import type { Job } from './request-review';
import type { Thread } from './thread-card';
import './line-notes.css';

// Notes on lines of a result's diff. They wait in this tab, like the comment draft, until Send back sends them as part of one message.

const listeners = new Set<() => void>();
const subscribe = (listener: () => void) => {
  listeners.add(listener);
  return () => void listeners.delete(listener);
};

function save(threadID: string, notes: LineNote[]) {
  saveLineNotes(threadID, notes);
  listeners.forEach((listener) => listener());
}

type Line = Omit<LineNote, 'note'>;
const sameLine = (a: Line, b: Line) => a.jobID === b.jobID && a.path === b.path && a.side === b.side && a.line === b.line;

function writeNote(threadID: string, line: Line, note: string) {
  const { jobID, path, side, line: number, text } = line;
  const next = { jobID, path, side, line: number, text, note };
  const notes = loadLineNotes(threadID);
  save(threadID, notes.some((row) => sameLine(row, line)) ? notes.map((row) => (sameLine(row, line) ? next : row)) : [...notes, next]);
}

const removeNote = (threadID: string, line: Line) => save(threadID, loadLineNotes(threadID).filter((row) => !sameLine(row, line)));

// A note can be blank only while its box is open.
const useStoredNotes = (threadID: string) => useSyncExternalStore(subscribe, () => loadLineNotes(threadID));

export function useLineNotes(threadID: string) {
  const stored = useStoredNotes(threadID);
  return useMemo(() => stored.filter((row) => row.note.trim()), [stored]);
}

// clearSentNotes keeps a note that was changed while the message was on its way.
export const clearSentNotes = (threadID: string, sent: LineNote[]) => save(threadID, loadLineNotes(threadID).filter((row) => !sent.includes(row)));

// canSendBack is true when a comment from this person starts a follow-up on the result, which is when notes can go along.
export const canSendBack = (thread: Thread, jobs: Job[], readOnly: boolean) =>
  !readOnly && thread.mine !== false && requestStatus(thread).key !== 'done' && !!jobs.length &&
  !jobs.at(-1)!.awaiting_answer && !jobs.some((job) => job.status === 'running' || job.status === 'queued');

export const lineName = ({ side, line }: Pick<Line, 'side' | 'line'>) => (side === 'old' ? `removed line ${line}` : `line ${line}`);
const countNotes = (count: number) => (count === 1 ? '1 note on a line' : `${count} notes on lines`);

// inlineCode quotes text as Markdown code. Its marks are longer than any run of backticks inside, so the text cannot end the quote.
function inlineCode(text: string) {
  const marks = '`'.repeat(Math.max(0, ...(text.match(/`+/g) ?? []).map((run) => run.length)) + 1);
  const space = /^`|`$/.test(text) ? ' ' : '';
  return marks + space + text + space + marks;
}

// onResult says whether the note's line is part of a result on screen now, and not of one a newer run replaced.
const onResult = (note: Line, jobs: Job[]) => jobs.some((job) => job.id === note.jobID && job.changes?.some((file) => file.path === note.path && file.preview));

// messageWithNotes is what Send back sends: the typed text, then one Markdown entry for each note.
export function messageWithNotes(typed: string, notes: LineNote[], jobs: Job[]) {
  if (!notes.length) return typed.trim();
  const ordered = [...notes].sort((a, b) => (a.path === b.path ? a.line - b.line : a.path < b.path ? -1 : 1));
  const entries = ordered.map((row) => {
    const where = `${inlineCode(row.path)}, ${lineName(row)}${onResult(row, jobs) ? '' : ' of an earlier result'}`;
    const quoted = row.text.trim() ? inlineCode(row.text) : '(empty line)';
    return `- ${where}: ${quoted}\n${row.note.trim().split('\n').map((text) => (text ? '  ' + text : '')).join('\n')}`;
  });
  return [typed.trim(), 'Notes on lines of the change:', entries.join('\n')].filter(Boolean).join('\n\n');
}

export type DiffLine = { kind: 'hunk' | 'marker' | 'added' | 'deleted' | 'context'; text: string; side?: 'new' | 'old'; line?: number };

// diffLines numbers the lines of a recorded diff: an added or unchanged line by the new file, a removed line by the old one.
export function diffLines(preview: string): DiffLine[] {
  let old = 0;
  let next = 0;
  let numbered = false;
  return preview.replace(/\n$/, '').split('\n').map((raw): DiffLine => {
    const hunk = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/.exec(raw);
    if (hunk) {
      old = Number(hunk[1]);
      next = Number(hunk[2]);
      numbered = true;
      return { kind: 'hunk', text: `Starting at line ${Math.max(1, next)}` };
    }
    // Git's "\ No newline at end of file" marker; other text after "\" is kept as sent.
    if (raw.startsWith('\\')) return { kind: 'marker', text: raw === '\\ No newline at end of file' ? 'The file has no line break at the end.' : raw.slice(1).trim() };
    const kind = raw.startsWith('+') ? 'added' : raw.startsWith('-') ? 'deleted' : 'context';
    // A CRLF file keeps its carriage return in the diff; it is not part of what the line says.
    const text = raw.slice(1).replace(/\r$/, '');
    if (!numbered) return { kind, text };
    if (kind === 'deleted') return { kind, text, side: 'old', line: old++ };
    if (kind === 'context') old++;
    return { kind, text, side: 'new', line: next++ };
  });
}

// NoteBox saves on every key, so there is nothing to lose when it closes. A note left blank is dropped.
function NoteBox({ threadID, line, name, note, close }: { threadID: string; line: Line; name: string; note: string; close: () => void }) {
  const box = useRef<HTMLDivElement>(null);
  const id = useId();
  const [text, setText] = useState(note);
  useLayer(box, true, { close, leaveFocus: () => true });
  useEffect(() => {
    const opened = box.current;
    opened?.scrollIntoView({ block: 'nearest' });
    return () => {
      const row = loadLineNotes(threadID).find((stored) => sameLine(stored, line));
      if (row && !row.note.trim()) removeNote(threadID, line);
    };
    // The box is for one line for as long as it is open.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);
  return (
    <div ref={box} className="line-note-box">
      <label htmlFor={id}>Note on {name}</label>
      <textarea
        id={id}
        rows={2}
        value={text}
        onChange={(event) => {
          setText(event.target.value);
          writeNote(threadID, line, event.target.value);
        }}
        onKeyDown={(event) => {
          if (event.key !== 'Enter' || !(event.metaKey || event.ctrlKey) || event.nativeEvent.isComposing) return;
          event.preventDefault();
          close();
        }}
      />
      <div className="line-note-actions">
        <button type="button" className="secondary" onClick={close}>Done</button>
        {text.trim() && <IconButton icon="trash" label="Remove note" onClick={() => { removeNote(threadID, line); close(); }} />}
      </div>
    </div>
  );
}

function NoteCard({ threadID, note, name, unsent = false, edit, removed }: { threadID: string; note: LineNote; name: string; unsent?: boolean; edit: () => void; removed: () => void }) {
  return (
    <div className="line-note">
      <div>
        <p>{note.note.trim()}</p>
        {unsent && <p className="line-note-state">Not sent yet</p>}
      </div>
      <IconButton icon="edit" label={`Edit the note on ${name}`} onClick={edit} />
      <IconButton icon="trash" label={`Remove the note on ${name}`} onClick={() => { removeNote(threadID, note); removed(); }} />
    </div>
  );
}

// NoteScope ties a diff to the ticket and run its notes belong to. A diff without one, such as an onlooker's, shows no notes and no controls.
export type NoteScope = { threadID: string; jobID: string; canAdd: boolean };

// NotePlaces puts the notes of a file that is drawn as a page. stops are the first lines of its blocks, in page order, owner is the
// stop whose block shows each line's notes, and name says what a note is on, because a page shows no line numbers.
export type NotePlaces = { stops: number[]; owner: number[]; name: (line: Pick<Line, 'side' | 'line' | 'text'>) => string };

// useNoteRows adds notes to one file's change. The file has one Tab stop: the arrow keys, Home and End move between its lines, or its blocks.
export function useNoteRows(path: string, lines: DiffLine[], scope?: NoteScope, places?: NotePlaces) {
  const name = places?.name ?? lineName;
  const notes = useStoredNotes(scope?.threadID ?? '');
  const rows = useRef<HTMLDivElement>(null);
  const [editing, setEditing] = useState<number>();
  const [current, setCurrent] = useState<number>();
  const stops = places?.stops ?? lines.flatMap((line, index) => (line.line === undefined ? [] : [index]));
  const stopOf = (index: number) => places?.owner[index] ?? index;
  const active = current ?? stops[0];
  const at = (index: number): Line | undefined => {
    const { side, line, text } = lines[index];
    return scope && side && line !== undefined ? { jobID: scope.jobID, path, side, line, text } : undefined;
  };
  const button = (index: number) => rows.current?.querySelector<HTMLButtonElement>(`[data-line-index="${index}"]`);
  const focusLine = (index: number) => requestAnimationFrame(() => button(stopOf(index))?.focus());
  function open(index: number) {
    setCurrent(stopOf(index));
    setEditing(index);
  }

  function onKeyDown(event: KeyboardEvent) {
    const from = stops.findIndex((index) => button(index) === event.target);
    const to = { ArrowDown: from + 1, ArrowUp: from - 1, Home: 0, End: stops.length - 1 }[event.key];
    if (from < 0 || to === undefined || event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
    event.preventDefault();
    const index = stops[Math.max(0, Math.min(stops.length - 1, to))];
    setCurrent(index);
    button(index)?.focus();
  }
  // Touch has no hover, so a tap on the line opens the box. A tap that ends a text selection does not.
  function tap(event: MouseEvent, index: number) {
    const touch = (event.nativeEvent as PointerEvent).pointerType === 'touch' || matchMedia('(hover: none)').matches;
    if (!scope?.canAdd || !at(index) || !touch || (event.target as Element).closest('button, a') || getSelection()?.toString()) return;
    open(index);
  }

  function control(index: number) {
    const line = at(index);
    if (!scope?.canAdd || !line) return null;
    const noted = notes.some((row) => sameLine(row, line));
    return (
      <IconButton
        icon={noted ? 'edit' : 'plus'}
        label={noted ? `Edit the note on ${name(line)}` : `Add a note to ${name(line)}`}
        className="line-note-add"
        data-line-index={index}
        data-noted={noted || undefined}
        tabIndex={index === active ? 0 : -1}
        onFocus={() => setCurrent(index)}
        onClick={() => open(index)}
      />
    );
  }
  function noteAt(index: number) {
    const line = at(index);
    if (!scope || !line) return null;
    const note = notes.find((row) => sameLine(row, line));
    if (editing === index)
      return <NoteBox key={index} threadID={scope.threadID} line={line} name={name(line)} note={note?.note ?? ''} close={() => { setEditing(undefined); focusLine(index); }} />;
    return note?.note.trim() ? <NoteCard key={index} threadID={scope.threadID} note={note} name={name(line)} unsent edit={() => open(index)} removed={() => focusLine(index)} /> : null;
  }
  // A block shows the notes on every line of it, so a note written in one view is there in the other.
  const noted = places && lines.flatMap((_, index) => (index === editing || notes.some((row) => at(index) && sameLine(row, at(index)!)) ? [index] : []));
  const under = (stop: number) => (noted ? noted.filter((index) => stopOf(index) === stop).map(noteAt) : noteAt(stop));
  return { rows, onKeyDown, tap, control, under };
}

type NotesToSendProps = { threadID: string; notes: LineNote[]; jobs: Job[]; going: boolean; closed: boolean; length: number };

// NotesToSend says beside Send back what does not go along, and keeps the notes whose result a newer run replaced.
export function NotesToSend({ threadID, notes, jobs, going, closed, length }: NotesToSendProps) {
  const stored = useStoredNotes(threadID);
  const [editing, setEditing] = useState<Line>();
  const list = useRef<HTMLDivElement>(null);
  const old = stored.filter((row) => !onResult(row, jobs));
  const refocus = () => requestAnimationFrame(() => (list.current ?? document.getElementById('thread-comment'))?.focus());
  if (!notes.length && !old.length) return null;
  const one = notes.length === 1;
  return (
    <>
      {!!old.length && (
        <div ref={list} className="old-line-notes" role="group" aria-label="Unsent notes on an earlier result" tabIndex={-1}>
          <p className="muted">Unsent notes on an earlier result</p>
          {old.map((row) => (
            <div key={[row.jobID, row.path, row.side, row.line].join('\n')} className="old-line-note">
              <p><code>{row.path}</code>, {lineName(row)}</p>
              <pre>{row.text.trim() ? row.text : '(empty line)'}</pre>
              {editing && sameLine(editing, row)
                ? <NoteBox threadID={threadID} line={row} name={lineName(row)} note={row.note} close={() => { setEditing(undefined); refocus(); }} />
                : <NoteCard threadID={threadID} note={row} name={lineName(row)} edit={() => setEditing(row)} removed={refocus} />}
            </div>
          ))}
        </div>
      )}
      {!!notes.length && length > 4000 && going ? (
        <p className="error notes-going">
          The message is {length.toLocaleString('en')} characters with {one ? 'your note' : 'your notes'}. The most is 4,000, so shorten it by {(length - 4000).toLocaleString('en')} to send it.
        </p>
      ) : !!notes.length && !going && (
        <p className="muted notes-going">
          {countNotes(notes.length)} {one ? 'is' : 'are'} not sent.{!closed && ` You can send ${one ? 'it' : 'them'} when you can send the result back.`}
        </p>
      )}
    </>
  );
}
