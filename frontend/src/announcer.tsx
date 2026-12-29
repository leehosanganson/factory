import { useEffect, useLayoutEffect, useRef } from 'react';

// The dashboard speaks to screen readers through one announcer: two visually hidden live regions, kept where a
// modal never makes them inert: outside every layer, or inside the native dialog on top. Screens never add their
// own aria-live, role="status" or role="alert"; they call announce at the moment something happens. The policy is
// in .agents/skills/ui-design/SKILL.md, section 8.
export type Tone = 'polite' | 'assertive';
const tones = ['assertive', 'polite'] as const;

// Calls closer together than this are read as one message, in order, with repeats dropped.
const gather = 250;
// The regions are emptied this long after speaking, so they never hold stale text.
const clearAfter = 5000;

let waiting: { text: string; tone: Tone }[] = [];
let flushTimer: ReturnType<typeof setTimeout> | undefined;
let clearTimer: ReturnType<typeof setTimeout> | undefined;

// The regions are made once and only ever moved, because a screen reader may miss text in a region that is new.
let holder: HTMLElement | undefined;
function regionFor(tone: Tone) {
  if (!holder) {
    holder = document.createElement('div');
    holder.setAttribute('data-layer-keep', '');
    // Out of the flow, so a dialog that holds it gets no extra gap and nothing more to scroll.
    holder.style.position = 'fixed';
    holder.innerHTML = '<div class="visually-hidden" role="status" aria-live="polite" aria-atomic="true" data-announcer="polite"></div><div class="visually-hidden" role="alert" aria-live="assertive" aria-atomic="true" data-announcer="assertive"></div>';
  }
  if (!holder.isConnected) document.body.append(holder);
  return holder.querySelector<HTMLElement>(`[data-announcer="${tone}"]`)!;
}

// placeAnnouncer moves the regions into the dialog on top, or back to the page: a native modal dialog hides everything
// outside it from screen readers. What was already read goes, so the move does not read it again.
export function placeAnnouncer(host: HTMLElement) {
  for (const tone of tones) regionFor(tone).textContent = '';
  if (holder!.parentElement !== host) host.append(holder!);
}

function flush() {
  flushTimer = undefined;
  const batch = waiting;
  waiting = [];
  for (const tone of tones) {
    const text = batch.filter((message) => message.tone === tone).map((message) => (/[.!?]$/.test(message.text) ? message.text : `${message.text}.`)).join(' ');
    if (!text) continue;
    const region = regionFor(tone);
    // Emptying first and filling a moment later makes a repeat of the same words a change, so it is read again.
    region.textContent = '';
    setTimeout(() => { region.textContent = text; }, 50);
  }
  clearTimeout(clearTimer);
  clearTimer = setTimeout(() => {
    for (const tone of tones) regionFor(tone).textContent = '';
  }, clearAfter);
}

// announce reads a short message to screen readers. Use polite for news, and assertive for a failure of
// the person's own action, with the reason and the next step.
export function announce(text: string, tone: Tone = 'polite') {
  const message = text.trim();
  if (!message) return;
  if (!waiting.some((queued) => queued.text === message && queued.tone === tone)) waiting.push({ text: message, tone });
  if (flushTimer === undefined) flushTimer = setTimeout(flush, gather);
}

// useAnnounce announces a message when it appears or changes, such as an error or notice held in state.
// A message that stays the same across renders or polls is read once. With delay, the message is read only
// if it is still shown after that long, as for loading text.
export function useAnnounce(message: string | false | null | undefined, tone: Tone = 'polite', delay = 0) {
  const text = message || '';
  useEffect(() => {
    if (!text) return;
    if (!delay) {
      announce(text, tone);
      return;
    }
    const timer = setTimeout(() => announce(text, tone), delay);
    return () => clearTimeout(timer);
  }, [text, tone, delay]);
}

// useAnnounceChange announces a background message, such as a summary a poll refreshes, only when it changes
// after the first value seen. The first value and refreshes that bring the same words are not read.
export function useAnnounceChange(message: string | false | null | undefined, tone: Tone = 'polite') {
  const last = useRef<string | null>(null);
  const text = message || '';
  useEffect(() => {
    if (last.current === null) {
      if (text) last.current = text;
      return;
    }
    if (text === last.current) return;
    last.current = text;
    if (text) announce(text, tone);
  }, [text, tone]);
}

// Announcer makes the two regions at the app root, so they exist from the first paint.
export function Announcer() {
  useLayoutEffect(() => { regionFor('polite'); }, []);
  return null;
}
