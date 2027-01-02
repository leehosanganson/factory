import { useEffect, useRef, useState, type ReactNode } from 'react';
import { useAnnounce } from './announcer';
import { api, type ApiError } from './api';
import { IconButton } from './icons';
import { Sheet } from './layer';
import { ListError, LoadingRows } from './page';

export const joinedPath = '/v1/joined-computers';
const sharingGuide = 'https://github.com/leehosanganson/factory/blob/main/docs/features/compose-local-control-plane.md#share-factory-with-others';
type Joined = { can_join: boolean; local_only: boolean; computers: { id: string; name: string; online: boolean; last_seen_at?: string }[] };
type Code = { id: string; command: string; code: string };
type Status = { status: 'waiting' | 'expired' } | { status: 'used'; worker_id: string };
type Panel = 'local' | 'creating' | { expired: Code } | { waiting: Code } | { connected: string };

export function useJoinComputer(csrf: string) {
  const [joined, setJoined] = useState<Joined>();
  const [failed, setFailed] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const [panel, setPanel] = useState<Panel>();
  const [error, setError] = useState('');
  const title = useRef<HTMLHeadingElement>(null);
  const pending = useRef<AbortController | null>(null);
  const waiting = typeof panel === 'object' && 'waiting' in panel ? panel.waiting : undefined;
  const expired = typeof panel === 'object' && 'expired' in panel ? panel.expired : undefined;
  const connected = typeof panel === 'object' && 'connected' in panel ? panel.connected : undefined;
  useAnnounce(connected && `${connected} joined`);
  useAnnounce(!!expired && 'Code too old');
  useAnnounce(panel === 'local' && 'Other computers can’t reach localhost.');
  useAnnounce(error || (failed && 'Could not load joined computers.'), 'assertive');

  useEffect(() => {
    const controller = new AbortController();
    let timer: number;
    async function load() {
      let again = true;
      if (!document.hidden) try {
        const data = await api<Joined>(joinedPath, { signal: controller.signal });
        if (controller.signal.aborted) return;
        setJoined(data);
        setFailed(false);
        again = data.can_join;
      } catch (cause) {
        if (controller.signal.aborted) return;
        const missing = (cause as ApiError).status === 404;
        if (missing) setJoined({ can_join: false, local_only: false, computers: [] });
        setFailed(!missing);
        again = !missing;
      }
      // A code works for a while after its window is closed, so a computer can join at any time.
      if (again) timer = window.setTimeout(load, 5000);
    }
    void load();
    return () => { controller.abort(); clearTimeout(timer); };
  }, [attempt]);

  useEffect(() => () => pending.current?.abort(), []);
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
        } else if (result.status === 'expired') setPanel({ expired: waiting! });
        else timer = window.setTimeout(check, 2000);
      } catch (cause) {
        if (controller.signal.aborted) return;
        if ((cause as ApiError).status === 404) setPanel({ expired: waiting! });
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

  // A button that was pressed can be gone in the next step. Without this the keyboard would lose its place.
  useEffect(() => {
    if (panel && document.activeElement === document.body) title.current?.focus();
  }, [panel, error]);

  const tools = joined?.can_join && <button className="page-create" aria-haspopup="dialog" onClick={() => void create()}>Add a computer</button>;
  const code = waiting || expired;
  // The caller draws the computer that joined: its agents come from the list of the page.
  const sheet = (guide: string, arrived: (id: string) => ReactNode) => panel && <Sheet open className="request-composer join-sheet" labelledBy="join-title" onClose={cancel}>
    <div className="join-heading"><h2 id="join-title" ref={title} tabIndex={-1}>Add a computer</h2><IconButton icon="close" label="Close" onClick={cancel}/></div>
    {connected ? arrived(connected)
      : panel === 'local' ? <p><strong>Other computers can’t reach localhost.</strong> <a href={sharingGuide} target="_blank" rel="noopener noreferrer">Share this server</a> under a name they can reach.</p>
      : error ? <ListError message={error} retry={() => waiting ? setError('') : void create()}/>
      : code ? <>
        <p>Do this on the computer where agents should work.</p>
        <ol className="join-steps">
          <li><a href={guide} target="_blank" rel="noopener noreferrer">Install Factory</a></li>
          <li><span>Run this command to connect it</span><CopyLine label="Command" value={code.command}/>
            <p className="join-note">On a Mac, add <code>--no-sandbox</code>. Agents can then change everything your account can.</p></li>
          <li><span>Enter this code when it asks</span>{expired
            ? <div className="join-old"><strong>Code too old</strong><button className="secondary" onClick={() => void create()}>Get new code</button></div>
            : <CopyLine label="Code" value={code.code}/>}</li>
        </ol>
        {waiting && <div className="join-wait"><span>Waiting for the computer…</span><span className="muted">Valid for 15 minutes</span></div>}
      </> : <LoadingRows/>}
  </Sheet>;
  const failure = failed && <ListError message="Could not load joined computers." retry={() => setAttempt(n => n + 1)}/>;
  return { joined, tools, sheet, connected, close: cancel, failure };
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
  return <><div className="join-line"><code aria-label={label}>{value}</code><IconButton icon={copied ? 'check' : 'copy'} label={copied ? 'Copied' : 'Copy ' + label.toLowerCase()} onClick={() => void copy()} onBlur={() => setCopied(false)}/></div>
    {error && <span data-message="error" className="error">{error}</span>}</>;
}
