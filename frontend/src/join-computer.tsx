import { useEffect, useRef, useState } from 'react';
import { useAnnounce } from './announcer';
import { api, type ApiError } from './api';
import { IconButton } from './icons';
import { ListError, LoadingRows } from './page';

export const joinedPath = '/v1/joined-computers';
type Joined = { can_join: boolean; local_only: boolean; computers: { id: string; name: string; online: boolean; last_seen_at?: string }[] };
type Code = { id: string; command: string; code: string };
type Status = { status: 'waiting' | 'expired' } | { status: 'used'; worker_id: string };
type Panel = 'local' | 'creating' | 'expired' | { waiting: Code } | { connected: string };

export function useJoinComputer(csrf: string) {
  const [joined, setJoined] = useState<Joined>();
  const [failed, setFailed] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const [panel, setPanel] = useState<Panel>();
  const [error, setError] = useState('');
  const pending = useRef<AbortController | null>(null);
  const section = useRef<HTMLElement>(null);
  const add = useRef<HTMLButtonElement>(null);
  const opened = useRef(false);
  const waiting = typeof panel === 'object' && 'waiting' in panel ? panel.waiting : undefined;
  const connected = typeof panel === 'object' && 'connected' in panel ? panel.connected : undefined;
  useAnnounce(connected && `${connected} connected`);
  useAnnounce(panel === 'expired' && 'Code too old');
  useAnnounce(panel === 'local' && 'Other computers can’t reach localhost.');
  useAnnounce(error || (failed && 'Could not load joined computers.'), 'assertive');

  useEffect(() => {
    const controller = new AbortController();
    api<Joined>(joinedPath, { signal: controller.signal }).then(data => {
      if (!controller.signal.aborted) { setJoined(data); setFailed(false); }
    }).catch((cause: ApiError) => {
      if (controller.signal.aborted) return;
      if (cause.status === 404) setJoined({ can_join: false, local_only: false, computers: [] });
      setFailed(cause.status !== 404);
    });
    return () => controller.abort();
  }, [attempt]);

  useEffect(() => () => pending.current?.abort(), []);
  // The button that was pressed is gone by now, and the keyboard's place with it.
  useEffect(() => {
    if (document.activeElement === document.body && (panel || opened.current)) (panel ? section : add).current?.focus({ preventScroll: true });
    opened.current = !!panel;
  }, [panel]);
  function cancel() {
    pending.current?.abort();
    setPanel(undefined);
    setError('');
  }
  async function create() {
    cancel();
    if (joined?.local_only) { setPanel('local'); return; }
    const controller = new AbortController();
    pending.current = controller;
    setPanel('creating');
    try {
      const code = await api<Code>('/v1/worker-codes', { method: 'POST', signal: controller.signal }, csrf);
      if (!controller.signal.aborted) setPanel({ waiting: code });
    } catch (cause) {
      if (controller.signal.aborted) return;
      const failure = cause as ApiError;
      setError(failure.code ? failure.message : 'Could not get a code.');
    }
  }

  useEffect(() => {
    if (!waiting || error) return;
    const path = '/v1/worker-codes/' + encodeURIComponent(waiting.id);
    let timer: number;
    let request: AbortController | undefined;
    async function check() {
      const controller = new AbortController();
      request = controller;
      try {
        const result = await api<Status>(path, { signal: controller.signal });
        if (controller.signal.aborted) return;
        if (result.status === 'used') {
          setPanel({ connected: result.worker_id });
          setAttempt(n => n + 1);
        } else if (result.status === 'expired') setPanel('expired');
        else timer = window.setTimeout(check, 2000);
      } catch (cause) {
        if (controller.signal.aborted) return;
        if ((cause as ApiError).status === 404) setPanel('expired');
        else setError('Could not check the code.');
      }
    }
    function stop() { clearTimeout(timer); request?.abort(); }
    function visibility() {
      stop();
      if (!document.hidden) void check();
    }
    if (!document.hidden) timer = window.setTimeout(check, 2000);
    document.addEventListener('visibilitychange', visibility);
    return () => { stop(); document.removeEventListener('visibilitychange', visibility); };
  }, [waiting, error]);

  const tools = panel && !connected ? <IconButton icon="close" label="Cancel" onClick={cancel}/>
    : joined?.can_join && <button ref={add} className="page-create" onClick={() => void create()}>Add a computer</button>;
  const content = panel && !connected && <section ref={section} tabIndex={-1} className="join-computer" aria-label="Add a computer">
    {panel === 'local' ? <><strong>Other computers can’t reach localhost.</strong><span>Set <code>FACTORY_UI_HOSTNAME</code> to a name they can reach.</span></>
      : panel === 'expired' ? <div className="agent-row"><strong className="join-expired">Code too old</strong><button className="secondary" onClick={() => void create()}>Get new code</button></div>
      : error ? <ListError message={error} retry={() => waiting ? setError('') : void create()}/>
      : waiting ? <>
        <div className="join-lines"><CopyLine label="Command" value={waiting.command}/><CopyLine label="Code" value={waiting.code}/></div>
        <div className="join-wait"><span>Waiting for the computer…</span><span className="muted">Valid for 15 minutes</span></div>
      </> : <LoadingRows/>}
  </section>;
  const failure = failed && <ListError message="Could not load joined computers." retry={() => setAttempt(n => n + 1)}/>;
  return { joined, tools, content, connected, failure };
}

function CopyLine({ label, value }: { label: string; value: string }) {
  const [copied, setCopied] = useState(false);
  const [error, setError] = useState('');
  useAnnounce(copied && `${label} copied`);
  useAnnounce(error, 'assertive');
  async function copy() {
    try {
      await navigator.clipboard.writeText(value);
      setError('');
      setCopied(true);
    } catch {
      setError('Could not copy. Select the text instead.');
    }
  }
  return <><div><code aria-label={label}>{value}</code><IconButton icon={copied ? 'check' : 'copy'} label={copied ? 'Copied' : 'Copy ' + label.toLowerCase()} onClick={() => void copy()} onBlur={() => setCopied(false)}/></div>
    {error && <span data-message="error" className="error">{error}</span>}</>;
}
