import { useEffect, useRef, useState, useSyncExternalStore } from 'react';
import { announce, useAnnounce } from './announcer';
import { agentValue, personValue } from './assignee-picker';
import { api, idempotency, type ApiError } from './api';
import { Writes } from './optimistic';
import { active, finished, mine, moveTask, taskState, type Access, type Change, type Task, type TaskList } from './task-list';
import type { OwnerProps } from './request-review';

type Operation = 'add' | 'edit' | 'complete' | 'remove' | 'skip' | 'reopen' | 'retry' | 'start' | 'stop';
// The open form lives here, not in the list, so its text outlives a list that is drawn again elsewhere.
export type Form = { key: string; task?: Task; timing?: boolean; text: string; who: string; waits: string[]; sent?: boolean };
type Pending = { op: Operation; tasks: Task[] };

function preview(tasks: Task[], op: Operation, task: Task | undefined, change: Change, review: OwnerProps): Task[] {
  const person = change.person === undefined ? task?.person : review.assign.people.find(p => p.id === change.person);
  const waits = change.waits_for ?? task?.waits_for ?? [];
  const open = tasks.filter(t => waits.includes(t.id) && !finished(t)).map(t => t.id);
  const fields = { text: change.text ?? task?.text ?? '', agent: change.person !== undefined ? undefined : change.agent ?? task?.agent,
    person: change.agent !== undefined ? undefined : person, waits_for: waits, open_waits: open };
  if (op === 'add') return [...tasks, { ...fields, id: 'pending', revision: 0, state: open.length ? 'waiting' : 'ready',
    added_by: { id: review.session.principal_id ?? '', name: 'You', kind: 'person' } }];
  if (!task) return tasks;
  if (op === 'remove') return tasks.filter(t => t.id !== task.id);
  if (change.above || change.below) {
    const from = tasks.findIndex(t => t.id === task.id), by = tasks.findIndex(t => t.id === (change.above || change.below));
    const to = by + Number(!!change.below) - Number(from < by);
    return moveTask(tasks, from, to, t => finished(t) || !!t.runs?.length).map(t => {
      if (finished(t) || t.waits_for === tasks.find(old => old.id === t.id)?.waits_for) return t;
      const open = t.waits_for.filter(id => tasks.some(w => w.id === id && !finished(w)));
      return { ...t, open_waits: open, state: open.length ? 'waiting' : 'ready' };
    });
  }
  return tasks.map(t => t.id !== task.id ? t : { ...t, ...fields,
    state: op === 'complete' ? 'done' : op === 'skip' ? 'skipped' : open.length ? 'waiting' : 'ready',
    runs: op === 'retry' || op === 'reopen' ? undefined : t.runs });
}

export function useTicketTasks(review: OwnerProps) {
  const { thread, session, threadJobs, assign, threadReadOnly } = review;
  const url = `/v1/threads/${encodeURIComponent(thread.id)}/tasks`;
  const [list, setList] = useState<TaskList | null>();
  const retried = useRef(new Map<string, { revision: number; job?: string }>());
  const [readError, setReadError] = useState('');
  const [error, setError] = useState('');
  const [form, setForm] = useState<Form>();
  // Forms left for another task, or closed before the server said they are saved: their words and their request come back.
  const unsaved = useRef(new Map<string | undefined, Form>());
  // The same task opened again keeps what was typed, unless somebody changed the task since.
  const openForm = (task?: Task, timing?: boolean) => {
    if (form?.text.trim()) unsaved.current.set(form.task?.id, form);
    setForm(f => {
      const typed = [f, unsaved.current.get(task?.id)].find(old => old && old.task?.id === task?.id && old.task?.revision === task?.revision) ?? {
        text: task?.text ?? '', who: task?.agent ? agentValue(task.agent) : task?.person ? personValue(task.person.id) : '',
        waits: task?.waits_for ?? tasks.map(t => t.id),
      };
      return { ...typed, key: idempotency(), task, timing };
    });
  };
  // An answer that comes late belongs to the form that asked, not to a form opened since.
  const changeForm = (key: string, change?: Partial<Form>) => setForm(f => f?.key !== key ? f : change && { ...f, ...change });
  const closeForm = (form: Form, saved?: boolean) => {
    if (form.sent && !saved) unsaved.current.set(form.task?.id, form);
    else unsaved.current.delete(form.task?.id);
    changeForm(form.key);
  };
  useAnnounce(error || readError, 'assertive');
  const [writes] = useState(() => new Writes<Pending>());
  const [pending] = useSyncExternalStore(writes.subscribe, writes.snapshot);
  const retry = useRef(new Map<string, string>());
  const [version, refresh] = useState(0);
  const reload = () => refresh(v => v + 1);
  useEffect(() => () => writes.reset(), [writes]);
  // Each ticket event (and the fallback poll) supplies a fresh jobs array, even for a text-only edit.
  useEffect(() => {
    if (pending) return;
    const controller = new AbortController();
    const { signal } = controller;
    void api<TaskList>(url, { signal }).then(result => {
      if (signal.aborted) return;
      setList({ ...result, tasks: result.tasks.map(t => {
        // A retry can be waiting behind another agent. GET still includes the old failed run.
        const retry = retried.current.get(t.id);
        if (retry && retry.revision === t.revision && retry.job === t.runs?.at(-1)?.job_id) return { ...t, retried: true };
        retried.current.delete(t.id);
        return t;
      }) });
      setReadError('');
    }).catch((e: ApiError) => {
      if (signal.aborted) return;
      if (e.status === 404 || e.status === 405 || e.status === 403) {
        setList(null);
        setReadError('');
      } else setReadError('Could not load tasks.');
    });
    return () => controller.abort();
  }, [url, threadJobs, pending, version]);

  const tasks = pending?.tasks ?? list?.tasks ?? [];
  const pair = !!thread.steps?.length;
  const access: Access = { me: session.principal_id, edit: !threadReadOnly || session.role === 'operator' || !!thread.owner_mine,
    locked: pair || !!thread.completed_at };
  const hasList = tasks.length > 0;
  const open = tasks.filter(t => !finished(t));
  const running = pending?.op === 'start' || (pending?.op !== 'stop' && open.some(active));
  const mineNow = open.find(t => mine(t, access.me) && t.state === 'ready');
  const canStart = !access.locked && access.edit && open.some(t => t.agent && taskState(t) !== 'failed');
  const action: 'start' | 'stop' | undefined = !canStart ? undefined : running ? 'stop' : 'start';
  async function send(op: Operation, task?: Task, change: Change = {}) {
    if (writes.snapshot().length || access.locked) return false;
    if (op === 'start' || op === 'retry') {
      if (assign.reviewIssue?.() === false) return false;
      if (thread.github_issue?.version) change = { issue_version: thread.github_issue.version };
    }
    const method = op === 'remove' ? 'DELETE' : op === 'edit' ? 'PATCH' : 'POST';
    const path = url + (task ? '/' + encodeURIComponent(task.id) : '') + (method === 'POST' && op !== 'add' ? '/' + op : '');
    const body = Object.keys(change).length ? JSON.stringify(change) : undefined;
    const signature = JSON.stringify([path, method, task?.revision, body]);
    const key = retry.current.get(signature) ?? idempotency();
    const headers = new Headers({ 'Idempotency-Key': key });
    if (task) headers.set('If-Match', `"${task.revision}"`);
    if (body) headers.set('Content-Type', 'application/json');
    setError('');
    try {
      await writes.enqueue({ op, tasks: preview(tasks, op, task, change, review) }, signal =>
        api<TaskList>(path, { signal, method, headers, body }, assign.csrf), {
        saved: result => {
          retry.current.delete(signature);
          // Only GET includes run history. Keep known runs until the next read.
          setList({ ...result, tasks: result.tasks.map(t => {
            const prior = tasks.find(old => old.id === t.id);
            const runs = prior?.runs;
            if (prior && prior.revision !== t.revision && taskState(prior) === 'failed') {
              retried.current.set(t.id, { revision: t.revision, job: runs?.at(-1)?.job_id });
            }
            return { ...t, runs, retried: retried.current.has(t.id) };
          }) });
          announce(op === 'start' ? 'Tasks started' : op === 'stop' ? 'Tasks stopped' : 'Tasks updated');
          void review.ticketChanged(thread.id);
        },
      });
      return true;
    } catch (reason) {
      const e = reason as ApiError;
      if (!e.status || e.status >= 500) retry.current.set(signature, key);
      setError(e.status ? e.message : 'No reply. Try again.');
      if (e.status === 401 || e.status === 403 || e.status === 409) void review.detailChanged(thread.id);
      return false;
    }
  }
  return { form, openForm, changeForm, closeForm, tasks, access, mineNow, hasList, pair, loading: list === undefined && !readError, loaded: !!list, open: open.length, busy: !!pending, action, send, error, readError, reload, wait: list?.wait_reason };
}
export type TicketTasks = ReturnType<typeof useTicketTasks>;
