import { useEffect, useRef, useState } from 'react';
import type { FormEvent } from 'react';

type Teammate = { username: string; name: string; principal_id: string; enabled: boolean; must_change_password: boolean };
type Issued = { name: string; username: string; password: string; kind: 'added' | 'reset' };

const base = '/ui/api/v1/teammates';
const loadFailure = 'Factory could not load teammates. Try again.';
const usernamePattern = /^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$/;
const loopbackHosts = ['localhost', '127.0.0.1', '[::1]', '::1'];
// Server codes the page turns into sentences; any other code keeps the server's own plain message.
const friendly: Record<string, string> = {
  username_taken: 'That username is already used on this server. Choose another.',
  account_limit: 'This server has reached its limit of 100 accounts, including removed teammates.',
  invalid_username: 'Use letters, numbers, dashes or underscores for the username, starting with a letter or number, up to 64 characters.',
  invalid_name: "Enter the teammate's name, up to 80 characters.",
  removed: 'This teammate was removed, so their password cannot be reset. Add them again with a new username.',
  not_found: 'That teammate is no longer on the list. Reload the page to see the current list.',
  unavailable: 'Factory could not save the account change. Reload and try again.',
};

// RequestFailure keeps the server's code and plain message for the screen.
class RequestFailure extends Error {
  constructor(readonly status: number, readonly code: string, message: string) { super(message); }
}

async function call<T>(csrf: string, path: string, method = 'GET', body?: unknown): Promise<T> {
  const headers: Record<string, string> = {};
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  if (method !== 'GET') headers['X-CSRF-Token'] = csrf;
  const response = await fetch(`${base}${path}`, { method, headers, credentials: 'same-origin', cache: 'no-store', body: body === undefined ? undefined : JSON.stringify(body) });
  const value = await response.json().catch(() => ({}));
  if (!response.ok) {
    const code: string = value.error?.code || '';
    throw new RequestFailure(response.status, code, friendly[code] || value.error?.message || '');
  }
  return value as T;
}

function statusOf(teammate: Teammate): { state: 'active' | 'choose' | 'removed'; words: string } {
  if (!teammate.enabled) return { state: 'removed', words: 'Removed' };
  return teammate.must_change_password ? { state: 'choose', words: 'Must choose a password' } : { state: 'active', words: 'Active' };
}

// TeammatesSettings lets the operator add, reset and remove teammate accounts. The card is hidden on servers without teammates.
export function TeammatesSettings({ csrf }: { csrf: string }) {
  const [teammates, setTeammates] = useState<Teammate[]>();
  const [hidden, setHidden] = useState(false);
  const [loadError, setLoadError] = useState('');
  const [attempt, setAttempt] = useState(0);
  const [name, setName] = useState('');
  const [username, setUsername] = useState('');
  const [formError, setFormError] = useState('');
  const [busy, setBusy] = useState('');
  const [issued, setIssued] = useState<Issued | null>(null);
  const [copied, setCopied] = useState(false);
  const [confirming, setConfirming] = useState('');
  const [notice, setNotice] = useState('');
  const [actionError, setActionError] = useState('');
  const loopback = typeof window !== 'undefined' && loopbackHosts.includes(window.location.hostname);
  // working stops a second change from starting while one is still in flight, even before the render shows busy.
  const working = useRef(false);
  // targets holds the elements focus can move to, by key; pendingFocus names the one to focus after the next render.
  const targets = useRef(new Map<string, HTMLElement>());
  const pendingFocus = useRef('');

  useEffect(() => {
    const element = pendingFocus.current ? targets.current.get(pendingFocus.current) : undefined;
    if (!element) return;
    pendingFocus.current = '';
    element.focus();
  });

  useEffect(() => {
    const controller = new AbortController();
    const load = async () => {
      try {
        const response = await fetch(base, { credentials: 'same-origin', cache: 'no-store', signal: controller.signal });
        if (controller.signal.aborted) return;
        // A server without teammate accounts has no such route, so the card does not appear.
        if (response.status === 404) { setHidden(true); return; }
        const value = await response.json().catch(() => ({}));
        if (!response.ok) throw new RequestFailure(response.status, value.error?.code || '', loadFailure);
        setTeammates(value.teammates || []);
        setLoadError('');
      } catch (cause) {
        if (!controller.signal.aborted) setLoadError(cause instanceof RequestFailure && cause.message ? cause.message : loadFailure);
      }
    };
    void load();
    return () => controller.abort();
  }, [csrf, attempt]);

  const reload = () => setAttempt((current) => current + 1);
  // at registers an element under a key so focus can be moved to it later.
  const at = (key: string) => (element: HTMLElement | null) => {
    if (element) targets.current.set(key, element);
    else targets.current.delete(key);
  };
  const focusNow = (key: string) => targets.current.get(key)?.focus();
  const focusAfterRender = (key: string) => { pendingFocus.current = key; };

  // run performs one change, then re-reads the list so the page shows what the server holds.
  const run = async (key: string, action: () => Promise<void>) => {
    if (working.current) return;
    working.current = true;
    setBusy(key);
    setActionError('');
    setNotice('');
    try {
      await action();
      reload();
    } catch (cause) {
      setActionError(cause instanceof RequestFailure && cause.message ? cause.message : 'Factory could not save this change. Try again.');
    } finally {
      working.current = false;
      setBusy('');
    }
  };

  const add = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (working.current) return;
    const trimmedName = name.trim();
    const trimmedUsername = username.trim();
    if (!trimmedName) { setFormError("Enter the teammate's name."); focusNow('name'); return; }
    if (trimmedName.length > 80) { setFormError("Use 80 characters or fewer for the teammate's name."); focusNow('name'); return; }
    if (!usernamePattern.test(trimmedUsername)) { setFormError(friendly.invalid_username); focusNow('username'); return; }
    setFormError('');
    await run('add', async () => {
      const result = await call<{ teammate: Teammate; starting_password: string }>(csrf, '', 'POST', { name: trimmedName, username: trimmedUsername });
      focusAfterRender('issued');
      setIssued({ name: result.teammate.name, username: result.teammate.username, password: result.starting_password, kind: 'added' });
      setCopied(false);
      setName('');
      setUsername('');
    });
  };

  const reset = (teammate: Teammate) => run(`reset:${teammate.username}`, async () => {
    const result = await call<{ teammate: Teammate; starting_password: string }>(csrf, '/reset', 'POST', { username: teammate.username });
    focusAfterRender('issued');
    setIssued({ name: result.teammate.name, username: result.teammate.username, password: result.starting_password, kind: 'reset' });
    setCopied(false);
  });

  const remove = (teammate: Teammate) => run(`remove:${teammate.username}`, async () => {
    await call(csrf, '/remove', 'POST', { username: teammate.username });
    setConfirming('');
    focusAfterRender('notice');
    setNotice(`${teammate.name} was removed. Their requests keep their name.`);
  });

  const copy = (password: string) => {
    void navigator.clipboard?.writeText(password).then(
      () => setCopied(true),
      () => setActionError('Copy did not work. Select the password and copy it by hand.'),
    );
  };

  if (hidden) return null;

  const heading = <>
    <p className="eyebrow">Teammates</p>
    <h1 id="teammates-title">Teammate accounts</h1>
  </>;

  return <section className="panel narrow github-settings teammates-settings" aria-labelledby="teammates-title">
    {heading}
    <p>Teammates can send requests and read the team board. They cannot change settings. Each teammate chooses their own password the first time they sign in.</p>
    {loopback && <p className="teammates-reach" role="note">Teammates can't open this address from their own computers yet. Whoever set up Factory needs to give it a shared address first.</p>}

    {loadError && <>
      <p className="github-field-error" role="alert">{loadError}</p>
      <div className="actions"><button type="button" onClick={reload}>Try again</button></div>
    </>}
    {!teammates && !loadError && <p role="status">Loading teammates...</p>}

    {issued && <section className="teammates-issued" role="region" tabIndex={-1} ref={at('issued')} aria-labelledby="teammates-issued-title">
      <h2 id="teammates-issued-title">{issued.kind === 'added' ? `${issued.name} was added` : `New starting password for ${issued.name}`}</h2>
      <p>Sign in as <code>{issued.username}</code> with this starting password:</p>
      <div className="teammates-password"><code>{issued.password}</code><button type="button" className="secondary" onClick={() => copy(issued.password)}>{copied ? 'Copied' : 'Copy'}</button></div>
      <p className="teammates-copy-now"><strong>Copy it now. It won't be shown again.</strong></p>
      <p className="teammates-pass-on">Pass this on privately, in person or in a message only {issued.name} will read. {issued.name} must choose a new password at first sign-in. When you select Done, the password is gone from this page.</p>
      <div className="actions"><button type="button" onClick={() => { setIssued(null); setCopied(false); focusAfterRender('name'); }}>Done, I have passed it on</button></div>
    </section>}

    {teammates && teammates.length === 0 && <p className="muted">No teammates yet. Add one below.</p>}
    {teammates && teammates.length > 0 && <ul className="github-repositories teammates-list">
      {teammates.map((teammate) => {
        const removing = confirming === teammate.username;
        const inProgress = busy.endsWith(`:${teammate.username}`);
        const status = statusOf(teammate);
        return <li key={teammate.username}>
          <div className="teammate-identity"><strong>{teammate.name}</strong> <code className="muted">{teammate.username}</code> <span className="teammate-status" data-state={status.state}>{status.words}</span></div>
          {teammate.enabled && !removing && <div className="actions">
            <button type="button" className="secondary" aria-disabled={busy !== ''} onClick={() => { if (busy === '') void reset(teammate); }}>{inProgress && busy.startsWith('reset:') ? 'Resetting...' : 'Reset password'}</button>
            <button type="button" className="github-danger" aria-disabled={busy !== ''} ref={at(`remove:${teammate.username}`)} onClick={() => {
              if (busy !== '') return;
              setConfirming(teammate.username);
              setActionError('');
              setNotice('');
              focusAfterRender('confirm');
            }}>Remove</button>
          </div>}
          {teammate.enabled && removing && <div className="teammates-confirm" role="group" aria-label={`Remove ${teammate.name}`}>
            <p>Remove {teammate.name}? They will be signed out and cannot sign in again. Their past requests keep their name.</p>
            <div className="actions">
              <button type="button" className="github-danger" ref={at('confirm')} aria-disabled={busy !== ''} onClick={() => { if (busy === '') void remove(teammate); }}>{inProgress && busy.startsWith('remove:') ? 'Removing...' : `Remove ${teammate.name}`}</button>
              <button type="button" className="secondary" aria-disabled={busy !== ''} onClick={() => {
                if (busy !== '') return;
                setConfirming('');
                focusAfterRender(`remove:${teammate.username}`);
              }}>Keep teammate</button>
            </div>
          </div>}
        </li>;
      })}
    </ul>}

    {notice && <p role="status" className="muted" tabIndex={-1} ref={at('notice')}>{notice}</p>}
    {actionError && <p className="github-field-error" role="alert">{actionError}</p>}

    <form className="github-form teammates-form" onSubmit={add} noValidate>
      <h2 className="github-subheading">Add a teammate</h2>
      <label htmlFor="teammate-name">Name</label>
      <input id="teammate-name" ref={at('name')} value={name} onChange={(event) => setName(event.target.value)} autoComplete="off" maxLength={200} readOnly={busy !== ''}/>
      <label htmlFor="teammate-username">Username to sign in with</label>
      <input id="teammate-username" ref={at('username')} value={username} onChange={(event) => setUsername(event.target.value)} autoComplete="off" spellCheck={false} maxLength={200} readOnly={busy !== ''} aria-describedby="teammate-username-hint"/>
      <p className="muted" id="teammate-username-hint">Letters, numbers, dashes or underscores, starting with a letter or number. Up to 64 characters.</p>
      {formError && <p className="github-field-error" role="alert">{formError}</p>}
      <div className="actions"><button type="submit" aria-disabled={busy !== ''}>{busy === 'add' ? 'Adding...' : 'Add teammate'}</button></div>
    </form>
  </section>;
}
