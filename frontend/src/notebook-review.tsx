import { acceptAll, decisions, reloadPicks, type Picks, type Receipt } from './note-picks';
import { DatabaseNotes, type NotePage } from './database-notes';
import { smallScreen } from './layout';
import { Icon, IconLink } from './icons';
import { MenuButton } from './layer';
import { useCallback, useEffect, useRef, useState } from 'react';
import type { FormEvent, ReactNode } from 'react';
import { TrustLine, type RunDetails } from './trust-line';
import { announce, useAnnounce } from './announcer';
import { jobCall, notebookCall, NotebookError, type JobStatus, type WorkingHandOff } from './notebook-api';
import { notebookHref, notebookResultHref } from './notebook-links';
import { refusalMessage } from './notebook-hand';

export function PageMenu({ children, label = 'Page options' }: { children: ReactNode; label?: string }) {
  return <MenuButton label={label} className="page-download" menuClassName="download-options">{children}</MenuButton>;
}

// The review of an agent's result: what the agent changed in the notes, and a choice for each note. The server
// authorizes each review and decision.
type Review = RunDetails & { checks_skipped?: boolean; pictures: { file: string }[]; pages: NotePage[]; result?: Receipt };

function loaded(review: Review, now: Decided, changed: string[] = []): Partial<Decided> {
  let pages = review.pages;
  if (review.result) {
    // A receipt has no text. Never attach it to a different set of versions.
    if (!pages.length && now.review) pages = now.review.pages;
    const seen = new Map(review.result.decisions.map(d => [d.id, d.seen]));
    if (pages.length !== seen.size || pages.some(page => seen.get(page.id) !== page.seen)) pages = [];
  }
  const picks = review.result ? Object.fromEntries(review.result.decisions.map(d => [d.id, d.pick]))
    : now.review ? reloadPicks(now.review.pages, now.picks, review.pages, changed) : acceptAll(review.pages);
  return { review: { ...review, pages }, picks, outcome: review.result ? review.result.kept ? 'kept' : 'discarded' : '' };
}

const reviewLoadFailure = "Factory couldn't load this review. Try again.";
const reviewActionFailure = "Factory couldn't finish that. Try again.";
const reviewMissingWords = (review?: Review) => review ? 'This review is no longer available.' : 'This result is no longer saved. It may have been discarded.';
const discardedWords = 'Discarded. These changes are not in your notes.';

type Decided = {
  jobID: string;
  review?: Review;
  picks: Picks;
  changed?: string[];
  loadError: '' | 'missing' | 'failed';
  loadAttempt: number;
  // Whether Confirm was pressed here, which says where a refusal belongs.
  acted: boolean;
  busy: boolean;
  outcome: '' | 'kept' | 'discarded';
  error: string;
  settled: number;
  // Whether the ticket was done when the last action had settled.
  settledDone?: boolean;
};
const undecided = (jobID: string): Decided =>
  ({ jobID, picks: {}, loadError: '', loadAttempt: 0, acted: false, busy: false, outcome: '', error: '', settled: 0 });

type ReviewOptions = {
  name: string;
  jobID: string;
  csrf: string;
  // The change is saved when onUpdate runs. The buttons wait until it has read the ticket again.
  onUpdate?: () => unknown;
  // A ticket's own state. When about changes, the result is read again.
  ticket?: { about: string; done: boolean };
};
export type NotebookDecision = ReturnType<typeof useNotebookReview>;

// useNotebookReview holds one result and everything a person can decide about it, so a ticket can offer Confirm in its
// decision row and the notes beside the discussion. Without a jobID it does nothing.
export function useNotebookReview({ name, jobID, csrf, onUpdate, ticket }: ReviewOptions) {
  const [held, setHeld] = useState(() => undecided(jobID));
  const state = held.jobID === jobID ? held : undecided(jobID);
  if (state !== held) setHeld(state);
  // A late answer about another result changes nothing here.
  const set = useCallback((patch: Partial<Decided> | ((now: Decided) => Partial<Decided>)) =>
    setHeld((now) => now.jobID !== jobID ? now : { ...now, ...(typeof patch === 'function' ? patch(now) : patch) }), [jobID]);
  const { review, picks, changed, loadError, loadAttempt, acted, busy, outcome, error, settled } = state;
  const inFlight = useRef('');
  // A read that started before an action ended says nothing about the result any more.
  const writes = useRef<Record<string, number>>({});
  const sectionRef = useRef<HTMLElement>(null);
  const messageRef = useRef<HTMLDivElement>(null);
  const resultPath = `/${encodeURIComponent(name)}/results/${encodeURIComponent(jobID)}`;
  const about = ticket?.about;

  useEffect(() => {
    if (!jobID) return;
    let active = true;
    const started = writes.current[jobID];
    const current = () => active && started === writes.current[jobID] && inFlight.current !== jobID;
    notebookCall<Review>(resultPath)
      .then((value) => { if (current()) set((now) => ({ ...loaded(value, now), loadError: '' })); })
      .catch((caught) => {
        if (!current()) return;
        const missing = caught instanceof NotebookError && caught.code === 'not_found';
        // What is on the page stays, unless it may no longer be read.
        set((now) => now.review && (!missing || now.outcome) ? {} : { loadError: missing ? 'missing' : 'failed' });
      });
    return () => { active = false; };
  }, [jobID, resultPath, loadAttempt, about, set]);

  const choices = review && decisions(review.pages, picks);
  const choose = (picks: Picks) => set({ picks, changed: changed?.filter(id => !picks[id]) });

  const closed = outcome === 'discarded';
  const kept = outcome === 'kept';

  // A refusal that leaves nothing to decide. The row stays to say it, as the review can be out of sight.
  // Once the ticket is finished or opened again, that is history, and the words stand beside the changes.
  const done = !!ticket?.done;
  const refusal = !acted || (state.settledDone !== undefined && state.settledDone !== done) ? '' : loadError === 'missing' ? reviewMissingWords(review) : closed || kept ? error : '';

  useEffect(() => { if (settled && !busy) set((now) => now.settledDone === undefined ? { settledDone: done } : {}); }, [settled, busy, done, set]);

  // Moving focus keeps keyboard and screen reader users on what changed: the message a decision leaves takes focus
  // once it has settled.
  useEffect(() => {
    if (!settled) return;
    const changedNote = sectionRef.current?.querySelector<HTMLElement>('[data-recheck]');
    if (changedNote) {
      changedNote.focus();
      announce('Notes changed. Review the marked notes again.', 'assertive');
    } else (sectionRef.current?.querySelector<HTMLElement>('[data-message="error"][data-outcome]') ?? messageRef.current?.querySelector<HTMLElement>('[data-outcome]')
      ?? sectionRef.current?.querySelector<HTMLElement>('[data-outcome]'))?.focus();
  }, [settled]);

  // An action's outcome takes focus, so it is read from there; loading and a failed load are announced.
  useAnnounce(loadError === 'failed' && reviewLoadFailure, 'assertive');
  useAnnounce(!!jobID && !loadError && !review && 'Loading the review', 'polite', 1000);

  async function decide() {
    if (!review || !choices) return;
    const settle = (result: Receipt) => set(now => loaded({ ...review, result }, now));
    try {
      settle(await notebookCall<Receipt>(resultPath + '/decide', 'POST', csrf, { decisions: choices }));
    } catch (caught) {
      if (!(caught instanceof NotebookError)) throw caught;
      if (caught.code === 'result_decided' && caught.result) settle(caught.result);
      else if (caught.code === 'notes_changed') {
        const fresh = await notebookCall<Review>(resultPath);
        set(now => ({ ...loaded(fresh, now, caught.pages), changed: fresh.result ? undefined : caught.pages }));
        if (!fresh.result) return;
      } else throw caught;
    }
    return onUpdate?.();
  }

  async function confirm() {
    if (inFlight.current === jobID) return;
    inFlight.current = jobID;
    set({ busy: true, acted: true, settledDone: undefined, error: '' });
    let refreshed: unknown;
    try {
      await decide();
    } catch (caught) {
      if (caught instanceof NotebookError && caught.code === 'not_found') {
        set({ loadError: 'missing' });
        // The ticket is not as it is shown either.
        if (ticket) refreshed = onUpdate?.();
      } else set({ error: caught instanceof NotebookError && caught.message || reviewActionFailure });
    } finally {
      writes.current[jobID] = (writes.current[jobID] ?? 0) + 1;
      // The buttons wait for the ticket's new state, so the next press is not about the old one.
      await refreshed;
      if (inFlight.current === jobID) inFlight.current = '';
      set((now) => ({ busy: false, settled: now.settled + 1 }));
    }
  }
  return { name, jobID, csrf, review, picks, changed, choices, choose, loadError, busy, outcome, error, refusal, closed, kept, confirm, sectionRef, messageRef,
    retry: () => set((now) => ({ loadError: '', loadAttempt: now.loadAttempt + 1 })),
    // Something is still to decide here.
    waiting: loadError !== 'missing' && !closed };
}

function ConfirmButton({ decision: { review, loadError, closed, kept, busy, choices, confirm } }: { decision: NotebookDecision }) {
  if (loadError || closed || kept || !review?.pages.length) return null;
  return <button type="button" data-action="keep" disabled={busy || !choices} aria-busy={busy} onClick={() => void confirm()}>Confirm</button>;
}

const ReviewError = ({ error }: { error: string }) => error ? <p data-message="error" tabIndex={-1} data-outcome className="notebook-error">{error}</p> : null;

// notebookRow is what a ticket's decision row shows of a result: Confirm, and what came of it.
export function notebookRow(decision: NotebookDecision, complete?: ReactNode) {
  const { loadError, retry, busy, kept, error, refusal, messageRef } = decision;
  const failed = loadError === 'failed';
  return {
    error: <div ref={messageRef} className="row-message">
      {failed && <ReviewError error={reviewLoadFailure} />}
      <ReviewError error={refusal || error} />
    </div>,
    button: failed ? <button type="button" className="secondary" onClick={retry}>Try again</button>
      : kept && busy ? <button type="button" disabled>Keeping…</button>
      : kept ? complete
      : decision.review ? <ConfirmButton decision={decision} />
      : <button type="button" disabled aria-label="Approve these changes">Approve</button>,
  };
}

type ReviewProps = { level: 1 | 2 | 3; standalone?: boolean; threadID?: string; keptAction?: ReactNode };
// NotebookReview shows one agent result. Level 1 stands alone, level 2 sits below the page title and level 3 is inside a request.
// keptAction is what a request that is still open offers once the result is kept.
export function NotebookReview(props: ReviewProps & { name: string; jobID: string; csrf: string; onUpdate?: () => unknown }) {
  return <NotebookChanges {...props} decision={useNotebookReview(props)} />;
}

// NotebookChanges shows a result and what can be done about it. With inRow, the ticket's decision row has the main step.
export function NotebookChanges({ decision, inRow = false, level, standalone = false, threadID = '', keptAction }: ReviewProps & { decision: NotebookDecision; inRow?: boolean }) {
  const { name, jobID, csrf, review, loadError, retry, busy, outcome, error, closed, kept, sectionRef } = decision;
  // Change this sends more instructions on the result's Thread. The thread id comes from the page when it is known,
  // and otherwise from the hand-off lookup, which names the Thread of each hand-off whose changes wait for review.
  const [askOpen, setAskOpen] = useState(false);
  const [changes, setChanges] = useState('');
  const [sendingChanges, setSendingChanges] = useState(false);
  const [changesError, setChangesError] = useState('');
  const [changesSent, setChangesSent] = useState(false);
  const [lookedUpThread, setLookedUpThread] = useState('');
  const changeAttempt = useRef<{ fingerprint: string; key: string } | null>(null);
  const changesField = useRef<HTMLTextAreaElement>(null);
  // The pictures the review shows are the result's own, so they do not change when the notebook does.
  const pictures = `results/${encodeURIComponent(jobID)}/pictures`;
  const headingID = `review-heading-${jobID}`;
  const Heading = level === 1 ? 'h1' : level === 2 ? 'h2' : 'h3';
  const Subheading = level === 1 ? 'h2' : level === 2 ? 'h3' : 'h4';

  const askable = !!review && !outcome;
  useEffect(() => {
    if (!askable || threadID) return;
    let active = true;
    notebookCall<{ hand_offs: WorkingHandOff[] }>('/working')
      .then((value) => { if (active) setLookedUpThread(value.hand_offs.find((item) => item.notebook === name && item.job_id === jobID)?.thread_id ?? ''); })
      .catch(() => undefined);
    return () => { active = false; };
  }, [askable, threadID, name, jobID]);
  // The field takes focus when the form opens, so a keyboard user can start typing at once.
  useEffect(() => {
    if (!askOpen) return;
    changesField.current?.focus();
    if (standalone && window.matchMedia(smallScreen).matches) changesField.current?.form?.scrollIntoView({ block: 'nearest' });
  }, [askOpen, standalone]);

  const heading = <Heading id={headingID} className={level === 1 ? undefined : 'sr-only'}>Review</Heading>;
  const section = { className: 'review', 'aria-labelledby': headingID, ref: sectionRef, tabIndex: -1 };
  if (loadError === 'failed') {
    return (
      <section {...section}>
        {heading}
        {!inRow && <>
          <ReviewError error={reviewLoadFailure} />
          <p><button type="button" className="secondary" onClick={retry}>Try again</button></p>
        </>}
      </section>
    );
  }
  if (loadError === 'missing') {
    return <section {...section}>{heading}{!inRow && <p className="muted" data-message="note" tabIndex={-1} data-outcome>{reviewMissingWords(review)}</p>}</section>;
  }
  if (!review) {
    return <section {...section}>{heading}<p className="muted" data-message="note">Loading the review…</p></section>;
  }
  const askThread = threadID || lookedUpThread;
  // sendChanges sends the instructions as a follow-up on the result's Thread. An identical retry reuses its Idempotency-Key.
  async function sendChanges(event: FormEvent) {
    event.preventDefault();
    const task = changes.trim();
    if (task === '' || !askThread) return;
    const body = { repository: name, task };
    const fingerprint = JSON.stringify(body);
    if (!changeAttempt.current || changeAttempt.current.fingerprint !== fingerprint) changeAttempt.current = { fingerprint, key: crypto.randomUUID() };
    const key = changeAttempt.current.key;
    setSendingChanges(true);
    setChangesError('');
    try {
      await jobCall<{ job: JobStatus }>(`/v1/threads/${encodeURIComponent(askThread)}/jobs`, 'POST', csrf, body, key);
      changeAttempt.current = null;
      setChanges('');
      setAskOpen(false);
      setChangesSent(true);
      announce('Sent');
    } catch (caught) {
      setChangesError(refusalMessage(caught, task));
      announce(refusalMessage(caught, task), 'assertive');
    } finally {
      setSendingChanges(false);
    }
  }
  const cancelChanges = () => {
    setAskOpen(false);
    sectionRef.current?.querySelector<HTMLButtonElement>('.review-actions .icon-action')?.focus();
  };

  return (
    <section {...section}>
      {heading}
      {(level !== 3 || review.checks_skipped) && (
        <div className="review-line">
          {level !== 3 && <TrustLine job={review} />}
          {review.checks_skipped && <span className="check-mark" data-check="quiet"><Icon name="clock" /><span>No automatic checks</span></span>}
        </div>
      )}
      {review.result && <p className="review-notice" data-message="note" data-outcome tabIndex={-1}>{kept ? 'Notes saved' : discardedWords}</p>}
      {review.pages.length === 0 && !review.result && <p className="empty">No pages changed.</p>}
      {review.pages.length > 0 && <DatabaseNotes review={review} decision={decision} folder={pictures} Heading={Subheading} />}
      {!inRow && <ReviewError error={error} />}
      {!closed && (
        <>
          <div className="review-actions actions">
            {!inRow && <ConfirmButton decision={decision} />}
            {!inRow && kept && keptAction}
            {askable && askThread && <PageMenu label="Review options">
              <button type="button" data-action="ask" onClick={() => { setChangesSent(false); setAskOpen(true); }} disabled={busy || sendingChanges}>Change this</button>
            </PageMenu>}
          </div>
          {changesSent && askable && <p data-message="note" className="notebook-status">Sent. When the new result is ready, find it on the Board.</p>}
          {askOpen && askable && askThread && (
            <form className="notebook-form review-ask" onSubmit={sendChanges} aria-labelledby={`${headingID}-ask`}>
              <h3 id={`${headingID}-ask`}>Change this</h3>
              <label htmlFor={`${headingID}-changes`}>What should change?</label>
              <textarea id={`${headingID}-changes`} ref={changesField} className="page-textarea" rows={4} value={changes} disabled={sendingChanges} aria-invalid={changesError ? true : undefined} onChange={(event) => setChanges(event.target.value)} />
              {changesError && <p data-message="error" className="notebook-error">{changesError}</p>}
              <div className="actions">
                <button type="submit" aria-busy={sendingChanges || undefined} disabled={sendingChanges || changes.trim() === ''}>{sendingChanges ? 'Sending…' : 'Send'}</button>
                <button type="button" className="secondary" onClick={cancelChanges} disabled={sendingChanges}>Cancel</button>
              </div>
            </form>
          )}
        </>
      )}
      {!standalone && <IconLink className="inline-review-link" icon={level === 2 ? 'expand' : 'external'} label="Open this review on its own page" href={notebookResultHref(name, jobID)} />}
    </section>
  );
}

// ResultScreen is the review on its own page, at #notebook/<name>/result/<job id>.
export function ResultScreen({ csrf, name, jobID }: { csrf: string; name: string; jobID: string }) {
  return (
    <section className="notebook-page review-screen">
      <p><IconLink icon="back" label="Back to notes" href={notebookHref(name)} /></p>
      <NotebookReview name={name} jobID={jobID} csrf={csrf} level={1} standalone />
    </section>
  );
}
