import { useEffect, useRef, useState, useSyncExternalStore } from 'react';
import { notify, sameSession } from './actions';
import { api, type ApiError } from './api';
import type { Job } from './request-review';
import type { DeliveryFields } from './status';
import { confirmLayer } from './layer';
import { Icon } from './icons';
import './work-copy.css';

export type Delivery = {
  state: 'held' | 'refused' | 'sending' | 'uncertain'; provider: 'github' | 'gitlab';
  can_allow?: boolean; commit?: string; checked?: boolean; findings_total?: number;
  findings?: { kind: string; path: string; line: number }[];
  reason: 'secret' | 'permission' | 'sign_in' | 'branch_rule' | 'missing' | 'behind' | 'other';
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
  if (delivery.state === 'held') return delivery.checked === false && !delivery.findings_total ? 'Check incomplete' : 'Possible secret';
  if (offline(delivery)) return `${delivery.computer?.name || 'Computer'} is offline`;
  const count = delivery.tries;
  return `${host} refused it` + (count > 2 ? ` ${count} times` : count === 2 ? ' twice' : '');
}

export function DeliveryLine({ delivery }: { delivery: Delivery }) {
  if (delivery.state === 'held') {
    const findings = delivery.findings ?? [];
    const more = (delivery.findings_total ?? 0) - findings.length;
    return <>
      <div className="copy-line"><Icon name="warning" className="state-needs_you"/>
        <span>{delivery.checked === false && !findings.length ? 'Factory could not check all of it.' : 'Possible secret.'} Work not sent.</span>
      </div>
      {findings.length > 0 && <ul className="copy-findings" role="list" aria-label="Possible secrets">
        {findings.map(({ kind, path, line }, index) => <li key={index}>
          <span>{kind}</span><span className="muted"><bdi>{path}</bdi>, line {line}</span>
        </li>)}
      </ul>}
      {more > 0 && <span className="muted">{more} more</span>}
      {delivery.checked === false && findings.length > 0 && <span>Factory could not check all of it.</span>}
      {offline(delivery) && <div className="copy-line"><Icon name="monitor" className="state-needs_you"/>{delivery.computer?.name || 'Computer'} is offline</div>}
    </>;
  }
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
export const canActOn = (delivery: DeliveryFields) => canRetry(delivery) || canCheck(delivery) ||
  (delivery.state === 'held' && !!delivery.can_allow && !!delivery.commit && !offline(delivery));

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
  const held = delivery.state === 'held';
  if (!canActOn(delivery) || (held && card)) return null;
  async function press(button: HTMLButtonElement) {
    if (pressed.has(jobID) || Date.now() - lastPress.current < 500) return;
    const current = sameSession();
    if (held) {
      const ok = await confirmLayer({ title: `Send to ${providerName(delivery)} anyway?`,
        body: 'This change may expose a secret.', action: 'Send anyway', danger: true });
      if (!ok || !current() || !button.isConnected || pressed.has(jobID)) return;
    }
    lastPress.current = Date.now();
    const action = check ? 'publication-check' : 'publish';
    setPressed(jobID, action);
    try {
      const result = await api<{ delivery?: Delivery }>(`/v1/jobs/${encodeURIComponent(jobID)}/${action}`, {
        method: 'POST',
        headers: held ? { 'Content-Type': 'application/json' } : undefined,
        body: held ? JSON.stringify({ allow_secrets: true, commit: delivery.commit }) : undefined,
      }, csrf);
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
  return <button type="button" className={card ? 'copy-card-action secondary' : held ? 'quiet' : undefined} aria-disabled={!!busy} aria-busy={!!busy} onClick={event => void press(event.currentTarget)}>
    {busy === 'publish' ? 'Sending…' : busy ? 'Checking…' : held ? 'Send anyway' : check ? `Check ${providerName(delivery)}` : 'Try again'}
  </button>;
}
