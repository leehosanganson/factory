import { Hint } from './hint';
import { useCallback, useEffect, useRef, useState } from 'react';
import type { FormEvent, ReactNode, RefObject } from 'react';
import { ProviderButtons, inviteLanding, inviteOutcomeMessages, providerNames, startProviderSignIn } from './sign-in-providers';
import { useAnnounce } from './announcer';

// The token travels in the address's fragment (#...), which browsers never send to a server or in a Referer header.
// The page posts it in a request body, so it stays out of every request line and access log.
const usernamePattern = /^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$/;
const minimumBytes = 16;
const maximumBytes = 1024;
const unreachable = 'Could not reach Factory. Check your connection, then try again.';
const failure = 'Factory could not create your account. Try again.';
const tooMany = 'Too many tries. Wait a few minutes, then try again.';
// Server codes for the choices on this page, turned into plain sentences; unknown codes keep the server's message.
const friendly: Record<string, string> = {
  invalid_name: 'Enter your name, up to 80 characters.',
  name_taken: 'Someone here already uses that name. Add a last name or choose another.',
  invalid_username: 'Use letters, numbers, dashes or underscores for the username, starting with a letter or number, up to 64 characters.',
  username_taken: 'That username is already used on this server. Choose another.',
  invalid_password: 'Use a password of at least 16 characters.',
  account_limit: 'This server has reached its limit of accounts. Ask the person who invited you.',
};

type Field = 'name' | 'username' | 'password' | 'confirm';
type FieldError = { field: Field; message: string } | null;

type State = { step: 'checking' } | { step: 'ready'; inviteName: string; expiresAt: string; providers: string[] } | { step: 'invalid' } | { step: 'blocked'; message: string };

async function post(path: string, body: unknown) {
  const response = await fetch(path, { method: 'POST', headers: { 'Content-Type': 'application/json' }, credentials: 'same-origin', cache: 'no-store', body: JSON.stringify(body) });
  const value = await response.json().catch(() => ({}));
  return { response, value, code: (value.error?.code as string | undefined) || '' };
}

function expiryWords(value: string) {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return '';
  return date.toLocaleString(undefined, { weekday: 'short', month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' });
}

function Frame({ children }: { children: ReactNode }) {
  return <>
    <header className="topbar">
      <div className="brand-group">
        <a className="brand" href="/ui">Factory</a>
        <span>Join</span>
      </div>
    </header>
    <main>{children}</main>
  </>;
}

// Read once when the page loads: a Google or GitHub accept comes back here only when it did not work.
const landing = inviteLanding();

// InvitePage lets a person with an invite link choose the name others see, their
// own username and password, or a linked Google or GitHub account, then signs them in.
export function InvitePage() {
  const token = landing.token;
  const [state, setState] = useState<State>(() => token ? { step: 'checking' } : { step: 'invalid' });
  const [attempt, setAttempt] = useState(0);
  const [name, setName] = useState('');
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [confirm, setConfirm] = useState('');
  // fieldError belongs to one field and shows under it; error is for the whole form (rate limit, network).
  const [fieldError, setFieldError] = useState<FieldError>(() => landing.outcome === 'name' || landing.outcome === 'username' ? { field: landing.outcome, message: inviteOutcomeMessages[landing.outcome] } : null);
  const [error, setError] = useState(() => landing.outcome === 'name' || landing.outcome === 'username' ? '' : inviteOutcomeMessages[landing.outcome] || '');
  const [busy, setBusy] = useState(false);
  const [providerPending, setProviderPending] = useState('');
  const clearProviderPending = useCallback(() => setProviderPending(''), []);
  const nameField = useRef<HTMLInputElement>(null);
  const usernameField = useRef<HTMLInputElement>(null);
  const passwordField = useRef<HTMLInputElement>(null);
  const confirmField = useRef<HTMLInputElement>(null);
  const heading = useRef<HTMLHeadingElement>(null);

  useEffect(() => {
    if (!token) return;
    let live = true;
    void (async () => {
      try {
        const { response, value, code } = await post('/ui/api/v1/invites/check', { token });
        if (!live) return;
        if (response.ok) {
          setName(value.name || '');
          setState({ step: 'ready', inviteName: value.name || '', expiresAt: value.expires_at || '', providers: value.sign_in_providers ?? [] });
        } else if (response.status === 429) setState({ step: 'blocked', message: value.error?.message || tooMany });
        else if (code === 'invite_invalid' || response.status === 404) setState({ step: 'invalid' });
        else setState({ step: 'blocked', message: value.error?.message || unreachable });
      } catch {
        if (live) setState({ step: 'blocked', message: unreachable });
      }
    })();
    return () => { live = false; };
  }, [token, attempt]);

  useEffect(() => {
    if (state.step === 'invalid' || state.step === 'blocked') heading.current?.focus();
  }, [state.step]);

  const inviteName = state.step === 'ready' ? state.inviteName : '';
  const fields: Record<Field, RefObject<HTMLInputElement | null>> = { name: nameField, username: usernameField, password: passwordField, confirm: confirmField };

  function fail(field: Field, message: string) {
    setError('');
    setFieldError({ field, message });
    fields[field].current?.focus();
  }

  // fieldProps links a field to its hint and, while it has one, to its error.
  function fieldProps(field: Field, hint?: string) {
    const invalid = fieldError?.field === field;
    const described = [invalid ? `invite-${field}-error` : '', hint || ''].filter(Boolean).join(' ');
    return { 'aria-invalid': invalid || undefined, 'aria-describedby': described || undefined };
  }

  function fieldMessage(field: Field) {
    return fieldError?.field === field ? <p className="invite-field-error" id={`invite-${field}-error`}>{fieldError.message}</p> : null;
  }

  function edited(field: Field) {
    if (fieldError?.field === field) setFieldError(null);
  }

  // choices checks the name and username that both ways of joining send, or shows what is wrong and returns null.
  // An empty name is left out, so the server uses the username. When the invite has a name, the server would use that
  // one instead of the empty box the person sees, so the page asks for a name.
  function choices(): { name?: string; username: string } | null {
    const chosenName = name.trim();
    const chosen = username.trim();
    if ([...chosenName].length > 80 || (!chosenName && inviteName)) { fail('name', friendly.invalid_name); return null; }
    if (!usernamePattern.test(chosen)) { fail('username', friendly.invalid_username); return null; }
    return { name: chosenName || undefined, username: chosen };
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || providerPending) return;
    const chosen = choices();
    if (!chosen) return;
    const bytes = new TextEncoder().encode(password).length;
    if (bytes < minimumBytes) { fail('password', friendly.invalid_password); return; }
    if (bytes > maximumBytes) { fail('password', 'Use a password of at most 1024 bytes.'); return; }
    if (password !== confirm) { fail('confirm', 'The passwords do not match. Type the same password in both boxes.'); return; }
    setError('');
    setFieldError(null);
    setBusy(true);
    try {
      const { response, value, code } = await post('/ui/api/v1/invites/accept', { token, ...chosen, password });
      if (response.ok) {
        // Replacing the address drops the used link from this tab's history.
        window.location.replace('/ui/');
        return;
      }
      if (code === 'invite_invalid') { setState({ step: 'invalid' }); return; }
      const message = friendly[code] || value.error?.message || (response.status === 429 ? tooMany : failure);
      if (code === 'invalid_name' || code === 'name_taken') fail('name', message);
      else if (code === 'invalid_username' || code === 'username_taken') fail('username', message);
      else if (code === 'invalid_password') fail('password', message);
      else setError(message);
    } catch {
      setError(unreachable);
    } finally {
      setBusy(false);
    }
  }

  // providerAccept creates the account through a provider with the name and username chosen here; the password fields are not used.
  async function providerAccept(provider: string) {
    if (busy || providerPending) return;
    const chosen = choices();
    if (!chosen) return;
    setError('');
    setFieldError(null);
    setProviderPending(provider);
    const refused = await startProviderSignIn(provider, { purpose: 'invite', token, ...chosen });
    if (!refused) return;
    setProviderPending('');
    if (refused.code === 'invite_invalid') { setState({ step: 'invalid' }); return; }
    const message = friendly[refused.code] || refused.message;
    if (refused.code === 'invalid_name' || refused.code === 'name_taken') fail('name', message);
    else if (refused.code === 'invalid_username' || refused.code === 'username_taken') fail('username', message);
    else setError(message);
  }

  useAnnounce(state.step === 'checking' && 'Checking your invite link', 'polite', 1000);
  useAnnounce(state.step === 'blocked' && state.message, 'assertive');
  useAnnounce(error, 'assertive');
  useAnnounce(fieldError?.message, 'assertive');

  if (state.step === 'checking') return <Frame><p className="session-opening" data-message="note">Checking your invite link…</p></Frame>;

  if (state.step === 'invalid' || state.step === 'blocked') {
    const invalid = state.step === 'invalid';
    return <Frame>
      <section className="panel narrow invite-page" aria-labelledby="invite-title">
        <p className="eyebrow">Factory invite</p>
        <h1 id="invite-title" tabIndex={-1} ref={heading}>{invalid ? "This invite link can't be used" : 'Try again in a few minutes'}</h1>
        {invalid
          ? <p>This invite link doesn't work any more. Ask the person who invited you for a new one.</p>
          : <p data-message="error">{state.message}</p>}
        <div className="actions">
          {!invalid && <button type="button" onClick={() => { setState({ step: 'checking' }); setAttempt((current) => current + 1); }}>Try again</button>}
          <a className="invite-sign-in" href="/ui">I already have an account</a>
        </div>
      </section>
    </Frame>;
  }

  const expires = expiryWords(state.expiresAt);
  return <Frame>
    <section className="panel narrow invite-page" aria-labelledby="invite-title">
      <p className="eyebrow">Factory invite</p>
      <h1 id="invite-title">Join Factory</h1>
      <p>Join the team to send requests and follow the board.</p>
      {expires && <p className="muted invite-expiry">This link works once, until {expires}.</p>}
      <form onSubmit={submit} noValidate>
        <label htmlFor="invite-name">Your name</label>
        <input id="invite-name" name="name" autoComplete="name" value={name} onChange={(event) => { setName(event.target.value); edited('name'); }} readOnly={busy} {...fieldProps('name', 'invite-name-hint')} ref={nameField}/>
        {fieldMessage('name')}
        <p className="muted invite-hint" id="invite-name-hint">{inviteName ? 'Your teammates see this name.' : 'Your teammates see this name. Leave it empty to use your username.'}</p>
        <div className="label-hint"><label htmlFor="invite-username">Username</label><Hint id="invite-username-hint" label="Username rules">Letters, numbers, dashes or underscores, starting with a letter or number.</Hint></div>
        <input id="invite-username" name="username" autoComplete="username" autoCapitalize="none" spellCheck={false} maxLength={64} value={username} onChange={(event) => { setUsername(event.target.value); edited('username'); }} readOnly={busy} {...fieldProps('username', 'invite-username-hint')} ref={usernameField}/>
        {fieldMessage('username')}

        <label htmlFor="invite-password">Password</label>
        <input id="invite-password" name="password" type="password" autoComplete="new-password" maxLength={1024} value={password} onChange={(event) => { setPassword(event.target.value); edited('password'); }} readOnly={busy} {...fieldProps('password', 'invite-password-hint')} ref={passwordField}/>
        {fieldMessage('password')}
        <p className="muted invite-hint" id="invite-password-hint">At least 16 characters. A few unrelated words make a strong password.</p>
        <label htmlFor="invite-confirm">Confirm password</label>
        <input id="invite-confirm" name="confirm_password" type="password" autoComplete="new-password" maxLength={1024} value={confirm} onChange={(event) => { setConfirm(event.target.value); edited('confirm'); }} readOnly={busy} {...fieldProps('confirm')} ref={confirmField}/>
        {fieldMessage('confirm')}
        {error && <p className="error invite-error" data-message="error">{error}</p>}
        <button type="submit" className="invite-submit" aria-disabled={busy || providerPending !== ''}>{busy ? 'Creating your account…' : 'Create account and sign in'}</button>
      </form>
      {state.providers.length > 0 && <>
        <ProviderButtons providers={state.providers} pending={busy ? 'password' : providerPending} onChoose={(provider) => void providerAccept(provider)} onBack={clearProviderPending} />
        <p className="muted invite-hint">Continuing with {state.providers.filter((name) => providerNames[name]).map((name) => providerNames[name]).join(' or ')} creates your account with the name and username above, without a Factory password. You then sign in with that account.</p>
      </>}
    </section>
  </Frame>;
}
