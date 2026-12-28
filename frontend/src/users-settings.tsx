import { ListError, Page } from './page';
import type { Person } from './thread-owner';
import { Sheet } from './layer';
import { Select } from './select';
import { Face } from './face';
import { useEffect, useRef, useState } from 'react';
import { Icon, IconButton, IconLink } from './icons';
import type { FormEvent, ReactNode } from 'react';
import { announce, useAnnounce } from './announcer';
import { providerName } from './sign-in-providers';
import { NameForm } from './account-name';
import { userHref } from './route';

function personName(name: string, id?: string) {
  const text = <strong><bdi>{name}</bdi></strong>;
  return id ? <a className="person-link" href={userHref('person', id)}>{text}</a> : text;
}

// User is a person's account. The server's calls and fields still say teammate.
type User = { email: string; has_password: boolean; removed: boolean; username: string; name: string; principal_id: string; enabled: boolean; must_change_password: boolean; two_step?: boolean; sign_in_providers?: string[]; invited_by?: string };
type Issued = { name: string; email: string; username: string; password: string; kind: 'added' | 'reset' };
// Only the admin gets created_by_name, the maker's shown name, and from_member.
type Invite = { id: string; name: string; created_by: string; created_by_name?: string; from_member?: boolean; created_at: string; expires_at: string };
type Place = 'people' | 'person' | 'invite' | 'invites' | 'switch' | 'password' | 'link';
type CreatedLink = { id: string; url: string; name: string; expiresAt: string };

const base = '/ui/api/v1/teammates';
const invitesBase = '/ui/api/v1/invites';
// The choices for how long an invite link works; the server accepts 1 to 14 days.
const inviteDays = [1, 2, 3, 7, 14];
// The server holds a member to these; the admin has neither.
const memberInviteLimit = 5;
const memberInviteDays = 7;
const usernamePattern = /^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$/;
const loopbackHosts = ['localhost', '127.0.0.1', '[::1]', '::1'];
// Server codes the page turns into sentences; any other code keeps the server's own plain message.
const friendly: Record<string, string> = {
  email_taken: 'Someone already uses that email.',
  email_invalid: 'Enter a valid email address.',
  username_taken: 'That username is already used on this server. Choose another.',
  account_limit: 'This server has reached its limit of 100 accounts, including removed users.',
  invalid_username: 'Use letters, numbers, dashes or underscores for the username, starting with a letter or number, up to 64 characters.',
  invalid_name: 'Enter a name, up to 80 characters.',
  turned_off: 'This user is turned off. Turn them on first.',
  removed: 'This user was removed, so their password cannot be reset. Add them again with a new username.',
  not_found: 'That user is no longer on the list. Reload the page to see the current list.',
  unavailable: 'Factory could not save the account change. Reload and try again.',
};

// RequestFailure keeps the server's code and plain message for the screen.
class RequestFailure extends Error {
  constructor(readonly status: number, readonly code: string, message: string) { super(message); }
}

async function call<T>(csrf: string, path: string, method = 'GET', body?: unknown, root = base): Promise<T> {
  const headers: Record<string, string> = {};
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  if (method !== 'GET') headers['X-CSRF-Token'] = csrf;
  const response = await fetch(`${root}${path}`, { method, headers, credentials: 'same-origin', cache: 'no-store', body: body === undefined ? undefined : JSON.stringify(body) });
  const value = await response.json().catch(() => ({}));
  if (!response.ok) {
    const code: string = value.error?.code || '';
    throw new RequestFailure(response.status, code, (root === base && friendly[code]) || value.error?.message || '');
  }
  return value as T;
}

function when(value: string) {
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? value : date.toLocaleString(undefined, { weekday: 'short', month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' });
}

const openLinks = (count: number) => count === 1 ? '1 open invite link' : `${count} open invite links`;

type SignInSettings = {
  services: { id: string; name: string; on: boolean }[];
  oidc: { issuer: string; client_id: string; state: 'ok' | 'unreachable' | 'invalid' | 'off' };
  join: string;
  group: string;
  revision: string;
};
const serviceStatus = { ok: 'Connected', unreachable: 'Cannot be reached', invalid: 'Wrong settings', off: 'Off' };
const signInGuide = 'https://github.com/leehosanganson/factory/blob/main/docs/features/rest-web-ui.md#team-sign-in-with-authentik';

function TeamSignIn({ csrf, expanded }: { csrf: string; expanded: boolean }) {
  const [settings, setSettings] = useState<SignInSettings>();
  const [attempt, setAttempt] = useState(0);
  const [join, setJoin] = useState('invited');
  const [group, setGroup] = useState('');
  const [pending, setPending] = useState<'test' | 'save' | 'load'>();
  const [conflict, setConflict] = useState(false);
  const [error, setError] = useState('');
  const [saved, setSaved] = useState(false);
  const dirty = settings && (join !== settings.join || group !== settings.group);
  useEffect(() => {
    if (!expanded && !dirty && !pending) {
      setSettings(undefined);
      setSaved(false);
      setConflict(false);
    }
    if (!expanded || settings) return;
    let live = true;
    setError('');
    void call<SignInSettings>(csrf, '/sign-in').then(value => {
      if (!live) return;
      if (!Array.isArray(value.services) || !value.oidc) throw new Error();
      setSettings(value);
      setJoin(value.join);
      setGroup(value.group);
    }).catch(() => { if (live) setError('Could not load sign-in settings.'); });
    return () => { live = false; };
  }, [csrf, expanded, settings, attempt, dirty, pending]);

  async function update(action: 'test' | 'save' | 'load') {
    if (pending || !settings) return;
    setPending(action);
    setError('');
    setSaved(false);
    try {
      if (action === 'test') {
        const result = await call<SignInSettings>(csrf, '/sign-in/test', 'POST');
        setSettings({ ...settings, oidc: result.oidc });
        announce(serviceStatus[result.oidc.state], result.oidc.state === 'ok' ? 'polite' : 'assertive');
      } else {
        const result = action === 'load'
          ? await call<SignInSettings>(csrf, '/sign-in')
          : await call<SignInSettings>(csrf, '/sign-in', 'PUT', { join, group: group.trim(), revision: settings.revision });
        setConflict(false);
        setSettings(result);
        setJoin(result.join);
        setGroup(result.group);
        setSaved(action === 'save');
        announce(action === 'save' ? 'Sign-in settings saved.' : 'Current settings loaded.', 'polite');
      }
    } catch (cause) {
      if (cause instanceof RequestFailure && cause.code === 'policy_changed') {
        setConflict(true);
        setError('Someone else changed these settings.');
      } else if (action === 'load') setError('Could not load sign-in settings.');
      else setError(action === 'test' ? 'Could not test the service. Try again.' : (cause instanceof RequestFailure && cause.message) || 'Sign-in settings were not saved. Try again.');
    } finally {
      setPending(undefined);
    }
  }

  useAnnounce(error, 'assertive');
  useAnnounce(expanded && !settings && !error && 'Loading sign-in settings', 'polite', 1000);
  const failure = error && <p className="github-field-error" data-message="error">{error}</p>;
  if (!expanded) return settings ? failure || null : null;
  if (!settings) return error ? <>{failure}<button type="button" className="secondary" onClick={() => setAttempt(n => n + 1)}>Try again</button></> : null;
  const { services, oidc } = settings;
  const team = services.find(service => service.id === 'oidc' && service.on);
  return <section className="team-sign-in" aria-labelledby="team-sign-in-title">
    <h3 id="team-sign-in-title">Sign-in services</h3>
    <div className="service-list">{services.filter(service => service.id !== 'oidc').map(service => <span key={service.id}>{service.name} · {service.on ? 'On' : 'Off'}</span>)}</div>
    {!team ? <p>Team sign-in is off. <a href={signInGuide} target="_blank" rel="noreferrer">Setup guide</a></p> : <>
      <div className="service-heading"><strong><bdi>{team.name}</bdi> · OIDC</strong>
        <span data-state={oidc.state}><Icon name={oidc.state === 'ok' ? 'checkCircle' : 'warning'}/>{serviceStatus[oidc.state]}</span>
      </div>
      <dl className="teammates-sign-in"><dt>Issuer address</dt><dd>{oidc.issuer}</dd><dt>Client ID</dt><dd>{oidc.client_id}</dd></dl>
      <form onSubmit={event => { event.preventDefault(); if (dirty) void update('save'); }}>
        <div><label htmlFor="team-join">Who may join</label>
          <Select id="team-join" listboxLabel="Who may join" value={join} disabled={!!pending} onChange={event => { setJoin(event.target.value); setSaved(false); }}>
            <option value="invited">Invited people</option>
            <option value="everyone">Everyone the service lets in</option>
          </Select>
        </div>
        <div><label htmlFor="team-group">Group (optional)</label>
          <input id="team-group" autoComplete="off" value={group} readOnly={!!pending} onChange={event => { setGroup(event.target.value); setSaved(false); }}/>
        </div>
        {failure}
        <div className="actions">
          {conflict && <button type="button" className="secondary" aria-disabled={!!pending} aria-busy={pending === 'load' || undefined} onClick={() => void update('load')}>Load current settings</button>}
          <button type="button" className="secondary" aria-disabled={!!pending} aria-busy={pending === 'test' || undefined} onClick={() => void update('test')}>{pending === 'test' ? 'Testing…' : 'Test again'}</button>
          <button type="submit" aria-disabled={!dirty || !!pending} aria-busy={pending === 'save' || undefined}>{pending === 'save' ? 'Saving…' : saved ? 'Saved' : 'Save'}</button>
        </div>
      </form>
    </>}
  </section>;
}

type Props = { csrf: string; oidcName?: string; self?: string; selfID?: string; member: boolean; canInvite?: boolean; signInOff?: boolean; people: Person[]; agentsFailed: boolean; retryAgents: () => Promise<void>; children: ReactNode };

export function UsersPage({ csrf, oidcName, self, selfID, member, canInvite, signInOff, people, agentsFailed, retryAgents, children }: Props) {
  const readOnly = signInOff || (member && !canInvite);
  const [panel, setPanel] = useState<'add' | { username: string }>();
  const [byUsername, setByUsername] = useState(false);
  const [email, setEmail] = useState('');
  const [showSettings, setShowSettings] = useState(false);
  const [adding, setAdding] = useState(false);
  const [users, setUsers] = useState<User[]>();
  // teamName is undefined until read.
  const [teamName, setTeamName] = useState<string>();
  const [hidden, setHidden] = useState(false);
  const [loadError, setLoadError] = useState('');
  const [attempt, setAttempt] = useState(0);
  const [name, setName] = useState('');
  const [username, setUsername] = useState('');
  const [formError, setFormError] = useState<{ field: string; message: string }>();
  const [busy, setBusy] = useState('');
  const [issued, setIssued] = useState<Issued | null>(null);
  // invites is undefined until read, and null on a server without invite links.
  const [invites, setInvites] = useState<Invite[] | null>();
  const [membersCanInvite, setMembersCanInvite] = useState(false);
  // refused: the admin turned member invites off while this member had the page open.
  const [refused, setRefused] = useState(false);
  const [inviteName, setInviteName] = useState('');
  const [days, setDays] = useState(7);
  const [link, setLink] = useState<CreatedLink | null>(null);
  const [inviteError, setInviteError] = useState('');
  const [copied, setCopied] = useState(false);
  const [confirming, setConfirming] = useState<'' | 'member-invites' | 'remove' | 'off' | 'two-step'>('');
  const [notice, setNotice] = useState<ReactNode>('');
  const [actionError, setActionError] = useState('');
  // place is the part of the page the last change belongs to, where its answer shows.
  const [place, setPlace] = useState<Place>('people');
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

  const subject = member ? 'your invites' : 'people';
  const loadFailure = `Factory could not load ${subject}. Check your connection.`;
  useEffect(() => {
    if (readOnly) return;
    const controller = new AbortController();
    const load = async () => {
      try {
        const read = async (path: string) => {
          const response = await fetch(path, { credentials: 'same-origin', cache: 'no-store', signal: controller.signal });
          return { status: response.status, ok: response.ok, value: await response.json().catch(() => ({})) };
        };
        // A server without user accounts has no such route, so show only the public names.
        const team = member ? undefined : await read(base);
        if (controller.signal.aborted) return;
        if (team?.status === 404) { setHidden(true); return; }
        if (team && !team.ok) throw new RequestFailure(team.status, team.value.error?.code || '', loadFailure);
        const { value: inviteValue, ...inviteResponse } = await read(invitesBase);
        if (controller.signal.aborted) return;
        if (member && inviteValue.error?.code === 'forbidden') { setRefused(true); return; }
        if (!inviteResponse.ok && (member || inviteResponse.status !== 404)) throw new RequestFailure(inviteResponse.status, inviteValue.error?.code || '', loadFailure);
        setUsers(team?.value.teammates || []);
        if (team) setTeamName(team.value.team_name || '');
        setMembersCanInvite(team?.value.members_can_invite === true);
        setInvites(inviteResponse.ok ? inviteValue.invites || [] : null);
        setLoadError('');
      } catch (cause) {
        if (!controller.signal.aborted) setLoadError(cause instanceof RequestFailure && cause.message ? cause.message : loadFailure);
      }
    };
    void load();
    return () => controller.abort();
  }, [csrf, attempt, member, loadFailure, readOnly]);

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
    setPlace(key === 'member-invites' ? 'switch' : panel ? 'person' : key === 'invite' ? 'invite' : key.startsWith('revoke:') ? 'invites' : 'people');
    setBusy(key);
    setActionError('');
    setNotice('');
    try {
      await action();
      reload();
    } catch (cause) {
      if (member && cause instanceof RequestFailure && cause.code === 'forbidden') {
        setRefused(true);
        focusAfterRender('refused');
        return;
      }
      if (panel && cause instanceof RequestFailure) {
        const field = cause.code.startsWith('email_') ? 'email' : cause.code.includes('username') ? 'username' : cause.code.includes('name') ? 'name' : '';
        if (field) {
          setFormError({ field, message: cause.message });
          focusAfterRender(field);
          return;
        }
      }
      setActionError(cause instanceof RequestFailure && cause.message ? cause.message : 'Factory could not save this change. Try again.');
    } finally {
      working.current = false;
      setBusy('');
    }
  };

  const closePanel = () => {
    setPanel(undefined);
    setIssued(null);
    setCopied(false);
    setConfirming('');
    setFormError(undefined);
    setActionError('');
  };

  const openPanel = (target: User | 'add') => {
    if (working.current) return;
    setName('');
    setUsername('');
    setByUsername(false);
    setEmail(target === 'add' ? '' : target.email || '');
    setNotice('');
    setActionError('');
    setConfirming('');
    setPanel(target === 'add' ? target : { username: target.username });
  };

  const add = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (working.current) return;
    const trimmedName = name.trim();
    const trimmedUsername = username.trim();
    if (!trimmedName) { setFormError({ field: 'name', message: 'Enter a name.' }); focusNow('name'); return; }
    if (trimmedName.length > 80) { setFormError({ field: 'name', message: 'Use 80 characters or fewer for the name.' }); focusNow('name'); return; }
    if (!byUsername && !email.trim()) { setFormError({ field: 'email', message: 'Enter an email address.' }); focusNow('email'); return; }
    if (byUsername && !usernamePattern.test(trimmedUsername)) { setFormError({ field: 'username', message: friendly.invalid_username }); focusNow('username'); return; }
    setFormError(undefined);
    await run('add', async () => {
      const result = await call<{ teammate: User; starting_password: string }>(csrf, '', 'POST', byUsername ? { name: trimmedName, username: trimmedUsername } : { name: trimmedName, email: email.trim() });
      focusAfterRender('issued');
      setLink(null);
      setIssued({ ...result.teammate, password: result.starting_password, kind: 'added' });
      setCopied(false);
      setName('');
      setUsername('');
    });
  };

  const updatePerson = (teammate: User) => {
    setUsers(current => current?.map(user => user.username === teammate.username ? { ...user, ...teammate } : user));
  };

  const reset = (user: User) => run(`reset:${user.username}`, async () => {
    const result = await call<{ teammate: User; starting_password: string }>(csrf, '/reset', 'POST', { username: user.username });
    updatePerson(result.teammate);
    focusAfterRender('issued');
    setLink(null);
    setIssued({ ...result.teammate, password: result.starting_password, kind: 'reset' });
    setCopied(false);
  });

  const saveEmail = (user: User) => run('email', async () => {
    setFormError(undefined);
    const result = await call<{ teammate: User }>(csrf, '/email', 'POST', { username: user.username, email: email.trim() });
    updatePerson(result.teammate);
    closePanel();
  });

  const setEnabled = (user: User, enabled: boolean) => run('enabled', async () => {
    const result = await call<{ teammate: User }>(csrf, '/enabled', 'POST', { username: user.username, enabled });
    updatePerson(result.teammate);
    closePanel();
  });

  const remove = (user: User) => run(`remove:${user.username}`, async () => {
    const result = await call<{ teammate: User }>(csrf, '/remove', 'POST', { username: user.username });
    updatePerson(result.teammate);
    closePanel();
    setPlace('people');
    focusAfterRender('notice');
    setNotice(<><bdi>{user.name}</bdi> was removed. Their tickets keep their name.</>);
  });

  const resetTwoStep = (user: User) => run(`two-step:${user.username}`, async () => {
    const result = await call<{ teammate: User }>(csrf, '/two-step/reset', 'POST', { username: user.username });
    updatePerson(result.teammate);
    closePanel();
    setPlace('people');
    focusAfterRender('notice');
    setNotice(<>Two-step sign-in is off for <bdi>{user.name}</bdi>. They can sign in with their password and turn it on again.</>);
  });

  const invite = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (working.current) return;
    const trimmedName = inviteName.trim();
    if (trimmedName.length > 80) { setInviteError('Use 80 characters or fewer for the name.'); focusNow('invite-name'); return; }
    setInviteError('');
    await run('invite', async () => {
      const result = await call<{ invite: Invite; token: string }>(csrf, '', 'POST', { name: trimmedName, expires_in_days: days }, invitesBase);
      focusAfterRender('link');
      setIssued(null);
      setLink({ id: result.invite.id, url: `${window.location.origin}/ui/invite#${result.token}`, name: result.invite.name, expiresAt: result.invite.expires_at });
      setCopied(false);
      setInviteName('');
    });
  };

  const openLinksOf = (user: User) => (invites ?? []).filter((pending) => pending.from_member && pending.created_by === user.username).length;

  const revoke = (pending: Invite) => run(`revoke:${pending.id}`, async () => {
    await call(csrf, '/revoke', 'POST', { id: pending.id }, invitesBase);
    if (link?.id === pending.id) setLink(null);
    focusAfterRender('notice');
    setNotice(<>The invite{pending.name && <> for <bdi>{pending.name}</bdi></>} was revoked. Its link no longer works.</>);
  });

  const membersOpen = (invites ?? []).filter((pending) => pending.from_member);

  // Turning member invites off stops links people may hold, so the page counts them now and asks first when there are any.
  const switchMemberInvites = (enabled: boolean, sure = false) => run('member-invites', async () => {
    if (!enabled && !sure) {
      const current = (await call<{ invites: Invite[] }>(csrf, '', 'GET', undefined, invitesBase)).invites;
      if (current.some((pending) => pending.from_member)) {
        setInvites(current);
        setConfirming('member-invites');
        focusAfterRender('confirm');
        return;
      }
    }
    const result = await call<{ members_can_invite: boolean; cancelled: number }>(csrf, '/member-invites', 'POST', { enabled });
    setMembersCanInvite(result.members_can_invite);
    setConfirming('');
    if (result.cancelled > 0) {
      focusAfterRender('notice');
      setNotice(`Members can't invite people now. ${openLinks(result.cancelled)} stopped working.`);
    } else if (sure) focusAfterRender('member-invites');
  });

  const copy = async (text: string, what: 'password' | 'link') => {
    try {
      await navigator.clipboard.writeText(text);
      setCopied(true);
    } catch {
      setPlace(what);
      setActionError(`Copy did not work. Select the ${what} and copy it by hand.`);
    }
  };

  // A notice gets focus when it appears, so it is read without an announcement.
  const failure = agentsFailed ? `Factory could not load ${loadError ? subject + ' and ' : ''}agents. Check your connection.` : loadError;
  useAnnounce(failure, 'assertive');
  const loading = member ? 'Loading your invites' : 'Loading people';
  useAnnounce(!readOnly && !users && !loadError && !hidden && !refused && loading, 'polite', 1000);
  useAnnounce(actionError, 'assertive');
  useAnnounce(inviteError, 'assertive');
  useAnnounce(formError?.message || '', 'assertive');

  // The answer to a change shows beside what was changed.
  const answer = (where: Place) => place === where && <>
    {notice && <p data-message="note" className="teammates-answer" tabIndex={-1} ref={at('notice')}>{notice}</p>}
    {actionError && <p className="github-field-error" data-message="error">{actionError}</p>}
  </>;
  const until = (value: string) => <span className="teammates-clock"><Icon name="clock"/><span className="sr-only">Expires </span>{when(value)}</span>;

  const issuedPanel = issued && <section className="teammates-issued" role="region" tabIndex={-1} ref={at('issued')} aria-labelledby="teammates-issued-title">
    <h2 id="teammates-issued-title">{issued.kind === 'added' ? <><bdi>{issued.name}</bdi> was added</> : <>New starting password for <bdi>{issued.name}</bdi></>}</h2>
    <dl className="teammates-sign-in">
      {issued.email && <><dt>Email</dt><dd><bdi>{issued.email}</bdi></dd></>}
      <dt>Username</dt><dd><code>{issued.username}</code></dd>
      <dt>Starting password</dt><dd className="teammates-password"><code>{issued.password}</code></dd>
    </dl>
    <p className="shown-once"><Icon name="warning"/>Shown only once</p>
    <p>Pass this on privately. <bdi>{issued.name}</bdi> must choose a new password at first sign-in.</p>
    {answer('password')}
    <div className="actions">
      <button type="button" onClick={() => copy(issued.password, 'password')}>{copied ? 'Copied' : 'Copy password'}</button>
      <button type="button" className="secondary" onClick={closePanel}>Done, I have passed it on</button>
    </div>
  </section>;

  const makersShown = !member && (invites ?? []).some((pending) => pending.created_by_name);

  const manage = !readOnly && !hidden && !refused && !!users;
  const inviteButton = manage && invites !== null && <button type="button" className={member ? 'page-create' : 'quiet'} aria-expanded={adding} aria-disabled={!!busy} onClick={() => {
    if (busy) return;
    if (!adding) focusAfterRender('invite-name');
    else {
      setLink(null);
      setCopied(false);
    }
    setAdding(!adding);
  }}>{adding ? 'Close' : 'Invite'}</button>;

  const forms = manage && adding && <>
    {loopback && <p className="teammates-reach" role="note"><Icon name="warning"/>This address only works on this device. Use a shared address for invites.</p>}

    {invites !== null && <div className="teammates-invite">
      {member && invites && invites.length >= memberInviteLimit ? <p className="muted" tabIndex={-1} ref={at('invite-name')}>You have {memberInviteLimit} open invites, the most you can have. Revoke one to make another.</p>
      : <form className="teammates-invite-form" onSubmit={invite} noValidate>
        <div className="teammates-invite-name"><label htmlFor="invite-name">Their name (optional)</label>
          <input id="invite-name" ref={at('invite-name')} value={inviteName} onChange={(event) => setInviteName(event.target.value)} autoComplete="off" maxLength={200} readOnly={busy !== ''} aria-invalid={inviteError ? true : undefined} aria-describedby={inviteError ? 'invite-name-error' : undefined}/></div>
        <div><label htmlFor="invite-days">Link works for</label>
          <Select listboxLabel="Link works for" id="invite-days" value={days} onChange={(event) => setDays(Number(event.target.value))} disabled={busy !== ''}>
            {inviteDays.filter((count) => !member || count <= memberInviteDays).map((count) => <option key={count} value={count}>{count === 1 ? '1 day' : `${count} days`}</option>)}
          </Select></div>
        <button type="submit" aria-disabled={busy !== ''}>{busy === 'invite' ? 'Creating link...' : 'Create invite link'}</button>
        {inviteError && <p className="github-field-error" id="invite-name-error" data-message="error">{inviteError}</p>}
      </form>}
      {answer('invite')}
      {link && <section className="teammates-issued teammates-link" role="region" tabIndex={-1} ref={at('link')} aria-labelledby="teammates-link-title">
        <h2 id="teammates-link-title">{link.name ? <>Invite link for <bdi>{link.name}</bdi></> : 'Invite link ready'}</h2>
        <div className="teammates-password"><code>{link.url}</code></div>
        <p className="teammates-link-facts"><span className="teammates-clock"><Icon name="clock"/>Works once, until {when(link.expiresAt)}</span><span className="shown-once"><Icon name="warning"/>Shown only once</span></p>
        <p>Anyone with the link can join, so send it privately.</p>
        {answer('link')}
        <div className="actions">
          <button type="button" onClick={() => copy(link.url, 'link')}>{copied ? 'Copied' : 'Copy link'}</button>
          <button type="button" className="secondary" onClick={() => { setLink(null); setCopied(false); focusAfterRender('invite-name'); }}>Done, I have sent it</button>
        </div>
      </section>}
    </div>}

  </>;

  const methods = (user: User) => <span className="person-methods">
    {user.has_password && <span>Password</span>}
    {user.sign_in_providers?.map(provider => <span key={provider} className="teammate-provider" data-provider={provider}>{providerName(provider, oidcName)}</span>)}
  </span>;

  const person = panel && panel !== 'add' ? users?.find(user => user.username === panel.username && !user.removed) : undefined;
  useEffect(() => {
    if (panel && panel !== 'add' && !person) closePanel();
  }, [panel, person]);
  const ask = (action: 'remove' | 'off' | 'two-step') => {
    if (working.current) return;
    setConfirming(action);
    setActionError('');
    focusAfterRender('confirm');
  };
  // Back to the person's dialog, with an email address that is not saved yet.
  const cancelAsk = () => {
    focusAfterRender(`ask-${confirming}`);
    setConfirming('');
    setActionError('');
  };
  const invalid = (field: string) => formError?.field === field ? { 'aria-invalid': true, 'aria-describedby': 'person-error' } : {};
  const emailField = <div>
    <label htmlFor="person-email">Email</label>
    <input id="person-email" ref={at('email')} value={email} onChange={event => { setEmail(event.target.value); setFormError(undefined); }} inputMode="email" autoComplete="off" autoCapitalize="none" spellCheck={false} readOnly={!!busy} {...invalid('email')}/>
  </div>;
  const errors = <>
    {formError && <p className="github-field-error" id="person-error" data-message="error">{formError.message}</p>}
    {answer('person')}
  </>;
  const dialog = manage && !member && (panel === 'add' || person) && <Sheet open className="request-composer person-sheet" labelledBy={issued ? 'teammates-issued-title' : 'person-title'} onClose={() => { if (!working.current && !issued) closePanel(); }}>
    {issuedPanel || <>
      <div className="person-heading">
        {person && <Face className="team-avatar" name={person.name} captioned/>}
        <div><h2 id="person-title">{person ? <bdi>{person.name}</bdi> : 'Add person'}</h2>{person && methods(person)}</div>
        <IconButton icon="close" label="Close" disabled={!!busy} onClick={closePanel}/>
      </div>
      {!person ? <form onSubmit={add} noValidate>
        <div><label htmlFor="teammate-name">Name</label>
          <input id="teammate-name" ref={at('name')} {...invalid('name')} value={name} onChange={event => { setName(event.target.value); setFormError(undefined); }} autoComplete="off" maxLength={200} readOnly={!!busy}/></div>
        {byUsername ? <div><label htmlFor="teammate-username">Username to sign in with</label>
          <input id="teammate-username" ref={at('username')} {...invalid('username')} value={username} onChange={event => { setUsername(event.target.value); setFormError(undefined); }} autoComplete="off" spellCheck={false} maxLength={200} readOnly={!!busy}/></div> : emailField}
        {errors}
        <div className="person-footer">
          <button type="button" className="quiet" disabled={!!busy} onClick={() => {
            setByUsername(!byUsername);
            setFormError(undefined);
            setActionError('');
            focusAfterRender(byUsername ? 'email' : 'username');
          }}>{byUsername ? 'Use email' : 'Use username'}</button>
          <button type="submit" aria-busy={busy === 'add'} aria-disabled={!!busy}>Add person</button>
        </div>
      </form> : confirming ? <div className="teammates-confirm" role="group" aria-label={confirming === 'remove' ? `Remove ${person.name}` : confirming === 'off' ? `Turn off ${person.name}` : `Reset two-step sign-in for ${person.name}`}>
        {confirming === 'remove' ? <p>Remove <bdi>{person.name}</bdi>? They cannot sign in again. Their past tickets keep their name.{openLinksOf(person) > 0 && ` ${openLinks(openLinksOf(person))} they made will stop working.`}</p>
          : confirming === 'off' ? <p>Turn off <bdi>{person.name}</bdi>? They will be signed out. Their agent keys and invites will stop working until you turn them back on.</p>
          : <p>Reset two-step sign-in for <bdi>{person.name}</bdi>? They will be signed out. Only their password will be needed. Their recovery codes will stop working.</p>}
        {answer('person')}
        <div className="actions">
          <button type="button" className="danger" ref={at('confirm')} aria-busy={!!busy} aria-disabled={!!busy} onClick={() => {
            if (confirming === 'remove') void remove(person);
            else if (confirming === 'off') void setEnabled(person, false);
            else void resetTwoStep(person);
          }}>{confirming === 'remove' ? <>Remove <bdi>{person.name}</bdi></> : confirming === 'off' ? 'Turn off' : 'Reset two-step sign-in'}</button>
          <button type="button" className="secondary" disabled={!!busy} onClick={cancelAsk}>{confirming === 'remove' ? 'Keep user' : 'Cancel'}</button>
        </div>
      </div> : <>
        <form onSubmit={event => { event.preventDefault(); void saveEmail(person); }}>
          {emailField}
          {errors}
          <div className="person-footer"><code>{person.username}</code>
            <button type="submit" disabled={!!busy || email.trim() === (person.email || '')} aria-busy={busy === 'email'}>Save email</button>
          </div>
        </form>
        <div className="person-actions">
          {person.enabled && <button type="button" className="quiet" disabled={!!busy} onClick={() => void reset(person)}>Reset password</button>}
          {person.enabled && person.two_step && <button type="button" className="quiet" disabled={!!busy} ref={at('ask-two-step')} onClick={() => ask('two-step')}>Reset two-step sign-in</button>}
          <button type="button" className="quiet" disabled={!!busy} ref={at('ask-off')} onClick={() => person.enabled ? ask('off') : void setEnabled(person, true)}>{person.enabled ? 'Turn off' : 'Turn on'}</button>
          <button type="button" className="danger-text" disabled={!!busy} ref={at('ask-remove')} aria-label={`Remove ${person.name}`} onClick={() => ask('remove')}>Remove</button>
        </div>
      </>}
    </>}
  </Sheet>;

  const accounts = manage && <>
    {!member && users && <ul className="teammates-list person-list" aria-label="People">
      {self && <li>
        <Face className="team-avatar" name={self} captioned/>
        <div className="teammate-identity">{personName(self, selfID)}</div>
        <span className="teammate-role">Admin</span>
      </li>}
      {users.map(user => {
        const removed = user.removed ?? !user.enabled;
        return <li key={user.username} data-removed={removed || undefined}>
          <Face className="team-avatar" name={user.name} captioned/>
          <div className="teammate-identity">
            <span className="teammate-name">{personName(user.name, user.enabled ? user.principal_id : undefined)}{user.enabled && user.two_step && <span className="teammate-two-step" title="Two-step sign-in on"><Icon name="shield"/><span className="sr-only">Two-step sign-in on</span></span>}</span>
            {user.invited_by && <span className="teammate-facts">Invited by <bdi>{user.invited_by}</bdi></span>}
          </div>
          <bdi className="person-address">{user.email || user.username}</bdi>
          {removed ? <span className="teammate-role">Removed</span>
            : !user.enabled ? <span className="teammate-role">Off</span>
            : user.must_change_password ? <span className="teammate-role is-waiting">Must choose a password</span>
            : methods(user)}
          {!removed && user.principal_id !== selfID && <IconButton icon="next" label={`Actions for ${user.name}`} aria-haspopup="dialog" onClick={() => openPanel(user)}/>}
        </li>;
      })}
    </ul>}
    {answer('people')}

    {invites && invites.length > 0 && <>
      <h2 className="teammates-invites-title" id="teammates-invites-title">{member ? 'Your open invites' : 'Open invites'}</h2>
      <ul className="teammates-list teammates-invites" aria-labelledby="teammates-invites-title">
        {invites.map((pending) => <li key={pending.id}>
          {pending.name ? <Face className="team-avatar is-invited" name={pending.name} captioned/> : <span className="team-avatar is-invited" aria-hidden="true"><Icon name="person"/></span>}
          <div className="teammate-identity">
            <strong>{pending.name ? <bdi>{pending.name}</bdi> : 'Unnamed invite'}</strong>
            <span className="teammate-facts">{until(pending.expires_at)}</span>
          </div>
          {makersShown && pending.created_by_name && <span className="teammates-maker"><span className="sr-only">From </span><Face className="maker-avatar" name={pending.created_by_name} captioned/><bdi>{pending.created_by_name}</bdi></span>}
          <button type="button" className="danger-text github-danger" aria-disabled={busy !== ''} aria-label={`Revoke invite${pending.name ? ` for ${pending.name}` : ''}`} onClick={() => { if (busy === '') void revoke(pending); }}>{busy === `revoke:${pending.id}` ? 'Revoking...' : 'Revoke'}</button>
        </li>)}
      </ul>
    </>}
    {answer('invites')}

  </>;

  const settings = manage && !member && <>
    {showSettings && invites !== null && <div className="member-invites">
      <label className="issue-intake-toggle">
        <input type="checkbox" role="switch" className="issue-intake-switch" ref={at('member-invites')} checked={membersCanInvite} aria-disabled={busy !== ''} aria-describedby="member-invites-about"
          onChange={(event) => { if (busy === '' && confirming !== 'member-invites') void switchMemberInvites(event.target.checked); }}/>
        Members can invite people
      </label>
      <p className="muted" id="member-invites-about">Up to {memberInviteLimit} open links each, up to {memberInviteDays} days, never admins</p>
      {confirming === 'member-invites' && <div className="teammates-confirm" role="group" aria-label="Turn off invites from members">
        <p>Members have {openLinks(membersOpen.length)}. {membersOpen.length === 1 ? 'It' : 'They'} will stop working for good.</p>
        <div className="actions">
          <button type="button" className="danger" ref={at('confirm')} aria-disabled={busy !== ''} onClick={() => { if (busy === '') void switchMemberInvites(false, true); }}>{busy === 'member-invites' ? 'Turning off...' : 'Turn off'}</button>
          <button type="button" className="secondary" aria-disabled={busy !== ''} onClick={() => {
            if (busy !== '') return;
            setConfirming('');
            focusAfterRender('member-invites');
          }}>Keep on</button>
        </div>
      </div>}
      {answer('switch')}
    </div>}
    {!showSettings && answer('switch')}
    {teamName !== undefined && <NameForm collapsed={!showSettings} name={teamName} csrf={csrf} saved={setTeamName} id="team-name" label={<label htmlFor="team-name">Team name (optional)</label>} path={`${base}/team-name`} action="Save team name" done="Team name saved." failure="The team name was not saved. Try again."/>}
  </>;

  return <Page id="users" title="Users" className="settings-page agents-page teammates-page" tools={member && inviteButton}
    back={<IconLink className="settings-back" icon="back" label={member ? 'Back to the Board' : 'Back to Settings'} href={member ? '#workbench' : '#settings'}/>}>
    {failure && <ListError message={failure} retry={() => { if (loadError) reload(); if (agentsFailed) void retryAgents(); }}/>}
    <section className="teammates-settings" aria-labelledby="people-heading">
      <div className="people-head"><h2 id="people-heading">People</h2>
        {settings && <div className="people-tools">
          <button type="button" className="quiet" aria-expanded={showSettings} ref={at('settings')} onClick={() => {
            setShowSettings(!showSettings);
            if (!showSettings) focusAfterRender('settings-title');
          }}>Team settings</button>
          {inviteButton}
          <button type="button" className="page-create" aria-haspopup="dialog" onClick={() => openPanel('add')}>Add person</button>
        </div>}
      </div>
      {settings && <div className={showSettings ? 'team-options' : undefined}>
        {showSettings && <div className="person-heading">
          <h2 tabIndex={-1} ref={at('settings-title')}>Team settings</h2>
          <IconButton icon="close" label="Close team settings" onClick={() => { setShowSettings(false); focusAfterRender('settings'); }}/>
        </div>}
        {settings}
        <TeamSignIn csrf={csrf} expanded={showSettings}/>
      </div>}
      {dialog}
      {(member || hidden || signInOff) && (people.length ? <ul className="teammates-list" aria-label="People">
        {people.map(person => <li key={person.id}>
          <Face className="team-avatar" name={person.name} captioned/>
          {personName(person.name, person.id)}
        </li>)}
      </ul> : <p className="muted">{signInOff ? 'Sign-in is off.' : 'No people listed.'}</p>)}
      {refused && <p data-message="note" tabIndex={-1} ref={at('refused')}>The admin turned off invites from members. Any open links you made no longer work.</p>}
      {!readOnly && !hidden && !refused && !users && !loadError && <p data-message="note">{loading}...</p>}
      {forms}
      {accounts}

    </section>
    {children}
  </Page>;
}
