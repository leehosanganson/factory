import { useEffect, useRef, useState, type FormEvent } from 'react';
import { Icon } from './icons';
import { AgentField, type AgentChoice } from './agent-field';
import { setupBlockedReason } from './draft-setup';
import { loadCompose, saveCompose, type StoredDraft } from './draft-storage';
import { GoalSelect } from './goals';
import { RepositoryField } from './repository-field';
import { StartFromTemplate } from './request-templates';
import { ResultDestination } from './result-destination';

type Availability = { repositories?: string[]; agents?: AgentChoice[]; queueBlocked: boolean };

export function assignmentBlock({ repositories, agents, queueBlocked }: Availability, repository: string, agent?: string) {
  if (queueBlocked) return setupBlockedReason;
  if (!repository.trim()) return 'Choose a project to assign this request.';
  if (repositories?.length && !repositories.includes(repository)) return 'This project is not available. Choose another project.';
  const selected = agent ? agents?.find((item) => item.name === agent) : undefined;
  if (agent && !selected?.ready) return 'This agent is not ready. Choose another agent or save a draft.';
  if (agents?.length && !agents.some((item) => item.ready)) return 'No agent is ready yet. You can save a draft for later.';
}

export function RequestComposer({ repositories, agents, queueBlocked, pending, onCreate, onOpen }: Availability & {
  pending: boolean;
  onCreate: (draft: StoredDraft, assign: boolean) => void;
  onOpen: () => void;
}) {
  const trigger = useRef<HTMLButtonElement>(null);
  const dialog = useRef<HTMLDialogElement>(null);
  const field = useRef<HTMLTextAreaElement>(null);
  const [task, setTask] = useState(loadCompose);
  const [project, setProject] = useState('');
  const [goal, setGoal] = useState('');
  const [agent, setAgent] = useState('');
  const repository = project || (repositories?.length === 1 ? repositories[0] : '');
  const reason = assignmentBlock({ repositories, agents, queueBlocked }, repository.trim(), agent)
    || (pending ? 'Wait for the previous request to finish sending.' : '');

  useEffect(() => {
    function shortcut(event: KeyboardEvent) {
      if (event.key.toLowerCase() !== 'c' || event.defaultPrevented || event.ctrlKey || event.metaKey || event.altKey || event.isComposing || event.repeat) return;
      const target = event.target;
      if (target instanceof HTMLElement && (target.isContentEditable || target.matches('input, textarea, select'))) return;
      if (document.querySelector('dialog[open], [role="dialog"]:not([hidden])')) return;
      event.preventDefault();
      trigger.current?.click();
    }
    document.addEventListener('keydown', shortcut);
    return () => document.removeEventListener('keydown', shortcut);
  }, []);

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const assign = (event.nativeEvent as SubmitEvent).submitter?.id === 'assign-request';
    if (!task.trim()) {
      field.current?.setCustomValidity('Enter a task.');
      field.current?.reportValidity();
      return;
    }
    if (!repository.trim() || (assign && reason)) return;
    const request = { repository: repository.trim(), task, ...(agent ? { agent } : {}) };
    onCreate({ key: crypto.randomUUID(), requestKey: crypto.randomUUID(), request, goalID: goal || undefined }, assign);
    setTask('');
    saveCompose('');
    setProject('');
    setGoal('');
    setAgent('');
    event.currentTarget.reset();
    dialog.current?.close();
  }

  return <>
    <button hidden id="board-new-request" ref={trigger} type="button" aria-haspopup="dialog" aria-keyshortcuts="c" onClick={() => {
      onOpen();
      dialog.current?.showModal();
      field.current?.focus();
    }}>New request</button>
    <dialog className="request-composer" ref={dialog} aria-labelledby="composer-title" onClose={() => document.getElementById('new-request')?.focus()}>
      <h2 id="composer-title">New request</h2>
      <form onSubmit={submit} autoComplete="off" onKeyDown={(event) => {
        // Enter in a one-line field assigns, like the primary button; it never saves a draft by surprise.
        if (event.key !== 'Enter' || event.nativeEvent.isComposing || !(event.target instanceof HTMLInputElement)) return;
        event.preventDefault();
        if (!reason) event.currentTarget.requestSubmit(event.currentTarget.querySelector<HTMLButtonElement>('#assign-request'));
      }}>
        <RepositoryField id="draft-repository" label="Project" repositories={repositories} value={repository} onChange={(value) => { setProject(value); setGoal(''); }}/>
        <ResultDestination/>
        <StartFromTemplate id="draft-template"/>
        <label htmlFor="draft-task">Task</label>
        <textarea ref={field} id="draft-task" name="task" aria-describedby="draft-task-warning" rows={4} maxLength={262144} required value={task} placeholder="What should the agent do?" onChange={({ currentTarget }) => {
          setTask(currentTarget.value);
          saveCompose(currentTarget.value);
          currentTarget.setCustomValidity(currentTarget.value.trim() ? '' : 'Enter a task.');
        }}/>
        <p className="muted field-note" id="draft-task-warning">Never paste passwords or API keys.</p>
        <AgentField id="draft-agent" agents={agents} value={agent} onChange={setAgent}/>
        <GoalSelect id="draft-goal" repository={repository} value={goal} onChange={setGoal} hideWhenEmpty help="Optional. Adds this request to a goal so you can track it with others."/>
        {reason && <p className="muted disabled-reason" id="assign-reason">{reason}</p>}
        <div className="composer-actions">
          <button type="button" className="secondary" onClick={() => dialog.current?.close()}>Cancel</button>
          <button type="submit" className="secondary"><Icon name="save" />Save as draft</button>
          <button type="submit" id="assign-request" aria-describedby={reason ? 'assign-reason' : undefined} disabled={!!reason}><Icon name="assign" />Assign</button>
        </div>
      </form>
    </dialog>
  </>;
}
