import { useEffect, useRef, useState } from 'react';
import { notify, sameSession } from './actions';
import { api, type ApiError } from './api';
import type { Job } from './request-review';
import { Icon } from './icons';
import './work-copy.css';

export type Delivery = {
  state: 'refused' | 'sending' | 'uncertain'; provider: 'github' | 'gitlab';
  reason: 'permission' | 'sign_in' | 'branch_rule' | 'missing' | 'behind' | 'other';
  tries: number; at: string; job_id: string; can_retry: boolean; can_check: boolean;
  computer?: { name?: string; online: boolean; last_seen?: string };
};

export const providerName = (delivery: Delivery) => delivery.provider === 'gitlab' ? 'GitLab' : 'GitHub';
export const offline = (delivery: Delivery) => delivery.computer?.online === false;

export function deliveryWords(delivery: Delivery) {
  const host = providerName(delivery);
  if (delivery.state === 'sending') return `Sending to ${host}`;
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

export const canRetry = (delivery: Delivery) => delivery.state === 'refused' && delivery.can_retry && !offline(delivery);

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

export function DeliveryAction({ delivery, csrf, refresh, card }: { delivery: Delivery; csrf: string; refresh: () => void; card?: boolean }) {
  const [busy, setBusy] = useState(false);
  const lastPress = useRef(0);
  const check = delivery.state === 'uncertain' && delivery.can_check;
  if (!check && !canRetry(delivery)) return null;
  async function press(button: HTMLButtonElement) {
    if (busy || Date.now() - lastPress.current < 500) return;
    lastPress.current = Date.now();
    setBusy(true);
    const current = sameSession();
    const action = check ? 'publication-check' : 'publish';
    try {
      const result = await api<{ delivery?: Delivery }>(`/v1/jobs/${encodeURIComponent(delivery.job_id)}/${action}`, { method: 'POST' }, csrf);
      if (current() && check && result.delivery?.state === 'uncertain') notify(`No answer from ${providerName(delivery)}.`);
    } catch (error) {
      if (current()) notify(failure(error as ApiError, delivery));
    } finally {
      if (current()) {
        if (document.activeElement === button) {
          const target = card ? button.closest('.ticket')?.querySelector('.ticket-open') : button.closest('.thread-result')?.querySelector('h2');
          if (target instanceof HTMLElement) target.focus({ preventScroll: true });
        }
        refresh();
        setBusy(false);
      }
    }
  }
  return <button type="button" className={card ? 'copy-card-action secondary' : undefined} aria-disabled={busy} onClick={event => void press(event.currentTarget)}>
    {check ? busy ? 'Checking…' : `Check ${providerName(delivery)}` : busy ? 'Sending…' : 'Try again'}
  </button>;
}
