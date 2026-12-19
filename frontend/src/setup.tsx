import { useEffect, useState } from 'react';
import type { FormEvent, ReactNode } from 'react';
import { useAnnounce } from './announcer';

let created = { message: '', signedIn: false };

// setupOutcome reports whether setup created the account in this page load
// and signed it in, so the app can confirm it on the right screen.
export function setupOutcome(): { message: string; signedIn: boolean } {
  return created;
}

export function SetupGate({ children }: { children: ReactNode }) {
  const [required, setRequired] = useState<boolean | null>(null);
  const [token, setToken] = useState({ required: true, available: true });
  const [error, setError] = useState('');
  const [pending, setPending] = useState(false);
  useEffect(() => {
    const controller = new AbortController();
    fetch('/ui/setup', { cache: 'no-store', signal: controller.signal }).then(async (response) => {
      if (response.status === 404) { setRequired(false); return; }
      if (!response.ok) throw new Error('Could not check setup. Reload to try again.');
      const result = await response.json();
      setToken({ required: result.token_required !== false, available: result.token_available === true });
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
      for (const field of token.required ? ['token', 'username', 'password'] : ['username', 'password']) body.set(field, String(data.get(field) || ''));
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
  useAnnounce(required === null && 'Checking setup', 'polite', 1000);
  useAnnounce(error, 'assertive');
  if (required === false) return children;
  const accountFields = <><label htmlFor="setup-username">Username</label><input id="setup-username" name="username" autoComplete="username" pattern="[A-Za-z0-9][A-Za-z0-9_\-]*" required maxLength={64}/><label htmlFor="setup-password">Password (at least 16 characters)</label><input id="setup-password" name="password" type="password" autoComplete="new-password" required minLength={16} maxLength={1024}/><button disabled={pending} type="submit">{pending ? 'Creating account...' : 'Create account'}</button></>;
  let body: ReactNode;
  if (required === null) body = <p data-message="note">Checking setup...</p>;
  else if (!token.required) body = <><p>You are the first person to open Factory on this computer. Choose a username and password; this account will own Factory. Next, you will choose the AI model that does the work.</p><form onSubmit={submit}>{accountFields}</form></>;
  else if (token.available) body = <><p>Create your account. Get the private setup token on the computer that runs Factory:</p><pre>docker compose exec controller /factory setup-token</pre><form onSubmit={submit}><label htmlFor="setup-token">Setup token</label><input id="setup-token" name="token" type="password" autoComplete="off" required maxLength={128}/>{accountFields}</form></>;
  else body = <><p>Factory can be reached from other computers, so it does not let the first visitor become its owner. Create the account on the computer that runs Factory:</p><ol><li>Save a password of at least 16 characters in <code>.local/factory-runtime/setup/admin-password</code>.</li><li>Add <code>FACTORY_ADMIN_USERNAME=your-name</code> and <code>FACTORY_ADMIN_PASSWORD_FILE=/var/lib/factory/setup/admin-password</code> to <code>.env</code>.</li><li>Run <code>make up</code> again, then reload this page and sign in.</li></ol></>;
  return <><header className="topbar"><div className="brand-group"><a className="brand" href="/ui">Factory</a><span>Setup</span></div></header><main><section className="panel narrow"><h1>Set up Factory</h1>{body}<p className="muted">The AI model signs in separately, so you never type its login here. Factory runs the tasks you give it on this computer, so only ask for work you would do yourself.</p><p data-message="error" className="error">{error}</p></section></main></>;
}
