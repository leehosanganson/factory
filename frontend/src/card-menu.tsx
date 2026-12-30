import { CardPopover, moveFocus } from './card-popover';
import type { ThreadAssign } from './assignee-picker';
import { useCardTools, type CardToolOptions, type Thread } from './thread-card';
import { saveLabels, savePriority } from './ticket-fields';
import { LabelPicker, PriorityMenu } from './ticket-marks';

export type CardMenuView = 'menu' | 'priority' | 'labels';
export type Move = 'top' | 'up' | 'down' | 'bottom' | 'working' | 'todo' | 'backlog';
const moves: [Move, string][] = [
  ['working', 'Move to Working'],
  ['backlog', 'Move to Backlog'],
  ['todo', 'Move to Todo'],
  ['top', 'Move to top'],
  ['up', 'Move up'],
  ['down', 'Move down'],
  ['bottom', 'Move to bottom'],
];

// CardMenu is a card's More menu: what the person can do to the request, its priority and labels, and every move a drag
// can make, for the keyboard and touch.
export function CardMenu({ thread, canMark, tools: options, view, onView, moves: allowed, onMove, assign, returnFocus, onClose }: {
  thread: Thread;
  // canMark is false on a server without priority and labels, and for someone who may not change them.
  canMark: boolean;
  tools: CardToolOptions;
  view: CardMenuView;
  onView: (view: CardMenuView) => void;
  // moves are the ones that would change something from where the card is.
  moves: Move[];
  onMove: (move: Move) => void;
  assign?: ThreadAssign;
  returnFocus: () => HTMLElement | null;
  onClose: () => void;
}) {
  const tools = useCardTools(thread, options);
  const item = (name: string, run: () => void) => <button key={name} type="button" role="menuitem" className="assignee-option" onClick={run}><span className="assignee-option-name">{name}</span></button>;
  return <CardPopover key={view} label={view === 'menu' ? 'Card' : view === 'priority' ? 'Priority' : 'Labels'} anchor={() => returnFocus()?.closest<HTMLElement>('.request-card') ?? null} returnFocus={returnFocus} onClose={onClose}>
    {view === 'menu' ? <div role="menu" aria-label="Card" className="assignee-menu" onKeyDown={(event) => moveFocus(event, '[role="menuitem"]')}>
      {thread.backlog && allowed.includes('todo') && item('Move to Todo', () => { onClose(); onMove('todo'); })}
      {tools.map(({ name, href, disabled, run }) => href
        ? <a key={name} role="menuitem" className="assignee-option" href={href} target="_blank" rel="noreferrer noopener" onClick={onClose}><span className="assignee-option-name">{name}</span></a>
        : <button key={name} type="button" role="menuitem" className="assignee-option" aria-disabled={disabled} onClick={() => { if (!disabled) { onClose(); run?.(); } }}><span className="assignee-option-name">{name}</span></button>)}
      {canMark && <>
        {tools.length > 0 && <hr/>}
        {item('Priority', () => onView('priority'))}
        {item('Labels', () => onView('labels'))}
      </>}
      {allowed.length > 0 && <hr/>}
      {moves.filter(([move]) => allowed.includes(move) && !(thread.backlog && move === 'todo')).map(([move, name]) => item(name, () => { onClose(); onMove(move); }))}
    </div>
      : !assign ? null : view === 'priority' ? <PriorityMenu value={thread.priority} onPick={(value) => { onClose(); if (value !== thread.priority) void savePriority(thread, value, assign); }}/>
        : <LabelPicker value={thread.labels ?? []} known={assign.labels ?? []} onChange={(value) => void saveLabels(thread, value, assign)}/>}
  </CardPopover>;
}
