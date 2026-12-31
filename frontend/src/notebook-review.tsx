import { acceptAll, decisions, reloadPicks, type Picks, type Receipt } from './note-picks';
import { DatabaseNotes, type NotePage } from './database-notes';
import { smallScreen } from './layout';
import { Icon, IconLink, type IconName } from './icons';
import { MenuButton } from './layer';
import { useCallback, useEffect, useRef, useState } from 'react';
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
// Only a database result has a pictures list, even when there are no pages.
type DatabaseReview = Omit<ReviewResult, 'pages'> & { pictures: { file: string }[]; pages: NotePage[]; result?: Receipt };
const databaseReview = (review?: ReviewResult | DatabaseReview): review is DatabaseReview => !!review && 'pictures' in review && Array.isArray(review.pictures);

function loaded(review: ReviewResult | DatabaseReview, now: Decided, changed: string[] = []): Partial<Decided> {
  if (!databaseReview(review)) return { review: { ...review, pages: review.pages ?? [] } };
  let pages = review.pages;
  if (review.result) {
    // A receipt has no text. Never attach it to a different set of versions.
    if (!pages.length && databaseReview(now.review)) pages = now.review.pages;
    const seen = new Map(review.result.decisions.map(d => [d.id, d.seen]));
    if (pages.length !== seen.size || pages.some(page => seen.get(page.id) !== page.seen)) pages = [];
  }
  const picks = review.result ? Object.fromEntries(review.result.decisions.map(d => [d.id, d.pick]))
    : databaseReview(now.review) ? reloadPicks(now.review.pages, now.picks, review.pages, changed) : acceptAll(review.pages);
  return { review: { ...review, pages }, picks, outcome: review.result ? review.result.kept ? 'kept' : 'discarded' : '' };
}

// Folder actions: Keep, Discard and Restore each send one request. Combine starts an agent job.
type ReviewAction = 'keep' | 'keep-rest' | 'discard' | 'restore' | 'combine' | 'mine' | 'factory' | 'both';
type QuestionAction = Exclude<ReviewAction, 'keep'>;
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
const reviewMissingWords = (database?: DatabaseReview) => database ? 'This review is no longer available.' : 'This result is no longer saved. It may have been discarded.';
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

type Decided = {
  jobID: string;
  review?: ReviewResult;
  picks: Picks;
  changed?: string[];
  loadError: ReviewLoad;
  loadAttempt: number;
  // The question that is open, and what it was asked about.
  pending: QuestionAction | '';
  askedFor: string;
  // The last action, which says where its error belongs.
  last: ReviewAction | '';
  busy: boolean;
  outcome: ReviewOutcome;
  error: string;
  clash?: string[];
  stale?: string[];
  released: boolean;
  limited: boolean;
  // A result settled another way stays open with only Discard, so the person can still remove the saved copy.
  elsewhere: boolean;
  combineJob?: JobStatus;
  settled: number;
  // Whether the ticket was done when the last action had settled.
  settledDone?: boolean;
};
const undecided = (jobID: string): Decided =>
  ({ jobID, picks: {}, loadError: '', loadAttempt: 0, pending: '', askedFor: '', last: '', busy: false, outcome: '', error: '', released: false, limited: false, elsewhere: false, settled: 0 });
// The main step of a result. In a ticket it stands in the decision row, with its question and its errors.
const isStep = (action: ReviewAction | '') => action === 'keep' || action === 'keep-rest' || action === 'combine';

type ReviewOptions = {
  name: string;
  jobID: string;
  csrf: string;
  standalone?: boolean;
  // The change is saved when onUpdate runs. The buttons wait until it has read the ticket again.
  onUpdate?: () => unknown;
  // A ticket's own state. When about changes, the result is read again; when run changes, an open question closes.
  ticket?: { run: string; about: string; done: boolean };
};
export type NotebookDecision = ReturnType<typeof useNotebookReview>;

// useNotebookReview holds one result and everything a person can decide about it, so a ticket can offer Approve in its
// decision row and the rest beside the changes. Without a jobID it does nothing.
export function useNotebookReview({ name, jobID, csrf, standalone = false, onUpdate, ticket }: ReviewOptions) {
  const [held, setHeld] = useState(() => undecided(jobID));
  const state = held.jobID === jobID ? held : undecided(jobID);
  if (state !== held) setHeld(state);
  // A late answer about another result changes nothing here.
  const set = useCallback((patch: Partial<Decided> | ((now: Decided) => Partial<Decided>)) =>
    setHeld((now) => now.jobID !== jobID ? now : { ...now, ...(typeof patch === 'function' ? patch(now) : patch) }), [jobID]);
  const { review, loadError, loadAttempt, busy, outcome, error, clash, stale, released, limited, elsewhere, combineJob, settled, last } = state;
  const inFlight = useRef('');
  // A read that started before an action ended says nothing about the result any more.
  const writes = useRef<Record<string, number>>({});
  // An Idempotency-Key is kept until its request is answered, so a retry after a lost reply does not run twice.
  const keys = useRef<Record<string, string>>({});
  const sectionRef = useRef<HTMLElement>(null);
  const stepRef = useRef<HTMLButtonElement>(null);
  const questionRef = useRef<HTMLDivElement>(null);
  const messageRef = useRef<HTMLDivElement>(null);
  const resultPath = `/${encodeURIComponent(name)}/results/${encodeURIComponent(jobID)}`;
  // An action's result shows in place, as this review's toast; once it ends, the state line and its Undo chip show.
  const resultScope = `review:${jobID}`;
  const toastLive = useToastLive(resultScope);
  const about = ticket?.about;

  useEffect(() => {
    if (!jobID) return;
    let active = true;
    const started = writes.current[jobID];
    const current = () => active && started === writes.current[jobID] && inFlight.current !== jobID;
    notebookCall<ReviewResult>(resultPath)
      .then((value) => {
        if (!current()) return;
        // Another person restored the version before this result.
        set((now) => ({ ...loaded(value, now), loadError: '',
          ...(value.kept && { clash: undefined }),
          ...(!value.kept && (now.review?.kept || now.outcome === 'kept') && { outcome: 'restored' as const }) }));
        // A combine still running from an earlier visit is shown again, so a reload does not offer the clash afresh.
        if (value.combine_job) {
          jobCall<JobStatus>(`/v1/jobs/${encodeURIComponent(value.combine_job)}`)
            .then((job) => { if (active) set({ combineJob: job }); })
            .catch(() => undefined);
        }
      })
      .catch((caught) => {
        if (!current()) return;
        const missing = caught instanceof NotebookError && caught.code === 'not_found';
        // What is on the page stays, unless another person discarded it.
        set((now) => now.review && (!missing || now.review.kept || now.outcome) ? {} : { loadError: missing ? 'missing' : 'failed' });
      });
    return () => { active = false; };
  }, [jobID, resultPath, loadAttempt, about, set]);

  const database = databaseReview(review) ? review : undefined;
  const choices = database && decisions(database.pages, state.picks);
  const choose = (picks: Picks) => set({ picks, changed: state.changed?.filter(id => !picks[id]) });

  // A combine job is checked again while it is queued or running, with the same delay as a hand-off's status.
  useEffect(() => {
    if (!combineJob || (combineJob.status !== 'queued' && combineJob.status !== 'running')) return;
    let active = true;
    const timer = window.setTimeout(() => {
      jobCall<JobStatus>(`/v1/jobs/${encodeURIComponent(combineJob.id)}`)
        .then((latest) => { if (active) set({ combineJob: latest }); })
        .catch(() => undefined);
    }, 3000);
    return () => { active = false; window.clearTimeout(timer); };
  }, [combineJob, set]);

  // The outcome of this screen decides what is offered: a result that is closed has no actions left.
  const closed = outcome === 'discarded' || outcome === 'restored' || outcome === 'settled' || outcome === 'superseded';
  const kept = !closed && (outcome === 'kept' || !!review?.kept);
  const pages = review?.pages ?? [];
  const cannotKeepPages = pages.filter((page) => page.problem);
  const keepablePages = pages.filter((page) => !page.problem);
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
  // A question is about one result as it was shown. When that changes, it closes.
  const subject = JSON.stringify([ticket?.run, ticket?.done, loadError, kept, closed, combining, handChoices, pages.map((page) => [page.path, page.problem])]);
  const pending = state.askedFor === subject ? state.pending : '';
  if (state.pending && !pending) set({ pending: '', askedFor: '' });
  const ask = (action: QuestionAction) => set({ pending: action, askedFor: subject });
  const step: ReviewAction | '' = loadError || kept || closed || released || elsewhere || combining || handChoices ? ''
    : clash ? 'combine' : keepSome ? 'keep-rest' : keepNone ? '' : 'keep';

  // A refusal of the main step that leaves nothing to decide. The row stays to say it, as the review can be out of sight.
  // Once the ticket is finished or opened again, that is history, and the words stand beside the changes.
  const done = !!ticket?.done;
  const refusal = !isStep(last) || (state.settledDone !== undefined && state.settledDone !== done) ? '' : loadError === 'missing' ? reviewMissingWords(database) : closed || kept ? error : '';

  useEffect(() => { if (settled && !busy) set((now) => now.settledDone === undefined ? { settledDone: done } : {}); }, [settled, busy, done, set]);

  // Moving focus keeps keyboard and screen reader users on what changed: a confirm panel takes focus when it opens,
  // and the message an action leaves takes focus once the action has settled.
  // Cancel hands focus back to the action button that opened the confirm panel.
  const cancelledFrom = useRef<ReviewAction | ''>('');
  const cancel = () => { cancelledFrom.current = pending; set({ pending: '' }); };
  useEffect(() => {
    if (pending) {
      const confirm = questionRef.current;
      // In the row focus starts on the question, so a second press of Enter keeps nothing.
      (confirm?.closest('.ticket-choice') ? confirm : confirm?.querySelector<HTMLElement>('[data-confirm]'))?.focus();
      if (standalone && window.matchMedia(smallScreen).matches) confirm?.scrollIntoView({ block: 'nearest' });
    } else if (cancelledFrom.current) (isStep(cancelledFrom.current) ? stepRef.current : sectionRef.current?.querySelector<HTMLElement>(`[data-action="${cancelledFrom.current}"]`))?.focus();
    cancelledFrom.current = '';
  }, [pending, standalone]);
  useEffect(() => {
    const changedNote = sectionRef.current?.querySelector<HTMLElement>('[data-recheck]');
    if (settled && changedNote) {
      changedNote.focus();
      announce('Notes changed. Review the marked notes again.', 'assertive');
    } else if (settled) (sectionRef.current?.querySelector<HTMLElement>('[data-message="error"][data-outcome], .review-choices') ?? messageRef.current?.querySelector<HTMLElement>('[data-outcome]')
      ?? sectionRef.current?.querySelector<HTMLElement>('[data-outcome]') ?? document.querySelector<HTMLElement>('.action-toast [data-outcome]'))?.focus();
  }, [settled]);

  // An action's outcome takes focus, so it is read from there; loading and a failed load are announced.
  useAnnounce(loadError === 'failed' && reviewLoadFailure, 'assertive');
  useAnnounce(!!jobID && !loadError && !review && 'Loading the review', 'polite', 1000);

  // keyFor reuses the key of a request that is not answered yet, and makes a new one otherwise.
  const keyName = (action: ReviewAction) => `${jobID} ${action}`;
  function keyFor(action: ReviewAction): string {
    return keys.current[keyName(action)] ??= crypto.randomUUID();
  }

  // restoreBefore restores the pages. When another plan is open the ticket stays closed, and the answer says so.
  async function restoreBefore() {
    const answer = await notebookCall<{ ticket_reopened?: boolean; message?: string } | undefined>(`${resultPath}/${reviewActionPaths.restore}`, 'POST', csrf);
    set({ error: answer?.ticket_reopened === false ? answer.message ?? '' : '', last: 'restore' });
  }

  // undoKeep takes a kept result back by restoring the version before it, as Restore does without its question.
  async function undoKeep() {
    try {
      await restoreBefore();
    } catch (caught) {
      throw new Error(caught instanceof NotebookError && caught.message ? caught.message : reviewActionFailure, { cause: caught });
    }
    writes.current[jobID] = (writes.current[jobID] ?? 0) + 1;
    set((now) => ({ outcome: 'restored', review: now.review && { ...now.review, kept: false } }));
    void onUpdate?.();
  }

  // write runs one review change through the action toast, which shows here in the review or in its ticket's message slot. A refusal is shown
  // inline below, with what it means for this result. A change that keeps pages can be undone.
  async function write(label: string, call: () => Promise<unknown>, undoable: boolean) {
    const outcome = await runAction({ label, run: call, undo: undoable ? undoKeep : undefined, target: resultScope, scope: resultScope, inlineFailure: true });
    if (!outcome.ok) throw outcome.error;
  }

  async function send(action: ReviewAction): Promise<Partial<Decided>> {
    if (action === 'combine') {
      const created = await notebookCall<{ job: JobStatus }>(`${resultPath}/combine`, 'POST', csrf, undefined, keyFor(action));
      return { combineJob: created.job };
    }
    if (action === 'mine' || action === 'factory' || action === 'both') {
      await write(choiceNotices[action], () => notebookCall(`${resultPath}/choose`, 'POST', csrf, { choice: action }, keyFor(action)), action !== 'mine');
      return { outcome: action === 'mine' ? 'settled' : 'kept' };
    }
    if (action === 'keep-rest') {
      const body = { skip_pages_with_problems: true, expected_paths: keepablePages.map(page => page.path) };
      await write(keptSomeWords(keepablePages, cannotKeepPages), () => notebookCall(`${resultPath}/keep`, 'POST', csrf, body), true);
      return { outcome: 'kept' };
    }
    const words = action === 'keep' ? keptWords : action === 'discard' ? discardedWords : restoredWords;
    await write(words, () => action === 'restore' ? restoreBefore() : notebookCall(`${resultPath}/${reviewActionPaths[action]}`, 'POST', csrf), action === 'keep');
    return { outcome: action === 'keep' ? 'kept' : action === 'discard' ? 'discarded' : 'restored' };
  }

  async function confirmNotes() {
    if (!database || !choices) return;
    try {
      const result = await notebookCall<Receipt>(resultPath + '/decide', 'POST', csrf, { decisions: choices });
      set(now => loaded({ ...database, kept: result.kept, result }, now));
    } catch (caught) {
      if (!(caught instanceof NotebookError)) throw caught;
      if (caught.code === 'result_decided' && caught.result) {
        const result = caught.result;
        set(now => loaded({ ...database, kept: result.kept, result }, now));
      } else if (caught.code === 'notes_changed') {
        const fresh = await notebookCall<DatabaseReview>(resultPath);
        set(now => ({ ...loaded(fresh, now, caught.pages), changed: fresh.result ? undefined : caught.pages }));
        if (!fresh.result) return;
      } else throw caught;
    }
    return onUpdate?.();
  }

  async function act(action: ReviewAction) {
    if (inFlight.current === jobID) return;
    inFlight.current = jobID;
    set({ busy: true, last: action, settledDone: undefined, error: '', clash: undefined, stale: undefined });
    let refreshed: unknown;
    try {
      if (database) {
        await confirmNotes();
        return;
      }
      const done = await send(action);
      delete keys.current[keyName(action)];
      set((now) => ({ ...done, pending: '', ...(done.outcome && done.outcome !== 'settled' && done.outcome !== 'discarded' && { review: now.review && { ...now.review, kept: done.outcome === 'kept' } }) }));
      if (action !== 'combine' && action !== 'discard' && action !== 'mine') refreshed = onUpdate?.();
    } catch (caught) {
      set({ pending: '' });
      if (!(caught instanceof NotebookError)) {
        set({ error: reviewActionFailure });
        return;
      }
      // A refusal changed nothing on the server, so the next try sends a new request.
      delete keys.current[keyName(action)];
      set((now) => refused(caught, now));
      // Somebody else settled this result, so the ticket is not as it is shown either.
      if (ticket && settledElsewhere.has(caught.code)) refreshed = onUpdate?.();
    } finally {
      writes.current[jobID] = (writes.current[jobID] ?? 0) + 1;
      // In a ticket the buttons wait for its new state, so the next press is not about the old one.
      if (ticket) await refreshed;
      if (inFlight.current === jobID) inFlight.current = '';
      set((now) => ({ busy: false, settled: now.settled + 1 }));
    }
  }
  return { database, choices, choose, picks: state.picks, changed: state.changed, name, jobID, csrf, resultPath, resultScope, toastLive, review, loadError, busy, outcome, error, clash, stale, released, elsewhere, limited, combineJob, last, pages, cannotKeepPages, keepablePages, keepSome, keepNone,
    closed, kept, refusal, combining, handChoices, pending, step, ask, cancel, act, sectionRef, stepRef, questionRef, messageRef,
    retry: () => set((now) => ({ loadError: '', loadAttempt: now.loadAttempt + 1 })),
    // Something is still to decide here.
    waiting: loadError !== 'missing' && !closed && !combining };
}

const settledElsewhere = new Set(['result_kept', 'result_superseded', 'result_handled', 'result_restored', 'not_found']);

// refused says what the server's refusal means for the result on the page.
function refused(caught: NotebookError, now: Decided): Partial<Decided> {
  const files = caught.pages.map(pageFile);
  const error = caught.message;
  switch (caught.code) {
    case 'result_paths_changed': return { error, review: undefined, loadAttempt: now.loadAttempt + 1 };
    case 'notebook_changes_clash': return { clash: files };
    case 'notebook_pages_changed': return { stale: files };
    case 'combine_limit': return { limited: true };
    case 'result_kept': return { error, review: now.review && { ...now.review, kept: true } };
    case 'result_superseded': return { error, outcome: 'superseded' };
    case 'result_handled': return { error, outcome: 'settled' };
    case 'result_settled_elsewhere': return { error, elsewhere: true };
    case 'result_released': return { error, released: true };
    case 'result_not_kept': return { error, review: now.review && { ...now.review, kept: false } };
    case 'result_restored': return { error, outcome: 'restored' };
    case 'not_found': return { loadError: 'missing' };
    default: return { error: error || reviewActionFailure };
  }
}

// ReviewStep is the main step: Approve (Keep outside a ticket), Keep the pages that can be kept, or Combine. The words are short; the name says it whole.
function ReviewStep({ decision, ticket = false }: { decision: NotebookDecision; ticket?: boolean }) {
  const { step, busy, ask, act, stepRef, keepablePages } = decision;
  if (!step) return null;
  if (decision.database) return decision.database.pages.length > 0 && <button type="button" ref={stepRef} data-action="keep" disabled={busy || !decision.choices} aria-busy={busy} onClick={() => void act('keep')}>Confirm</button>;
  const words = step === 'keep' ? (ticket ? 'Approve' : 'Keep') : step === 'combine' ? 'Combine' : `Keep ${changeCount(keepablePages)}`;
  const label = words + (step === 'keep' ? ' these changes' : step === 'combine' ? ' the changes' : ' that can be kept');
  return <button ref={stepRef} type="button" data-action={step} onClick={() => step === 'keep' ? void act(step) : ask(step)} disabled={busy} aria-label={label} title={label}>{words}</button>;
}

// ReviewQuestion asks before a change and names what it does.
function ReviewQuestion({ decision }: { decision: NotebookDecision }) {
  const { pending, busy, act, cancel, keepablePages, cannotKeepPages, questionRef, jobID } = decision;
  if (!pending) return null;
  const asks: Record<QuestionAction, string> = { 'keep-rest': keepSomeAsk(keepablePages, cannotKeepPages), discard: discardWords, restore: restoreWords, combine: combineWords, ...choiceAsks };
  const yes: Record<QuestionAction, string> = { 'keep-rest': `Yes, keep the ${changeCount(keepablePages)}`, discard: 'Yes, discard these changes', restore: 'Yes, restore it', combine: 'Yes, combine the changes', ...choiceYes };
  return (
    <div className="review-confirm" ref={questionRef} role="group" tabIndex={-1} aria-labelledby={`review-question-${jobID}`}>
      <p id={`review-question-${jobID}`}>{asks[pending]}</p>
      <div className="actions">
        <button type="button" className={pending === 'discard' ? 'danger' : undefined} data-confirm onClick={() => void act(pending)} disabled={busy}>{busy ? busyWords[pending] : yes[pending]}</button>
        <button type="button" className="secondary" onClick={cancel} disabled={busy}>Cancel</button>
      </div>
    </div>
  );
}
const busyWords: Record<ReviewAction, string> = { keep: 'Keeping…', 'keep-rest': 'Keeping…', discard: 'Discarding…', restore: 'Restoring…', combine: 'Starting…', mine: 'Keeping…', factory: 'Applying…', both: 'Keeping…' };

function ReviewClash({ decision: { clash, closed, kept, elsewhere, combining, pending, pages, name }, inRow }: { decision: NotebookDecision; inRow?: boolean }) {
  if (!clash || kept || closed || elsewhere || combining || pending) return null;
  const titleOf = (file: string) => pages.find((page) => pageFile(page.path) === file)?.title || file;
  return (
    <div className="review-confirm" data-message="error" tabIndex={-1} data-outcome>
      <p>{inRow ? 'Your pages changed while Factory was working. Combine or discard the changes.' : clashLead}</p>
      <ul className="review-links review-history" aria-label="Pages to check">
        {clash.map((file) => <li key={file}>{hasHistory(file) ? <a href={historyHref(name, file)}>History for {titleOf(file)}</a> : titleOf(file)}</li>)}
      </ul>
    </div>
  );
}

// ReviewState says where the changes are now, once the toast of the action has gone.
function ReviewState({ decision: { kept, outcome, error, toastLive, resultScope } }: { decision: NotebookDecision }) {
  const words = kept ? keptStateWords : outcome === 'discarded' || (outcome === 'settled' && !error) ? notKeptStateWords : outcome === 'restored' && !error ? restoredStateWords : '';
  if (!words || toastLive) return null;
  return (
    <div className="review-state">
      <p data-message="note" tabIndex={-1} data-outcome className="review-notice">{words}</p>
      <UndoChip target={resultScope} />
    </div>
  );
}

const ReviewError = ({ error }: { error: string }) => error ? <p data-message="error" tabIndex={-1} data-outcome className="notebook-error">{error}</p> : null;

// notebookRow is what a ticket's decision row shows of a result: the main step, its question, and what came of it.
export function notebookRow(decision: NotebookDecision, complete?: ReactNode) {
  const { loadError, retry, busy, kept, last, pending, error, refusal, limited, messageRef } = decision;
  const failed = loadError === 'failed';
  return {
    error: <div ref={messageRef} className="row-message">
      {failed && <ReviewError error={reviewLoadFailure} />}
      {!decision.database && kept && !busy && !refusal && <ReviewState decision={decision} />}
      <ReviewClash decision={decision} inRow />
      {limited && !kept && last === 'combine' && <ReviewError error={combineLimitWords} />}
      {isStep(last) && <ReviewError error={refusal || error} />}
    </div>,
    question: isStep(pending) && <ReviewQuestion decision={decision} />,
    button: isStep(pending) ? undefined : failed ? <button type="button" className="secondary" onClick={retry}>Try again</button>
      : kept && busy && last !== 'restore' ? <button type="button" disabled>Keeping…</button>
      : kept ? complete
      : decision.review ? <ReviewStep decision={decision} ticket />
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
  const { name, jobID, csrf, resultScope, review, loadError, retry, busy, outcome, error, stale, released, limited, elsewhere, combineJob, last, cannotKeepPages, keepablePages, keepSome,
    closed, kept, combining, handChoices, pending, ask, sectionRef } = decision;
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
    return <section {...section}>{heading}{!inRow && <p className="muted" data-message="note" tabIndex={-1} data-outcome>{reviewMissingWords(decision.database)}</p>}</section>;
  }
  if (!review) {
    return <section {...section}>{heading}<p className="muted" data-message="note">Loading the review…</p></section>;
  }
  const cannotKeep = cannotKeepPages.length;
  const titleOf = (file: string) => review.pages.find((page) => pageFile(page.path) === file)?.title || file;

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
      {review.combined && (
        <div className="review-combined">
          <p>{combinedWords}</p>
          <p className="muted">Original ticket: “{review.combined.request}”</p>
        </div>
      )}
      {/* Inside a ticket use its message slot, outside the scrolling review. */}
      {level !== 3 && <ToastSlot rank={3} scope={resultScope} />}
      {decision.database?.result && <p className="review-notice" data-message="note" data-outcome tabIndex={-1}>{kept ? 'Notes saved' : discardedWords}</p>}
      {!decision.database && !(inRow && kept) && <ReviewState decision={decision} />}
      {review.sources && review.sources.length > 0 && <ReviewSources sources={review.sources} pages={review.pages} />}
      {review.truncated && <p className="muted">Some of this review is left out. {review.truncated_reason}</p>}
      {review.pages.length === 0 && !decision.database?.result && <p className="empty">No pages changed.</p>}
      {decision.database && review.pages.length > 0 && <DatabaseNotes review={decision.database} decision={decision} folder={pictures} Heading={Subheading} />}
      {!decision.database && review.pages.length > 0 && !combining && (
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
      {!inRow && <ReviewClash decision={decision} />}
      {stale && !closed && (
        <div className="review-confirm" data-message="error" tabIndex={-1} data-outcome>
          <p>{stale.some(hasHistory) ? staleWords : stalePictureWords}</p>
          <ul className="review-links">
            {stale.map((file) => <li key={file}>{hasHistory(file) ? <a href={historyHref(name, file)}>Open History for {titleOf(file)}</a> : titleOf(file)}</li>)}
          </ul>
        </div>
      )}
      {!(inRow && isStep(last)) && <ReviewError error={error} />}
      {cannotKeep > 0 && !closed && !kept && !released && !elsewhere && !combining && !handChoices && (!pending || pending === 'keep-rest') && (
        <p className="review-cannot-keep">{keepSome ? cannotKeepSomeWords(cannotKeepPages, keepablePages) : cannotKeepWords(cannotKeepPages)}</p>
      )}
      {!closed && !(inRow && isStep(pending)) && <ReviewQuestion decision={decision} />}
      {handChoices && !pending && (
        <section className="review-choices" tabIndex={-1} data-outcome aria-labelledby={`${headingID}-choices`}>
          <p id={`${headingID}-choices`} className="review-caption">{combineFailedWords}</p>
          {limited && !(inRow && last === 'combine') && <p className="muted">{combineLimitWords}</p>}
          <ul className="review-choice-list">
            {(['mine', 'factory', 'both'] as const).map((choice) => (
              <li key={choice} className="review-choice">
                <button type="button" className="secondary" data-action={choice} aria-describedby={`${headingID}-${choice}`} onClick={() => ask(choice)} disabled={busy}>{choiceLabels[choice]}</button>
                <p id={`${headingID}-${choice}`} className="muted">{choiceLines[choice]}</p>
              </li>
            ))}
            <li className="review-choice review-choice-discard">
              <button type="button" className="danger-text" data-action="discard" aria-describedby={`${headingID}-discard`} onClick={() => ask('discard')} disabled={busy}>Discard these changes</button>
              <p id={`${headingID}-discard`} className="muted">{choiceLines.discard}</p>
            </li>
          </ul>
        </section>
      )}
      {!closed && (!pending || inRow && isStep(pending)) && !combining && !handChoices && (
        <>
          <div className="review-actions actions">
            {!inRow && <ReviewStep decision={decision} />}
            {!decision.database && !kept && <button type="button" className="danger-text" data-action="discard" onClick={() => ask('discard')} disabled={busy} aria-label="Discard these changes" title="Discard these changes">Discard</button>}
            {!inRow && kept && keptAction}
            {!decision.database && kept && !released && <button type="button" className="secondary" data-action="restore" onClick={() => ask('restore')} disabled={busy}>Restore the version before this</button>}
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
