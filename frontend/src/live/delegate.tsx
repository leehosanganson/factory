import { useLayoutEffect, useRef, useState, type KeyboardEvent, type RefObject } from 'react';
import { Icon } from '../icons';
import { useLayer } from '../layer';
import { announce, useAnnounce } from '../announcer';
import type { AgentChoice } from '../agent-field';
import type { DelegationRequest } from './contract';
import { newStepID, type DelegateTarget, type FinishedDelegation, type LiveSession } from './session';
import { LiveError } from './transport';

// Telling an agent what to do from a live page: highlight text, type the instruction in the slim field that appears
// under it, and press Enter. An agent is named in the instruction with @, as a teammate is; without one, the automatic
// agent takes it. The agent's changes come back as suggestions in the page. A finished delegation takes a reply the
// same way.

const maxInstructionBytes = 4 << 10;
const maxQuoteBytes = 16 << 10;
// The counter shows once the instruction is this close to its limit.
const counterFrom = maxInstructionBytes - 512;
const phoneQuery = '(max-width: 640px)';
const gap = 6;

const bytesOf = (text: string) => new TextEncoder().encode(text).length;

// Agent is who an instruction goes to: a configured agent's name and the label people know it by.
type Agent = { name: string; label: string };

// refusal says in a few words why a request was refused.
function refusal(error: unknown): string {
  if (!(error instanceof LiveError)) return "Factory couldn't send this. Try again.";
  switch (error.code) {
    case 'target_changed': return 'The text changed; select it again.';
    case 'read_only': return 'You can read this page but not change it.';
    case 'execution_not_ready': return "Agents can't start yet. Finish AI model setup, then try again.";
    case 'not_supported': return "This kind of request isn't available yet.";
    case 'network': return 'Factory could not reach the server. Your text is kept. Try again.';
    default: return error.message || "Factory couldn't send this. Try again.";
  }
}

// mentionAt is the @word being typed just before the caret, if any.
function mentionAt(text: string, caret: number): { from: number; query: string } | null {
  const match = /(^|\s)@([^\s@]*)$/.exec(text.slice(0, caret));
  return match ? { from: caret - match[2].length - 1, query: match[2] } : null;
}

// namedAgent finds an @name typed in full rather than picked from the list, and the instruction without it.
function namedAgent(text: string, agents: AgentChoice[]): { agent: Agent; rest: string } | null {
  for (const match of text.matchAll(/(^|\s)@(\S+)/g)) {
    const word = match[2].toLowerCase();
    const agent = agents.find((choice) => choice.name.toLowerCase() === word || choice.label.toLowerCase() === word);
    if (agent) return { agent: { name: agent.name, label: agent.label }, rest: (text.slice(0, match.index) + match[1] + text.slice(match.index + match[0].length)).replace(/\s+/g, ' ') };
  }
  return null;
}

// Send sends an instruction to an agent ('automatic' when none was named), answering an error to show or '' when sent.
type Send = (instruction: string, agent: string) => Promise<string>;

// The field grows with its text up to this many lines, then scrolls.
const maxLines = 4;

// InstructInput is the slim field an instruction is typed in: a chip for the agent named with @, the text, which wraps
// and grows as it is typed, and the agents to pick from while an @name is typed. Enter sends; Shift+Enter starts a new
// line.
function InstructInput({ id, label, placeholder, agents, initialAgent = null, text, onText, send, closeList }: {
  id: string;
  label: string;
  placeholder: string;
  agents: AgentChoice[];
  initialAgent?: Agent | null;
  text: string;
  onText: (text: string) => void;
  send: Send;
  closeList?: RefObject<(() => void) | null>;
}) {
  const input = useRef<HTMLTextAreaElement>(null);
  // pendingCaret is where the caret goes once a picked agent's @word has left the text, before the next key.
  const pendingCaret = useRef<number | null>(null);
  useLayoutEffect(() => {
    if (pendingCaret.current === null) return;
    input.current?.setSelectionRange(pendingCaret.current, pendingCaret.current);
    pendingCaret.current = null;
  });
  // The field is as tall as its text, up to maxLines lines.
  useLayoutEffect(() => {
    const field = input.current;
    if (!field) return;
    const style = getComputedStyle(field);
    const most = parseFloat(style.lineHeight) * maxLines + parseFloat(style.paddingTop) + parseFloat(style.paddingBottom);
    field.style.height = 'auto';
    field.style.height = `${Math.min(field.scrollHeight, most)}px`;
    field.style.overflowY = field.scrollHeight > most ? 'auto' : 'hidden';
  }, [text]);
  const [agent, setAgent] = useState<Agent | null>(initialAgent);
  const [caret, setCaret] = useState(text.length);
  const [active, setActive] = useState(0);
  // closed is where the @word was when its list was closed with Escape or by leaving the field.
  const [closed, setClosed] = useState(-1);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  useAnnounce(error, 'assertive');

  const mention = mentionAt(text, caret);
  const query = mention?.query.toLowerCase() ?? '';
  const options = mention && mention.from !== closed ? agents.filter((choice) => [choice.label, choice.name].some((name) => name.toLowerCase().startsWith(query))) : [];
  const open = options.length > 0;
  const chosen = Math.min(active, options.length - 1);
  // Escape reaches the field's layer first, which closes an open list of agents through this.
  if (closeList) closeList.current = open && mention ? () => setClosed(mention.from) : null;
  const bytes = bytesOf(text);
  const tooLong = bytes > maxInstructionBytes;

  function pick(choice: AgentChoice) {
    if (!mention) return;
    const next = text.slice(0, mention.from) + text.slice(caret).replace(/^ /, '');
    setAgent({ name: choice.name, label: choice.label });
    onText(next);
    setActive(0);
    setCaret(mention.from);
    pendingCaret.current = mention.from;
  }

  async function submit() {
    if (busy) return;
    const named = agent ? null : namedAgent(text, agents);
    const instruction = (named ? named.rest : text).trim();
    if (!instruction) {
      setError('Say what the agent should do.');
      return;
    }
    if (tooLong) return;
    setBusy(true);
    setError('');
    const refused = await send(instruction, (named?.agent ?? agent)?.name ?? 'automatic');
    setBusy(false);
    if (refused) {
      setError(refused);
      return;
    }
    onText('');
    setAgent(initialAgent);
  }

  function onKeyDown(event: KeyboardEvent<HTMLTextAreaElement>) {
    if (event.nativeEvent.isComposing) return;
    if (open && (event.key === 'ArrowDown' || event.key === 'ArrowUp')) {
      event.preventDefault();
      setActive((chosen + (event.key === 'ArrowDown' ? 1 : options.length - 1)) % options.length);
    } else if (open && (event.key === 'Enter' || event.key === 'Tab') && !event.shiftKey) {
      event.preventDefault();
      pick(options[chosen]);
    } else if (open && event.key === 'Escape') {
      event.preventDefault();
      setClosed(mention!.from);
    } else if (event.key === 'Enter' && !event.shiftKey) {
      event.preventDefault();
      void submit();
    } else if (event.key === 'Backspace' && agent && event.currentTarget.selectionStart === 0 && event.currentTarget.selectionEnd === 0) {
      event.preventDefault();
      setAgent(null);
    }
  }

  const listId = `${id}-agents`;
  const described = [agent && `${id}-to`, error && `${id}-error`, bytes >= counterFrom && `${id}-count`].filter(Boolean).join(' ') || undefined;
  return (
    <div className="live-instruct-box">
      <div className="live-instruct-row">
        {agent && <span id={`${id}-to`} className="live-instruct-chip" title="Backspace removes the agent"><span className="sr-only">To </span>@{agent.label}</span>}
        <textarea ref={input} id={id} rows={1} aria-label={label} aria-autocomplete="list" aria-controls={open ? listId : undefined}
          aria-activedescendant={open ? `${listId}-${chosen}` : undefined} aria-invalid={error || tooLong ? true : undefined} aria-describedby={described}
          placeholder={placeholder} value={text} readOnly={busy} autoComplete="off"
          onChange={(event) => { onText(event.target.value); setCaret(event.target.selectionStart ?? event.target.value.length); setActive(0); setClosed(-1); if (error) setError(''); }}
          onSelect={(event) => setCaret(event.currentTarget.selectionStart ?? 0)}
          onKeyDown={onKeyDown}
          onBlur={() => setClosed(mention?.from ?? -1)} />
        <button type="button" className="live-instruct-send" aria-label="Send to the agent" title="Send (Enter)" disabled={busy || tooLong}
          onMouseDown={(event) => event.preventDefault()} onClick={() => void submit()}><Icon name={busy ? 'progress' : 'send'} /></button>
      </div>
      {open && <ul id={listId} role="listbox" className="live-instruct-agents" aria-label="Agents">
        {options.map((choice, index) => (
          <li key={choice.name} id={`${listId}-${index}`} role="option" aria-selected={index === chosen} onMouseDown={(event) => event.preventDefault()} onClick={() => pick(choice)}>
            {choice.label}{!choice.ready && <span className="muted"> · not ready</span>}
          </li>
        ))}
      </ul>}
      {bytes >= counterFrom && <p id={`${id}-count`} className="live-instruct-count" data-over={tooLong || undefined}>{bytes.toLocaleString('en-US')} / {maxInstructionBytes.toLocaleString('en-US')} bytes</p>}
      {error && <p id={`${id}-error`} data-message="error" className="notebook-error">{error}</p>}
    </div>
  );
}

// useDelegate sends instructions about a target as suggestions requests. Each instruction and agent keeps one
// Idempotency-Key while it is retried, so a send whose answer was lost starts the work once. missing says why nothing
// is sent when there is no target.
function useDelegate(session: LiveSession, file: string, target: () => DelegateTarget | null, missing: string, onNotReady?: () => void, parentID?: string): Send {
  const keys = useRef(new Map<string, string>());
  return async (instruction, agent) => {
    const about = target();
    if (!about) return missing;
    if (about.target.kind === 'selection' && bytesOf(about.target.quote) > maxQuoteBytes) return 'Select less text: at most 16 KiB.';
    const request: DelegationRequest = { page: file, target: about.target, agent, instruction, result: 'suggestions', ...(parentID ? { parent_id: parentID } : {}) };
    const fingerprint = JSON.stringify(request);
    if (!keys.current.has(fingerprint)) keys.current.set(fingerprint, newStepID());
    try {
      await session.delegate(request, keys.current.get(fingerprint)!);
      announce('Sent to the agent');
      return '';
    } catch (caught) {
      if (caught instanceof LiveError && caught.code === 'execution_not_ready') onNotReady?.();
      return refusal(caught);
    }
  };
}

// useKeyboardInset is how far a phone's on-screen keyboard covers the bottom of the layout viewport, which fixed
// positions use, so a docked field can sit above it.
export function useKeyboardInset(enabled: boolean) {
  const [inset, setInset] = useState(0);
  useLayoutEffect(() => {
    const viewport = window.visualViewport;
    if (!enabled || !viewport) return;
    const measure = () => setInset(Math.max(0, Math.round(window.innerHeight - viewport.height - viewport.offsetTop)));
    measure();
    viewport.addEventListener('resize', measure);
    viewport.addEventListener('scroll', measure);
    return () => {
      viewport.removeEventListener('resize', measure);
      viewport.removeEventListener('scroll', measure);
    };
  }, [enabled]);
  return inset;
}

// InstructField is the slim field under the selected text, like a note in the margin: the text below moves down to
// make room for it, and it lines up with where the selection starts. It stays quiet until it is used: Enter sends, and
// Escape dismisses it and leaves the selection as it was. A phone docks it at the bottom of the screen, above the
// keyboard.
export function InstructField({ session, file, agents, at, agent = null, text, onText, onDismiss, onSent, container, onNotReady }: {
  session: LiveSession;
  file: string;
  agents: AgentChoice[];
  at: string;
  // agent is who the instruction goes to from the start, when the page named one.
  agent?: Agent | null;
  text: string;
  onText: (text: string) => void;
  onDismiss: () => void;
  onSent: () => void;
  container: RefObject<HTMLElement | null>;
  onNotReady: () => void;
}) {
  const ref = useRef<HTMLDivElement>(null);
  const closeList = useRef<(() => void) | null>(null);
  const [place, setPlace] = useState<{ top: number; left: number } | 'dock' | null>(null);
  useLayoutEffect(() => {
    const field = ref.current;
    if (!field) return;
    const measure = () => {
      if (window.matchMedia(phoneQuery).matches) {
        session.makeInstructGap(0, null);
        setPlace('dock');
        return;
      }
      const box = container.current;
      const room = session.makeInstructGap(field.offsetHeight + 2 * gap, box);
      const spot = box && session.selectionSpot(box);
      if (!box || !room || !spot) return;
      const next = { top: Math.round(room.top + gap), left: Math.round(Math.max(0, Math.min(spot.left, box.clientWidth - field.offsetWidth))) };
      setPlace((previous) => (previous && previous !== 'dock' && previous.top === next.top && previous.left === next.left ? previous : next));
    };
    measure();
    // The field grows as its text wraps, and the room under the text grows with it.
    const resized = new ResizeObserver(measure);
    resized.observe(field);
    window.addEventListener('resize', measure);
    return () => {
      resized.disconnect();
      window.removeEventListener('resize', measure);
      session.makeInstructGap(0, null);
    };
  }, [container, session, at]);
  const docked = place === 'dock';
  const inset = useKeyboardInset(docked);
  useLayer(ref, true, {
    // Escape closes the list of agents first, and only then the field.
    close: () => (closeList.current ? closeList.current() : onDismiss()),
    initialFocus: 'none',
    returnFocus: () => session.editorElement(),
    kept: () => text.trim() !== '',
  });
  const delegate = useDelegate(session, file, () => session.selectionTarget(), 'Select the text again.', onNotReady);
  async function send(instruction: string, agent: string) {
    const refused = await delegate(instruction, agent);
    if (!refused) onSent();
    return refused;
  }

  const style = docked ? { bottom: inset } : place ? { top: place.top, left: place.left } : { visibility: 'hidden' as const };
  return (
    <div ref={ref} className={`live-instruct${docked ? ' is-dock' : ''}`} role="group" aria-label="Instruction for an agent" style={style}>
      <InstructInput id="live-instruct" label="Tell an agent what to do with the selected text" placeholder="Tell an agent what to do…" agents={agents}
        initialAgent={agent} text={text} onText={onText} send={send} closeList={closeList} />
    </div>
  );
}

// ReplyField takes the next change to an agent's finished work: a new request about the same text, with the finished one as
// its parent. It goes back to the same agent unless another is named with @.
export function ReplyField({ session, file, agents, done, apart, text, onText, onFocus }: { session: LiveSession; file: string; agents: AgentChoice[]; done: FinishedDelegation; apart: string; text: string; onText: (text: string) => void; onFocus: () => void }) {
  const delegate = useDelegate(session, file, () => session.replyTarget(done.id), "Factory can't find the text this work was about. Select it and try again.", undefined, done.id);
  const initial = done.agent.id === 'automatic' ? null : { name: done.agent.id, label: done.agent.name };
  async function send(instruction: string, agent: string) {
    const refused = await delegate(instruction, agent);
    if (!refused) session.dismissDelegation(done.id);
    return refused;
  }
  const label = `Describe the change for ${done.agent.name}${apart}`;
  return (
    <div className="live-instruct is-reply" title={apart ? label : undefined} onFocus={onFocus}>
      <InstructInput id={`live-reply-${done.id}`} label={label} placeholder="Describe the change" agents={agents} initialAgent={initial}
        text={text} onText={onText} send={send} />
    </div>
  );
}
