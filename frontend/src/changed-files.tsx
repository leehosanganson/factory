import { updatedAgo } from './dates';
import { createContext, useContext, useId, useMemo, useRef, useState, type ReactNode } from 'react';
import { IconButton, IconLink } from './icons';
import { useChangeRequest } from './change-request';
import type { ProjectSource } from './project-source';
import { isNotebookJob, isUnfinishedJob } from './run-checks';
import { DocumentPreview, useFileLines } from './document-result';
import { documentParts, isRemovedDocument } from './document-parts';
import type { NoteScope } from './line-notes';
import { useAnnounce } from './announcer';
import type { PullRequestReview, Job, ChangedFile } from './request-review';

function DocumentChange({ file, jobID, notes }: { file: ChangedFile; jobID?: string; notes?: NoteScope }) {
  const place = useRef<HTMLDivElement>(null);
  const { lines, cut } = useFileLines(file, place, jobID);
  const parts = useMemo(() => documentParts(file, lines), [file, lines]);
  const removed = isRemovedDocument(file);
  return (
    <details open={!removed}>
      <summary>{removed ? <code className="removed-name"><span className="visually-hidden">Removed: </span>{file.path}</code> : <code>{file.path}</code>}</summary>
      <div ref={place}>{parts && <DocumentPreview file={file} lines={lines} parts={parts} cut={cut} notes={notes} />}</div>
    </details>
  );
}

export const plural = (count: number, word: string) => `${count} ${word}${count === 1 ? '' : 's'}`;
// linkURLOf returns the public link of the job's project, or undefined when the project is not a link project.
const linkURLOf = (job: Job, source?: ProjectSource) => {
  const alias = job.specification?.repository ?? '';
  return source && Object.prototype.hasOwnProperty.call(source.linkURLs, alias) ? source.linkURLs[alias] : undefined;
};

// hostOf returns the host name of a link, or an empty text when the link does not parse.
const hostOf = (link: string) => {
  try {
    return new URL(link).hostname;
  } catch {
    return '';
  }
};

// pullRequestOffer is what the operator can do in Settings so that the next change comes as a pull request. It is offered
// only where GitHub could give one.
export function pullRequestOffer(job: Job, gitlab: boolean, source?: ProjectSource) {
  if (gitlab || job.status !== 'succeeded' || job.pull_request || job.folder_result || !job.changes?.length || isNotebookJob(job)) return undefined;
  const link = linkURLOf(job, source);
  const connect = 'Connect GitHub';
  if (link === undefined) return source?.github === 'not_connected' ? connect : undefined;
  if (source?.github === 'unavailable' || hostOf(link) !== 'github.com') return undefined;
  return source?.github === 'connected' ? 'Add this repository in GitHub' : connect;
}

// htmlPreviewable is true for a changed text web page, the only kind of change the owner can preview as a page.
const htmlPreviewable = (file: ChangedFile) => !file.binary && /\.html?$/i.test(file.path);
const htmlPreviewNote = 'Scripts and external files are blocked.';
type HtmlPreviewState = { status: 'closed' } | { status: 'loading' } | { status: 'ready' } | { status: 'failed' };

// HtmlPreview shows a changed web page the way it will look. The page is loaded into an empty sandbox, so its scripts never run and it cannot reach Factory.
// The frame loads the page from its own address, where the server sends a policy that allows inline styles; a frame filled from here would get the dashboard's policy, which blocks them.
// The first request only finds out whether there is a page to show, because a frame does not tell when it was refused.
// Close returns focus to the Preview button, which stays in place while the panel is open.
export function HtmlPreview({ jobID, file }: { jobID: string; file: ChangedFile }) {
  const [state, setState] = useState<HtmlPreviewState>({ status: 'closed' });
  const previewButton = useRef<HTMLButtonElement>(null);
  const attempt = useRef(0);
  const panelID = `html-preview-${useId()}`;
  const open = state.status !== 'closed';
  const address = `/ui/api/v1/jobs/${encodeURIComponent(jobID)}/files?path=${encodeURIComponent(file.path)}`;
  async function openPreview() {
    const current = ++attempt.current;
    setState({ status: 'loading' });
    try {
      const response = await fetch(address, {
        credentials: 'same-origin',
        cache: 'no-store',
      });
      if (!response.ok) throw new Error(`Request failed (${response.status}).`);
      if (current === attempt.current) setState({ status: 'ready' });
    } catch {
      if (current === attempt.current) setState({ status: 'failed' });
    }
  }
  function close() {
    attempt.current++;
    setState({ status: 'closed' });
    previewButton.current?.focus();
  }
  useAnnounce(state.status === 'loading' && 'Loading the preview', 'polite', 1000);
  useAnnounce(state.status === 'failed' && 'The preview could not be loaded. Download the changed files (.zip) to open this page on your computer.', 'assertive');
  return (
    <div className="html-preview-row">
      <span id={panelID + '-name'}>{file.path}</span>
      <button
        aria-describedby={panelID + '-name'}
        ref={previewButton}
        type="button"
        className="secondary"
        aria-expanded={open}
        aria-controls={open ? panelID : undefined}
        onClick={() => (open ? close() : void openPreview())}
      >
        Preview
      </button>
      {open && (
        <section id={panelID} className="html-preview" aria-label={`Preview of ${file.path}`}>
          <p className="muted">{htmlPreviewNote}</p>
          {state.status === 'loading' && <p data-message="note">Loading the preview…</p>}
          {state.status === 'failed' && (
            <p data-message="error">The preview could not be loaded. Download the changed files (.zip) to open this page on your computer.</p>
          )}
          {state.status === 'ready' && (
            <iframe className="html-preview-frame" sandbox="" src={`${address}&view=page`} title={`Preview of ${file.path}`} />
          )}
          <p>
            <IconButton icon="close" label="Close preview" onClick={close} />
          </p>
        </section>
      )}
    </div>
  );
}
// documents says that the result is only documents, where the pull request is just how they are kept.
export function ReviewLine({ review, documents }: { review: PullRequestReview; documents?: boolean }): ReactNode {
  const cr = useChangeRequest();
  const host = cr.gitlab ? 'GitLab' : 'GitHub';
  const { state, by, at } = review;
  const actor = review.factory_by ? ' by ' + review.factory_by : by ? ' by @' + by : '';
  const when = at && new Date(at);
  const time = when && <>, <time dateTime={at} title={when.toLocaleString()}>{updatedAgo(when).replace('Just', 'just')}</time></>;
  switch (state) {
    case 'approved': return <>Approved{actor} on {host}{time}.</>;
    case 'changes_requested': return <>Changes requested{actor} on {host}.</>;
    case 'merged': return <span className="merged">{!review.factory_by ? 'Merged' : documents ? 'Approved' : 'Approved and merged'}{actor}{time}.</span>;
    case 'closed': return <>{cr.title} closed without merging.</>;
    default: return null;
  }
}

const pullLink = (job: Job) => job.pull_request?.url?.startsWith('https://') ? job.pull_request : undefined;
// Without a link to read the change elsewhere, the names say what it touched.
const showNames = (job: Job) => !job.download && !pullLink(job);

export function FileTotal({ job }: { job: Job }) {
  const [open, setOpen] = useState(false);
  const id = useId();
  const files = job.changes;
  if (!files?.length || showNames(job)) return null;
  const count = job.changes_truncated ? files.length + '+ files' : plural(files.length, 'file');
  if (job.status !== 'succeeded') return <span className="file-total">{count}</span>;
  return (
    <>
      <button type="button" className="file-total" aria-expanded={open} aria-controls={open ? id : undefined} onClick={() => setOpen(!open)}>
        {count}
      </button>
      {open && <div id={id} className="result-files">
        <ul>{files.map(file => <li key={file.path}><bdi>{file.path}</bdi></li>)}</ul>
        {job.changes_truncated && <span className="muted">More files not shown</span>}
      </div>}
    </>
  );
}

export const ShownResults = createContext<{ id?: string; pull?: boolean; download?: boolean }>({});

export function changedHead(job?: Job) {
  const pull = job?.pull_request;
  if (pull?.review?.state === 'merged' || pull?.review?.state === 'closed') return;
  if (!pull?.commit || !pull.head || pull.head.toLowerCase() === pull.commit.toLowerCase()) return;
  return { request: pull.url.includes('/-/merge_requests/') ? 'Merge request' : 'Pull request', commit: pull.head.slice(0, 7) };
}

// ChangesLink opens the pull request at its host. Its name also says which one, and where approving would merge it.
export function ChangesLink({ job, lands }: { job: Job; lands?: boolean }) {
  const cr = useChangeRequest();
  const pull = pullLink(job);
  if (!pull) return null;
  const name = cr.review(pull.number, lands ? pull.review?.base : undefined);
  return <a className="pr-link result-place" href={pull.url} target="_blank" rel="noreferrer noopener" aria-label={name} title={name}>Review {cr.gitlab ? 'MR !' : 'PR #'}{pull.number}</a>;
}

// ResultLinks says where one run's result is. While Approve is offered (lands), DecisionRow has the link and this names the branch.
export function ResultLinks({ job, secondary = false, teammate = false, lands = false }: { job: Job; secondary?: boolean; teammate?: boolean; lands?: boolean }) {
  const state = !teammate && job.pull_request?.review?.state;
  const needsReview = state === 'waiting' || state === 'changes_requested';
  const cr = useChangeRequest();
  const shown = useContext(ShownResults);
  const base = lands && pullLink(job)?.review?.base;
  const pull = lands || shown.id === job.id && shown.pull ? undefined : pullLink(job);
  return (
    <>
      {base && <span className="result-place-name">Merge into {base}</span>}
      {pull && (secondary ? <ChangesLink job={job}/> : <a className="secondary pr-link" href={pull.url} target="_blank" rel="noreferrer noopener">
        {needsReview && !cr.gitlab ? `Review on GitHub (#${pull.number})` : cr.open(pull.number)}
      </a>)}
      {job.download && !(shown.id === job.id && shown.download) && (secondary || job.pull_request || job.folder_result ? (
        <IconLink icon="download" label="Download the changed files (.zip)" className="download-link secondary"
          href={`/ui/api/v1/jobs/${encodeURIComponent(job.id)}/download`} download />
      ) : (
        <a className="main download-link" href={`/ui/api/v1/jobs/${encodeURIComponent(job.id)}/download`} download aria-label="Download the changed files (.zip)">
          Download
        </a>
      ))}
      <FileTotal key={job.id} job={job} />
    </>
  );
}
export function leadPage(job?: Job) {
  if (!job?.download || job.pull_request || !job.can_accept) return;
  return job.changes?.find(file => /^index\.html?$/i.test(file.path) && htmlPreviewable(file)) ?? job.changes?.find(htmlPreviewable);
}

export function ChangedFiles({ job, notes, teammate, previewed, copyShown }: { job: Job; copyShown?: boolean; notes?: NoteScope; teammate?: boolean; previewed?: ChangedFile }) {
  const unfinished = isUnfinishedJob(job);
  const names = showNames(job);
  const website = job.download && job.verification?.checks?.some((check) => check.name === 'website');
  const files = job.changes?.map((file) => {
    if (file === previewed) return null;
    if (documentParts(file)) return <li key={file.path}><DocumentChange file={file} jobID={job.download ? job.id : undefined} notes={notes} /></li>;
    if (job.download && htmlPreviewable(file)) return <li key={file.path}><HtmlPreview jobID={job.id} file={file} /></li>;
    return names && <li key={file.path}><code>{file.path}</code></li>;
  }).filter(Boolean);
  if (!files?.length && !website && !(unfinished && (pullLink(job) || (job.download && !copyShown)))) return null;
  const list = (
    <>
      <h3 className="visually-hidden">What changed</h3>
      {unfinished && !copyShown && <div className="result-links"><ResultLinks job={job} secondary teammate={teammate} /></div>}
      {!!files?.length && <ul className="changed-files">{files}</ul>}
      {names && job.changes_truncated && <p className="muted">More files not shown</p>}
      {website && <WebsiteSteps />}
    </>
  );
  if (!isUnfinishedJob(job)) return <div className="job-changes">{list}</div>;
  return (
    <div className="job-changes">
      <details className="unfinished-changes">
        <summary>Show the unfinished changes</summary>
        <p className="unfinished-caution">Don't use these changes yet. They are unfinished.</p>
        {list}
      </details>
    </div>
  );
}
// WebsiteSteps tells the owner of a website project how to get the downloaded change onto the live site. A website
// project is one Factory checked as a website, so the steps show only where they apply.
function WebsiteSteps() {
  return (
    <details className="website-steps">
      <summary>How to put this on your website</summary>
      <ol>
        <li>Download the changed files and open the zip.</li>
        <li>Open your web host's file manager, or the app you use to upload your site.</li>
        <li>
          Upload each file from the zip's <strong>files</strong> folder to the same place on your site. It replaces the old file.
        </li>
        <li>If READ-ME.txt in the zip lists files to delete, delete them on your site too.</li>
        <li>Open your website and check the changed pages.</li>
      </ol>
    </details>
  );
}
