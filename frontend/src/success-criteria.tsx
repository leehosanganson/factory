import { useEffect, useLayoutEffect, useRef, useState, type PointerEvent as ReactPointerEvent } from 'react';
import { flushSync } from 'react-dom';
import { announce, useAnnounce } from './announcer';
import { api, type ApiError } from './api';
import { longPress, shiftsFor, slotAt, swallowClick } from './board-move';
import { Face } from './face';
import { Icon, IconButton } from './icons';
import { loadCriterionDraft, saveCriterionDraft, type CriterionDraft } from './draft-storage';
import { carrying, useLayer } from './layer';
import { caught, glide, Tracker } from './motion';
import { SlidingList } from './sliding';
import { criteriaError, criteriaLimit, criterionLines, position, type Criterion, type CriterionChange, type Place } from './ticket-criteria';
import { checkedCriteria, CriterionProof, type TicketStep } from './ticket-steps';
import './success-criteria.css';

type Write = { remove: Criterion } | { text: string; place: Place } | { row: Criterion; place: Place } | { row: Criterion; patch: { checked: boolean } | { text: string } };

function Checker({ row }: { row: Criterion }) {
  const by = row.checked_by;
  if (!by || !row.checked_at) return null;
  const label = `Checked by ${by.name || by.id}, ${new Date(row.checked_at).toLocaleString()}`;
  return <span className="criterion-by" role="img" title={label} aria-label={label}><Face name={by.name || by.id} agent={by.kind === 'agent'} captioned/></span>;
}

// CriteriaCount is the same mark wherever the list itself is not beside it.
export function CriteriaCount({ rows }: { rows: { checked: boolean }[] }) {
  return <><Icon name="checklist"/><span className="visually-hidden">Success criteria </span>{rows.filter(row => row.checked).length} of {rows.length}</>;
}

export function useCriteria(id: string, rows: Criterion[], editable: boolean, csrf: string, changed: (id: string, change?: CriterionChange) => Promise<boolean>, steps?: TicketStep[]) {
  const [draft, setDraft] = useState<CriterionDraft | undefined>(() => editable ? loadCriterionDraft(id) : undefined);
  // Words kept from an earlier visit wait without taking the focus, and Escape closes the ticket as usual.
  const [resumed, setResumed] = useState(!!draft);
  useEffect(() => saveCriterionDraft(id, draft), [id, draft]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [undo, setUndo] = useState<{ row: Criterion; next?: string }>();
  const [away, setAway] = useState(false);
  const [checks, setChecks] = useState<Record<string, boolean>>({});
  const [moving, setMoving] = useState<string>();
  const stopPress = useRef<() => void>(undefined);
  useEffect(() => () => stopPress.current?.(), []);
  // held is the line in a hand, and how far the lines make room for it.
  const [held, setHeld] = useState<{ id: string; slot: number; shifts: number[] }>();
  // order is where a line was put down, until the server's answer has it there.
  const [order, setOrder] = useState<string[]>();
  const lines = order ? [...order.flatMap(line => rows.find(row => row.id === line) ?? []), ...rows.filter(row => !order.includes(row.id))] : rows;
  const list = useRef<HTMLElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const undoButton = useRef<HTMLButtonElement>(null);
  const editor = useRef<HTMLLIElement>(null);
  const field = useRef<HTMLTextAreaElement>(null);
  const original = draft?.original;
  const current = original && rows.find(row => row.id === original.id);
  const removed = original && !current;
  const full = rows.length >= criteriaLimit;
  const displayed = checkedCriteria(rows, steps);
  const count = displayed.filter(row => row.checked).length;
  const message = removed ? 'Removed elsewhere. Save as new.' : error;
  useAnnounce(message, 'assertive');
  const refocus = useRef(false);
  useLayer(editor, !!draft && !resumed, { initialFocus: 'field', close: cancel, leaveFocus: () => true });
  useLayoutEffect(() => {
    if (!draft && refocus.current) {
      refocus.current = false;
      (list.current ?? trigger.current)?.focus({ preventScroll: true });
    }
  }, [draft]);
  // Moving a line takes the focus from it, so it gets the focus back in its new place.
  const moved = useRef<{ id: string; from: number }>(undefined);
  useLayoutEffect(() => {
    if (!moved.current || lines[moved.current.from]?.id === moved.current.id) return;
    if (document.activeElement === document.body) list.current?.querySelector<HTMLElement>(`[data-line="${CSS.escape(moved.current.id)}"] .criterion-text`)?.focus({ preventScroll: true });
    moved.current = undefined;
  });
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
    unsure.current = undefined;
    refocus.current = true;
    setDraft(undefined);
  }

  // Writes go one after the other, so a second quick check is not lost and never races the first.
  const queue = useRef<Promise<unknown>>(Promise.resolve());
  const shown = useRef(rows);
  useLayoutEffect(() => { shown.current = rows; });
  const written = useRef(new Map<string, Criterion>());
  // An add whose answer never came may still be on the list. Trying again must not add it twice.
  const unsure = useRef<{ text: string; before: Set<string> }>(undefined);
  function write(action: Write): Promise<boolean> {
    const run = queue.current.then(() => send(action));
    queue.current = run;
    return run;
  }

  async function check(row: Criterion, checked: boolean) {
    setChecks(value => ({ ...value, [row.id]: checked }));
    await write({ row, patch: { checked } });
    setChecks(({ [row.id]: last, ...rest }) => last === checked || last === undefined ? rest : { ...rest, [row.id]: last });
  }

  async function send(action: Write) {
    const before = new Set([...shown.current.map(line => line.id), ...written.current.keys()]);
    if ('text' in action && unsure.current?.text === action.text) {
      const known = unsure.current.before;
      setBusy(true);
      const read = await changed(id);
      await new Promise(done => window.setTimeout(done));
      setBusy(false);
      if (!read) { setError('Could not save. Try again.'); return false; }
      unsure.current = undefined;
      if (shown.current.some(line => line.text === action.text && !known.has(line.id))) return true;
    }
    const row = 'remove' in action ? action.remove : 'row' in action ? action.row : undefined;
    const path = `/v1/threads/${encodeURIComponent(id)}/criteria` + (row ? '/' + encodeURIComponent(row.id) : '') + ('row' in action && 'place' in action ? '/position' : '');
    const body = 'remove' in action ? undefined : 'patch' in action ? action.patch : 'text' in action ? { text: action.text, ...action.place } : action.place;
    const headers = new Headers();
    if (body) headers.set('Content-Type', 'application/json');
    if (row) {
      const last = written.current.get(row.id);
      const revision = 'patch' in action && 'checked' in action.patch ? Math.max(row.revision, last?.revision ?? 0) : row.revision;
      headers.set('If-Match', `"${revision}"`);
    }
    setBusy(true);
    setError('');
    try {
      const line = await api<Criterion>(path, { method: !row ? 'POST' : body ? 'PUT' : 'DELETE', headers, body: JSON.stringify(body), signal: AbortSignal.timeout(15000) }, csrf);
      if ('remove' in action) {
        setUndo({ row: action.remove, next: rows[rows.indexOf(action.remove) + 1]?.id });
        void changed(id, { remove: action.remove.id });
        announce('Criterion removed. Undo available.');
      } else {
        written.current.set(line.id, line);
        if (!row) unsure.current = undefined;
        void changed(id, { line, place: 'place' in action ? action.place : undefined });
        if (!('patch' in action && 'checked' in action.patch)) announce('place' in action && row ? 'Criterion moved.' : 'Criterion saved.');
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
        if ('text' in action) unsure.current = { text: action.text, before };
        setError('Could not save. Try again.');
        await changed(id);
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
      if (lines[0] !== current.text && !await write({ row: original, patch: { text: lines[0] } })) return;
      lines.shift();
    }
    while (lines.length) {
      setDraft({ text: lines.join('\n') });
      if (!await write({ text: lines[0], place: {} })) return;
      lines.shift();
    }
    if (original || size >= criteriaLimit) cancel();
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
    if (!place || busy) return;
    moved.current = { id: rows[from].id, from };
    const next = rows.map(row => row.id);
    next.splice(to, 0, ...next.splice(from, 1));
    setOrder(next);
    void write({ row: rows[from], place }).then(done => {
      if (!done) moved.current = { id: rows[from].id, from: to };
      setOrder(undefined);
    });
  }
  // hold lets the mouse carry a line: the line stays under the pointer, the others make room, and on release it settles.
  // Escape, or a pointer the browser takes away, puts it back.
  function hold(event: ReactPointerEvent, index: number) {
    const cards = Array.from(list.current!.querySelectorAll<HTMLElement>('[data-line]'));
    const line = cards[index], { pointerId, clientY } = event;
    const hand = new Tracker(), stop = new AbortController(), { signal } = stop;
    let slot: number | undefined, start = clientY;
    const end = (keep: boolean, at?: number) => {
      stop.abort();
      if (slot === undefined) return;
      const from = line.getBoundingClientRect().top, to = slot > index ? slot - 1 : slot;
      line.style.transform = '';
      flushSync(() => { setHeld(undefined); if (keep) move(index, to); });
      glide(line, { x: 0, y: from - line.getBoundingClientRect().top }, { speed: { x: 0, y: hand.speed(at).y } });
      if (keep) swallowClick(pointerId, false);
    };
    window.addEventListener('pointermove', next => {
      if (next.pointerId !== pointerId) return;
      if (slot === undefined) {
        if (Math.abs(next.clientY - clientY) < 6) return;
        // A line that is still on its way is held where it is.
        start = clientY - caught(line).y;
      }
      carrying(() => { end(false); swallowClick(pointerId, true); });
      hand.add(0, next.clientY, next.timeStamp);
      line.style.transform = `translateY(${next.clientY - start}px)`;
      const now = slotAt(cards, next.clientX, next.clientY);
      if (now === slot) return;
      slot = now;
      setHeld({ id: rows[index].id, slot, shifts: shiftsFor(cards, index, slot).map(shift => shift.y) });
    }, { signal });
    window.addEventListener('pointerup', next => { if (next.pointerId === pointerId) end(true, next.timeStamp); }, { signal });
    window.addEventListener('pointercancel', () => end(false), { signal });
    window.addEventListener('blur', () => end(false), { signal });
    signal.addEventListener('abort', () => carrying());
    return () => stop.abort();
  }
  // A line already stands in its new place while the server saves that, so an edit asked for meanwhile opens right after.
  const next = useRef<string>(undefined);
  useLayoutEffect(() => {
    if (order || busy || !next.current) return;
    const row = rows.find(line => line.id === next.current);
    next.current = undefined;
    if (row) begin(row);
  });
  function begin(row?: Criterion) {
    if (order) next.current = row?.id;
    if (busy || order || draft) return;
    setError('');
    setMoving(undefined);
    setResumed(false);
    setDraft({ original: row, text: row?.text ?? '' });
  }
  const add = editable && !draft && !full && <IconButton ref={trigger} icon={hasRows ? 'plus' : 'checklist'} label={hasRows ? 'Add criterion' : 'Add success criteria'} onClick={() => begin()}/>;
  const input = draft && <li key="editor" ref={editor} className="criterion-input">
    <textarea aria-label="Criterion" ref={field} rows={1} readOnly={busy} value={draft.text} onFocus={() => setResumed(false)} aria-describedby={message ? 'criterion-message' : undefined} aria-invalid={!!message}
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
  const items = lines.map((row, index) => {
    if (row.id === original?.id) return input;
    const passed = displayed.find(line => line.id === row.id) !== row;
    const checked = passed || (checks[row.id] ?? row.checked);
    return <li key={row.id} data-line={row.id} data-checked={checked} data-held={held?.id === row.id || undefined} style={held && held.id !== row.id && held.shifts[index] ? { translate: `0 ${held.shifts[index]}px` } : undefined}
      onKeyDown={event => {
        if (!editable || !event.altKey || !['ArrowUp', 'ArrowDown'].includes(event.key)) return;
        event.preventDefault();
        move(index, index + (event.key === 'ArrowUp' ? -1 : 1));
      }}>
      <label><input type="checkbox" checked={checked} disabled={!editable || passed} aria-label={row.text}
        onChange={() => void check(row, !checked)}/></label>
      <div className="criterion-content">
      {editable ? <button type="button" className="criterion-text quiet" aria-label={`Edit ${row.text}`} aria-disabled={!!draft || busy} aria-keyshortcuts="Alt+ArrowUp Alt+ArrowDown" onClick={() => begin(row)}
        onPointerDown={event => {
          if (event.button !== 0 || busy || draft || rows.length < 2) return;
          if (event.pointerType !== 'mouse') {
            stopPress.current?.();
            stopPress.current = longPress(event, () => setMoving(row.id));
            return;
          }
          stopPress.current?.();
          stopPress.current = hold(event, index);
        }} onContextMenu={event => event.preventDefault()}>{row.text}</button> : <span className="criterion-text">{row.text}</span>}
      {steps && <CriterionProof steps={steps} row={row}/>}
      </div>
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
      <div className="criteria-heading"><h3>Success criteria</h3>{hasRows && !away && <small>{count} of {rows.length}</small>}{hasRows && add}</div>
      <SlidingList>{items}</SlidingList>
    </section>}
    {message && <div id="criterion-message" className="discussion-error" data-message="error">{message}</div>}
    {undo && !full && <div className="ticket-undo" data-message="note">Criterion removed.<button ref={undoButton} type="button" className="quiet" aria-disabled={busy} onClick={async () => {
      if (busy) return;
      const place = rows.some(row => row.id === undo.next) ? { above: undo.next } : {};
      if (await write({ text: undo.row.text, place })) {
        setUndo(undefined);
        if (document.activeElement === undoButton.current) list.current?.focus({ preventScroll: true });
      }
    }}>Undo</button></div>}
  </>;
  const jump = hasRows && <button type="button" className="criteria-jump quiet" hidden={!away} onClick={() => {
    list.current?.focus({ preventScroll: true });
    list.current?.scrollIntoView({ block: 'start' });
  }}>{away && <CriteriaCount rows={displayed}/>}</button>;
  return { section, jump, trigger: !hasRows && add };
}
