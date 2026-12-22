import { useRef, useState } from 'react';
import { repositoryLabel } from './repository-field';
import { useAnnounce } from './announcer';

// The project every new Factory starts with: an empty Git repository the helper can change safely.
export const practiceProject = 'local';
const readyTask = 'Add a short welcome note to a new file called README.md.';

// FirstRequestOffer is shown to an operator whose AI model is ready and who has no requests yet. It sends one
// ready-made, editable task to the practice project through the normal request send, so a new operator sees
// Factory work without first writing a task. onSend sends the request and opens it.
export function FirstRequestOffer({ onSend }: { onSend: (task: string, key: string) => Promise<void> }) {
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
  return <section className="first-request" aria-labelledby="first-request-title">
    <p className="eyebrow">Your AI model is ready</p>
    <h2 id="first-request-title">Try Factory with a practice request</h2>
    <p>Changes nothing of yours. <span id="practice-security">Never include passwords or API keys.</span></p>
    <form onSubmit={(event) => { event.preventDefault(); void send(); }}>
      <p className="first-request-project">Project: {repositoryLabel(practiceProject)}</p>
      <label htmlFor="first-request-task">Request</label>
      <textarea id="first-request-task" aria-describedby="practice-security" rows={2} maxLength={262144} required value={task} onChange={(event) => { setTask(event.currentTarget.value); key.current = crypto.randomUUID(); }}/>
      <div className="actions"><button type="submit" aria-disabled={pending}>{pending ? 'Sending…' : 'Send a first request'}</button></div>
    </form>
    {error && <p className="error" data-message="error">{error}</p>}
  </section>;
}
