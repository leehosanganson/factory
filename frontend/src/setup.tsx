import { useEffect, useState } from 'react';
import type { FormEvent, ReactNode } from 'react';

let created = { message: '', signedIn: false };

// setupOutcome reports whether setup created the account in this page load
// and signed it in, so the app can confirm it on the right screen.
export function setupOutcome(): { message: string; signedIn: boolean } {
  return created;
}

export function SetupGate({ children }: { children: ReactNode }) {
  const [required, setRequired] = useState<boolean | null>(null);
  const [error, setError] = useState('');
  const [pending, setPending] = useState(false);
  useEffect(() => {
    const controller = new AbortController();
    fetch('/ui/setup', { cache: 'no-store', signal: controller.signal }).then(async (response) => {
      if (response.status === 404) { setRequired(false); return; }
      if (!response.ok) throw new Error('Could not check setup. Reload to try again.');
      const result = await response.json();
      setRequired(result.required === true);
    }).catch((failure: Error) => { if (!controller.signal.aborted) setError(failure.message); });
    return () => controller.abort();
  }, []);
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const form = event.currentTarget;
    setPending(true);
    setError('');
    try {
      const data = new FormData(form);
      const body = new URLSearchParams();
      for (const field of ['token', 'username', 'password']) body.set(field, String(data.get(field) || ''));
      const response = await fetch('/ui/setup', { method: 'POST', headers: { 'Content-Type': 'application/x-www-form-urlencoded' }, body });
      if (!response.ok) throw new Error(response.status === 401 ? 'The setup token is not valid.' : 'Setup failed. Check your inputs and try again.');
      form.reset();
      const username = body.get('username') || '';
      const signIn = await fetch('/ui/login', { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/x-www-form-urlencoded' }, body: new URLSearchParams({ username, password: body.get('password') || '' }), cache: 'no-store' }).catch(() => null);
      created = signIn?.ok ? { message: `Account created. You are signed in as ${username}.`, signedIn: true } : { message: 'Account created. Sign in to continue.', signedIn: false };
      setRequired(false);
    } catch (failure) { setError((failure as Error).message); }
    finally { setPending(false); }
  }
  if (required === false) return children;
  return <><header className="topbar"><div className="brand-group"><a className="brand" href="/ui">Factory</a><span>Setup</span></div></header><main><section className="panel narrow"><p className="eyebrow">YOUR DEVELOPMENT ENVIRONMENT</p><h1>Set up Factory</h1>{required === null ? <p role="status">Checking setup...</p> : <><p>Create your operator account. Get the private setup token from your Docker host:</p><pre>docker compose exec controller /factory setup-token</pre><form onSubmit={submit}><label htmlFor="setup-token">Setup token</label><input id="setup-token" name="token" type="password" autoComplete="off" required maxLength={128}/><label htmlFor="setup-username">Username</label><input id="setup-username" name="username" autoComplete="username" pattern="[A-Za-z0-9][A-Za-z0-9_\-]*" required maxLength={64}/><label htmlFor="setup-password">Password (at least 16 characters)</label><input id="setup-password" name="password" type="password" autoComplete="new-password" required minLength={16} maxLength={1024}/><button disabled={pending} type="submit">{pending ? 'Creating account...' : 'Create account'}</button></form><p className="muted">The coding agent's login stays on the Worker and is never entered here. A container is not a sandbox for untrusted code.</p></>}<p role="alert" className="error">{error}</p></section></main></>;
}
