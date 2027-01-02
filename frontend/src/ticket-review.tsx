import { IconLink } from './icons';
import { RequestReview, type Session, type Job } from './request-review';
import { api } from './api';
import { limitationWords } from './limitation-words';
import type { ProjectSource } from './project-source';
import type { Address } from './use-address';
import type { Schedules } from './use-schedules';
import type { OpenTicket } from './use-open-ticket';
import type { LiveTickets } from './use-live-tickets';
import type { TicketChanges } from './use-ticket-changes';
import type { TicketActions } from './use-ticket-actions';

type Props = {
  session: Session; address: Address; notice: string; ticket: OpenTicket; changes: TicketChanges; actions: TicketActions; ticketChanged: LiveTickets['ticketChanged'];
  projectSource?: ProjectSource; firstRequestID: string; repeatOnSchedule: Schedules['repeatOnSchedule'];
};

// TicketReview is the open ticket, in the side panel of the Board or on its own page.
export function TicketReview({ session, address: { requestID, fullPage }, notice, ticket, changes, actions, ticketChanged, projectSource, firstRequestID, repeatOnSchedule }: Props) {
  const { thread, threadJobs, threadGoal, setThreadGoal, threadReadOnly, unavailable, threadHeading, threadPending, inspectThread, detailChanged } = ticket;
  const { assign, preview, applyFields } = changes;
  const { readEntries, sendComment, sendInstruction, sendFollowup, completeThread, approveThread } = actions;
  return (
    <section className="thread-review" aria-label={fullPage ? "Ticket review" : undefined}>
      {notice && <div className="notice error" data-message="error">{notice}</div>}
      {thread?.id === requestID ? <RequestReview
        key={thread.id} thread={preview(thread)} detailChanged={detailChanged} threadJobs={threadJobs} threadReadOnly={threadReadOnly}
        threadHeading={threadHeading} session={session} firstRequestID={firstRequestID}
        threadGoal={threadGoal} setThreadGoal={setThreadGoal} projectSource={projectSource}
        limitationWords={limitationWords} threadPending={threadPending} assign={assign} applyDates={applyFields}
        sendFollowup={sendFollowup} readEntries={readEntries} sendComment={sendComment} sendInstruction={sendInstruction}
        completeThread={completeThread} approveThread={approveThread} inspectThread={inspectThread} ticketChanged={ticketChanged} repeatOnSchedule={repeatOnSchedule}
        cancel={(id) => api(`/v1/jobs/${encodeURIComponent(id)}/cancel`, { method: 'POST' }, session.csrf).then(() => undefined)}
        readStatus={(id) => api<Job>(`/v1/jobs/${encodeURIComponent(id)}`, {}, session.csrf).then((latest) => latest.status)}
      /> : unavailable === requestID ? (
        <><p data-message="note">This ticket is not available.</p>{!fullPage && <IconLink className="request-back" icon="back" label="Back to the Board" href="#workbench" />}</>
      ) : <p data-message="note">Loading ticket…</p>}
    </section>
  );
}
