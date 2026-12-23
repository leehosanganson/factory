import { useEffect, useRef, useState } from 'react';
import type { FormEvent, ReactNode } from 'react';
import { useAnnounce } from './announcer';
import { CommandLine } from './command-line';
import { EntryLoading, EntryPage, FieldError, PasswordField, passwordProblem, tooManyTries, unreachable, usernamePattern, usernameRules } from './entry-page';

let created = { message: '', signedIn: false };

// setupOutcome reports whether setup created the account in this page load
// and signed it in, so the app can confirm it on the right screen.
export function setupOutcome(): { message: string; signedIn: boolean } {
  return created;
}

type Setup = { step: 'checking' } | { step: 'failed'; message: string } | { step: 'done' } | { step: 'needed'; token: 'none' | 'ask' | 'elsewhere' };
type Problem = { field: 'token' | 'username' | 'password' | 'form'; message: string } | null;

// SetupGate shows the first account's form until Factory has an owner, and the app after that. While it checks, it
// says only that Factory is opening: almost everyone who sees this already has an account.
export function SetupGate({ children }: { children: ReactNode }) {
  const [state, setState] = useState<Setup>({ step: 'checking' });
  const [attempt, setAttempt] = useState(0);
  const [setupToken, setSetupToken] = useState('');
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [error, setError] = useState<Problem>(null);
  const [pending, setPending] = useState(false);
  // inFlight blocks a second submit before the re-render, so a double click sends one request.
  const inFlight = useRef(false);
  const heading = useRef<HTMLHeadingElement>(null);
  const tokenField = useRef<HTMLInputElement>(null);
  const usernameField = useRef<HTMLInputElement>(null);
  const passwordField = useRef<HTMLInputElement>(null);
  useEffect(() => {
    const controller = new AbortController();
    void (async () => {
      let message = unreachable;
      try {
        const response = await fetch('/ui/setup', { cache: 'no-store', signal: controller.signal });
        if (response.status === 404) { setState({ step: 'done' }); return; }
        if (!response.ok) { message = 'Factory answered, but it is not ready yet. Try again in a moment.'; throw new Error(message); }
        const result = await response.json();
        setState(result.required !== true ? { step: 'done' }
          : { step: 'needed', token: result.token_required === false ? 'none' : result.token_available === true ? 'ask' : 'elsewhere' });
      } catch {
        if (!controller.signal.aborted) setState({ step: 'failed', message });
      }
    })();
    return () => controller.abort();
  }, [attempt]);

  // Try again leaves the page with the button, so the next page's title takes the focus.
  useEffect(() => {
    if (state.step === 'failed' || (state.step === 'needed' && attempt > 0)) heading.current?.focus();
  }, [state.step, attempt]);

  function fail(field: NonNullable<Problem>['field'], message: string) {
    setError({ field, message });
    ({ token: tokenField.current, username: usernameField.current, password: passwordField.current, form: null })[field]?.focus();
  }
  const change = (field: NonNullable<Problem>['field'], set: (value: string) => void) => (value: string) => { set(value); if (error?.field === field) setError(null); };
  const errorAt = (field: NonNullable<Problem>['field']) => error?.field === field ? error.message : undefined;

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (inFlight.current || state.step !== 'needed') return;
    const asksToken = state.token === 'ask';
    if (asksToken && !setupToken.trim()) { fail('token', 'Enter the setup token that command shows.'); return; }
    if (!usernamePattern.test(username)) { fail('username', usernameRules); return; }
    const problem = passwordProblem(password);
    if (problem) { fail('password', problem); return; }
    inFlight.current = true;
    setPending(true);
    setError(null);
    try {
      const response = await fetch('/ui/setup', { method: 'POST', headers: { 'Content-Type': 'application/x-www-form-urlencoded' }, body: new URLSearchParams({ ...(asksToken ? { token: setupToken } : {}), username, password }) });
      if (!response.ok) {
        if (response.status === 401 && asksToken) fail('token', 'The setup token is not valid.');
        else fail('form', response.status === 429 ? tooManyTries : 'Setup failed. Check your inputs and try again.');
        return;
      }
      const signIn = await fetch('/ui/login', { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/x-www-form-urlencoded' }, body: new URLSearchParams({ username, password }), cache: 'no-store' }).catch(() => null);
      created = signIn?.ok ? { message: `Account created. You are signed in as ${username}.`, signedIn: true } : { message: 'Account created. Sign in to continue.', signedIn: false };
      setSetupToken('');
      setPassword('');
      setState({ step: 'done' });
    } catch { fail('form', unreachable); }
    finally { inFlight.current = false; setPending(false); }
  }
  useAnnounce(state.step === 'checking' && 'Opening Factory', 'polite', 1000);
  useAnnounce(state.step === 'failed' && state.message, 'assertive');
  useAnnounce(error?.message, 'assertive');
  if (state.step === 'done') return children;
  if (state.step === 'checking') return <EntryLoading>Opening Factory…</EntryLoading>;
  if (state.step === 'failed') return <EntryPage titleID="setup-title" title="Factory did not open" headingRef={heading}>
    <p data-message="error">{state.message}</p>
    <button type="button" onClick={() => { setState({ step: 'checking' }); setAttempt((current) => current + 1); }}>Try again</button>
  </EntryPage>;
  return <EntryPage titleID="setup-title" title="Set up Factory" headingRef={heading} className={state.token === 'elsewhere' ? 'is-wide' : undefined}>
    {state.token === 'none' && <p className="entry-lead">You are the first person to open Factory on this computer. Choose a username and password; this account will own Factory. Next, you will choose the AI model that does the work.</p>}
    {state.token === 'ask' && <>
      <p className="entry-lead">Create the account that will own Factory. First, get the private setup token on the computer that runs it:</p>
      <CommandLine what="setup command">docker compose exec controller /factory setup-token</CommandLine>
    </>}
    {state.token === 'elsewhere' ? <>
      <p className="entry-lead">Factory can be reached from other computers, so it does not let the first visitor become its owner. Create the account on the computer that runs Factory:</p>
      <ol className="entry-steps">
        <li>Save a password of at least 16 characters in this file:<CommandLine what="password file">.local/factory-runtime/setup/admin-password</CommandLine></li>
        <li>Add these two lines to <code>.env</code>, with your own username:<CommandLine what="username line">FACTORY_ADMIN_USERNAME=your-name</CommandLine><CommandLine what="password file line">FACTORY_ADMIN_PASSWORD_FILE=/var/lib/factory/setup/admin-password</CommandLine></li>
        <li>Start Factory again, then reload this page and sign in:<CommandLine what="start command">make up</CommandLine></li>
      </ol>
    </> : <form onSubmit={submit} noValidate>
      {state.token === 'ask' && <>
        <label htmlFor="setup-token">Setup token</label>
        <input id="setup-token" name="token" type="password" autoComplete="off" required maxLength={128} value={setupToken} onChange={(event) => change('token', setSetupToken)(event.target.value)} readOnly={pending} aria-invalid={errorAt('token') ? true : undefined} aria-describedby={errorAt('token') ? 'setup-token-error' : undefined} ref={tokenField}/>
        <FieldError id="setup-token-error">{errorAt('token')}</FieldError>
      </>}
      <label htmlFor="setup-username">Username</label>
      <input id="setup-username" name="username" autoComplete="username" autoCapitalize="none" spellCheck={false} required maxLength={64} value={username} onChange={(event) => change('username', setUsername)(event.target.value)} readOnly={pending} aria-invalid={errorAt('username') ? true : undefined} aria-describedby={errorAt('username') ? 'setup-username-error' : undefined} ref={usernameField}/>
      <FieldError id="setup-username-error">{errorAt('username')}</FieldError>
      <PasswordField id="setup-password" name="password" label="Password" choosing value={password} onChange={change('password', setPassword)} error={errorAt('password')} readOnly={pending} inputRef={passwordField}/>
      {error?.field === 'form' && <p className="error" data-message="error">{error.message}</p>}
      <button type="submit" aria-disabled={pending}>{pending ? 'Creating account…' : 'Create account'}</button>
    </form>}
    <p className="entry-hint">The AI model signs in separately, so you never type its login here. Factory runs the tasks you give it on this computer, so only ask for work you would do yourself.</p>
  </EntryPage>;
}
