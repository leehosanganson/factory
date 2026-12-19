import { useState, useSyncExternalStore } from 'react';
import { Icon, type IconName } from '../icons';
import { confirmLayer } from '../layer';
import { useAnnounce } from '../announcer';
import type { LiveSession, LiveStatus } from './session';

// The live page's save status and its waiting-changes gate. The status replaces the Save button of a page saved by
// hand; the gate appears only when changes are held for the person to send, review or discard.

const noSubscribe = () => () => {};

// useLiveStatus follows a live session's status, or answers null without one.
export function useLiveStatus(session: LiveSession | null): LiveStatus | null {
  return useSyncExternalStore(session ? session.subscribe : noSubscribe, () => session?.getStatus() ?? null);
}

const changes = (count: number) => `${count} ${count === 1 ? 'change' : 'changes'} waiting`;

// statusWord is the quiet status next to the page title: an icon, a tone and a few words, or nothing. short is the
// form a phone shows, so the title keeps its room.
function statusWord(status: LiveStatus): { icon: IconName; tone: string; text: string; short: string } | null {
  if (status.write === 'failed') return { icon: 'failed', tone: 'error', text: 'Not sent', short: 'Not sent' };
  if (status.write === 'queued') {
    const text = status.online ? changes(status.waiting) : `Offline · ${changes(status.waiting)}`;
    return { icon: 'warning', tone: 'warn', text, short: `${status.waiting} waiting` };
  }
  if (!status.online) return { icon: 'warning', tone: 'warn', text: 'Offline', short: 'Offline' };
  if (status.write === 'sent' && status.slow) return { icon: 'progress', tone: 'quiet', text: 'Sending…', short: 'Sending…' };
  if (status.saved) return { icon: 'check', tone: 'ok', text: 'Saved', short: 'Saved' };
  return null;
}

export function LiveStatusWord({ status }: { status: LiveStatus }) {
  const word = statusWord(status);
  useAnnounce(word && word.tone !== 'ok' && word.tone !== 'quiet' ? word.text : '', word?.tone === 'error' ? 'assertive' : 'polite');
  if (!word) return null;
  return (
    <p className="live-status" data-tone={word.tone}>
      <Icon name={word.icon} /><span className="live-status-words">{word.text}</span><span className="live-status-short">{word.short}</span>
    </p>
  );
}

// LiveGate offers Send, Review and Discard for changes held while offline, and Copy and Discard for a refused change.
// Nothing is sent until the person chooses.
export function LiveGate({ session, status }: { session: LiveSession; status: LiveStatus }) {
  const [reviewing, setReviewing] = useState(false);
  const [copied, setCopied] = useState('');
  const failed = status.write === 'failed';
  if (!failed && !(status.write === 'queued' && status.online)) return null;

  async function discard() {
    if (!(await confirmLayer({ title: 'Discard your changes?', body: 'The changes that were not sent are removed from the page.', action: 'Discard', danger: true }))) return;
    session.discardWaiting();
    setReviewing(false);
  }

  async function copy() {
    const text = session.waitingChanges().map((change) => change.inserted).filter(Boolean).join('\n\n');
    try {
      await navigator.clipboard.writeText(text);
      setCopied('Copied');
    } catch {
      setCopied("This browser won't let Factory copy. Select the text on the page and copy it instead.");
    }
  }

  const waiting = reviewing ? session.waitingChanges() : [];
  return (
    <section className="draft-offer live-gate" aria-label={failed ? 'Change not sent' : 'Changes waiting'}>
      <p>{failed ? `Not sent. ${status.failure}` : `${changes(status.waiting)}. ${status.waiting === 1 ? 'Send it now, review it first, or discard it.' : 'Send them now, review them first, or discard them.'}`}</p>
      <div className="actions">
        {failed
          ? <button type="button" onClick={() => void copy()}><Icon name="copy" />Copy</button>
          : <>
            <button type="button" onClick={() => session.sendWaiting()}><Icon name="check" />Send</button>
            <button type="button" className="secondary" aria-expanded={reviewing} onClick={() => setReviewing(!reviewing)}><Icon name="eye" />Review</button>
          </>}
        <button type="button" className="secondary live-discard" onClick={() => void discard()}><Icon name="trash" />Discard</button>
      </div>
      {copied && <p data-message="note" className="notebook-status">{copied}</p>}
      {reviewing && (
        <div className="live-waiting-review">
          <p id="live-waiting-label" className="live-waiting-label">Not sent yet</p>
          <ul className="live-waiting" aria-labelledby="live-waiting-label">
            {waiting.map((change, index) => (
              <li key={index}>
                {change.before}
                {change.deleted && <del><span className="sr-only">Removed: </span>{change.deleted}</del>}
                {change.inserted && <ins><span className="sr-only">Added: </span>{change.inserted}</ins>}
                {change.after}
              </li>
            ))}
          </ul>
        </div>
      )}
    </section>
  );
}
