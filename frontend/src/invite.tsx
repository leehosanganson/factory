import { useCallback, useEffect, useRef, useState } from 'react';
import type { FormEvent, RefObject } from 'react';
import { ProviderButtons, inviteLanding, inviteOutcomeMessages, providerError, startProviderSignIn } from './sign-in-providers';
import { useAnnounce } from './announcer';
import { Face } from './face';
import { Icon } from './icons';
import { EntryLoading, EntryPage, FieldError, PasswordField, passwordProblem, suggestUsername, tooManyTries, unreachable, usernamePattern, usernameRules } from './entry-page';

// The token travels in the address's fragment (#...), which browsers never send to a server or in a Referer header.
// The page posts it in a request body, so it stays out of every request line and access log.
const failure = 'Factory could not create your account. Try again.';
// Server codes for the choices on this page, turned into plain sentences; unknown codes keep the server's message.
const friendly: Record<string, string> = {
  invalid_name: 'Enter your name, up to 80 characters.',
  name_taken: 'Someone here already uses that name. Add a last name or choose another.',
  invalid_username: usernameRules,
  username_taken: 'That username is already used on this server. Choose another.',
  invalid_password: 'Use a password of at least 16 characters.',
  account_limit: 'This server has reached its limit of accounts. Ask the person who invited you.',
};

type Field = 'name' | 'username' | 'password';
type FieldProblem = { field: Field; message: string } | null;

type State = { step: 'checking' } | { step: 'ready'; inviter: string; team: string; inviteName: string; expiresAt: string; providers: string[]; oidcName?: string } | { step: 'invalid' } | { step: 'blocked'; message: string };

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

// Read once when the page loads: a provider accept comes back here only when it did not work.
const landing = inviteLanding();

// InvitePage lets a person with an invite link choose the name others see, their
// own username and password, or a linked sign-in, then signs them in.
export function InvitePage() {
  const token = landing.token;
  const [state, setState] = useState<State>(() => token ? { step: 'checking' } : { step: 'invalid' });
  const [attempt, setAttempt] = useState(0);
  const [name, setName] = useState('');
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  // The username follows the name until the person edits it.
  const [ownUsername, setOwnUsername] = useState(false);
  // fieldError belongs to one field and shows under it; error is for the whole form (rate limit, network).
  const [fieldError, setFieldError] = useState<FieldProblem>(() => landing.outcome === 'name' || landing.outcome === 'username' ? { field: landing.outcome, message: inviteOutcomeMessages[landing.outcome] } : null);
  const [error, setError] = useState(() => landing.outcome === 'name' || landing.outcome === 'username' ? '' : inviteOutcomeMessages[landing.outcome] || '');
  const [busy, setBusy] = useState(false);
  // inFlight blocks a second submit before the re-render, so a double click cannot use the link twice.
  const inFlight = useRef(false);
  const [providerPending, setProviderPending] = useState('');
  const clearProviderPending = useCallback(() => setProviderPending(''), []);
  const nameField = useRef<HTMLInputElement>(null);
  const usernameField = useRef<HTMLInputElement>(null);
  const passwordField = useRef<HTMLInputElement>(null);
  const heading = useRef<HTMLHeadingElement>(null);

  useEffect(() => {
    if (!token) return;
    let live = true;
    void (async () => {
      try {
        const { response, value, code } = await post('/ui/api/v1/invites/check', { token });
        if (!live) return;
        if (response.ok) {
          // Invite checks list IDs only. A failed name lookup must not block joining by password.
          const oidcName = value.sign_in_providers?.includes('oidc')
            ? await fetch('/ui/session', { cache: 'no-store' }).then(response => response.json()).then(session => session.sign_in_names?.oidc).catch(() => undefined)
            : undefined;
          if (!live) return;
          setName(value.name || '');
          setUsername(suggestUsername(value.name || ''));
          setState({ step: 'ready', inviter: value.inviter || '', team: value.team || '', inviteName: value.name || '', expiresAt: value.expires_at || '', oidcName, providers: value.sign_in_providers ?? [] });
        } else if (response.status === 429) setState({ step: 'blocked', message: value.error?.message || tooManyTries });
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
  const fields: Record<Field, RefObject<HTMLInputElement | null>> = { name: nameField, username: usernameField, password: passwordField };

  function fail(field: Field, message: string) {
    setError('');
    setFieldError({ field, message });
    fields[field].current?.focus();
  }

  const errorAt = (field: Field) => fieldError?.field === field ? fieldError.message : undefined;

  // fieldProps links a field to its hint and, while it has one, to its error.
  function fieldProps(field: Field) {
    const invalid = fieldError?.field === field;
    return { 'aria-invalid': invalid || undefined, 'aria-describedby': `${invalid ? `invite-${field}-error ` : ''}invite-${field}-hint` };
  }

  function editName(value: string) {
    setName(value);
    edited('name');
    if (!ownUsername) { setUsername(suggestUsername(value)); edited('username'); }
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
    if (inFlight.current || busy || providerPending) return;
    const chosen = choices();
    if (!chosen) return;
    const problem = passwordProblem(password);
    if (problem) { fail('password', problem); return; }
    setError('');
    setFieldError(null);
    inFlight.current = true;
    setBusy(true);
    let leaving = false;
    try {
      const { response, value, code } = await post('/ui/api/v1/invites/accept', { token, ...chosen, password });
      if (response.ok) {
        // The link is used up, so the form stays closed until the app opens.
        leaving = true;
        // Replacing the address drops the used link from this tab's history.
        window.location.replace('/ui/');
        return;
      }
      if (code === 'invite_invalid') { setState({ step: 'invalid' }); return; }
      const message = friendly[code] || value.error?.message || (response.status === 429 ? tooManyTries : failure);
      if (code === 'invalid_name' || code === 'name_taken') fail('name', message);
      else if (code === 'invalid_username' || code === 'username_taken') fail('username', message);
      else if (code === 'invalid_password') fail('password', message);
      else setError(message);
    } catch {
      setError(unreachable);
    } finally {
      if (!leaving) {
        inFlight.current = false;
        setBusy(false);
      }
    }
  }

  // providerAccept creates the account through a provider with the name and username chosen here; the password fields are not used.
  async function providerAccept(provider: string) {
    if (inFlight.current || busy || providerPending) return;
    const chosen = choices();
    if (!chosen) return;
    setError('');
    setFieldError(null);
    inFlight.current = true;
    setProviderPending(provider);
    const refused = await startProviderSignIn(provider, { purpose: 'invite', token, ...chosen });
    inFlight.current = false;
    if (!refused) return;
    setProviderPending('');
    if (refused.code === 'invite_invalid') { setState({ step: 'invalid' }); return; }
    const message = friendly[refused.code] || providerError(refused, provider, state.step === 'ready' ? state.oidcName : undefined);
    if (refused.code === 'invalid_name' || refused.code === 'name_taken') fail('name', message);
    else if (refused.code === 'invalid_username' || refused.code === 'username_taken') fail('username', message);
    else setError(message);
  }

  useAnnounce(state.step === 'checking' && 'Checking your invite link', 'polite', 1000);
  useAnnounce(state.step === 'blocked' && state.message, 'assertive');
  useAnnounce(error, 'assertive');
  useAnnounce(fieldError?.message, 'assertive');

  if (state.step === 'checking') return <EntryLoading>Checking your invite link…</EntryLoading>;

  const haveAccount = <a href="/ui">Sign in</a>;
  if (state.step === 'invalid' || state.step === 'blocked') {
    const invalid = state.step === 'invalid';
    return <EntryPage titleID="invite-title" title={invalid ? "This invite link can't be used" : 'Try again in a few minutes'} headingRef={heading} mark={invalid ? 'link' : 'clock'} foot={haveAccount}>
      {invalid
        ? <p>Ask the person who invited you for a new one.</p>
        : <p data-message="error">{state.message}</p>}
      {!invalid && <button type="button" onClick={() => { setState({ step: 'checking' }); setAttempt((current) => current + 1); }}>Try again</button>}
    </EntryPage>;
  }

  const expires = expiryWords(state.expiresAt);
  // bdi keeps a name written right to left from rearranging the words around it.
  const team = <><span aria-hidden="true">Join </span><bdi>{state.team || 'Factory'}</bdi></>;
  const title = state.inviter ? <><span className="sr-only"><bdi>{state.inviter}</bdi> invited you to </span>{team}</> : <><span className="sr-only">You're invited to </span>{team}</>;
  // The name others will see: a face that follows the typing, so the page shows what the name is for.
  const shownName = name.trim() || username.trim();
  const faces = <div className="invite-faces">
    {state.inviter && <>
      <span className="invite-face"><Face className="entry-face" name={state.inviter} captioned/><bdi>{state.inviter}</bdi></span>
      <span className="invite-path" aria-hidden="true"><Icon name="next"/></span>
    </>}
    <span className="invite-face" aria-hidden="true">
      {shownName ? <Face className="entry-face" name={shownName} captioned/> : <span className="entry-face is-empty"><Icon name="person"/></span>}
      <bdi>{shownName || 'You'}</bdi>
    </span>
  </div>;
  return <EntryPage titleID="invite-title" title={title} mark={faces} foot={<>
    {expires && <p><Icon name="clock"/>Works once, until {expires}</p>}
    {haveAccount}
  </>}>
    <form onSubmit={submit} noValidate>
      <label htmlFor="invite-name">Your name</label>
      <input id="invite-name" name="name" autoComplete="name" value={name} onChange={(event) => editName(event.target.value)} readOnly={busy} {...fieldProps('name')} ref={nameField}/>
      <FieldError id="invite-name-error">{errorAt('name')}</FieldError>
      <span className="sr-only" id="invite-name-hint">{inviteName ? 'Others see this name.' : 'Others see this name. Leave it empty to use your username.'}</span>
      <label htmlFor="invite-username">Username</label>
      <input id="invite-username" name="username" autoComplete="username" autoCapitalize="none" spellCheck={false} maxLength={64} value={username} onChange={(event) => { setUsername(event.target.value); setOwnUsername(event.target.value !== ''); edited('username'); }} readOnly={busy} {...fieldProps('username')} ref={usernameField}/>
      <FieldError id="invite-username-error">{errorAt('username')}</FieldError>
      <span className="sr-only" id="invite-username-hint">You sign in with this.</span>
      <ProviderButtons oidcName={state.oidcName} first providers={state.providers} pending={busy ? 'password' : providerPending} onChoose={(provider) => void providerAccept(provider)} onBack={clearProviderPending}/>
      <PasswordField id="invite-password" name="password" label="Password" choosing value={password} onChange={(value) => { setPassword(value); edited('password'); }} error={errorAt('password')} readOnly={busy} inputRef={passwordField}/>
      {error && <p className="error" data-message="error">{error}</p>}
      <button type="submit" className="invite-submit" aria-busy={busy || undefined} aria-disabled={busy || providerPending !== ''}>{busy ? 'Joining…' : 'Join'}</button>
    </form>
  </EntryPage>;
}
