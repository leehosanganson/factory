import { useEffect, useRef, useState } from 'react';
import type { FormEvent } from 'react';
import { useAnnounce } from './announcer';

// StopRequest lets the owner stop a queued or running job from its request page. Cancel
// is applied by the Worker at its next heartbeat, so a running job reports "stopping"
// until it reaches an ended state.
type StoppableJob = { id: string; status: string; stopping?: boolean };
type StopRequestProps = {
  job: StoppableJob;
  // notebook is true when the job works in a notebook, whose next run starts without this run's changes.
  notebook: boolean;
  busy: boolean;
  // cancel rejects with an error whose code is job_not_cancelable when the job already ended.
  cancel: (id: string) => Promise<void>;
  // readStatus returns the job's current status.
  readStatus: (id: string) => Promise<string>;
  // sendFollowup resolves true once the text was sent as a follow-up.
  sendFollowup: (text: string, notice?: string) => Promise<boolean>;
  // refresh reloads the request so the job card reflects the server.
  refresh: () => Promise<void>;
};

type CodedError = Error & { code?: string };

const endedStatuses = ['succeeded', 'failed', 'canceled'];
const pollInterval = 2000;
const longWait = 60_000;
// Polling stops after this long; the page then keeps the "taking longer" message.
const maxWait = 10 * 60_000;
const alreadyEndedNotice = 'It had already finished, so your message was sent as a follow-up.';

export function StopRequest({ job, notebook, busy, cancel, readStatus, sendFollowup, refresh }: StopRequestProps) {
  const trigger = useRef<HTMLButtonElement>(null);
  const [confirming, setConfirming] = useState(false);
  const [redirecting, setRedirecting] = useState(false);
  const [instructions, setInstructions] = useState('');
  const [starting, setStarting] = useState(false);
  const [sending, setSending] = useState(false);
  const [error, setError] = useState('');
  const [startedAt, setStartedAt] = useState<number | null>(null);
  const [now, setNow] = useState(() => Date.now());
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; };
  }, []);

  const keptWords = notebook
    ? 'Changes it made in this run are not kept.'
    : 'Factory keeps the changes it already made, or says on this request if it could not.';
  const stopping = starting || sending || !!job.stopping;
  useEffect(() => {
    if (job.stopping && startedAt === null) setStartedAt(Date.now());
  }, [job.stopping, startedAt]);
  useEffect(() => {
    if (!stopping) return;
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [stopping]);
  // A reloaded page that already shows a stop in progress waits for it to finish too.
  useEffect(() => {
    if (!job.stopping) return;
    let active = true;
    void waitUntilEnded(job.id).then((ended) => {
      if (active && ended && mounted.current) void refresh();
    });
    return () => { active = false; };
    // Only the job identity and its stopping flag decide when this wait starts.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [job.id, job.stopping]);

  // waitUntilEnded polls until the job reaches an ended state. It gives up when the
  // card is gone or after maxWait, and reports whether the job ended.
  async function waitUntilEnded(id: string): Promise<boolean> {
    const deadline = Date.now() + maxWait;
    while (mounted.current && Date.now() < deadline) {
      try {
        const status = await readStatus(id);
        if (endedStatuses.includes(status)) return true;
      } catch {
        // A failed read is retried on the next tick; the deadline bounds the wait.
      }
      await new Promise((resolve) => window.setTimeout(resolve, pollInterval));
    }
    return false;
  }

  function beginStop() {
    setError('');
    setStarting(true);
    setStartedAt(Date.now());
  }

  async function stopOnly() {
    setConfirming(false);
    beginStop();
    try {
      await cancel(job.id);
      if (!mounted.current) return;
      setStarting(false);
      await refresh();
    } catch (caught) {
      if (!mounted.current) return;
      setStarting(false);
      setStartedAt(null);
      if ((caught as CodedError).code === 'job_not_cancelable') {
        setError('That request already finished, so there is nothing to stop.');
        await refresh();
      } else {
        setError((caught as Error).message);
      }
    }
  }

  async function stopAndSend(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const text = instructions.trim();
    if (!text || busy || starting || sending) return;
    setError('');
    beginStop();
    let alreadyEnded = false;
    try {
      await cancel(job.id);
    } catch (caught) {
      if ((caught as CodedError).code !== 'job_not_cancelable') {
        if (mounted.current) { setStarting(false); setStartedAt(null); setError((caught as Error).message); }
        return;
      }
      alreadyEnded = true;
    }
    if (!alreadyEnded) {
      const ended = await waitUntilEnded(job.id);
      if (!ended) {
        if (mounted.current) {
          setStarting(false);
          setStartedAt(null);
          setError('Factory has not confirmed the stop yet. Your message was not sent; try again in a moment.');
        }
        return;
      }
    }
    if (!mounted.current) return;
    setStarting(false);
    setSending(true);
    const sent = await sendFollowup(text, alreadyEnded ? alreadyEndedNotice : undefined);
    if (!mounted.current) return;
    setSending(false);
    setStartedAt(null);
    if (sent) {
      setInstructions('');
      setRedirecting(false);
    } else {
      setError('Your message was not sent. It is still here, so you can send it again.');
    }
  }

  const elapsed = startedAt === null ? 0 : now - startedAt;
  const working = starting || sending || !!job.stopping;
  const takingLong = working && elapsed > longWait;
  useAnnounce(working && 'Stopping');
  useAnnounce(takingLong && 'This is taking longer than usual.');
  useAnnounce(error, 'assertive');

  if (working) {
    return (
      <div className="stop-request">
        <p className="stop-status"><span className="stop-spinner" aria-hidden="true"/><strong>Stopping…</strong> this can take a few seconds. The request will show as Stopped.</p>
        {takingLong && <p className="muted">This is taking longer than usual. Ask whoever runs Factory to check it.</p>}
      </div>
    );
  }

  return (
    <div className="stop-request">
      {confirming ? (
        <div className="stop-confirm" tabIndex={-1} role="group" aria-label="Confirm stop">
          <p><strong>Stop now?</strong></p>
          <p className="muted">{job.status === 'queued' ? 'The request will not start. Nothing is deleted, and you can send new instructions afterwards.' : `The agent stops. ${keptWords} You can send new instructions afterwards.`}</p>
          <div className="actions">
            <button type="button" className="secondary" disabled={busy} onClick={() => void stopOnly()}>Stop</button>
            <button type="button" className="secondary" onClick={() => { setConfirming(false); requestAnimationFrame(() => trigger.current?.focus()); }}>Keep going</button>
          </div>
        </div>
      ) : (
        <div className="actions">
          <button type="button" className="secondary" ref={trigger} data-open-stop disabled={busy || redirecting} onClick={() => { setError(''); setConfirming(true); }}>Stop</button>
          <button type="button" className="secondary stop-trigger" disabled={busy} aria-expanded={redirecting} onClick={() => { setError(''); setRedirecting(!redirecting); }}>Stop and send new instructions</button>
        </div>
      )}
      {redirecting && (
        <form className="stop-redirect" onSubmit={(event) => void stopAndSend(event)}>
          <label htmlFor={`stop-instructions-${job.id}`}>New instructions</label>
          <textarea id={`stop-instructions-${job.id}`} name="instructions" rows={3} maxLength={262144} required value={instructions} onChange={(event) => setInstructions(event.target.value)}/>
          <p className="muted">The agent stops first. Then your new instructions are sent. {keptWords}</p>
          <div className="actions">
            <button type="submit" disabled={busy || !instructions.trim()} aria-describedby={!busy && !instructions.trim() ? `stop-instructions-reason-${job.id}` : undefined}>Stop and send</button>
            {!busy && !instructions.trim() && <p className="muted disabled-reason" id={`stop-instructions-reason-${job.id}`}>Write new instructions to send them.</p>}
            <button type="button" className="secondary" onClick={() => { setRedirecting(false); setError(''); }}>Keep going</button>
          </div>
        </form>
      )}
      {error && <p className="error" data-message="error">{error}</p>}
    </div>
  );
}
