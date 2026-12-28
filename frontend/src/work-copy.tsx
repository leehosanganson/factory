import { useEffect, useRef, useState, useSyncExternalStore } from 'react';
import { notify, sameSession } from './actions';
import { api, type ApiError } from './api';
import type { Job } from './request-review';
import type { DeliveryFields } from './status';
import { Icon } from './icons';
import './work-copy.css';

export type Delivery = {
  state: 'refused' | 'sending' | 'uncertain'; provider: 'github' | 'gitlab';
  reason: 'permission' | 'sign_in' | 'branch_rule' | 'missing' | 'behind' | 'other';
  tries: number; at: string; job_id: string; can_retry: boolean; can_check: boolean; checking?: boolean; queued?: boolean;
  computer?: { name?: string; online: boolean; last_seen?: string };
};

export const providerName = (delivery: Delivery) => delivery.provider === 'gitlab' ? 'GitLab' : 'GitHub';
export const offline = (delivery: Pick<DeliveryFields, 'computer'>) => delivery.computer?.online === false;

export function deliveryWords(delivery: Delivery) {
  const host = providerName(delivery);
  if (delivery.state === 'sending') {
    if (delivery.queued) return `Waiting for ${delivery.computer?.name || 'computer'}`;
    return delivery.checking ? `Checking ${host}` : `Sending to ${host}`;
  }
  if (delivery.state === 'uncertain') return `May be on ${host} already`;
  if (offline(delivery)) return `${delivery.computer?.name || 'Computer'} is offline`;
  const count = delivery.tries;
  return `${host} refused it` + (count > 2 ? ` ${count} times` : count === 2 ? ' twice' : '');
}

export function DeliveryLine({ delivery }: { delivery: Delivery }) {
  const sending = delivery.state === 'sending';
  const away = delivery.state === 'refused' && offline(delivery);
  const at = away ? delivery.computer?.last_seen : delivery.at;
  const date = at && new Date(at);
  return <div className="copy-line">
    <Icon name={sending ? 'progress' : away ? 'monitor' : delivery.state === 'uncertain' ? 'bubble' : 'warning'} className={sending ? 'state-working' : 'state-needs_you'}/>
    <span>{deliveryWords(delivery)}</span>
    {!sending && date && <time className="muted" dateTime={at} title={date.toLocaleString()}>{away ? date.toLocaleDateString() : date.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', hour12: false })}</time>}
  </div>;
}

const canRetry = (delivery: DeliveryFields) => delivery.state === 'refused' && !!delivery.can_retry && !offline(delivery);
const canCheck = (delivery: DeliveryFields) => delivery.state === 'uncertain' && !!delivery.can_check;
// canActOn is true when this viewer has a button that settles the delivery now.
export const canActOn = (delivery: DeliveryFields) => canRetry(delivery) || canCheck(delivery);

// pressed holds each Job whose send or check has not been followed by a fresh read yet. The Board card and the open
// ticket share it, so neither can send while the other waits.
const pressed = new Map<string, 'publish' | 'publication-check'>();
const listeners = new Set<() => void>();
function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => { listeners.delete(listener); };
}
function setPressed(jobID: string, action?: 'publish' | 'publication-check') {
  if (action) pressed.set(jobID, action);
  else pressed.delete(jobID);
  for (const listener of listeners) listener();
}
const readAgainAfter = 2000;

function failure(error: ApiError, delivery: Delivery) {
  switch (error.code) {
    case 'delivery_uncertain': return `Check ${providerName(delivery)} before trying again.`;
    case 'computer_offline': return `${delivery.computer?.name || 'Computer'} is offline.`;
    case 'delivery_done': return `Already sent to ${providerName(delivery)}.`;
    default: return error.status === 409 ? 'The ticket changed.' : 'No answer from Factory.';
  }
}

// The Board summary does not grant download access. Only an offline card needs the private copy here.
export function OfflineDownload({ threadID, jobID }: { threadID: string; jobID: string }) {
  const [available, setAvailable] = useState(false);
  useEffect(() => {
    const controller = new AbortController();
    void api<{ jobs?: Job[]; read_only?: boolean }>(`/v1/threads/${encodeURIComponent(threadID)}`, { signal: controller.signal })
      .then(detail => {
        const job = detail.jobs?.at(-1);
        if (!detail.read_only && job?.id === jobID && job.download && !job.download_too_large) setAvailable(true);
      }).catch(() => { /* The ticket remains available. */ });
    return () => controller.abort();
  }, [threadID, jobID]);
  return available && <a className="copy-card-action secondary" href={`/ui/api/v1/jobs/${encodeURIComponent(jobID)}/download`} download>Download</a>;
}

// refresh answers true once the ticket or the Board shows what the server says now.
export function DeliveryAction({ delivery, csrf, refresh, card }: { delivery: Delivery; csrf: string; refresh: () => Promise<boolean>; card?: boolean }) {
  const jobID = delivery.job_id;
  const busy = useSyncExternalStore(subscribe, () => pressed.get(jobID));
  const lastPress = useRef(0);
  const check = canCheck(delivery);
  const pending = useRef<string | undefined>(undefined);
  useEffect(() => {
    if (pending.current !== jobID || delivery.state === 'sending' || busy) return;
    pending.current = undefined;
    if (delivery.state === 'uncertain') notify(`No answer from ${providerName(delivery)}.`);
  }, [jobID, delivery, busy]);
  if (!canActOn(delivery)) return null;
  async function press(button: HTMLButtonElement) {
    if (pressed.has(jobID) || Date.now() - lastPress.current < 500) return;
    lastPress.current = Date.now();
    const current = sameSession();
    const action = check ? 'publication-check' : 'publish';
    setPressed(jobID, action);
    try {
      const result = await api<{ delivery?: Delivery }>(`/v1/jobs/${encodeURIComponent(jobID)}/${action}`, { method: 'POST' }, csrf);
      if (current() && check && result.delivery?.state === 'sending') pending.current = jobID;
      if (current() && check && result.delivery?.state === 'uncertain') notify(`No answer from ${providerName(delivery)}.`);
    } catch (error) {
      if (current()) notify(failure(error as ApiError, delivery));
    }
    if (current() && document.activeElement === button) {
      const target = card ? button.closest('.ticket')?.querySelector('.ticket-open') : button.closest('.thread-result')?.querySelector('h2');
      if (target instanceof HTMLElement) target.focus({ preventScroll: true });
    }
    while (current() && !await refresh()) await new Promise((resolve) => setTimeout(resolve, readAgainAfter));
    setPressed(jobID);
  }
  return <button type="button" className={card ? 'copy-card-action secondary' : undefined} aria-disabled={!!busy} aria-busy={!!busy} onClick={event => void press(event.currentTarget)}>
    {busy === 'publish' ? 'Sending…' : busy ? 'Checking…' : check ? `Check ${providerName(delivery)}` : 'Try again'}
  </button>;
}
