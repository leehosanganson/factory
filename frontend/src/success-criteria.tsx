import { useEffect, useLayoutEffect, useRef, useState } from 'react';
import { announce, useAnnounce } from './announcer';
import { api, type ApiError } from './api';
import { longPress, slotAt, swallowClick } from './board-move';
import { Face } from './face';
import { IconButton } from './icons';
import { useLayer } from './layer';
import { criteriaError, criteriaLimit, criterionLines, position, type Criterion, type CriterionChange, type Place } from './ticket-criteria';
import './success-criteria.css';

type Draft = { original?: Criterion; text: string };
type Write = { remove: Criterion } | { text: string; place: Place } | { row: Criterion; place: Place } | { row: Criterion; patch: { checked: boolean } | { text: string } };

function Checker({ row }: { row: Criterion }) {
  const by = row.checked_by;
  if (!by || !row.checked_at) return null;
  const label = `Checked by ${by.name || by.id}, ${new Date(row.checked_at).toLocaleString()}`;
  return <span className="criterion-by" role="img" title={label} aria-label={label}><Face name={by.name || by.id} agent={by.kind === 'agent'} captioned/></span>;
}

export function useCriteria(id: string, rows: Criterion[], editable: boolean, csrf: string, changed: (id: string, change?: CriterionChange) => Promise<boolean>) {
  const [draft, setDraft] = useState<Draft>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [undo, setUndo] = useState<{ row: Criterion; next?: string }>();
  const [away, setAway] = useState(false);
  const [unsupported, setUnsupported] = useState(false);
  const [moving, setMoving] = useState<string>();
  const stopPress = useRef<() => void>(undefined);
  useEffect(() => () => stopPress.current?.(), []);
  const [drop, setDrop] = useState<number>();
  const list = useRef<HTMLElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const undoButton = useRef<HTMLButtonElement>(null);
  const editor = useRef<HTMLLIElement>(null);
  const field = useRef<HTMLTextAreaElement>(null);
  const original = draft?.original;
  const current = original && rows.find(row => row.id === original.id);
  const removed = original && !current;
  const full = rows.length >= criteriaLimit;
  const count = rows.filter(row => row.checked).length;
  const progress = `${count} of ${rows.length}`;
  const message = removed ? 'Removed elsewhere. Save as new.' : error;
  useAnnounce(message, 'assertive');
  const refocus = useRef(false);
  useLayer(editor, !!draft, { initialFocus: 'field', close: cancel, leaveFocus: () => true });
  useLayoutEffect(() => {
    if (!draft && refocus.current) {
      refocus.current = false;
      (list.current ?? trigger.current)?.focus({ preventScroll: true });
    }
  }, [draft]);
  const hasRows = rows.length > 0;
  useEffect(() => {
    const node = list.current;
    if (!node || !hasRows) return;
    const root = node.closest('.request-peek');
    const header = root?.querySelector('.peek-actions') ?? document.querySelector('.request-top');
    const observer = new IntersectionObserver(([entry]) => setAway(!entry.isIntersecting), {
      root, rootMargin: `-${header?.clientHeight ?? 0}px 0px 0px`,
    });
    observer.observe(node);
    return () => observer.disconnect();
  }, [hasRows]);
  useEffect(() => {
    if (!undo) return;
    if (document.activeElement === document.body) undoButton.current?.focus({ preventScroll: true });
    const timer = window.setTimeout(() => {
      if (document.activeElement === undoButton.current) (list.current ?? trigger.current)?.focus({ preventScroll: true });
      setUndo(undefined);
    }, 10000);
    return () => window.clearTimeout(timer);
  }, [undo]);

  function cancel() {
    if (busy) return;
    setError('');
    refocus.current = true;
    setDraft(undefined);
  }

  async function write(action: Write) {
    const row = 'remove' in action ? action.remove : 'row' in action ? action.row : undefined;
    const path = `/v1/threads/${encodeURIComponent(id)}/criteria` + (row ? '/' + encodeURIComponent(row.id) : '') + ('row' in action && 'place' in action ? '/position' : '');
    const body = 'remove' in action ? undefined : 'patch' in action ? action.patch : 'text' in action ? { text: action.text, ...action.place } : action.place;
    const headers = new Headers();
    if (body) headers.set('Content-Type', 'application/json');
    if (row) headers.set('If-Match', `"${row.revision}"`);
    setBusy(true);
    setError('');
    try {
      const line = await api<Criterion>(path, { method: !row ? 'POST' : body ? 'PUT' : 'DELETE', headers, body: JSON.stringify(body), signal: AbortSignal.timeout(15000) }, csrf);
      if ('remove' in action) {
        setUndo({ row: action.remove, next: rows[rows.indexOf(action.remove) + 1]?.id });
        void changed(id, { remove: action.remove.id });
        announce('Criterion removed. Undo available.');
      } else {
        void changed(id, { line, place: 'place' in action ? action.place : undefined });
        announce('place' in action && row ? 'Criterion moved.' : 'Criterion saved.');
      }
      return true;
    } catch (reason) {
      const failure = reason as ApiError;
      const latest = failure.current as Criterion | undefined;
      if (failure.status === 409 && failure.code === 'revision_conflict' && latest && latest.id === row?.id) {
        setError(`Changed elsewhere: ${latest.text}. Check and try again.`);
        setDraft(value => value?.original?.id === latest.id ? { ...value, original: latest } : value);
        void changed(id, { line: latest });
      } else {
        if (!row && failure.status === 404 && !failure.code) setUnsupported(true);
        setError('Could not save. Try again.');
        void changed(id);
      }
      return false;
    } finally {
      setBusy(false);
    }
  }

  async function save(text: string) {
    if (busy) return;
    const lines = criterionLines(text);
    if (!lines.length) return cancel();
    const issue = criteriaError(lines, rows.length - Number(!!current));
    if (issue) { setError(issue); return; }
    const size = rows.length + lines.length - Number(!!current);
    if (original && current) {
      if (!await write({ row: original, patch: { text: lines[0] } })) return;
      lines.shift();
    }
    while (lines.length) {
      setDraft({ text: lines.join('\n') });
      if (!await write({ text: lines[0], place: {} })) return;
      lines.shift();
    }
    if (size >= criteriaLimit) cancel();
    else {
      setDraft({ text: '' });
      requestAnimationFrame(() => {
        if (editor.current?.contains(document.activeElement)) {
          field.current?.focus();
          field.current?.scrollIntoView({ block: 'nearest' });
        }
      });
    }
  }

  function move(from: number, to: number) {
    setMoving(undefined);
    const place = position(rows, from, to);
    if (place && !busy) void write({ row: rows[from], place });
  }
  function begin(row?: Criterion) {
    if (busy || draft) return;
    setError('');
    setMoving(undefined);
    setDraft({ original: row, text: row?.text ?? '' });
  }
  const add = editable && !unsupported && !draft && !full && <IconButton ref={trigger} icon={hasRows ? 'plus' : 'checklist'} label={hasRows ? 'Add criterion' : 'Add success criteria'} onClick={() => begin()}/>;
  const input = draft && <li key="editor" ref={editor} className="criterion-input">
    <textarea aria-label="Criterion" ref={field} rows={1} readOnly={busy} value={draft.text} aria-describedby={message ? 'criterion-message' : undefined} aria-invalid={!!message}
      onChange={event => setDraft({ ...draft, text: event.target.value })}
      onPaste={event => {
        const value = event.clipboardData.getData('text');
        if (busy || criterionLines(value).length < 2) return;
        event.preventDefault();
        const { selectionStart, selectionEnd } = event.currentTarget;
        const text = draft.text.slice(0, selectionStart) + value + draft.text.slice(selectionEnd);
        setDraft({ ...draft, text });
        void save(text);
      }} onKeyDown={event => {
        if (event.nativeEvent.isComposing) return;
        if (event.key === 'Enter') { event.preventDefault(); void save(draft.text); }
        if (event.key === 'Backspace' && !draft.text && !original) cancel();
      }}/>
    <IconButton icon="check" label="Save criterion" disabled={busy} onClick={() => void save(draft.text)}/>
    <IconButton icon="close" label="Cancel edit" disabled={busy} onClick={cancel}/>
  </li>;
  const items = rows.map((row, index) => {
    if (row.id === original?.id) return input;
    return <li key={row.id} data-line="" data-checked={row.checked} data-before={drop === index || undefined} data-after={drop === rows.length && index === rows.length - 1 || undefined}
      onKeyDown={event => {
        if (!editable || !event.altKey || !['ArrowUp', 'ArrowDown'].includes(event.key)) return;
        event.preventDefault();
        move(index, index + (event.key === 'ArrowUp' ? -1 : 1));
      }}>
      <label><input type="checkbox" checked={row.checked} disabled={!editable} aria-disabled={busy} aria-label={row.text}
        onChange={() => { if (!busy) void write({ row, patch: { checked: !row.checked } }); }}/></label>
      {editable ? <button type="button" className="criterion-text quiet" aria-disabled={!!draft || busy} aria-keyshortcuts="Alt+ArrowUp Alt+ArrowDown" onClick={() => begin(row)}
        onPointerDown={event => {
          if (event.button !== 0 || busy || draft || rows.length < 2) return;
          if (event.pointerType !== 'mouse') {
            stopPress.current?.();
            stopPress.current = longPress(event, () => setMoving(row.id));
            return;
          }
          const target = event.currentTarget;
          const cards = Array.from(list.current!.querySelectorAll<HTMLElement>('[data-line]'));
          const start = event.clientY;
          let slot: number | undefined;
          target.setPointerCapture(event.pointerId);
          target.onpointermove = next => {
            if (slot === undefined && Math.abs(next.clientY - start) < 6) return;
            slot = slotAt(cards, next.clientX, next.clientY);
            setDrop(slot);
          };
          target.onpointerup = () => {
            if (slot === undefined) return;
            swallowClick(false);
            move(index, slot > index ? slot - 1 : slot);
          };
          target.onlostpointercapture = () => {
            target.onpointermove = target.onpointerup = target.onlostpointercapture = null;
            setDrop(undefined);
          };
        }} onContextMenu={event => event.preventDefault()}>{row.text}</button> : <span className="criterion-text">{row.text}</span>}
      <Checker row={row}/>
      {editable && (moving === row.id ? <>
        {index > 0 && <IconButton icon="moveUp" label="Move up" onClick={() => move(index, index - 1)}/>}
        {index + 1 < rows.length && <IconButton icon="moveDown" label="Move down" onClick={() => move(index, index + 1)}/>}
        <IconButton icon="close" label="Cancel move" onClick={() => setMoving(undefined)}/>
      </> : <IconButton icon="close" label={`Remove ${row.text}`} aria-disabled={busy} onClick={() => { if (!busy) void write({ remove: row }); }}/>)}
    </li>;
  });
  if (!current && input) items.push(input);
  const section = <>
    {(hasRows || draft) && <section className="success-criteria" aria-label="Success criteria" tabIndex={-1} ref={list} aria-busy={busy}>
      <div className="criteria-heading"><h3>Success criteria</h3>{hasRows && !away && <small>{progress}</small>}{hasRows && add}</div>
      <ul>{items}</ul>
    </section>}
    {message && <div id="criterion-message" className="discussion-error" data-message="error">{message}</div>}
    {undo && !full && <div className="made-undo" data-message="note">Criterion removed.<button ref={undoButton} type="button" className="quiet" aria-disabled={busy} onClick={async () => {
      if (busy) return;
      const place = rows.some(row => row.id === undo.next) ? { above: undo.next } : {};
      if (await write({ text: undo.row.text, place })) {
        setUndo(undefined);
        if (document.activeElement === undoButton.current) list.current?.focus({ preventScroll: true });
      }
    }}>Undo</button></div>}
  </>;
  const jump = hasRows && <a className="criteria-jump" hidden={!away} href="#success-criteria" onClick={event => {
    event.preventDefault();
    list.current?.focus({ preventScroll: true });
    list.current?.scrollIntoView({ block: 'start' });
  }}>{away && progress}</a>;
  return { section, jump, trigger: !hasRows && add };
}
