import { useRef, useState } from 'react';
import { loadCompose } from './draft-storage';
import { startNextRequestFrom } from './request-templates';
import { useAnnounce } from './announcer';

// The project every new Factory starts with: an empty Git repository the helper can change safely.
export const practiceProject = 'local';
const readyTask = 'Add a short welcome note to a new file called README.md.';

// FirstRequestOffer is shown to an operator whose agent is ready and who has no requests yet. It sends one
// ready-made, editable task to the practice project through the normal request send, so a new operator sees
// Factory work without first writing a task. onSend sends the request and opens it. step fits it into the list of first
// steps on Requests, where the step above already says that the agent is ready.
export function FirstRequestOffer({ step = false, onSend }: { step?: boolean; onSend: (task: string, key: string) => Promise<void> }) {
  const [task, setTask] = useState(readyTask);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState('');
  // A retry of the same words reuses its request key, so a lost reply does not start the work twice.
  const key = useRef(crypto.randomUUID());
  const send = async () => {
    if (pending || !task.trim()) return;
    setPending(true); setError('');
    try { await onSend(task, key.current); } catch (cause) { setError((cause as Error).message); } finally { setPending(false); }
  };
  useAnnounce(error, 'assertive');
  const Title = step ? 'h3' : 'h2';
  return <section className="first-request" aria-labelledby="first-request-title">
    <form onSubmit={(event) => { event.preventDefault(); void send(); }}>
      <div className="setup-text">
        {!step && <p className="eyebrow">Your agent is ready</p>}
        <Title id="first-request-title">Try Factory with a practice ticket</Title>
        <p>It runs in an empty practice project and changes nothing of yours.</p>
        <label htmlFor="first-request-task">Ticket</label>
        <textarea id="first-request-task" aria-describedby="practice-security" rows={2} maxLength={262144} required value={task} onChange={(event) => { setTask(event.currentTarget.value); key.current = crypto.randomUUID(); }}/>
        <p id="practice-security">Never include passwords or API keys.</p>
        {error && <p className="error" data-message="error">{error}</p>}
      </div>
      <button type="submit" aria-busy={pending || undefined} aria-disabled={pending}>{pending ? 'Sending…' : 'Send a first ticket'}</button>
    </form>
  </section>;
}

export function TicketExamples({ open }: { open: () => void }) {
  if (loadCompose().trim()) return null;
  return <div className="ticket-examples" role="group" aria-label="Examples">
    {['Write a welcome note', 'Check the links in the README', 'Summarize recent changes'].map(task =>
      <button key={task} type="button" className="quiet" aria-haspopup="dialog" onClick={() => {
        startNextRequestFrom({ task, project: '', agent: '' });
        open();
      }}>{task}</button>)}
  </div>;
}
