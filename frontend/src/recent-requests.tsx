import { useEffect, useRef, useState } from 'react';
import { announce } from './announcer';
import { date } from './dates';
import { EmptyRequests } from './first-run-card';
import type { Job } from './request-review';
import { jobStatus, StatusChip } from './status';
import { updatedAgo } from './thread-card';

// recentRequestsStep is how many requests Recent requests shows at first, and how many more each Show more requests adds.
const recentRequestsStep = 10;

// RecentRequests lists the loaded requests newest first. It shows the first 10 and adds 10 more each time
// Show more requests is pressed, so the page stays short. When the last ones are shown the button goes away,
// so focus moves to the first request it revealed.
export function RecentRequests({ jobs, onOpen, onNewRequest }: { onNewRequest: () => void; jobs: Job[]; onOpen: (id: string) => void }) {
  const [shown, setShown] = useState(recentRequestsStep);
  const list = useRef<HTMLDivElement>(null);
  const focusAt = useRef<number | null>(null);
  useEffect(() => {
    const index = focusAt.current;
    focusAt.current = null;
    if (index !== null) list.current?.querySelectorAll<HTMLAnchorElement>('.job-link')[index]?.focus();
  }, [shown]);
  const newest = [...jobs].reverse();
  const visible = newest.slice(0, shown);
  function showMore() {
    if (shown + recentRequestsStep >= newest.length) focusAt.current = shown;
    setShown(shown + recentRequestsStep);
    announce(`Showing ${Math.min(shown + recentRequestsStep, newest.length)} of ${newest.length} requests.`);
  }
  return <>
    <div className="job-list" ref={list}>
      {visible.length ? (
        visible.map((job) => (
          <article className="job-row" key={job.id}>
            <a
              className="job-link"
              href={`#job-${encodeURIComponent(job.id)}`}
              title={job.id}
              onClick={(e) => {
                e.preventDefault();
                onOpen(job.id);
              }}
            >
              {jobLabel(job)}
            </a>
            <StatusChip status={jobStatus(job)} className="status"/>
            <time className="job-meta" dateTime={job.updated_at} title={`Sent ${date(job.created_at)} · Updated ${date(job.updated_at)}`}>{updatedAgo(new Date(job.updated_at))}</time>
          </article>
        ))
      ) : (
        <EmptyRequests onNewRequest={onNewRequest} />
      )}
    </div>
    {newest.length > recentRequestsStep && <div className="job-more">
      <p className="muted" data-message="note">Showing {visible.length} of {newest.length} requests.</p>
      {visible.length < newest.length && <button type="button" className="secondary" onClick={showMore}>Show more requests</button>}
    </div>}
  </>;
}

// jobLabel names a request by its task's first line. The server sends that line only for your own
// requests, so another person's request is named by who sent it and when.
export function jobLabel(job: Job) {
  const line = job.title || (job.specification ? shorten(job.specification.task) : '');
  if (line) return line;
  return job.submitter_name ? `Request by ${job.submitter_name}, ${date(job.created_at)}` : `Request from ${date(job.created_at)}`;
}

export function shorten(text: string): string {
  const line = text.trim().split('\n')[0];
  return line.length > 80 ? `${line.slice(0, 77)}…` : line;
}
