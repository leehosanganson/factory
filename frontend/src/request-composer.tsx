import { useEffect, useLayoutEffect, useRef, useState, type FormEvent } from 'react';
import { useAnnounce } from './announcer';
import { leaveToast, notify, ToastSlot } from './actions';
import { smallScreen } from './layout';
import { useKeyboardInset, useNarrowScreen } from './phone-fold';
import { criteriaError, criterionLines } from './ticket-criteria';
import { DraftFields } from './draft-fields';
import { ListError } from './page';
import { Hint } from './hint';
import { IconButton } from './icons';
import { Sheet, useShortcut } from './layer';
import { practiceProject } from './first-request';
import { CheckPicker } from './ticket-steps';
import { Face } from './face';
import type { AgentChoice } from './agent-field';
import { AssigneePicker, agentValue, anyAgent, assigneeOptions, parseAssignee } from './assignee-picker';
import { TaskPlan, type PlannedTask } from './task-plan';
import type { Person } from './thread-owner';
import { setupBlockedReason } from './draft-setup';
import { lastPair, loadCompose, loadComposeFor, loadDrafts, saveCompose, saveComposeFor, saveDrafts, saveTrayOpen, type StoredDraft, type TicketDetails } from './draft-storage';
import { GoalSelect, type GoalRef } from './goals';
import { useFolderLabel } from './folder-names';
import { shorten } from './recent-requests';
import { RepositoryField, useRecentFolders } from './repository-field';
import { StartFromTemplate, takeNextStart } from './request-templates';
import { ResultDestination } from './result-destination';
import { setTicketAttempt, ticketAttempt, useTicketAttempt, type TicketAttempt } from './ticket-attempt';

type Availability = { repositories?: string[]; agents?: AgentChoice[]; queueBlocked: boolean };

const projectGone = (repositories: string[] | undefined, repository: string) => !!repository && !!repositories?.length && !repositories.includes(repository);
const projectGoneReason = 'This project is not available. Choose another project.';
const chooseProject = 'Choose a project to assign this ticket.';

export function assignmentBlock({ repositories, agents, queueBlocked }: Availability, repository: string, agent?: string) {
  if (queueBlocked) return setupBlockedReason;
  if (!repository.trim()) return chooseProject;
  if (projectGone(repositories, repository)) return projectGoneReason;
  const selected = agent ? agents?.find((item) => item.name === agent) : undefined;
  if (agent && !selected?.ready) return 'This agent is not ready. Choose another agent or save a draft.';
  if (agents?.length && !agents.some((item) => item.ready)) return 'No agent is ready yet. You can save a draft for later.';
}

// TicketRequest is a ticket no agent works on yet: its project, its text and, when a person was picked, its owner.
export type TicketRequest = { plan?: PlannedTask[]; start?: boolean; backlog?: boolean; criteria?: string[]; repository: string; task: string; owner?: string; details?: TicketDetails };

// The composer starts with an agent picked, as one would usually do the work: Any agent, or the only one there is.
const startingAgent = (agents?: AgentChoice[]) => agentValue(agents?.length === 1 ? agents[0].name : anyAgent);

type UnsentDraft = StoredDraft & { error?: string };

// formOf is everything the window holds that makes its ticket, so an answer can tell whether it still shows those words.
const formOf = (task: string, criteria = '', project = '', goal = '', details: TicketDetails = {}, owner = '', plan?: PlannedTask[]) => JSON.stringify([task, criteria, project, goal, details, owner, ...(plan?.length ? [plan] : [])]);
// Older records did not keep the choice, so only those borrow it from the attempt.
const matchesStored = (attempt: TicketAttempt) => {
  const { criteria, project, goal, details, assignee, plan } = loadComposeFor();
  return (assignee === undefined || assignee === attempt.assignee)
    && attempt.form === formOf(loadCompose(), criteria, project, goal, details, ownerOf(attempt.assignee), plan);
};
const ownerOf = (assignee: string) => {
  const choice = parseAssignee(assignee);
  return choice.kind === 'person' ? choice.id : '';
};

// live is the window on this page, if there is one. Without it the stored words stand for it.
let live: { form: string; assignee: string; open: boolean; clear: () => void; keep: (draft: UnsentDraft) => void } | null = null;
const composerScope = 'composer';
// An attempt without an answer by then has failed, so the person can go on. The server may still have added the ticket;
// the same key keeps a retry from adding it twice.
const answerWaitMs = 30_000;

// addTicketOnce sends one attempt and gives its answer to the words it was sent with. When the person has written
// something else by then, a refusal is a message that names its ticket, and the refused words become a draft.
async function addTicketOnce(sent: TicketAttempt, draft: StoredDraft, add: (signal: AbortSignal) => Promise<void>) {
  setTicketAttempt(sent);
  let error = '';
  const wait = new AbortController();
  const timer = window.setTimeout(() => wait.abort(), answerWaitMs);
  try { await add(wait.signal); }
  catch (failure) { error = wait.signal.aborted || failure instanceof TypeError ? 'Could not reach Factory.' : (failure as Error).message; }
  finally { window.clearTimeout(timer); }
  // Signing out forgets the attempt, so its answer says nothing to the next person.
  if (ticketAttempt() !== sent) return false;
  const unchanged = live ? live.assignee === sent.assignee && live.form === sent.form : matchesStored(sent);
  setTicketAttempt(error && unchanged ? { ...sent, sending: false, error } : null);
  if (!error) {
    if (unchanged && live) live.clear();
    else if (unchanged) { saveCompose(''); saveComposeFor('', ''); }
    return true;
  }
  if (!unchanged && live) live.keep({ ...draft, error });
  else if (!unchanged) { saveDrafts([...loadDrafts(), draft]); saveTrayOpen(true); }
  if (!unchanged || !live?.open) notify(`Not added: ${shorten(draft.request.task)}. ${error}${unchanged ? '' : ' Draft kept.'}`, 'error', undefined, undefined, composerScope);
  return false;
}

export function RequestComposer({ me, repositories, agents, people, peopleLoaded, peopleError, labels, queueBlocked, pending, onCreate, onAddTicket, onOpen }: Availability & {
  me?: string; people: Person[];
  peopleLoaded: boolean;
  peopleError?: { retry: () => void; pending: boolean };
  labels?: string[];
  pending: boolean;
  onCreate: (draft: UnsentDraft, assign: boolean) => void;
  // onAddTicket adds a ticket for a person or no one; it rejects with the reason to show, also once signal ends it.
  onAddTicket: (ticket: TicketRequest, key: string, goalID: string | undefined, signal: AbortSignal) => Promise<void>;
  onOpen: () => void;
}) {
  const trigger = useRef<HTMLButtonElement>(null);
  const field = useRef<HTMLTextAreaElement>(null);
  const [open, setOpen] = useState(false);
  const [backlog, setBacklog] = useState(false);
  const [restored, setRestored] = useState(false);
  const [title, setTitle] = useState(() => loadCompose().split('\n', 1)[0]);
  const [body, setBody] = useState(() => loadCompose().split('\n').slice(1).join('\n'));
  const [saved] = useState(loadComposeFor);
  const [plan, setPlan] = useState<PlannedTask[]>(saved.plan ?? []);
  const planned = plan.length > 0;
  const taskOptions = assigneeOptions(people.map(p => p.id === me ? { ...p, name: 'You' } : p), agents, { withAgents: !!agents?.length });
  const startPlan = !backlog && plan.some(t => t.who.startsWith('agent:'));
  const planError = plan.some(t => !taskOptions.some(o => o.value === t.who)) ? 'Choose someone available for each task.'
    : plan.some(t => [...t.text.trim()].length > 500) ? 'Keep each task to 500 characters.' : '';
  const [details, setDetails] = useState<TicketDetails>(saved.details ?? {});
  const [chosenChecker, setChecker] = useState(saved.checker ?? '');
  const [criteriaText, setCriteriaText] = useState(saved.criteria ?? '');
  const [showCriteria, setShowCriteria] = useState(!!criteriaText);
  const criteria = criterionLines(criteriaText);
  const checker = !planned && criteria.length ? chosenChecker : '';
  const invalid = criteriaError(criteria);
  const incomplete = !!invalid || !!planError || plan.some(t => !t.text.trim());
  useAnnounce(invalid, 'assertive');
  const task = body ? title + '\n' + body : title;
  function write(nextTitle: string, nextBody: string) {
    setTitle(nextTitle);
    setBody(nextBody);
    saveCompose(nextBody ? nextTitle + '\n' + nextBody : nextTitle);
    field.current?.setCustomValidity(nextTitle.trim() ? '' : 'Enter a title.');
  }
  function fill(text: string) {
    const [first, ...rest] = text.split('\n');
    write(first, rest.join('\n'));
    field.current?.focus();
  }
  const [project, setProject] = useState(saved.project);
  const [goal, setGoal] = useState(saved.goal);
  const hasWords = planned || !!(task + criteriaText).trim();
  const attempt = useTicketAttempt();
  // Only a matching attempt can restore its assignee. A later pick belongs to the unsent words.
  const [assignee, setAssignee] = useState(() => {
    if (attempt && matchesStored(attempt)) return attempt.assignee;
    return hasWords ? saved.assignee ?? '' : startingAgent(agents);
  });
  const [missing, setMissing] = useState(false);
  // offer is the project or goal whose page this was opened from, while a draft for another one stays as it is.
  const [offer, setOffer] = useState<{ project: string; goal?: GoalRef } | null>(null);
  // The goal it was opened from is known before the list of goals is, and also when that list does not load.
  const [startGoal, setStartGoal] = useState<GoalRef>();
  const label = useFolderLabel();
  const { remember } = useRecentFolders();
  const choices = repositories?.length === 1 ? repositories : repositories?.filter(name => name !== practiceProject);
  const repository = project || (choices?.length === 1 ? choices[0] : '');
  // Words keep the project they were written for, also when Factory chose it. Only an empty form follows the list.
  if (!project && repository && hasWords) setProject(repository);
  // The list can change while the form is open. A pick it no longer has is dropped, never passed on to who is left.
  // A list that is not read yet says nothing about who is gone, so until then the pick stays.
  const choice = parseAssignee(assignee);
  const unread = choice.kind === 'person' ? !peopleLoaded : choice.kind === 'agent' && !agents;
  const verifyingPerson = !planned && unread && choice.kind === 'person';
  const savedName = (saved.assignee === assignee ? saved.assigneeName : undefined)
    || (attempt?.assignee === assignee ? attempt.assigneeName : undefined);
  const options = assigneeOptions(people, agents, { keep: unread ? [{ value: assignee, name: savedName || 'Loading…', agent: choice.kind === 'agent' }] : [] });
  const selected = options.find(option => option.value === assignee);
  if (!selected) {
    setMissing(hasWords);
    setAssignee(!hasWords && assignee === agentValue(anyAgent) ? startingAgent(agents) : '');
  }
  const assigneeName = unread ? savedName : selected?.name;
  useEffect(() => saveComposeFor(project, goal, details, criteriaText, hasWords ? assignee : undefined, hasWords ? assigneeName : undefined, checker, planned ? plan : undefined),
    [project, goal, details, criteriaText, hasWords, assignee, assigneeName, checker, plan, planned]);
  useAnnounce(open && missing && !assignee && 'Assignee unavailable. No one selected.');
  const loadFailure = 'Could not load people.';
  useAnnounce(open && verifyingPerson && peopleError && !peopleError.pending && loadFailure + ' Try again.', 'assertive');
  const formElement = useRef<HTMLFormElement>(null);
  const form = formOf(task, criteriaText, project, goal, details, ownerOf(assignee), plan);
  // An answer shows only under the words it is about.
  const own = attempt?.form === form && attempt.assignee === assignee ? attempt : null;
  const waiting = !!attempt?.sending;
  const adding = waiting && !!own;
  const ticketError = own?.error ?? '';
  useAnnounce(open && ticketError, 'assertive');
  // Only Start now assigns an agent. Todo cannot name one, even if the picker shows one.
  const agentPicked = planned ? startPlan : choice.kind === 'agent';
  // Any agent, or the only agent, leaves the choice to Factory, so the request names none.
  const agent = !planned && choice.kind === 'agent' && choice.name !== anyAgent && agents?.length !== 1 ? choice.name : '';
  // Without success criteria there is nothing to check, so the assignee keeps its place and the form stands still.
  const pairing = !!criteria.length && !!(agent || checker);
  const checkIssue = checker && (!agent || checker === agent ? 'Choose two different agents.' : !agents?.some(item => item.name === checker && item.ready) ? 'Choose an available checker.' : '');
  const reason = checkIssue || assignmentBlock({ repositories, agents, queueBlocked }, repository.trim(), agent) || (pending || waiting && !adding ? 'Wait for the previous ticket to finish sending.' : '');
  const projectMissing = !repository.trim();
  // No ticket can be made without a project, by an agent or in Todo.
  const gone = projectGone(repositories, repository.trim());
  const projectReason = projectMissing ? chooseProject : gone ? projectGoneReason : '';
  useAnnounce(open && gone && projectGoneReason);
  const shortcut = 'Control+Enter Meta+Enter';
  const phone = useNarrowScreen(smallScreen);

  useKeyboardInset(open);
  useShortcut('c', () => trigger.current?.click());

  function pickAssignee(value: string) {
    setAssignee(value);
    // A check needs a named builder, other than the checker.
    const picked = parseAssignee(value);
    if (picked.kind !== 'agent' || picked.name === anyAgent || picked.name === chosenChecker) setChecker('');
  }

  function restorePair(project: string) {
    const pair = lastPair(project);
    if (pair && agents?.some(item => item.name === pair.agent) && agents.some(item => item.name === pair.checker)) {
      setAssignee(agentValue(pair.agent));
      setChecker(pair.checker);
      setShowCriteria(true);
    }
  }

  function moveTo(place: { project: string; goal?: GoalRef }) {
    setProject(place.project);
    if (!hasWords) restorePair(place.project);
    setGoal(place.goal?.id ?? '');
  }

  const returnTo = useRef<string | undefined>(undefined);
  function cancel() {
    setMissing(false);
    setOpen(false);
    if (returnTo.current && location.hash === '#workbench') location.replace(returnTo.current);
  }

  function finish() {
    setMissing(false);
    write('', '');
    setCriteriaText('');
    setPlan([]);
    setChecker('');
    setShowCriteria(false);
    setDetails({});
    // The person may have left this page while the answer came, so no effect clears these.
    saveComposeFor('', '');
    setProject('');
    setGoal('');
    setAssignee(startingAgent(agents));
    formElement.current?.reset();
    setOpen(false);
  }

  useLayoutEffect(() => {
    const mine = { form, assignee, open, clear: finish, keep: (draft: UnsentDraft) => onCreate(draft, false) };
    live = mine;
    return () => { if (live === mine) live = null; };
  });

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const action = (event.nativeEvent as SubmitEvent).submitter?.id;
    const start = action === 'assign-request';
    if (!title.trim()) {
      field.current?.setCustomValidity('Enter a title.');
      field.current?.reportValidity();
      return;
    }
    const add = action === 'add-ticket';
    if (incomplete || adding || projectMissing || ((start || add) && (ticketAttempt()?.sending || waiting || verifyingPerson || projectReason)) || (start && (!agentPicked || reason))) return;
    const fields = { details, repository: repository.trim(), task, ...(criteria.length ? { criteria } : {}) };
    const list = planned ? { plan, start: start || !add && startPlan } : {};
    if (add || planned && start) {
      const ticket: TicketRequest = { ...fields, ...list, ...(backlog ? { backlog } : {}), ...(!planned && choice.kind === 'person' ? { owner: choice.id } : {}) };
      // A retried ticket keeps its key, so a lost answer cannot add it twice.
      const fingerprint = JSON.stringify([ticket, goal]);
      const key = attempt?.fingerprint === fingerprint ? attempt.key : crypto.randomUUID();
      const draft = { key: crypto.randomUUID(), requestKey: key, request: { ...fields, ...list }, goalID: goal || undefined };
      const added = await addTicketOnce({ form, fingerprint, key, assignee, assigneeName: assigneeName ?? '', sending: true, error: '' }, draft, signal => onAddTicket(ticket, key, goal || undefined, signal));
      if (added && label(repository).project) remember(repository);
      return;
    }
    const request = { ...fields, ...list, ...(agent ? { agent } : {}), ...(checker ? { checker } : {}) };
    onCreate({ key: crypto.randomUUID(), requestKey: planned && own ? own.key : crypto.randomUUID(), request, goalID: goal || undefined }, start);
    if (label(repository).project) remember(repository);
    finish();
  }

  // A button that only waits for an answer stays focusable, so a refusal does not leave a keyboard on the page itself.
  const saveDraft = <button key="save" type="submit" id="save-draft" className="secondary" aria-disabled={adding || undefined} disabled={incomplete}>Save draft</button>;
  const templates = <StartFromTemplate key="templates" id="draft-template" project={repository} onPick={template => {
    fill(template.task);
    setChecker('');
    if (agents?.some(agent => agent.name === template.agent)) setAssignee(agentValue(template.agent));
  }}/>;

  return <>
    <button hidden id="board-new-request" ref={trigger} type="button" aria-haspopup="dialog" aria-keyshortcuts="c" onClick={() => {
      onOpen();
      leaveToast();
      const start = takeNextStart();
      if (!start && !hasWords && repository) restorePair(repository);
      const later = !!(start && 'folders' in start && start.backlog);
      setBacklog(later);
      if (later) setAssignee('');
      returnTo.current = start && 'folders' in start ? start.returnTo : undefined;
      setOffer(null);
      if (start && 'folders' in start && start.backlog) {
        setStartGoal(undefined);
      } else if (start && 'folders' in start) {
        setStartGoal(start.goal);
        if (start.goal ? !hasWords : !repository || (!hasWords && !goal)) moveTo(start);
        else if (start.goal ? start.goal.id !== goal : !start.folders.includes(repository)) setOffer(start);
      } else if (start) {
        if (start.project) setProject(start.project);
        setGoal('');
        fill(start.task);
        setPlan([]);
        setChecker('');
        setCriteriaText('');
        setShowCriteria(false);
        setDetails({});
        setAssignee(agents?.some((item) => item.name === start.agent) ? agentValue(start.agent) : startingAgent(agents));
      }
      setRestored((!start || !('task' in start)) && hasWords);
      setOpen(true);
    }}>New ticket</button>
    <Sheet open={open} onClose={cancel} className="request-composer ticket-compose" labelledBy="composer-title"
      initialFocus={() => field.current} kept={() => hasWords}>
      <div className="request-heading">
        <h2 id="composer-title">New ticket</h2>
        <Hint id="draft-task-warning" label="Ticket privacy" icon="shield">Never paste passwords or API keys.</Hint>
        <IconButton icon="close" label="Cancel" onClick={cancel}/>
      </div>
      <form ref={formElement} onSubmit={(event) => void submit(event)} autoComplete="off" onKeyDown={(event) => {
        if (event.key !== 'Enter' || event.defaultPrevented || event.nativeEvent.isComposing) return;
        if (!(event.target instanceof HTMLElement) || event.target.closest('.card-popover, .assignee-menu, .assignee-sheet')) return;
        if (!event.ctrlKey && !event.metaKey && !(event.target instanceof HTMLInputElement && event.target.id === 'draft-repository')) return;
        event.preventDefault();
        event.currentTarget.querySelector<HTMLButtonElement>('[aria-keyshortcuts]')?.click();
      }}>
        <label htmlFor="draft-task" className="sr-only">Ticket title</label>
        <textarea ref={field} id="draft-task" name="task" aria-describedby="draft-task-warning" rows={1} maxLength={262144 - (body ? body.length + 1 : 0)} required value={title} placeholder="Ticket title" onChange={({ currentTarget }) => {
          const [first, ...rest] = currentTarget.value.split('\n');
          write(first, rest.length ? (body ? [...rest, body] : rest).join('\n') : body);
          if (rest.length) currentTarget.form?.querySelector<HTMLTextAreaElement>('#draft-body')?.focus();
        }}/>
        <textarea id="draft-body" aria-label="Description" rows={3} maxLength={Math.max(0, 262143 - title.length)} value={body} placeholder="Description" onChange={event => write(title, event.currentTarget.value)}/>
        {showCriteria && <div className="draft-criteria">
          <label htmlFor="draft-criteria">Success criteria</label>
          <textarea id="draft-criteria" placeholder="One per line" rows={2} value={criteriaText} onChange={event => setCriteriaText(event.target.value)}
            aria-invalid={!!invalid} aria-describedby={invalid ? 'criteria-error' : undefined}/>
          {invalid && <p id="criteria-error" className="draft-error" data-message="error">{invalid}</p>}
        </div>}
        <TaskPlan plan={plan} options={taskOptions} change={setPlan} busy={adding}/>
        {planError && <p className="draft-error" data-message="error">{planError}</p>}
        <div className="draft-chips">
          <div className="composer-project" data-state={!projectReason ? 'set' : gone || task.trim() ? 'needed' : 'empty'}>
            <RepositoryField id="draft-repository" label="Project" hideLabel repositories={repositories} value={repository} onChange={(value) => { setProject(value); setGoal(''); setOffer(null); if (!agent && !checker && agentPicked) restorePair(value); }}/>
          </div>
          {!planned && !pairing && <AssigneePicker id="draft-assignee" value={assignee} options={options} onPick={pickAssignee}/>}
          {!showCriteria && <IconButton icon="checklist" label="Add success criteria" onClick={() => {
            setShowCriteria(true);
            requestAnimationFrame(() => document.getElementById('draft-criteria')?.focus());
          }}/>}
          <DraftFields details={details} labels={labels} change={setDetails}/>
          <GoalSelect id="draft-goal" repository={repository} value={goal} current={startGoal?.id === goal ? startGoal : undefined} onChange={setGoal} hideWhenEmpty hideLabel/>
        </div>
        {pairing && <div className="step-pickers">
          <div><small>Build</small><AssigneePicker id="draft-assignee" value={assignee} options={options} onPick={pickAssignee}/></div>
          <div><small>Check</small><CheckPicker agents={agents} builder={agent} checker={checker} change={setChecker}/></div>
          {checker && <div><small>Approve</small><span><Face name="You" captioned/>You</span></div>}
        </div>}
        {verifyingPerson && peopleError && <ListError message={loadFailure} {...peopleError}/>}
        <ResultDestination project={repository}/>
        {(offer || (restored && hasWords)) && <p className="draft-kept" role="note">Draft kept{offer && <button type="button" className="quiet" onClick={() => {
          moveTo(offer);
          setOffer(null);
          field.current?.focus();
        }}>Move to {offer.goal?.name ?? label(offer.project).text}</button>}</p>}
        {projectReason && <p className={gone ? 'draft-error' : 'sr-only'} id="project-reason" data-message={gone ? 'error' : undefined}>{projectReason}</p>}
        {reason && reason !== projectReason && <p className={checkIssue || queueBlocked || pending || waiting ? 'muted disabled-reason' : 'sr-only'} id="assign-reason">{reason}</p>}
        {ticketError && <p className="draft-error" data-message="error">{ticketError}</p>}
        {open && <ToastSlot rank={2} scope={composerScope}/>}
        <div className="request-foot"><div className="composer-actions request-send">
          {/* Templates get their own row above on a phone, so Tab reaches them first there. */}
          {phone ? [templates, saveDraft] : [saveDraft, templates]}
          {(!planned || !startPlan) && <button type="submit" id="add-ticket" className={agentPicked ? 'secondary' : undefined} aria-keyshortcuts={agentPicked ? undefined : shortcut}
            aria-busy={adding} aria-describedby={projectReason ? 'project-reason' : waiting && !adding ? 'assign-reason' : undefined} aria-disabled={waiting || undefined} disabled={verifyingPerson || !!projectReason || incomplete}>{backlog ? 'Add to Backlog' : agentPicked ? 'Add unassigned' : 'Add to Todo'}</button>}
          {(!planned || startPlan) && <button type="submit" id="assign-request" aria-keyshortcuts={agentPicked ? shortcut : undefined} aria-describedby={`${projectReason && 'project-reason '}${reason && reason !== projectReason ? 'assign-reason ' : ''}${planned ? '' : 'draft-assignee'}`}
            disabled={!agentPicked || waiting || !!reason || incomplete}>Start now</button>}
        </div></div>
      </form>
    </Sheet>
  </>;
}
