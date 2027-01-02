import { useCallback, useEffect, useState, type FormEvent } from 'react';
import { clearComments } from './ticket-writes';
import type { Session } from './request-review';
import { setupOutcome } from './setup';
import { SignInCode } from './two-step';
import { providerError, signInOutcome, startProviderSignIn } from './sign-in-providers';
import { unreachable } from './entry-page';
import { SignInPage, addressChanged, passwordRefused, signInFailed, tokenRefused } from './sign-in-page';
import { claimUnsentText } from './draft-storage';
import type { SignedIn } from './use-session';

export type SignIn = ReturnType<typeof useSignIn>;

// useSignIn reads who is signed in when the page opens, and signs a person in. The form's state stays here, so it survives
// while the app is open behind it.
export function useSignIn({ session, setSession, mounted, loginGeneration }: SignedIn) {
  // The sign-in form waits for the first session read, so a signed-in person never sees it flash before the dashboard.
  const [sessionLoaded, setSessionLoaded] = useState(false);
  const [token, setToken] = useState('');
  const [username, setUsername] = useState('');
  const [loginPending, setLoginPending] = useState(false);
  // A provider sign-in comes back to the page with its outcome, which can be the second step still to do.
  const [loginError, setLoginError] = useState('');
  // The notice is filled in after the first render, into a live region already on the page, so screen readers announce it.
  const [signInNotice, setSignInNotice] = useState('');
  useEffect(() => setSignInNotice(signInOutcome().notice), []);
  // secondStep is set when the password was right and the account also needs a code from its authenticator app.
  const [secondStep, setSecondStep] = useState(() => signInOutcome().secondStep);
  const [providerPending, setProviderPending] = useState('');
  const clearProviderPending = useCallback(() => setProviderPending(''), []);
  const [loginHint, setLoginHint] = useState(() => setupOutcome().signedIn ? '' : setupOutcome().message);
  useEffect(() => {
    void fetch('/ui/session', { credentials: 'same-origin', cache: 'no-store' }).then(async response => {
      if (!response.ok) throw new Error('Session unavailable');
      const value: Session = await response.json();
      // A sign-in that started meanwhile owns the session; a late initial read must not sign it out.
      if (loginGeneration.current === 0) {
        if (value.authenticated === false) clearComments();
        claimUnsentText(value);
        setSession(value);
        setLoginError(signInOutcome(value.sign_in_names?.oidc).message);
      }
    }).catch(() => {
      // Without the session the service's own name is unknown, so the message uses the general one.
      if (loginGeneration.current === 0) setLoginError(signInOutcome().message);
    }).finally(() => setSessionLoaded(true));
  }, [setSession, loginGeneration]);

  async function login(event: FormEvent<HTMLFormElement>) {
    event.preventDefault(); if (loginPending || providerPending) return; const generation = ++loginGeneration.current; mounted.current = true; setLoginPending(true); setLoginError(''); setSignInNotice(''); const value = token; setToken('');
    try {
      const response = await fetch('/ui/login', { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/x-www-form-urlencoded' }, body: new URLSearchParams(session.password_login ? { username, password: value } : { token: value }), cache: 'no-store' });
      if (response.status === 429) { const text = (await response.text()).trim(); throw new Error(text.startsWith('Too many sign-in attempts.') ? text : 'Too many sign-in attempts. Try again in a minute.'); }
      if (response.status === 400) throw new Error(addressChanged);
      if (response.status === 401) throw new Error(session.password_login ? passwordRefused : tokenRefused);
      if (!response.ok) throw new Error(signInFailed);
      const newSession = await response.json();
      if (mounted.current && loginGeneration.current === generation) {
        setLoginHint('');
        if (newSession.second_step) setSecondStep(true);
        else {
          claimUnsentText(newSession);
          setSession({ ...newSession, password_login: session.password_login });
        }
      }
    } catch (error) { if (mounted.current && loginGeneration.current === generation) setLoginError(error instanceof TypeError ? unreachable : (error as Error).message); }
    finally { if (mounted.current && loginGeneration.current === generation) setLoginPending(false); }
  }
  async function providerSignIn(provider: string) {
    if (loginPending || providerPending) return;
    setProviderPending(provider); setLoginError(''); setLoginHint(''); setSignInNotice('');
    const refused = await startProviderSignIn(provider, { purpose: 'sign-in' });
    if (!refused || !mounted.current) return;
    setProviderPending(''); setLoginError(providerError(refused, provider, session.sign_in_names?.oidc));
  }
  // A password change keeps this session, so the page reads the full session again instead of signing in.
  async function finishPasswordChange() {
    try {
      const response = await fetch('/ui/session', { credentials: 'same-origin', cache: 'no-store' });
      const current: Session = await response.json();
      if (response.ok && current.authenticated && !current.must_change_password) { claimUnsentText(current); setSession(current); return; }
    } catch { /* Fall through: the page still needs to leave the password screen. */ }
    setSession((previous) => ({ ...previous, must_change_password: false }));
  }
  return {
    sessionLoaded, token, setToken, username, setUsername, loginPending, loginError, setLoginError, signInNotice, loginHint, secondStep, setSecondStep,
    providerPending, clearProviderPending, login, providerSignIn, finishPasswordChange,
  };
}

// SignInEntry is what someone sees who is not signed in: the sign-in page, or the second step of it.
export function SignInEntry({ auth: { session, setSession }, signIn }: { auth: SignedIn; signIn: SignIn }) {
  const { secondStep, setSecondStep, loginError, setLoginError } = signIn;
  return secondStep ? <SignInCode<Session>
    onSignedIn={(signedIn) => { setSecondStep(false); setLoginError(''); claimUnsentText(signedIn); setSession({ ...signedIn, password_login: session.password_login }); }}
    onStartOver={(message) => { setSecondStep(false); setLoginError(message); }}
  /> : <SignInPage
    passwordLogin={session.password_login === true} username={signIn.username} onUsername={signIn.setUsername} secret={signIn.token} onSecret={signIn.setToken}
    pending={signIn.loginPending} error={loginError} notice={signIn.signInNotice} hint={signIn.loginHint} onSubmit={signIn.login}
    oidcName={session.sign_in_names?.oidc} providers={session.sign_in_providers ?? []} providerPending={signIn.providerPending} onProvider={(provider) => void signIn.providerSignIn(provider)} onProviderBack={signIn.clearProviderPending}
  />;
}
