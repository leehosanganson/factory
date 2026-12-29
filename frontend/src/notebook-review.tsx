import { smallScreen } from './layout';
import { Icon, IconLink, type IconName } from './icons';
import { MenuButton } from './layer';
import { useEffect, useRef, useState } from 'react';
import type { FormEvent, ReactNode } from 'react';
import { StatusChip } from './status';
import { Markdown } from './markdown';
import { splitHead } from './page-types';
import { LoadedPageLinks, PageLinks } from './page-links';
import { isPagePath, isPicturePath } from './page-names';
import { Picture, PictureFolder } from './picture';
import { TrustLine, type RunDetails } from './trust-line';
import { announce, useAnnounce } from './announcer';
import { runAction, ToastSlot, UndoChip, useToastLive } from './actions';
import { jobCall, notebookCall, NotebookError, type JobStatus, type WorkingHandOff } from './notebook-api';
import { historyHref, notebookHref, notebookResultHref, pageHref } from './notebook-links';
import { notebookJobStatus, refusalMessage } from './notebook-hand';

export function PageMenu({ children, label = 'Page options' }: { children: ReactNode; label?: string }) {
  return <MenuButton label={label} className="page-download" menuClassName="download-options">{children}</MenuButton>;
}

// The review of an agent's result. It shows what the agent changed in the notebook as readable text, then offers
// Keep, Discard and Restore the version before this. The server authorizes each review and action.
type ReviewRegion = { before_start: number; before_end: number; after_start: number; after_end: number; before: string; after: string };
type ReviewPage = { path: string; title: string; status: string; problem?: string; regions: ReviewRegion[] };
type ReviewResult = RunDetails & { checks_skipped?: boolean; kept: boolean; pages: ReviewPage[]; truncated: boolean; truncated_reason?: string; combined?: { request: string }; combine_job?: string; sources?: string[] };
// Keep, Discard and Restore each send one request. Combine starts an agent job; the three choices settle the result by hand.
type ReviewAction = 'keep' | 'keep-rest' | 'discard' | 'restore' | 'combine' | 'mine' | 'factory' | 'both';
type ReviewOutcome = '' | 'kept' | 'discarded' | 'restored' | 'settled' | 'superseded';
type ReviewLoad = '' | 'missing' | 'failed';
type ChoiceAction = 'mine' | 'factory' | 'both';

const reviewActionPaths: Record<'keep' | 'discard' | 'restore', string> = { keep: 'keep', discard: 'discard', restore: 'restore-before' };
const combineStarting = "Combining your changes with Factory's…";
const combineWords = "An agent will read your page and Factory's changes and write one page for you to review. Nothing is kept until you say so.";
const combinedWords = "This combines your changes with Factory's.";
const combineLimitWords = 'Factory has tried to combine these twice.';
const combineFailedWords = "Factory couldn't combine these pages. Choose what to keep:";
const combiningLeaveWords = "You'll see the combined page here when it's ready. You can leave this page.";
const choiceNotices: Record<ChoiceAction, string> = {
  mine: "Kept your pages. Factory's changes are not in your notes.",
  factory: "Kept. Factory's version of the pages you both changed is now in your notes.",
  both: "Kept both versions. Each page you both changed has your text, then Factory's.",
};
const choiceLines: Record<ChoiceAction | 'discard', string> = {
  mine: "Keep your pages as they are. Factory's changes are not kept, and this review closes.",
  factory: "Use Factory's version of each page you both changed. Your text on those pages is replaced.",
  both: "Keep your text and Factory's text on each page you both changed, one under the other.",
  discard: "Drop Factory's changes without keeping them. This can't be undone.",
};
const choiceLabels: Record<ChoiceAction, string> = { mine: 'Keep mine', factory: "Use Factory's", both: 'Keep both' };
const choiceAsks: Record<ChoiceAction, string> = {
  mine: "Keep your pages as they are? Factory's changes will not be kept, and this review closes.",
  factory: "Use Factory's version of each page you both changed? Your text on those pages is replaced, and it stays in each page's History. Other changes are kept.",
  both: "Keep both versions on each page you both changed? Your text stays, with Factory's text below a divider. Other changes are kept.",
};
const choiceYes: Record<ChoiceAction, string> = { mine: 'Yes, keep mine', factory: "Yes, use Factory's", both: 'Yes, keep both' };
const reviewMarks: Record<string, { icon: IconName; word: string }> = { added: { icon: 'pageNew', word: 'New page' }, changed: { icon: 'pageChanged', word: 'Changed' }, removed: { icon: 'pageRemoved', word: 'Removed' } };
const newPictureMark = { icon: 'pageNew', word: 'New picture' } as const;
const reviewCannotKeep = "Can't keep";
const reviewLeftOut = 'Left out';
const reviewWillBeLeftOut = 'Will be left out';
// cannotKeepWords summarises the changes Factory cannot keep, above Discard, when no page of the result can be kept.
// The server would refuse any Keep, so Keep is not offered.
const cannotKeepWords = (left: ReviewPage[]) => `${changeCount(left)} can't be kept, so this result can't be kept. Discard these changes, then hand the work to an agent again.`;
// cannotKeepSomeWords is the summary when some pages can be kept: it names the pages and files that will be left out.
const cannotKeepSomeWords = (left: ReviewPage[], keepable: ReviewPage[]) => `${changeCount(left)} can't be kept (${nameList(left.map(pageTitleOf))}), so ${left.length === 1 ? 'it will' : 'they will'} be left out if you keep the rest. The other ${changeCount(keepable)} can be kept.`;
// keepSomeAsk is the question before Keep of the pages that can be kept, and what happens to the rest.
const keepSomeAsk = (keepable: ReviewPage[], left: ReviewPage[]) => `Keep the ${changeCount(keepable)} that can be kept? ${nameList(left.map(pageTitleOf))} ${left.length === 1 ? "can't be kept, so it is" : "can't be kept, so they are"} left out and not changed. You can restore the version before this from History.`;
// keptSomeWords says what a partial Keep kept and what it left out.
const keptSomeWords = (keepable: ReviewPage[], left: ReviewPage[]) => `Kept ${changeCount(keepable)}. ${nameList(left.map(pageTitleOf))} ${left.length === 1 ? "was" : "were"} left out, so ${left.length === 1 ? "it is" : "they are"} not in your notes.`;
const isPicture = (page: ReviewPage) => isPicturePath(page.path);
// A changed file that is not one of the notebook's pages or pictures is named by its path rather than a title.
const isOutsidePages = (page: ReviewPage) => !isPagePath(page.path) && !isPicture(page);
const pageTitleOf = (page: ReviewPage) => (isOutsidePages(page) ? page.path : page.title || pageFile(page.path));
// changeCount counts changed pages, pictures and other files apart, such as "2 pages, 1 picture and 1 file".
function changeCount(changes: ReviewPage[]): string {
  const files = changes.filter(isOutsidePages).length;
  const pictures = changes.filter(isPicture).length;
  const counts: [number, string][] = [[changes.length - files - pictures, 'page'], [pictures, 'picture'], [files, 'file']];
  return nameList(counts.filter(([count]) => count > 0).map(([count, word]) => `${count} ${word}${count === 1 ? '' : 's'}`));
}
const outsideLeftOutWords = "This file is outside your notes, so Factory can't keep it. It will be left out if you keep the rest.";
// leftOutWords is the sentence shown for a change that will be left out when the rest can be kept: the reason, then
// what happens. The reason for a page or a picture is the server's problem without its next step.
const leftOutWords = (page: ReviewPage) => (isOutsidePages(page) ? outsideLeftOutWords : `${(page.problem ?? '').split('. Discard these changes')[0]}. It will be left out if you keep the rest.`);
// nameList ends a long list of names with "and N more".
function nameList(names: string[]): string {
  const shown = names.length > 3 ? [...names.slice(0, 3), `${names.length - 3} more`] : names;
  return shown.length === 1 ? shown[0] : `${shown.slice(0, -1).join(', ')} and ${shown[shown.length - 1]}`;
}
const reviewLoadFailure = "Factory couldn't load this review. Try again.";
const reviewActionFailure = "Factory couldn't finish that. Try again.";
const reviewMissingWords = 'This result is no longer saved. It may have been discarded.';
const keepWords = 'Keep these changes in your notes. You can restore the version before this from History.';
const discardWords = "Discard these changes? This can't be undone.";
const restoreWords = "Restore the version before this? The pages this result changed go back to how they were before it was kept. The newer text stays in each page's History.";
const keptWords = 'Kept. These changes are now in your notes.';
const keptStateWords = 'These changes are in your notes.';
const notKeptStateWords = 'These changes are not in your notes.';
const restoredStateWords = 'The pages show the versions from before this was kept.';
const discardedWords = 'Discarded. These changes are not in your notes.';
const restoredWords = "Restored. The pages show the versions from before this was kept. The newer text is still in each page's History.";
const clashLead = "Your pages changed while Factory was working, so these changes can't be kept as they are. Combine them into one page you can review, or discard Factory's changes.";
const staleWords = 'These pages changed after this was kept, so nothing was restored. Open History on each page to choose a version:';
const stalePictureWords = 'These changed after this was kept, so nothing was restored:';

// namesFile reports whether text names file on its own, not as part of a longer name such as data.md for a.md.
function namesFile(text: string, file: string): boolean {
  for (let at = text.indexOf(file); at >= 0; at = text.indexOf(file, at + 1)) {
    const before = text[at - 1] ?? '';
    const after = text[at + file.length] ?? '';
    if (!/[A-Za-z0-9_.-]/.test(before) && !/[A-Za-z0-9_-]/.test(after)) return true;
  }
  return false;
}

// sourcePlaces lists the page or section given right after each place text names file, such as "p. 4" in
// "(Survey 2026.pdf, p. 4)", once each and in the order they appear.
const sourcePlacePattern = /^[`*_]*\s*[,:]?\s*((?:pp?\.|pages?|sections?|sec\.|§|slides?|rows?|tables?|chapters?|ch\.)\s*\d[\dA-Za-z.]*(?:\s*[-–]\s*\d[\dA-Za-z.]*)?)/i;
function sourcePlaces(text: string, file: string): string[] {
  const places: string[] = [];
  for (let at = text.indexOf(file); at >= 0; at = text.indexOf(file, at + 1)) {
    const before = text[at - 1] ?? '';
    const after = text[at + file.length] ?? '';
    if (/[A-Za-z0-9_.-]/.test(before) || /[A-Za-z0-9_-]/.test(after)) continue;
    const place = sourcePlacePattern.exec(text.slice(at + file.length, at + file.length + 40))?.[1].replace(/\s+/g, ' ').replace(/\.$/, '');
    if (place && !places.includes(place)) places.push(place);
  }
  return places;
}

const maxShownPlaces = 8;
const maxShownUnsourced = 20;
const maxUnsourcedLine = 160;

// sourceWords says whether the changed text names file, and which pages or sections it gives for it.
function sourceWords(text: string, file: string): string {
  if (!namesFile(text, file)) return '(not named in these changes)';
  const places = sourcePlaces(text, file);
  if (places.length === 0) return '(named in these changes, with no page or section)';
  const shown = places.slice(0, maxShownPlaces).join(', ');
  const more = places.length > maxShownPlaces ? `, and ${places.length - maxShownPlaces} more` : '';
  return `(named in these changes: ${shown}${more})`;
}

// unsourcedLines lists the added lines that state a number but name none of the given files and no web link. These are
// the facts a person should check before relying on them. Headings, table rules, code and date markers are left out.
function unsourcedLines(pages: ReviewPage[], sources: string[]): string[] {
  const lines: string[] = [];
  for (const page of pages) {
    for (const region of page.regions) {
      const earlier = new Set(region.before.split('\n').map((line) => line.trim()));
      let fenced = false;
      for (const raw of region.after.split('\n')) {
        const line = raw.trim();
        if (/^(```|~~~)/.test(line)) {
          fenced = !fenced;
          continue;
        }
        if (fenced || line === '' || earlier.has(line) || line.startsWith('#')) continue;
        if (/^\|?\s*:?-{3,}/.test(line)) continue;
        if (!/\d/.test(line.replace(/^(?:[-*+]|\d+[.)])\s+/, '').replace(/@\d{4}-\d{2}-\d{2}/g, ''))) continue;
        if (/https?:\/\//i.test(line) || sources.some((file) => namesFile(line, file))) continue;
        const shown = line.startsWith('|') ? line.replace(/^\||\|$/g, '').split('|').map((cell) => cell.trim()).join(' · ') : line;
        if (!lines.includes(shown)) lines.push(shown);
      }
    }
  }
  return lines;
}

// ReviewSources names the source files the hand-off gave the agent, says whether the changed text names each one and
// with which pages or sections, and lists added lines with numbers that name no source.
function ReviewSources({ sources, pages }: { sources: string[]; pages: ReviewPage[] }) {
  const after = pages.flatMap((page) => page.regions.map((region) => region.after)).join('\n');
  const unsourced = unsourcedLines(pages, sources);
  return (
    <div className="review-sources">
      <p className="review-caption">Sources you gave the agent:</p>
      <ul aria-label="Sources you gave the agent">
        {sources.map((file) => (
          <li key={file}>
            <span className="hand-source-name">{file}</span>{' '}
            <span className="muted">{sourceWords(after, file)}</span>
          </li>
        ))}
      </ul>
      {unsourced.length === 0 ? (
        <p className="muted">Every checked added line with a number names one of these files or a web link.</p>
      ) : (
        <details className="review-unsourced">
          <summary>{unsourced.length === 1 ? '1 added line with a number names no source' : `${unsourced.length} added lines with numbers name no source`}</summary>
          <p className="muted">These lines name none of your files and no web link. Check them before you rely on them.</p>
          <ul aria-label="Added lines with no source">
            {unsourced.slice(0, maxShownUnsourced).map((line) => (
              <li key={line}>{line.length > maxUnsourcedLine ? `${line.slice(0, maxUnsourcedLine)}…` : line}</li>
            ))}
          </ul>
          {unsourced.length > maxShownUnsourced && <p className="muted">{`And ${unsourced.length - maxShownUnsourced} more.`}</p>}
        </details>
      )}
    </div>
  );
}

// pageFile is the page's file name, such as plan.md, from a path such as pages/plan.md.
function pageFile(path: string): string {
  return path.replace(/^pages\//, '');
}

// hasHistory is false for a picture: only pages have a History to open.
const hasHistory = (file: string) => !isPicturePath(`pages/${file}`);

// readRegion splits what a page's head says, such as its type, from the text under it. The dashes around a head are left
// out. Only a change that starts at the page's first line can hold its head.
function readRegion(source: string, start: number): [facts: string, text: string] {
  const [head, text] = start > 1 ? ['', source.trimEnd()] : splitHead(source.trimEnd());
  return [head && head.split('\n').slice(1).filter((line) => line.trim() && line.trim() !== '---').join('\n\n') + '\n\n', text.replace(/^\n+/, '')];
}

// ReviewRegionBlocks shows one changed place in a page. The text is shown with the bounded Markdown renderer, so a
// heading or list reads as one, and a region that starts or ends inside a list or code block still shows its text.
// Removed text is struck through and new text is underlined; a screen reader hears the words instead.
// A new page's first heading is left out when it only repeats the title above it.
function ReviewRegionBlocks({ region, title, folder }: { region: ReviewRegion; title?: string; folder: string }) {
  const added = region.before === '';
  const removed = region.after === '';
  const [facts, text] = readRegion(region.after, region.after_start);
  const [first, ...rest] = text.split('\n');
  const after = facts + (title && rest.join('').trim() && first.trim() === `# ${title}` ? rest.join('\n') : text);
  return (
    <div className="review-region">
      {!added && (
        <div className="review-block">
          <span className="visually-hidden">Before</span>
          <div className="review-text"><PictureFolder value={`${folder}/before`}><Markdown source={readRegion(region.before, region.before_start).join('')} shift={3} /></PictureFolder></div>
        </div>
      )}
      {!removed && (
        <div className="review-block review-after">
          <span className="visually-hidden">{added ? 'Added' : 'After'}</span>
          <div className="review-text"><PictureFolder value={`${folder}/after`}><Markdown source={after} shift={3} /></PictureFolder></div>
        </div>
      )}
    </div>
  );
}

// ReviewPicture shows a picture the result adds, changes or removes, as the agent found it and as it left it.
function ReviewPicture({ page, folder }: { page: ReviewPage; folder: string }) {
  const address = encodeURIComponent(pageFile(page.path));
  return (
    <div className="review-pictures">
      {page.status !== 'added' && (
        <div className="review-block">
          <span className="visually-hidden">Before</span>
          <PictureFolder value={`${folder}/before`}><Picture address={address} alt={pageTitleOf(page)} /></PictureFolder>
        </div>
      )}
      {page.status !== 'removed' && (
        <div className="review-block review-after">
          <span className="visually-hidden">{page.status === 'added' ? 'Added' : 'After'}</span>
          <PictureFolder value={`${folder}/after`}><Picture address={address} alt={pageTitleOf(page)} /></PictureFolder>
        </div>
      )}
    </div>
  );
}

// NotebookReview shows one agent result. Level 1 stands alone, level 2 sits below the page title and level 3 is inside a request.
// keptAction is what a request that is still open offers once the result is kept.
export function NotebookReview({ name, jobID, csrf, level, standalone = false, threadID = '', onUpdate, keptAction }: { name: string; jobID: string; csrf: string; level: 1 | 2 | 3; standalone?: boolean; threadID?: string; onUpdate?: () => void; keptAction?: ReactNode }) {
  const [review, setReview] = useState<ReviewResult>();
  const [loadError, setLoadError] = useState<ReviewLoad>('');
  const [loadAttempt, setLoadAttempt] = useState(0);
  const [pending, setPending] = useState<ReviewAction | ''>('');
  const [busy, setBusy] = useState(false);
  const [outcome, setOutcome] = useState<ReviewOutcome>('');
  const [error, setError] = useState('');
  const [clash, setClash] = useState<string[]>();
  const [stale, setStale] = useState<string[]>();
  const [released, setReleased] = useState(false);
  const [limited, setLimited] = useState(false);
  // A result settled another way stays open with only Discard, so the person can still remove the saved copy.
  const [elsewhere, setElsewhere] = useState(false);
  const [combineJob, setCombineJob] = useState<JobStatus>();
  const [settled, setSettled] = useState(0);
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
  const inFlight = useRef(false);
  // An Idempotency-Key is kept until its request is answered, so a retry after a lost reply does not run twice.
  const keys = useRef<Partial<Record<ReviewAction, string>>>({});
  const sectionRef = useRef<HTMLElement>(null);
  const resultPath = `/${encodeURIComponent(name)}/results/${encodeURIComponent(jobID)}`;
  // The pictures the review shows are the result's own, so they do not change when the notebook does.
  const pictures = `results/${encodeURIComponent(jobID)}/pictures`;
  const headingID = `review-heading-${jobID}`;
  // An action's result shows in place, as this review's toast; once it ends, the state line and its Undo chip show.
  const resultScope = `review:${jobID}`;
  const toastLive = useToastLive(resultScope);
  const Heading = level === 1 ? 'h1' : level === 2 ? 'h2' : 'h3';
  const Subheading = level === 1 ? 'h2' : level === 2 ? 'h3' : 'h4';

  const askable = !!review && outcome === '' && !review.kept && !released && !elsewhere;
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

  useEffect(() => {
    let active = true;
    notebookCall<ReviewResult>(resultPath)
      .then((value) => {
        if (!active) return;
        setReview({ ...value, pages: value.pages ?? [] });
        // A combine still running from an earlier visit is shown again, so a reload does not offer the clash afresh.
        if (value.combine_job) {
          jobCall<JobStatus>(`/v1/jobs/${encodeURIComponent(value.combine_job)}`)
            .then((job) => { if (active) setCombineJob(job); })
            .catch(() => undefined);
        }
      })
      .catch((caught) => {
        if (!active) return;
        setLoadError(caught instanceof NotebookError && caught.code === 'not_found' ? 'missing' : 'failed');
      });
    return () => { active = false; };
  }, [resultPath, loadAttempt]);

  // Moving focus keeps keyboard and screen reader users on what changed: a confirm panel takes focus when it opens,
  // and the message an action leaves takes focus once the action has settled.
  // Cancel hands focus back to the action button that opened the confirm panel.
  const cancelledFrom = useRef('');
  const cancel = () => { cancelledFrom.current = pending; setPending(''); };
  useEffect(() => {
    if (pending) {
      const confirm = sectionRef.current?.querySelector<HTMLElement>('[data-confirm]');
      confirm?.focus();
      if (standalone && window.matchMedia(smallScreen).matches) confirm?.closest('.review-confirm')?.scrollIntoView({ block: 'nearest' });
    } else if (cancelledFrom.current) sectionRef.current?.querySelector<HTMLElement>(`[data-action="${cancelledFrom.current}"]`)?.focus();
    cancelledFrom.current = '';
  }, [pending, standalone]);
  useEffect(() => {
    if (settled) (sectionRef.current?.querySelector<HTMLElement>('[data-message="error"][data-outcome]') ?? sectionRef.current?.querySelector<HTMLElement>('[data-outcome]')
      ?? document.querySelector<HTMLElement>('.action-toast [data-outcome]'))?.focus();
  }, [settled]);

  // A combine job is checked again while it is queued or running, with the same delay as a hand-off's status.
  useEffect(() => {
    if (!combineJob || (combineJob.status !== 'queued' && combineJob.status !== 'running')) return;
    let active = true;
    const timer = window.setTimeout(() => {
      jobCall<JobStatus>(`/v1/jobs/${encodeURIComponent(combineJob.id)}`)
        .then((latest) => { if (active) setCombineJob(latest); })
        .catch(() => undefined);
    }, 3000);
    return () => { active = false; window.clearTimeout(timer); };
  }, [combineJob]);

  const heading = <Heading id={headingID} className={level === 1 ? undefined : 'sr-only'}>Review</Heading>;
  // An action's outcome takes focus, so it is read from there; loading and a failed load are announced.
  useAnnounce(loadError === 'failed' && reviewLoadFailure, 'assertive');
  useAnnounce(!loadError && !review && 'Loading the review', 'polite', 1000);
  if (loadError === 'failed') {
    return (
      <section className="review" aria-labelledby={headingID}>
        {heading}
        <p data-message="error" tabIndex={-1} data-outcome className="notebook-error">{reviewLoadFailure}</p>
        <p><button type="button" className="secondary" onClick={() => { setLoadError(''); setLoadAttempt((count) => count + 1); }}>Try again</button></p>
      </section>
    );
  }
  if (loadError === 'missing') {
    return <section className="review" aria-labelledby={headingID}>{heading}<p className="muted">{reviewMissingWords}</p></section>;
  }
  if (!review) {
    return <section className="review" aria-labelledby={headingID}>{heading}<p className="muted" data-message="note">Loading the review…</p></section>;
  }
  // The outcome of this screen decides what is offered: a result that is closed has no actions left.
  const closed = outcome === 'discarded' || outcome === 'restored' || outcome === 'settled' || outcome === 'superseded';
  const kept = !closed && (outcome === 'kept' || review.kept);
  const titleOf = (file: string) => review.pages.find((page) => pageFile(page.path) === file)?.title || file;
  const cannotKeepPages = review.pages.filter((page) => page.problem);
  const keepablePages = review.pages.filter((page) => !page.problem);
  const stateText = kept ? keptStateWords : outcome === 'discarded' || (outcome === 'settled' && !error) ? notKeptStateWords : outcome === 'restored' && !error ? restoredStateWords : '';
  const cannotKeep = cannotKeepPages.length;
  // Some pages can be kept: Keep offers those pages and leaves out the rest, including files outside the notebook's
  // pages, and the whole-result Keep is not offered. When no page can be kept, the whole-result summary stays.
  const keepSome = cannotKeep > 0 && keepablePages.length > 0;
  // keepNone: the server would refuse the whole result, so Keep is not offered and Discard becomes the main action.
  const keepNone = cannotKeep > 0 && !keepSome;
  const combining = combineJob !== undefined && (combineJob.status === 'queued' || combineJob.status === 'running' || combineJob.status === 'succeeded');
  const combineEnded = combineJob !== undefined && !combining;
  // Hand choices replace Combine once the combine has failed or has reached its limit.
  const handChoices = !closed && !kept && !released && !combining && !elsewhere && (limited || combineEnded);

  // keyFor reuses the key of a request that is not answered yet, and makes a new one otherwise.
  function keyFor(action: ReviewAction): string {
    keys.current[action] ??= crypto.randomUUID();
    return keys.current[action];
  }

  // restoreBefore restores the pages. When another plan is open the ticket stays closed, and the answer says so.
  async function restoreBefore() {
    const answer = await notebookCall<{ ticket_reopened?: boolean; message?: string } | undefined>(`${resultPath}/${reviewActionPaths.restore}`, 'POST', csrf);
    setError(answer?.ticket_reopened === false ? answer.message ?? '' : '');
  }

  // undoKeep takes a kept result back by restoring the version before it, as Restore does without its question.
  async function undoKeep() {
    try {
      await restoreBefore();
    } catch (caught) {
      throw new Error(caught instanceof NotebookError && caught.message ? caught.message : reviewActionFailure, { cause: caught });
    }
    setOutcome('restored');
    setReview((current) => current && { ...current, kept: false });
    onUpdate?.();
  }

  // write runs one review change through the action toast, which shows here in the review or in its ticket's message slot. A refusal is shown
  // inline below, with what it means for this result. A change that keeps pages can be undone.
  async function write(label: string, call: () => Promise<unknown>, undoable: boolean) {
    const outcome = await runAction({ label, run: call, undo: undoable ? undoKeep : undefined, target: resultScope, scope: resultScope, inlineFailure: true });
    if (!outcome.ok) throw outcome.error;
  }

  async function act(action: ReviewAction) {
    if (inFlight.current) return;
    inFlight.current = true;
    setBusy(true);
    setError('');
    setClash(undefined);
    setStale(undefined);
    try {
      if (action === 'combine') {
        const created = await notebookCall<{ job: JobStatus }>(`${resultPath}/combine`, 'POST', csrf, undefined, keyFor(action));
        delete keys.current[action];
        setPending('');
        setCombineJob(created.job);
      } else if (action === 'mine' || action === 'factory' || action === 'both') {
        await write(choiceNotices[action], () => notebookCall(`${resultPath}/choose`, 'POST', csrf, { choice: action }, keyFor(action)), action !== 'mine');
        delete keys.current[action];
        setPending('');
        if (action === 'mine') {
          setOutcome('settled');
        } else {
          setOutcome('kept');
          setReview((current) => current && { ...current, kept: true });
        }
      } else if (action === 'keep-rest') {
        // The body asks the server to keep the pages that can be kept and leave out the rest; the server checks them again.
        await write(keptSomeWords(keepablePages, cannotKeepPages), () => notebookCall(`${resultPath}/keep`, 'POST', csrf, { skip_pages_with_problems: true }), true);
        setPending('');
        setOutcome('kept');
        setReview((current) => current && { ...current, kept: true });
      } else {
        const words = action === 'keep' ? keptWords : action === 'discard' ? discardedWords : restoredWords;
        await write(words, () => action === 'restore' ? restoreBefore() : notebookCall(`${resultPath}/${reviewActionPaths[action]}`, 'POST', csrf), action === 'keep');
        setPending('');
        if (action === 'keep') {
          setOutcome('kept');
          setReview((current) => current && { ...current, kept: true });
        } else if (action === 'discard') {
          setOutcome('discarded');
        } else {
          setOutcome('restored');
          setReview((current) => current && { ...current, kept: false });
        }
      }
      if (action !== 'combine' && action !== 'discard' && action !== 'mine') onUpdate?.();
    } catch (caught) {
      setPending('');
      if (!(caught instanceof NotebookError)) {
        setError(reviewActionFailure);
        return;
      }
      // A refusal changed nothing on the server, so the next try sends a new request.
      delete keys.current[action];
      const pages = caught.pages.map(pageFile);
      switch (caught.code) {
        case 'notebook_changes_clash':
          setClash(pages);
          break;
        case 'notebook_pages_changed':
          setStale(pages);
          break;
        case 'notebook_no_clash':
          setError(caught.message);
          break;
        case 'combine_limit':
          setLimited(true);
          break;
        case 'result_kept':
          setReview((current) => current && { ...current, kept: true });
          setError(caught.message);
          break;
        case 'result_superseded':
          setOutcome('superseded');
          setError(caught.message);
          break;
        case 'result_handled':
          setOutcome('settled');
          setError(caught.message);
          break;
        case 'result_settled_elsewhere':
          setElsewhere(true);
          setError(caught.message);
          break;
        case 'keep_both_too_long':
          setError(caught.message);
          break;
        case 'result_released':
          setReleased(true);
          setError(caught.message);
          break;
        case 'result_not_kept':
          setReview((current) => current && { ...current, kept: false });
          setError(caught.message);
          break;
        case 'result_restored':
          setOutcome('restored');
          setError(caught.message);
          break;
        default:
          setError(caught.message || reviewActionFailure);
      }
    } finally {
      inFlight.current = false;
      setBusy(false);
      setSettled((count) => count + 1);
    }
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

  const asks: Record<ReviewAction, string> = { keep: keepWords, 'keep-rest': keepSomeAsk(keepablePages, cannotKeepPages), discard: discardWords, restore: restoreWords, combine: combineWords, ...choiceAsks };
  const yes: Record<ReviewAction, string> = { keep: 'Yes, keep these changes', 'keep-rest': `Yes, keep the ${changeCount(keepablePages)}`, discard: 'Yes, discard these changes', restore: 'Yes, restore it', combine: 'Yes, combine the changes', ...choiceYes };
  const busyWords: Record<ReviewAction, string> = { keep: 'Keeping…', 'keep-rest': 'Keeping…', discard: 'Discarding…', restore: 'Restoring…', combine: 'Starting…', mine: 'Keeping…', factory: 'Applying…', both: 'Keeping…' };

  return (
    <section className="review" aria-labelledby={headingID} ref={sectionRef}>
      {heading}
      {(level !== 3 || review.checks_skipped) && (
        <div className="review-line">
          {level !== 3 && <TrustLine job={review} />}
          {review.checks_skipped && <span className="check-mark" data-check="quiet"><Icon name="clock" /><span>No automatic checks</span></span>}
        </div>
      )}
      {review.combined && (
        <div className="review-combined">
          <p>{combinedWords}</p>
          <p className="muted">Original ticket: “{review.combined.request}”</p>
        </div>
      )}
      {/* Inside a ticket use its message slot, outside the scrolling review. */}
      {level !== 3 && <ToastSlot rank={3} scope={resultScope} />}
      {stateText && !toastLive && (
        <div className="review-state">
          <p data-message="note" tabIndex={-1} data-outcome className="review-notice">{stateText}</p>
          <UndoChip target={resultScope} />
        </div>
      )}
      {review.sources && review.sources.length > 0 && <ReviewSources sources={review.sources} pages={review.pages} />}
      {review.truncated && <p className="muted">Some of this review is left out. {review.truncated_reason}</p>}
      {review.pages.length === 0 && <p className="empty">No pages changed.</p>}
      {review.pages.length > 0 && !combining && (
        <ul className="review-pages" aria-label="Changed pages">
          {review.pages.map((page) => {
            const mark = page.status === 'added' && isPicture(page) ? newPictureMark : reviewMarks[page.status] ?? reviewMarks.changed;
            // A kept page's name opens it in the notebook.
            const open = kept && !page.problem && page.status !== 'removed' && !isPicture(page);
            return <li className="review-page" key={page.path}>
              <div className="review-page-head">
                <span className="review-page-mark" data-status={page.status} role="img" aria-label={mark.word} title={mark.word}><Icon name={mark.icon} /></span>
                <Subheading>{open ? <a href={pageHref(name, pageFile(page.path))}>{pageTitleOf(page)}</a> : pageTitleOf(page)}</Subheading>
                {page.problem && <span className="review-status">{kept ? reviewLeftOut : keepSome ? reviewWillBeLeftOut : reviewCannotKeep}</span>}
              </div>
              {page.problem && !kept && <p className="review-problem">{keepSome ? leftOutWords(page) : page.problem}</p>}
              {isPicture(page) && !page.problem && <PageLinks name={name} pages={null}><ReviewPicture page={page} folder={pictures} /></PageLinks>}
              <LoadedPageLinks name={name} text={page.regions.map((region) => `${region.before}\n${region.after}`).join('\n')}>
                {page.regions.map((region, index) => <ReviewRegionBlocks key={index} region={region} folder={pictures} title={page.status === 'added' && index === 0 ? pageTitleOf(page) : undefined} />)}
              </LoadedPageLinks>
            </li>;
          })}
        </ul>
      )}
      {combining && combineJob && (
        <section className="review-combining" data-message="note" tabIndex={-1} data-outcome aria-labelledby={`${headingID}-combining`}>
          <p id={`${headingID}-combining`}><strong>{combineStarting}</strong></p>
          <StatusChip as="p" status={notebookJobStatus(combineJob)}/>
          <p>{combiningLeaveWords}</p>
          {combineJob.status === 'succeeded'
            ? <p><a href={notebookResultHref(name, combineJob.id)}>Review the combined changes</a></p>
            : <p className="muted">Its progress also shows under <a className="back-link" href="#threads-title">Board</a>.</p>}
        </section>
      )}
      {clash && !closed && !elsewhere && !combining && !pending && (
        <div className="review-confirm" data-message="error" tabIndex={-1} data-outcome>
          <p>{clashLead}</p>
          <ul className="review-links review-history" aria-label="Pages to check">
            {clash.map((file) => <li key={file}>{hasHistory(file) ? <a href={historyHref(name, file)}>History for {titleOf(file)}</a> : titleOf(file)}</li>)}
          </ul>
        </div>
      )}
      {stale && !closed && (
        <div className="review-confirm" data-message="error" tabIndex={-1} data-outcome>
          <p>{stale.some(hasHistory) ? staleWords : stalePictureWords}</p>
          <ul className="review-links">
            {stale.map((file) => <li key={file}>{hasHistory(file) ? <a href={historyHref(name, file)}>Open History for {titleOf(file)}</a> : titleOf(file)}</li>)}
          </ul>
        </div>
      )}
      {error && <p data-message="error" tabIndex={-1} data-outcome className="notebook-error">{error}</p>}
      {cannotKeep > 0 && !closed && !kept && !released && !elsewhere && !combining && !handChoices && (!pending || pending === 'keep' || pending === 'keep-rest') && (
        <p className="review-cannot-keep">{keepSome ? cannotKeepSomeWords(cannotKeepPages, keepablePages) : cannotKeepWords(cannotKeepPages)}</p>
      )}
      {pending && !closed && (
        <div className="review-confirm">
          <p>{asks[pending]}</p>
          <div className="actions">
            <button type="button" className={pending === 'discard' ? 'danger' : undefined} data-confirm onClick={() => void act(pending)} disabled={busy}>{busy ? busyWords[pending] : yes[pending]}</button>
            <button type="button" className="secondary" onClick={cancel} disabled={busy}>Cancel</button>
          </div>
        </div>
      )}
      {handChoices && !pending && (
        <section className="review-choices" aria-labelledby={`${headingID}-choices`}>
          <p id={`${headingID}-choices`} className="review-caption">{combineFailedWords}</p>
          {limited && <p className="muted">{combineLimitWords}</p>}
          <ul className="review-choice-list">
            {(['mine', 'factory', 'both'] as const).map((choice) => (
              <li key={choice} className="review-choice">
                <button type="button" className="secondary" data-action={choice} aria-describedby={`${headingID}-${choice}`} onClick={() => setPending(choice)} disabled={busy}>{choiceLabels[choice]}</button>
                <p id={`${headingID}-${choice}`} className="muted">{choiceLines[choice]}</p>
              </li>
            ))}
            <li className="review-choice review-choice-discard">
              <button type="button" className="danger-text" data-action="discard" aria-describedby={`${headingID}-discard`} onClick={() => setPending('discard')} disabled={busy}>Discard these changes</button>
              <p id={`${headingID}-discard`} className="muted">{choiceLines.discard}</p>
            </li>
          </ul>
        </section>
      )}
      {!closed && !pending && !combining && !handChoices && (
        <>
          <div className="review-actions actions">
            {!kept && !released && !clash && !elsewhere && !keepSome && !keepNone && <button type="button" data-action="keep" onClick={() => setPending('keep')} disabled={busy} aria-label="Keep these changes" title="Keep these changes">Keep</button>}
            {!kept && !released && !clash && !elsewhere && keepSome && <button type="button" data-action="keep-rest" onClick={() => setPending('keep-rest')} disabled={busy}>Keep the {changeCount(keepablePages)} that can be kept</button>}
            {!kept && !released && clash && !elsewhere && <button type="button" data-action="combine" onClick={() => setPending('combine')} disabled={busy}>Combine the changes</button>}
            {!kept && <button type="button" className="danger-text" data-action="discard" onClick={() => setPending('discard')} disabled={busy} aria-label="Discard these changes" title="Discard these changes">Discard</button>}
            {kept && keptAction}
            {kept && !released && <button type="button" className="secondary" data-action="restore" onClick={() => setPending('restore')} disabled={busy}>Restore the version before this</button>}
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
