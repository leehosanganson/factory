import { useEffect, useRef, useState, type FormEvent } from 'react';
import { useAnnounce } from './announcer';
import { leaveToast } from './actions';
import { useKeyboardInset } from './phone-fold';
import { criteriaError, criterionLines } from './ticket-criteria';
import { DraftFields } from './draft-fields';
import { Select } from './select';
import { Hint } from './hint';
import { IconButton } from './icons';
import { Sheet, useShortcut } from './layer';
import type { AgentChoice } from './agent-field';
import { AssigneePicker, agentValue, anyAgent, assigneeOptions, parseAssignee } from './assignee-picker';
import type { Person } from './thread-owner';
import { setupBlockedReason } from './draft-setup';
import { loadCompose, loadComposeFor, saveCompose, saveComposeFor, type StoredDraft, type TicketDetails } from './draft-storage';
import { GoalSelect, type GoalRef } from './goals';
import { useFolderLabel } from './folder-names';
import { RepositoryField, useRecentFolders } from './repository-field';
import { StartFromTemplate, takeNextStart } from './request-templates';
import { ResultDestination } from './result-destination';

type Availability = { repositories?: string[]; agents?: AgentChoice[]; queueBlocked: boolean };

export function assignmentBlock({ repositories, agents, queueBlocked }: Availability, repository: string, agent?: string) {
  if (queueBlocked) return setupBlockedReason;
  if (!repository.trim()) return 'Choose a project to assign this ticket.';
  if (repositories?.length && !repositories.includes(repository)) return 'This project is not available. Choose another project.';
  const selected = agent ? agents?.find((item) => item.name === agent) : undefined;
  if (agent && !selected?.ready) return 'This agent is not ready. Choose another agent or save a draft.';
  if (agents?.length && !agents.some((item) => item.ready)) return 'No agent is ready yet. You can save a draft for later.';
}

// TicketRequest is a ticket no agent works on yet: its project, its text and, when a person was picked, its owner.
export type TicketRequest = { criteria?: string[]; repository: string; task: string; owner?: string; details?: TicketDetails };

// The composer starts with an agent picked, as one would usually do the work: Any agent, or the only one there is.
const startingAgent = (agents?: AgentChoice[]) => agentValue(agents?.length === 1 ? agents[0].name : anyAgent);

export function RequestComposer({ repositories, agents, people, labels, queueBlocked, pending, onCreate, onAddTicket, onOpen }: Availability & {
  people: Person[];
  labels?: string[];
  pending: boolean;
  onCreate: (draft: StoredDraft, assign: boolean) => void;
  // onAddTicket adds a ticket for a person or no one; it rejects with the reason to show here.
  onAddTicket: (ticket: TicketRequest, key: string, goalID?: string) => Promise<void>;
  onOpen: () => void;
}) {
  const trigger = useRef<HTMLButtonElement>(null);
  const field = useRef<HTMLTextAreaElement>(null);
  const [open, setOpen] = useState(false);
  const [restored, setRestored] = useState(false);
  const [title, setTitle] = useState(() => loadCompose().split('\n', 1)[0]);
  const [body, setBody] = useState(() => loadCompose().split('\n').slice(1).join('\n'));
  const [details, setDetails] = useState<TicketDetails>(() => loadComposeFor().details ?? {});
  const [criteriaText, setCriteriaText] = useState(() => loadComposeFor().criteria ?? '');
  const [showCriteria, setShowCriteria] = useState(!!criteriaText);
  const criteria = criterionLines(criteriaText);
  const invalid = criteriaError(criteria);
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
  const [project, setProject] = useState(() => loadComposeFor().project);
  const [goal, setGoal] = useState(() => loadComposeFor().goal);
  useEffect(() => saveComposeFor(project, goal, details, criteriaText), [project, goal, details, criteriaText]);
  const [assignee, setAssignee] = useState(() => startingAgent(agents));
  // offer is the project or goal whose page this was opened from, while a draft for another one stays as it is.
  const [offer, setOffer] = useState<{ project: string; goal?: GoalRef } | null>(null);
  // The goal it was opened from is known before the list of goals is, and also when that list does not load.
  const [startGoal, setStartGoal] = useState<GoalRef>();
  const label = useFolderLabel();
  const { remember } = useRecentFolders();
  const [adding, setAdding] = useState(false);
  const [ticketError, setTicketError] = useState('');
  useAnnounce(ticketError, 'assertive');
  const ticketAttempt = useRef<{ fingerprint: string; key: string } | null>(null);
  const repository = project || (repositories?.length === 1 ? repositories[0] : '');
  const choice = parseAssignee(assignee);
  // Picking an agent starts the work now; a person or no one makes a ticket for later.
  const starting = choice.kind === 'agent';
  // Any agent, or the only agent, leaves the choice to Factory, so the request names none.
  const agent = choice.kind === 'agent' && choice.name !== anyAgent && (agents?.length ?? 0) > 1 ? choice.name : '';
  const reason = starting
    ? assignmentBlock({ repositories, agents, queueBlocked }, repository.trim(), agent) || (pending ? 'Wait for the previous ticket to finish sending.' : '')
    : !repository.trim() ? 'Choose a project for this ticket.' : adding ? 'Wait for the ticket to finish adding.' : '';
  const options = assigneeOptions(people, agents);
  // The project field itself shows that a project is missing. Its words stay for screen readers, on the button they turn off.
  const projectMissing = !repository.trim() && !(starting && queueBlocked);

  useKeyboardInset(open);
  useShortcut('c', () => trigger.current?.click());

  function moveTo(place: { project: string; goal?: GoalRef }) {
    setProject(place.project);
    setGoal(place.goal?.id ?? '');
  }

  const returnTo = useRef<string | undefined>(undefined);
  function cancel() {
    setOpen(false);
    if (returnTo.current && location.hash === '#workbench') location.replace(returnTo.current);
  }

  function finish(form: HTMLFormElement) {
    if (label(repository).project) remember(repository);
    write('', '');
    setCriteriaText('');
    setShowCriteria(false);
    setDetails({});
    // The person may have left this page while the answer came, so no effect clears these.
    saveComposeFor('', '');
    setProject('');
    setGoal('');
    setAssignee(startingAgent(agents));
    setTicketError('');
    form.reset();
    setOpen(false);
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const form = event.currentTarget;
    const primary = (event.nativeEvent as SubmitEvent).submitter?.id === 'assign-request';
    if (!title.trim()) {
      field.current?.setCustomValidity('Enter a title.');
      field.current?.reportValidity();
      return;
    }
    if (invalid || !repository.trim() || (primary && reason)) return;
    const fields = { details, repository: repository.trim(), task, ...(criteria.length ? { criteria } : {}) };
    if (primary && !starting) {
      const ticket: TicketRequest = { ...fields, ...(choice.kind === 'person' ? { owner: choice.id } : {}) };
      // A retried ticket keeps its key, so a lost answer cannot add it twice.
      const fingerprint = JSON.stringify([ticket, goal]);
      if (ticketAttempt.current?.fingerprint !== fingerprint) ticketAttempt.current = { fingerprint, key: crypto.randomUUID() };
      setAdding(true);
      setTicketError('');
      try {
        await onAddTicket(ticket, ticketAttempt.current.key, goal || undefined);
        ticketAttempt.current = null;
        finish(form);
      } catch (error) {
        setTicketError((error as Error).message);
      } finally {
        setAdding(false);
      }
      return;
    }
    const request = { ...fields, ...(agent ? { agent } : {}) };
    onCreate({ key: crypto.randomUUID(), requestKey: crypto.randomUUID(), request, goalID: goal || undefined }, primary);
    finish(form);
  }

  return <>
    <button hidden id="board-new-request" ref={trigger} type="button" aria-haspopup="dialog" aria-keyshortcuts="c" onClick={() => {
      onOpen();
      leaveToast();
      const start = takeNextStart();
      returnTo.current = start && 'folders' in start ? start.returnTo : undefined;
      setOffer(null);
      if (start && 'folders' in start) {
        setStartGoal(start.goal);
        if (start.goal ? !task.trim() : !repository || (!task.trim() && !goal)) moveTo(start);
        else if (start.goal ? start.goal.id !== goal : !start.folders.includes(repository)) setOffer(start);
      } else if (start) {
        if (start.project) setProject(start.project);
        setGoal('');
        fill(start.task);
        setCriteriaText('');
        setShowCriteria(false);
        setDetails({});
        setAssignee(agents?.some((item) => item.name === start.agent) ? agentValue(start.agent) : startingAgent(agents));
      }
      setRestored((!start || !('task' in start)) && task.trim() !== '');
      setOpen(true);
    }}>New ticket</button>
    <Sheet open={open} onClose={cancel} className="request-composer ticket-compose" labelledBy="composer-title"
      initialFocus={() => field.current} kept={() => task.trim() !== ''}>
      <div className="request-heading">
        <h2 id="composer-title">New ticket</h2>
        <Hint id="draft-task-warning" label="Ticket privacy" icon="shield">Never paste passwords or API keys.</Hint>
        <IconButton icon="close" label="Cancel" onClick={cancel}/>
      </div>
      <form onSubmit={(event) => void submit(event)} autoComplete="off" onKeyDown={(event) => {
        if (event.key !== 'Enter' || event.defaultPrevented || event.nativeEvent.isComposing) return;
        if (!(event.target instanceof HTMLElement) || event.target.closest('.card-popover, .assignee-sheet, .select-list')) return;
        if (!event.ctrlKey && !event.metaKey && !(event.target instanceof HTMLInputElement && event.target.id === 'draft-repository')) return;
        event.preventDefault();
        if (!reason) event.currentTarget.requestSubmit(event.currentTarget.querySelector<HTMLButtonElement>('#assign-request'));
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
        <div className="draft-chips">
          <div className="composer-project" data-state={!projectMissing ? 'set' : task.trim() ? 'needed' : 'empty'}>
            <RepositoryField id="draft-repository" label="Project" hideLabel repositories={repositories} value={repository} onChange={(value) => { setProject(value); setGoal(''); setOffer(null); }}/>
          </div>
          <AssigneePicker id="draft-assignee" value={assignee} options={options} onPick={setAssignee}/>
          <Select id="draft-state" triggerLabel="State" listboxLabel="State" value={starting ? 'start' : 'todo'} onChange={event => setAssignee(event.currentTarget.value === 'todo' ? '' : startingAgent(agents))}>
            <option value="todo">Todo</option><option value="start">Start now</option>
          </Select>
          {!showCriteria && <IconButton icon="checklist" label="Add success criteria" onClick={() => {
            setShowCriteria(true);
            requestAnimationFrame(() => document.getElementById('draft-criteria')?.focus());
          }}/>}
          <DraftFields details={details} labels={labels} change={setDetails}/>
          <GoalSelect id="draft-goal" repository={repository} value={goal} current={startGoal?.id === goal ? startGoal : undefined} onChange={setGoal} hideWhenEmpty hideLabel/>
        </div>
        <ResultDestination project={repository}/>
        {(offer || (restored && task.trim() !== '')) && <p className="draft-kept" role="note">Draft kept{offer && <button type="button" className="quiet" onClick={() => {
          moveTo(offer);
          setOffer(null);
          field.current?.focus();
        }}>Move to {offer.goal?.name ?? label(offer.project).text}</button>}</p>}
        {reason && <p className={projectMissing ? 'sr-only' : 'muted disabled-reason'} id="assign-reason">{reason}</p>}
        {ticketError && <p className="draft-error" data-message="error">{ticketError}</p>}
        <div className="composer-actions request-send" data-starting={starting || undefined}>
          <button type="submit" className="secondary" disabled={!!invalid}>Save as draft</button>
          <StartFromTemplate id="draft-template" project={repository} onPick={template => {
            fill(template.task);
            if (agents?.some(agent => agent.name === template.agent)) setAssignee(agentValue(template.agent));
          }}/>
          <kbd aria-hidden="true">Ctrl ↵</kbd>
          <button type="submit" id="assign-request" aria-keyshortcuts="Control+Enter Meta+Enter" aria-describedby={reason ? 'assign-reason draft-assignee' : 'draft-assignee'} disabled={!!reason || !!invalid}>
            {starting ? 'Start' : adding ? 'Adding…' : 'Add ticket'}
          </button>
        </div>
      </form>
    </Sheet>
  </>;
}
