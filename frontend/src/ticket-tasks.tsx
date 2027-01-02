import { useEffect, useRef, useState, type ReactNode } from 'react';
import { agentLabel } from './agent-field';
import { useAnnounce, useAnnounceChange } from './announcer';
import { assigneeOptions, nameMe, parseAssignee } from './assignee-picker';
import { Face } from './face';
import { Icon, IconButton } from './icons';
import { Sheet, useLayer } from './layer';
import { useNarrowScreen } from './phone-fold';
import { LiveStep } from './live-step';
import { OpenCriteria } from './ticket-result';
import type { OwnerProps } from './request-review';
import { after, finished, mine, taskActions, taskGroups, taskLine, taskState, type Action, type Task } from './task-list';
import type { Form, TicketTasks } from './use-ticket-tasks';
import { useTaskMove } from './use-task-move';
import './ticket-tasks.css';

type Props = { model: TicketTasks; review: OwnerProps };
const labels: Record<Action, string> = { edit: 'Edit task', when: 'When', up: 'Move up', down: 'Move down', complete: 'Complete task', skip: 'Skip task', retry: 'Try again', reopen: 'Reopen task', remove: 'Remove task' };

export function Options({ close, back, children }: { close: () => void; back?: () => HTMLElement | null | undefined; children: ReactNode }) {
  const phone = useNarrowScreen();
  const ref = useRef<HTMLDivElement>(null);
  useLayer(ref, !phone, { close, initialFocus: () => ref.current?.querySelector('button'), returnFocus: back });
  useEffect(() => {
    if (phone) return;
    // A press on the button that opened the menu is left to that button, which closes it.
    function outside(event: PointerEvent) {
      const opener = ref.current?.parentElement?.querySelector('[aria-expanded=true]');
      if (![ref.current, opener].some(el => el?.contains(event.target as Node))) close();
    }
    document.addEventListener('pointerdown', outside, true);
    return () => document.removeEventListener('pointerdown', outside, true);
  }, [phone, close]);
  if (phone) return <Sheet open className="assignee-sheet task-menu" label="Task options" onClose={close} returnFocus={back}>{children}</Sheet>;
  return <div className="task-menu" ref={ref}>{children}</div>;
}

type Fields = Pick<Form, 'text' | 'who' | 'waits'>;
type Row = { id: string; text: string; waits_for: string[] };

type FieldMenu = 'who' | 'when' | '';
export function TaskFields({ tasks, id, draft, change, options, busy, actions, enter, menuState }: {
  menuState?: [FieldMenu, (name: FieldMenu) => void];
  tasks: Row[]; id?: string; draft: Fields & { timing?: boolean }; change: (fields: Partial<Fields>) => void;
  options: ReturnType<typeof assigneeOptions>; busy: boolean; actions?: ReactNode; enter?: () => void;
}) {
  const { timing, text, who, waits } = draft;
  const localMenu = useState<FieldMenu>('');
  const [menu, setMenu] = menuState ?? localMenu;
  const [chosen, setChosen] = useState(false);
  const others = tasks.filter(t => t.id !== id);
  const previous = id ? tasks[tasks.findIndex(t => t.id === id) - 1] : others.at(-1);
  const custom = chosen || waits.length > 1 || !!waits.length && waits[0] !== previous?.id;
  const blocked = new Set([id]);
  for (let size = 0; size !== blocked.size;) {
    size = blocked.size;
    for (const t of others) if (t.waits_for.some(wait => blocked.has(wait))) blocked.add(t.id);
  }
  const selected = options.find(o => o.value === who);
  const dismiss = () => setMenu('');
  function pick(ids: string[]) {
    change({ waits: ids });
    setChosen(false);
    dismiss();
  }
  const form = useRef<HTMLDivElement>(null);
  const back = (name: string) => () => form.current?.querySelector<HTMLElement>(`[aria-label=${name}]`);
  return <div className="task-fields" ref={form}>
    {enter ? <textarea aria-label="Task" placeholder="Task" rows={1} value={text} disabled={busy}
      onChange={e => change({ text: taskLine(e.target.value) })} onKeyDown={e => {
        if (e.key === 'Enter' && !e.ctrlKey && !e.metaKey && !e.nativeEvent.isComposing) { e.preventDefault(); enter(); }
      }}/> : <input aria-label="Task" placeholder="Task" autoFocus={!timing} value={text} disabled={busy} onChange={e => change({ text: taskLine(e.target.value) })}/>}
    <div className="task-line">
      <button className="secondary" type="button" aria-label="Who" disabled={busy} aria-expanded={menu === 'who'} onClick={() => setMenu(menu === 'who' ? '' : 'who')}>
        {who && selected && <Face name={selected.face ?? selected.name} agent={selected.agent} captioned/>}{who ? selected?.name ?? 'Unavailable' : 'Who'}<Icon name="chevronDown"/>
      </button>
      {(!actions || !!others.length || !!waits.length) && <button className="secondary" type="button" aria-label="When" disabled={busy} aria-expanded={menu === 'when'} onClick={() => setMenu(menu === 'when' ? '' : 'when')}>{!actions && waits.length > 1 && waits.length < others.length ? 'After ' + waits.length + ' of ' + others.length : after(waits, tasks)}{!actions && <Icon name="chevronDown"/>}</button>}
      {actions}
    </div>
    {menu === 'who' && <Options close={dismiss} back={back('Who')}><small>Who</small>{options.map(o => <button className="quiet" type="button" key={o.value} onClick={() => { change({ who: o.value }); dismiss(); }}>
      {o.value && <Face name={o.face ?? o.name} agent={o.agent} captioned/>}{o.name}{o.value === who && <Icon name="check"/>}
    </button>)}</Options>}
    {menu === 'when' && <Options close={dismiss} back={back('When')}>
      <button className="quiet" type="button" onClick={() => pick([])}>No wait{!custom && !waits.length && <Icon name="check"/>}</button>
      {previous && !blocked.has(previous.id) && <button className="quiet" type="button" onClick={() => pick([previous.id])}>After {actions ? previous.text : 'the task above'}{!custom && waits[0] === previous.id && <Icon name="check"/>}</button>}
      {(others.length > 1 || !previous && others.length > 0) && <button className="quiet" type="button" onClick={() => setChosen(true)}>After chosen tasks{custom && <Icon name="check"/>}</button>}
      {custom && others.filter(t => !blocked.has(t.id)).map(t => <label key={t.id}><input type="checkbox" checked={waits.includes(t.id)} onChange={e => { setChosen(true); change({ waits: e.target.checked ? [...waits, t.id] : waits.filter(id => id !== t.id) }); }}/>{t.text}</label>)}
      {custom && <button className="quiet" type="button" onClick={dismiss}>Done</button>}
    </Options>}
  </div>;
}

function Editor({ model, review, draft, close }: Props & { draft: Form; close: (saved?: boolean) => void }) {
  const { tasks, access, busy } = model;
  const { task, text, who, waits } = draft;
  const change = (fields: Partial<Form>) => model.changeForm(draft.key, fields);
  const current = tasks.find(t => t.id === task?.id);
  const others = tasks.filter(t => t.id !== task?.id);
  const [menu, setMenu] = useState<FieldMenu>(draft.timing ? 'when' : '');
  const stale = !access.edit || access.locked ? 'You can no longer change these tasks.' : task && !busy && (!current ? 'Task removed.' : current.revision !== task.revision ? 'Task changed. Reopen it to edit.' : '');
  useAnnounce(stale);
  const options = nameMe(assigneeOptions(review.assign.people, review.assign.agents), access.me);
  const selected = options.find(o => o.value === who);
  const form = useRef<HTMLFormElement>(null);
  // Escape leaves the form, not the whole ticket.
  useLayer(form, true, { close: () => menu ? setMenu('') : close(), initialFocus: 'none' });
  return <form ref={form} className="task-editor" onSubmit={async e => {
    e.preventDefault();
    if (busy || stale || !text.trim()) return;
    change({ sent: true });
    const value = parseAssignee(who);
    const assignment = value.kind === 'agent' ? { agent: value.name } : { person: value.kind === 'person' ? value.id : '' };
    if (await model.send(task ? 'edit' : 'add', task, { text: text.trim(), ...assignment, ...(waits === task?.waits_for ? {} : { waits_for: waits }) })) close(true);
  }}>
    <TaskFields menuState={[menu, setMenu]} tasks={tasks} id={task?.id} draft={draft} change={change} options={options} busy={busy} actions={<>
      <button type="button" className="quiet" onClick={() => close()}>Cancel</button>
      <button className="secondary" disabled={busy || !!stale || !text.trim() || !selected || waits.some(id => !others.some(t => t.id === id))}>{task ? 'Save' : 'Add'}</button>
    </>}/>
    {stale && <span data-message="error">{stale}</span>}
  </form>;
}

export function TicketTaskList({ model, review }: Props) {
  const { tasks, access, busy, send, open, form: editor, openForm } = model;
  const phone = useNarrowScreen();
  const [menu, show] = useState('');
  const [remove, confirm] = useState(false);
  const done = tasks.length - open;
  useAnnounceChange(tasks.length && `${done} of ${tasks.length} tasks done` || '');
  const canEdit = access.edit && !access.locked;
  const own = model.mineNow;
  const list = useRef<HTMLElement>(null);
  const opener = (id: string) => list.current?.querySelector<HTMLElement>(`[data-opens="${CSS.escape(id)}"]`);
  function closeEditor(form: Form, saved?: boolean) {
    const shown = list.current?.querySelector('.task-editor');
    model.closeForm(form, saved);
    if (!shown) return;
    // The button that adds a task comes back only once the form is gone.
    requestAnimationFrame(() => { if (!list.current?.querySelector('.task-editor')) opener(form.task?.id ?? 'add')?.focus(); });
  }
  const hold = useTaskMove(JSON.stringify([tasks, access, busy, menu, editor?.key]), (from, to) => {
    const task = tasks[from];
    const up = from > to;
    if (taskActions(task, tasks, access).includes(up ? 'up' : 'down')) void send('edit', task, up ? { above: tasks[to].id } : { below: tasks[to].id });
  });
  function row(task: Task) {
    const actions = taskActions(task, tasks, access);
    const name = task.agent ? agentLabel(review.assign.agents, task.agent) : mine(task, access.me) ? 'You' : task.person?.name || 'No one';
    const run = task.runs?.at(-1);
    const job = run && review.threadJobs.find(j => j.id === run.job_id);
    const state = taskState(task);
    const complete = mine(task, access.me) && actions.includes('complete');
    const status = state === 'done' ? 'Done' : state === 'skipped' ? 'Skipped' : state === 'failed' ? 'Failed' : state === 'canceled' ? 'Paused'
      : state === 'needs_answer' ? 'Question' : state === 'queued' ? 'Queued' : state === 'need_attention' ? 'Needs attention' : '';
    const close = () => { show(''); confirm(false); };
    function act(action: Action) {
      if (action === 'remove' && !remove) { confirm(true); return; }
      close();
      const i = tasks.indexOf(task);
      if (action === 'edit' || action === 'when') openForm(task, action === 'when');
      else if (action === 'up') void send('edit', task, { above: tasks[i - 1].id });
      else if (action === 'down') void send('edit', task, { below: tasks[i + 1].id });
      else void send(action, task);
    }
    const draggable = !busy && !menu && !editor && !task.runs?.length && ['ready', 'waiting'].includes(state) && (actions.includes('up') || actions.includes('down'));
    return <div className="task-item" data-task-index={tasks.indexOf(task)} key={task.id} onKeyDown={e => {
      if (!e.altKey || !['ArrowUp', 'ArrowDown'].includes(e.key)) return;
      const move = e.key === 'ArrowUp' ? 'up' : 'down';
      if (actions.includes(move)) { e.preventDefault(); act(move); }
    }}>
      <div className="task-row" data-movable={draggable || undefined} onPointerDown={e => {
        if (draggable && !(e.target as Element).closest('button')) hold(e, tasks.indexOf(task));
      }} onContextMenu={e => { if (draggable) e.preventDefault(); }} data-state={complete ? 'mine' : state}>
        <Face name={task.agent ? name : task.person?.name || name} agent={!!task.agent} captioned/>
        <span>{task.text}</span><span className="task-who">{name}{status && <small>{status}</small>}</span>
        {actions.some(a => a !== 'complete' || !complete) && <IconButton icon="more" data-opens={task.id} label={`Options for ${task.text}`} aria-disabled={busy || undefined} aria-expanded={menu === task.id} onClick={() => { if (!busy) { confirm(false); show(menu === task.id ? '' : task.id); } }}/>}
      </div>
      {menu === task.id && !!actions.length && <Options close={close} back={() => opener(task.id)}>{remove ? <>
        <small>Remove {task.text}?</small>
        {tasks.filter(t => t.waits_for.includes(task.id)).map(t => {
          const waits = [...new Set([...t.waits_for.filter(id => id !== task.id), ...task.waits_for])];
          return <p key={t.id}>{t.text} {waits.length ? `will wait for ${tasks.filter(w => waits.includes(w.id)).map(w => w.text).join(', ')}` : 'will not wait'}.</p>;
        })}
        <button className="quiet" onClick={close}>Cancel</button><button className="quiet danger-text" onClick={() => act('remove')}>Remove task</button>
      </> : <>
        <small>{task.text} · Added by {task.added_by.kind === 'person' && task.added_by.id === access.me ? 'you' : task.added_by.name}</small>
        {actions.filter(a => a !== 'retry' && !(complete && a === 'complete')).map(a => <button key={a} className={a === 'remove' ? 'quiet danger-text' : 'quiet'} onClick={() => act(a)}>{labels[a]}{(a === 'up' || a === 'down') && <kbd>Alt + {a === 'up' ? '↑' : '↓'}</kbd>}</button>)}
      </>}</Options>}
      {state === 'failed' && <div className="task-foot"><span>{job?.failure_reason || (job === review.threadJobs.at(-1) && review.thread.failure_reason) || 'The run failed.'}</span>
        {actions.includes('retry') && <button className="secondary" disabled={busy} onClick={() => act('retry')}>Try again</button>}
      </div>}
      {state === 'queued' && run?.wait_reason && <small>{run.wait_reason === 'needs_task_worker' ? 'Waiting for a Worker that supports tasks.' : job?.waiting || 'Waiting for the agent.'}</small>}
      {complete && <div className="task-foot"><button className={task !== own || review.answering ? 'secondary' : undefined} disabled={busy} onClick={() => act('complete')}>Complete task</button></div>}
    </div>;
  }
  if (!model.hasList && !(model.loaded && canEdit) && !model.readError && !model.error && !editor) return null;
  return <section ref={list} aria-label="Tasks" className="ticket-tasks" data-phone={phone || undefined}>
    {model.hasList ? <div className="criteria-heading"><h3>Tasks</h3><small>{done} of {tasks.length}</small>
      {canEdit && !editor && tasks.length < 30 && <IconButton icon="plus" label="Add a task" data-opens="add" disabled={busy} onClick={() => openForm()}/>}
    </div> : canEdit && model.loaded && !editor && <button type="button" className="secondary" data-opens="add" disabled={busy} onClick={() => openForm()}>Add a task</button>}
    {taskGroups(tasks).map(group => group.tasks[0] && finished(group.tasks[0]) && done > 3 ? <details key="finished"><summary>{done} done</summary>{group.tasks.map(row)}</details> :
      <div key={group.tasks[0].id}>{group.heading && <div className="task-group">{group.heading}</div>}{group.tasks.map(row)}</div>)}
    {editor && <Editor key={editor.key} draft={editor} model={model} review={review} close={saved => closeEditor(editor, saved)}/>}
    {model.wait && <p className="muted">{model.wait}</p>}
    {model.readError && <p data-message="error">{model.readError} <button type="button" className="secondary" onClick={model.reload}>Reload tasks</button></p>}
    {model.error && <p data-message="error">{model.error}</p>}
  </section>;
}

export function TaskControls({ model, review }: Props) {
  const { action, busy, send, tasks, open } = model;
  const stop = action === 'stop';
  const paused = tasks.some(t => taskState(t) === 'canceled');
  const secondary = stop || !!model.mineNow;
  const progress = review.threadJobs.at(-1)?.steps?.at(-1);
  if (review.answering || (open && !action)) return null;
  return <div className="decision-actions task-controls" data-action={action}>
    {stop && progress && <LiveStep step={progress}/>}
    {!open && <OpenCriteria thread={review.thread}/>}
    {!open && !busy && !review.threadReadOnly && <button type="button" disabled={review.threadPending} onClick={e => { if (e.detail < 2) review.completeThread(); }}>Complete</button>}
    {action && <button type="button" className={secondary ? 'secondary' : undefined} disabled={busy} onClick={e => { if (e.detail < 2) void send(action); }}>{stop ? 'Stop' : paused ? 'Start again' : 'Start'}</button>}
  </div>;
}
