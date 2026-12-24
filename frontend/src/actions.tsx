import { useEffect, useId, useSyncExternalStore } from 'react';
import { announce } from './announcer';
import { useShortcut } from './layer';
import { pageOf } from './route';
import { Kbd } from './shortcuts';

// Every change a person makes goes through runAction, so each one leaves exactly one message: a toast in the
// current page's message slot with the result in a few words and, for a change that can be taken back, Undo.
// The toast stays 10 seconds (paused while it is hovered or the person has moved focus to its Undo). After it
// ends, the card or line the change was made on shows a small Undo chip until the next action on it, a reload,
// a sign-out, or 10 minutes. Going to another page ends a toast that has nothing left to do; a failure, or an Undo still
// possible, stays its full time (leavePage). A take-back with its own name, such as Stop for work an assignment started, is never in the toast:
// it shows on the card at once, so it has one place and stays beside the work it stops. Z undoes the latest change that can still be undone. Toasts sit in the page flow, never over cards or controls.
export const toastTime = 10_000;
export const chipTime = 10 * 60_000;

// button names the take-back when it is not a plain Undo, such as Stop for work an assignment just started. Such a
// take-back lives on its card only (onCard).
type UndoButton = { text: string };
type UndoRecord = { label: string; undo: () => Promise<unknown>; button?: UndoButton; target?: string; scope?: string; at: number; done: boolean; wanted?: () => boolean };
// fleeting marks a toast about one request that ends when the person opens another request or the composer. page is the
// page it belongs to (pageOf).
type Toast = { id: number; text: string; tone: 'note' | 'error'; page: string; record?: UndoRecord; scope?: string; fleeting?: boolean; next?: NextStep };
// NextStep is the one thing to do about a result that is not all there, in the words of its button.
type NextStep = { text: string; run: () => void };

let toast: Toast | null = null;
let toastTimer: ReturnType<typeof setTimeout> | undefined;
let toastLeft = toastTime;
let toastStarted = 0;
let toastPaused = false;
let nextID = 1;
const chips = new Map<string, { record: UndoRecord; timer: ReturnType<typeof setTimeout> }>();
let latest: UndoRecord | null = null;
// session changes when someone signs in or out. An action begun in an older one says nothing any more.
let session = 0;

// sameSession returns a check that turns false once the person signs out.
export function sameSession() {
  const from = session;
  return () => from === session;
}

// forgetActions leaves no message and no Undo of one person for the next one in this tab.
export function forgetActions() {
  session++;
  clearTimeout(toastTimer);
  toast = null;
  latest = null;
  for (const target of [...chips.keys()]) dropChip(target);
  changed();
}

// Slots are the places a toast can show: the frame's fallback, a page's message slot, a modal sheet's, or a
// review's own. The toast shows in the highest ranked slot mounted, the latest one on a tie; a scoped slot
// shows only the toasts of its own scope.
type Slot = { key: string; rank: number; scope?: string; order: number };
let slots: Slot[] = [];
let slotOrder = 0;

let version = 0;
const listeners = new Set<() => void>();
function changed() {
  version++;
  for (const listener of listeners) listener();
}
function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => { listeners.delete(listener); };
}
const useVersion = () => useSyncExternalStore(subscribe, () => version);

const onCard = (record: UndoRecord) => !!record.button && !!record.target;
// undoOf is the change a toast still offers to undo.
const undoOf = ({ record }: Toast) => record && !record.done && !onCard(record) ? record : undefined;

function sentence(text: string) {
  return /[.!?]$/.test(text) ? text : `${text}.`;
}

function dropChip(target: string) {
  const chip = chips.get(target);
  if (!chip) return;
  clearTimeout(chip.timer);
  chips.delete(target);
}

function placeChip(record: UndoRecord) {
  if (!record.target || record.done) return;
  const left = record.at + chipTime - Date.now();
  if (left <= 0) return;
  dropChip(record.target);
  const target = record.target;
  chips.set(target, { record, timer: setTimeout(() => { if (chips.get(target)?.record === record) { chips.delete(target); changed(); } }, left) });
}

// endToast removes the toast; a change it offered to undo leaves its chip on the card or line. A new action whose own
// result shows elsewhere calls it, so an older Undo does not stand beside it as if it were about the new one.
export function endToast() {
  clearTimeout(toastTimer);
  const ended = toast;
  toast = null;
  if (ended?.record) placeChip(ended.record);
  changed();
}

function startTimer() {
  clearTimeout(toastTimer);
  toastStarted = Date.now();
  toastTimer = setTimeout(endToast, toastLeft);
}

function showToast(text: string, tone: Toast['tone'], record?: UndoRecord, scope?: string, fleeting = false, page = pageOf(window.location.hash), next?: NextStep) {
  if (toast?.record && toast.record !== record) placeChip(toast.record);
  toast = { id: nextID++, text, tone, page, record, scope, fleeting, next };
  toastLeft = toastTime;
  toastPaused = false;
  startTimer();
  changed();
}

// held tells whether the person holds the toast open: the pointer is over it, or they moved focus to one of its
// buttons. Focus the app puts on the result's words, so they are read, does not hold it.
function held(element: Element, focused: Element | null, hovered = element.matches(':hover')) {
  return hovered || (!!focused && element.contains(focused) && !focused.matches('[data-outcome]'));
}

// shownIn is the slot that last showed the current toast.
let shownIn: { id: Toast['id']; key: string } | undefined;

// reveal scrolls a toast into view only when it moved to another slot, such as from a sheet to the page when the sheet
// closes over a board scrolled down. A toast for an action made on the page itself does not pull the page away from
// the card the person is working on; the card's Undo chip and the announcement cover that case.
function reveal(element: HTMLElement | null, id: Toast['id'], key: string) {
  if (!element) return;
  const moved = shownIn?.id === id && shownIn.key !== key;
  shownIn = { id, key };
  if (moved) element.scrollIntoView({ block: 'nearest' });
}

function pauseToast(paused: boolean) {
  if (!toast || paused === toastPaused) return;
  toastPaused = paused;
  if (paused) {
    clearTimeout(toastTimer);
    toastLeft = Math.max(0, toastLeft - (Date.now() - toastStarted));
  } else startTimer();
}

// leaveToast ends a fleeting toast when the person moves on: to the composer (no target) or to a request other than
// target. Its Undo (or Stop) stays on its card as the chip.
export function leaveToast(target?: string) {
  if (toast?.fleeting && (!target || toast.record?.target !== target)) endToast();
}

// leavePage ends a finished action's toast once the person is on another page. One that stays may have been held open by
// the pointer or focus on the page it left, which will not say it let go, so its time runs again.
export function leavePage(page: string) {
  if (!toast || toast.page === page) return;
  if (toast.tone === 'error' || undoOf(toast)) pauseToast(false);
  else endToast();
}

// PartlySaved is a failure after some of a change was saved and could not be taken back; its message says what was
// saved, so it is shown as it is, never as "Not undone". over means that nothing is left to undo.
export class PartlySaved extends Error {
  constructor(message: string, readonly over = false) { super(message); }
}

function reason(error: unknown) {
  return (error instanceof Error && error.message) || 'That did not work. Try again.';
}

export type ActionResult<T> = { ok: true; value: T } | { ok: false; error: unknown };

// runAction runs one write and reports its result once. label is the result in a few words, or a function of
// the write's result. undo, when given, takes the change back. target names the card or line the change was
// made on ('thread:<id>', 'review:<job id>'), for its Undo chip. scope sends the toast to a slot of the same
// scope, such as a review that shows its own result in place. inlineFailure leaves a failure to the caller,
// for a screen that shows it beside the control with more to do; otherwise the toast says why it failed.
// quiet leaves out the toast for a change the board itself shows at once, such as a moved card; Z still undoes it.
// undoButton renames Undo for a result, such as Stop for an assignment that started work. fleeting, for a result,
// ends its toast when the person opens another request or the composer (leaveToast). partly, for a result, says that
// not everything was saved: the toast reads as an error and still offers Undo for what was. wanted is asked when the
// answer comes, and again before an undo: once it is false, nothing is said or undone. A sign-out does the same.
export async function runAction<T>({ label, run, undo, undoButton, target, scope, inlineFailure = false, quiet = false, fleeting, partly, wanted }: {
  label: string | ((value: T) => string);
  run: () => Promise<T>;
  undo?: (value: T) => Promise<unknown>;
  undoButton?: (value: T) => UndoButton | undefined;
  target?: string;
  scope?: string;
  inlineFailure?: boolean;
  quiet?: boolean;
  fleeting?: (value: T) => boolean;
  partly?: (value: T) => boolean;
  wanted?: () => boolean;
}): Promise<ActionResult<T>> {
  const same = sameSession();
  const asked = () => same() && (!wanted || wanted());
  try {
    const value = await run();
    if (!asked()) return { ok: true, value };
    if (target) {
      // A new change on the same card or line ends the old one's Undo; a failed one leaves it as it was.
      dropChip(target);
      if (latest?.target === target) latest = null;
      if (toast?.record?.target === target) toast.record.done = true;
    }
    const text = typeof label === 'function' ? label(value) : label;
    const record = undo ? { label: text, undo: () => undo(value), button: undoButton?.(value), target, scope, at: Date.now(), done: false, wanted: asked } : undefined;
    if (record) latest = record;
    if (record && onCard(record)) placeChip(record);
    if (quiet) changed();
    else showToast(text, partly?.(value) ? 'error' : 'note', record, scope, fleeting?.(value));
    announce(text, partly?.(value) ? 'assertive' : 'polite');
    return { ok: true, value };
  } catch (error) {
    if (!inlineFailure && asked()) {
      const why = reason(error);
      showToast(why, 'error', undefined, scope);
      announce(why, 'assertive');
    }
    return { ok: false, error };
  }
}

// notify shows the result of a change that is reported without running it here, such as a schedule paused on
// its own card. It follows the same rules as runAction's toast. page is where the toast belongs, for an action that
// goes on to open another page itself. next is offered as a button beside the words.
export function notify(text: string, tone: Toast['tone'] = 'note', page?: string, next?: NextStep) {
  showToast(text, tone, undefined, undefined, false, page, next);
  announce(text, tone === 'error' ? 'assertive' : 'polite');
}

const unwanted = (record: UndoRecord) => !!record.wanted && !record.wanted();

async function undoRecord(record: UndoRecord) {
  if (record.done || unwanted(record)) return;
  record.done = true;
  try {
    await record.undo();
  } catch (error) {
    if (unwanted(record)) return;
    record.done = error instanceof PartlySaved && error.over;
    if (record.done && latest === record) latest = null;
    const why = error instanceof PartlySaved ? reason(error) : `Not undone. ${reason(error)}`;
    showToast(why, 'error', undefined, record.scope);
    if (record.target) placeChip(record);
    announce(why, 'assertive');
    changed();
    return;
  }
  if (unwanted(record)) return;
  if (record.target && chips.get(record.target)?.record === record) dropChip(record.target);
  if (latest === record) latest = null;
  if (toast?.record === record) endToast();
  else changed();
  announce(record.button ? `${record.button.text}: done` : `Undone: ${record.label.replace(/[.!?]$/, '')}`);
}

// undoLatest takes back the latest change that can still be undone, as Z does.
export function undoLatest() {
  const record = latest;
  if (!record || record.done || unwanted(record) || Date.now() - record.at > chipTime) {
    latest = null;
    announce('Nothing to undo');
    return;
  }
  void undoRecord(record);
}

// useUndoShortcut makes Z undo the latest change, except while typing or while a modal layer is open.
export function useUndoShortcut() {
  useShortcut('z', undoLatest);
}

// toastLive reports whether a toast for scope is showing, so a screen can hold back its own state line until it ends.
export function useToastLive(scope: string) {
  useVersion();
  return toast?.scope === scope;
}

function activeSlot(scope: string | undefined) {
  const scoped = scope ? slots.filter((slot) => slot.scope === scope) : [];
  const pool = scoped.length ? scoped : slots.filter((slot) => !slot.scope);
  return pool.reduce<Slot | undefined>((best, slot) => (!best || slot.rank > best.rank || (slot.rank === best.rank && slot.order > best.order) ? slot : best), undefined);
}

// ToastSlot is where the toast shows: the page's message slot (rank 1), a modal sheet's (rank 2), or the frame's
// fallback for screens without the page layout (rank 0). It renders nothing when it holds no toast, so the slot
// reserves no space.
export function ToastSlot({ rank, scope }: { rank: number; scope?: string }) {
  const key = useId();
  useVersion();
  useEffect(() => {
    slots = [...slots, { key, rank, scope, order: ++slotOrder }];
    changed();
    return () => {
      slots = slots.filter((slot) => slot.key !== key);
      changed();
    };
  }, [key, rank, scope]);
  if (!toast || activeSlot(toast.scope)?.key !== key) return null;
  const shown = toast;
  const record = undoOf(shown);
  return (
    <div className="action-toast" data-toast={shown.tone} key={shown.id} ref={(element) => reveal(element, shown.id, key)}
      onMouseEnter={() => pauseToast(true)}
      onMouseLeave={(event) => pauseToast(held(event.currentTarget, document.activeElement, false))}
      onFocus={(event) => pauseToast(held(event.currentTarget, event.target))}
      onBlur={(event) => pauseToast(held(event.currentTarget, event.relatedTarget as Element | null))}>
      <p data-message={shown.tone} data-outcome tabIndex={-1}>{sentence(shown.text)}</p>
      {record && <button type="button" className="secondary toast-undo" aria-keyshortcuts="z" title={`${record.button?.text ?? 'Undo'} (Z)`} onClick={() => void undoRecord(record)}>{record.button?.text ?? 'Undo'}<span aria-hidden="true"><Kbd action="Undo last action" /></span></button>}
      {shown.next && <button type="button" className="secondary toast-undo" onClick={() => { endToast(); shown.next!.run(); }}>{shown.next.text}</button>}
    </div>
  );
}

// revealed holds the on-card take-backs already scrolled into view, so each pulls the page at most once.
const revealed = new WeakSet<UndoRecord>();

// showChip scrolls a new on-card take-back into view: the card may have moved to another lane, out of sight on a phone.
function showChip(element: HTMLElement | null, record: UndoRecord) {
  if (!element || revealed.has(record)) return;
  revealed.add(record);
  if (Date.now() - record.at < 2000) element.scrollIntoView({ block: 'nearest' });
}

function shownChip(target: string) {
  const chip = chips.get(target);
  if (!chip || chip.record.done || (toast?.record === chip.record && !onCard(chip.record))) return undefined;
  return chip.record;
}

// useCardTakeBack tells a card whether it shows a named take-back such as Stop, so it leaves out its own Stop.
export function useCardTakeBack(target: string) {
  return useSyncExternalStore(subscribe, () => shownChip(target))?.button;
}

// UndoChip shows Undo on the card or line named by target once that change's toast has ended, and a named
// take-back such as Stop at once.
export function UndoChip({ target, allowStop = true }: { target: string; allowStop?: boolean }) {
  const record = useSyncExternalStore(subscribe, () => shownChip(target));
  const undoneByKey = useSyncExternalStore(subscribe, () => !!record && latest === record);
  if (!record || (!allowStop && record.button?.text === 'Stop')) return null;
  return (
    <button type="button" className="undo-chip" ref={(element) => { if (onCard(record)) showChip(element, record); }} aria-label={`${record.button?.text ?? 'Undo'}: ${record.label.replace(/[.!?]$/, '')}`} title={`${record.button?.text ?? 'Undo'} (Z)`}
      aria-keyshortcuts={undoneByKey ? 'z' : undefined} onClick={() => void undoRecord(record)}>
      {record.button?.text ?? 'Undo'}
    </button>
  );
}

// UndoShortcut turns on Z for the signed-in pages.
export function UndoShortcut() {
  useUndoShortcut();
  return null;
}
