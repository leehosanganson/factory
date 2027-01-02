import { useRef, useState } from 'react';
import { assigneeOptions, parseAssignee } from './assignee-picker';
import { useNarrowScreen } from './phone-fold';
import { IconButton } from './icons';
import { Options, TaskFields } from './ticket-tasks';
import { useTaskMove } from './use-task-move';

export type PlannedTask = { id: string; text: string; who: string; waits: string[] };

export function taskRequest(plan: PlannedTask[]) {
  return plan.map(row => {
    const who = parseAssignee(row.who);
    const assignment = who.kind === 'agent' ? { agent: who.name } : who.kind === 'person' ? { person: who.id } : {};
    return { text: row.text.trim(), ...assignment, waits_for: row.waits.map(id => plan.findIndex(t => t.id === id) + 1) };
  });
}

export function TaskPlan({ plan, options, change, busy }: {
  plan: PlannedTask[]; options: ReturnType<typeof assigneeOptions>; change: (next: PlannedTask[]) => void; busy: boolean;
}) {
  const phone = useNarrowScreen();
  const [menu, setMenu] = useState('');
  const list = useRef<HTMLElement>(null);
  const tasks = plan.map(t => ({ ...t, waits_for: t.waits }));
  function add() {
    if (plan.length >= 30 || busy) return;
    change([...plan, { id: crypto.randomUUID(), text: '', who: '', waits: plan.map(t => t.id) }]);
    requestAnimationFrame(() => list.current?.querySelectorAll<HTMLTextAreaElement>('.task-fields > textarea')[plan.length]?.focus());
  }
  function move(from: number, to: number) {
    setMenu('');
    if (to < 0 || to >= plan.length || busy) return;
    const rows = [...plan];
    rows.splice(to, 0, ...rows.splice(from, 1));
    change(rows);
  }
  function remove(row: PlannedTask) {
    setMenu('');
    change(plan.filter(t => t !== row).map(t => !t.waits.includes(row.id) ? t : {
      ...t, waits: [...new Set([...t.waits.filter(id => id !== row.id), ...row.waits])],
    }));
  }
  const hold = useTaskMove(JSON.stringify([plan, busy, menu]), (from, to) => move(from, to));
  return <section className="ticket-tasks task-plan" ref={list} data-phone={phone || undefined} aria-label="Tasks">
    {!plan.length ? <button className="secondary" type="button" onClick={add} disabled={busy}>Add a task</button> : <>
      <div className="criteria-heading"><h3>Tasks</h3>{plan.length < 30 && <IconButton label="Add a task" icon="plus" onClick={add} disabled={busy}/>}</div>
      <div className="task-columns" aria-hidden="true"><span>Task</span><span>Who</span><span>When</span></div>
      {plan.map((row, i) => <div key={row.id} className="task-item" data-task-index={i} onKeyDown={e => {
        if (e.altKey && ['ArrowUp', 'ArrowDown'].includes(e.key)) { e.preventDefault(); move(i, i + (e.key === 'ArrowUp' ? -1 : 1)); }
      }}>
        <TaskFields tasks={tasks} id={row.id} draft={row} change={fields => change(plan.map(t => t === row ? { ...t, ...fields } : t))}
          options={options} busy={busy} enter={() => { if (row.text.trim()) add(); }}/>
        <IconButton icon="more" label={`Options for ${row.text || 'task'}`} disabled={busy} aria-expanded={menu === row.id}
          onPointerDown={e => { if (!busy && !menu && plan.length > 1) hold(e, i); }} onClick={() => setMenu(menu === row.id ? '' : row.id)}/>
        {menu === row.id && <Options close={() => setMenu('')}>
          {i > 0 && <button className="quiet" type="button" onClick={() => move(i, i - 1)}>Move up</button>}
          {i < plan.length - 1 && <button className="quiet" type="button" onClick={() => move(i, i + 1)}>Move down</button>}
          <button className="quiet danger-text" type="button" onClick={() => remove(row)}>Remove task</button>
        </Options>}
      </div>)}
    </>}
  </section>;
}
