import { ListError, Page } from './page';
import type { Person } from './thread-owner';
import { Select } from './select';
import { Face } from './face';
import { useEffect, useRef, useState } from 'react';
import { Icon, IconButton, IconLink } from './icons';
import type { FormEvent, ReactNode } from 'react';
import { useAnnounce } from './announcer';
import { providerNames } from './sign-in-providers';
import { newAgent } from './route';
import { NameForm } from './account-name';

type Teammate = { username: string; name: string; principal_id: string; enabled: boolean; must_change_password: boolean; two_step?: boolean; sign_in_providers?: string[]; invited_by?: string };
type Issued = { name: string; username: string; password: string; kind: 'added' | 'reset' };
// Only the admin gets created_by_name, the maker's shown name, and from_member.
type Invite = { id: string; name: string; created_by: string; created_by_name?: string; from_member?: boolean; created_at: string; expires_at: string };
type Place = 'people' | 'add' | 'invite' | 'invites' | 'switch' | 'password' | 'link';
type CreatedLink = { url: string; name: string; expiresAt: string };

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

type Props = { csrf: string; self?: string; member: boolean; canInvite?: boolean; signInOff?: boolean; people: Person[]; agentsFailed: boolean; retryAgents: () => Promise<void>; children: ReactNode };

export function TeammatesPage({ csrf, self, member, canInvite, signInOff, people, agentsFailed, retryAgents, children }: Props) {
  const readOnly = signInOff || (member && !canInvite);
  const [adding, setAdding] = useState(false);
  const [teammates, setTeammates] = useState<Teammate[]>();
  // teamName is undefined until read.
  const [teamName, setTeamName] = useState<string>();
  const [hidden, setHidden] = useState(false);
  const [loadError, setLoadError] = useState('');
  const [attempt, setAttempt] = useState(0);
  const [name, setName] = useState('');
  const [username, setUsername] = useState('');
  const [formError, setFormError] = useState('');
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
  // confirming names the row action waiting for confirmation, as "remove:username" or "two-step:username", or "member-invites".
  const [confirming, setConfirming] = useState('');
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

  const subject = member ? 'your invites' : 'teammates';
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
        // A server without teammate accounts has no such route, so show only the public names.
        const team = member ? undefined : await read(base);
        if (controller.signal.aborted) return;
        if (team?.status === 404) { setHidden(true); return; }
        if (team && !team.ok) throw new RequestFailure(team.status, team.value.error?.code || '', loadFailure);
        const { value: inviteValue, ...inviteResponse } = await read(invitesBase);
        if (controller.signal.aborted) return;
        if (member && inviteValue.error?.code === 'forbidden') { setRefused(true); return; }
        if (!inviteResponse.ok && (member || inviteResponse.status !== 404)) throw new RequestFailure(inviteResponse.status, inviteValue.error?.code || '', loadFailure);
        setTeammates(team?.value.teammates || []);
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
    setPlace(key === 'member-invites' ? 'switch' : key === 'add' ? 'add' : key === 'invite' ? 'invite' : key.startsWith('revoke:') ? 'invites' : 'people');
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
      setLink(null);
      setIssued({ name: result.teammate.name, username: result.teammate.username, password: result.starting_password, kind: 'added' });
      setCopied(false);
      setName('');
      setUsername('');
    });
  };

  const reset = (teammate: Teammate) => run(`reset:${teammate.username}`, async () => {
    const result = await call<{ teammate: Teammate; starting_password: string }>(csrf, '/reset', 'POST', { username: teammate.username });
    focusAfterRender('issued');
    setLink(null);
    setIssued({ name: result.teammate.name, username: result.teammate.username, password: result.starting_password, kind: 'reset' });
    setCopied(false);
  });

  const remove = (teammate: Teammate) => run(`remove:${teammate.username}`, async () => {
    await call(csrf, '/remove', 'POST', { username: teammate.username });
    setConfirming('');
    focusAfterRender('notice');
    setNotice(<><bdi>{teammate.name}</bdi> was removed. Their tickets keep their name.</>);
  });

  const resetTwoStep = (teammate: Teammate) => run(`two-step:${teammate.username}`, async () => {
    await call(csrf, '/two-step/reset', 'POST', { username: teammate.username });
    setConfirming('');
    focusAfterRender('notice');
    setNotice(<>Two-step sign-in is off for <bdi>{teammate.name}</bdi>. They can sign in with their password and turn it on again.</>);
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
      setLink({ url: `${window.location.origin}/ui/invite#${result.token}`, name: result.invite.name, expiresAt: result.invite.expires_at });
      setCopied(false);
      setInviteName('');
    });
  };

  const openLinksOf = (teammate: Teammate) => (invites ?? []).filter((pending) => pending.from_member && pending.created_by === teammate.username).length;

  const revoke = (pending: Invite) => run(`revoke:${pending.id}`, async () => {
    await call(csrf, '/revoke', 'POST', { id: pending.id }, invitesBase);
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

  const copy = (text: string, what: 'password' | 'link') => {
    void navigator.clipboard?.writeText(text).then(
      () => setCopied(true),
      () => { setPlace(what); setActionError(`Copy did not work. Select the ${what} and copy it by hand.`); },
    );
  };

  // A notice gets focus when it appears, so it is read without an announcement.
  const failure = agentsFailed ? `Factory could not load ${loadError ? subject + ' and ' : ''}agents. Check your connection.` : loadError;
  useAnnounce(failure, 'assertive');
  const loading = member ? 'Loading your invites' : 'Loading teammates';
  useAnnounce(!readOnly && !teammates && !loadError && !hidden && !refused && loading, 'polite', 1000);
  useAnnounce(actionError, 'assertive');
  useAnnounce(inviteError, 'assertive');
  useAnnounce(formError, 'assertive');

  // The answer to a change shows beside what was changed.
  const answer = (where: Place) => place === where && <>
    {notice && <p data-message="note" className="teammates-answer" tabIndex={-1} ref={at('notice')}>{notice}</p>}
    {actionError && !confirming.startsWith('two-step:') && <p className="github-field-error" data-message="error">{actionError}</p>}
  </>;
  const until = (value: string) => <span className="teammates-clock"><Icon name="clock"/><span className="sr-only">Expires </span>{when(value)}</span>;

  const issuedPanel = (kind: Issued['kind']) => issued?.kind === kind && <section className="teammates-issued" role="region" tabIndex={-1} ref={at('issued')} aria-labelledby="teammates-issued-title">
    <h2 id="teammates-issued-title">{issued.kind === 'added' ? <><bdi>{issued.name}</bdi> was added</> : <>New starting password for <bdi>{issued.name}</bdi></>}</h2>
    <dl className="teammates-sign-in">
      <dt>Username</dt><dd><code>{issued.username}</code></dd>
      <dt>Starting password</dt><dd className="teammates-password"><code>{issued.password}</code></dd>
    </dl>
    <p className="shown-once"><Icon name="warning"/>Shown only once</p>
    <p>Pass this on privately. <bdi>{issued.name}</bdi> must choose a new password at first sign-in.</p>
    {answer('password')}
    <div className="actions">
      <button type="button" onClick={() => copy(issued.password, 'password')}>{copied ? 'Copied' : 'Copy password'}</button>
      <button type="button" className="secondary" onClick={() => { setIssued(null); setCopied(false); focusAfterRender(issued.kind === 'reset' ? `actions:${issued.username}` : 'name'); }}>Done, I have passed it on</button>
    </div>
  </section>;

  const makersShown = !member && (invites ?? []).some((pending) => pending.created_by_name);

  const manage = !readOnly && !hidden && !refused && !!teammates;
  const inviteButton = manage && <button type="button" className={member ? 'page-create' : 'quiet'} aria-expanded={adding} aria-disabled={!!busy} onClick={() => {
    if (busy) return;
    if (!adding) focusAfterRender(invites === null ? 'name' : 'invite-name');
    setAdding(!adding);
  }}>{adding ? 'Close' : invites === null ? 'Add person' : 'Invite'}</button>;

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

    {!member && <details className="starting-password" open={invites === null}>
      <summary>{invites === null ? 'Add a teammate' : 'Add with a starting password'}</summary>
      <form className="teammates-add-form" onSubmit={add} noValidate>
        <div><label htmlFor="teammate-name">Name</label>
          <input id="teammate-name" ref={at('name')} value={name} onChange={(event) => setName(event.target.value)} autoComplete="off" maxLength={200} readOnly={busy !== ''}/></div>
        <div><label htmlFor="teammate-username">Username to sign in with</label>
          <input id="teammate-username" ref={at('username')} value={username} onChange={(event) => setUsername(event.target.value)} autoComplete="off" spellCheck={false} maxLength={200} readOnly={busy !== ''}/></div>
        <button type="submit" className={invites === null ? undefined : 'secondary'} aria-disabled={busy !== ''}>{busy === 'add' ? 'Adding...' : 'Add teammate'}</button>
        {formError && <p className="github-field-error" data-message="error">{formError}</p>}
      </form>
      {answer('add')}
    </details>}
  </>;

  const accounts = manage && <>
    {issuedPanel('added')}

    {!member && teammates && <ul className="teammates-list" aria-label="People">
      {self && <li>
        <Face className="team-avatar" name={self} captioned/>
        <div className="teammate-identity"><strong><bdi>{self}</bdi></strong></div>
        <span className="teammate-role">Admin</span>
      </li>}
      {teammates.map((teammate) => {
        const removing = confirming === `remove:${teammate.username}`;
        const resettingTwoStep = confirming === `two-step:${teammate.username}`;
        const inProgress = busy.endsWith(`:${teammate.username}`);
        const facts: ReactNode[] = [];
        if (teammate.username !== teammate.name) facts.push(teammate.username);
        if (teammate.enabled) for (const provider of teammate.sign_in_providers ?? []) facts.push(<span className="teammate-provider" data-provider={provider}>{providerNames[provider] ?? provider}</span>);
        if (teammate.invited_by) facts.push(<>Invited by <bdi>{teammate.invited_by}</bdi></>);
        return <li key={teammate.username} data-removed={!teammate.enabled || undefined}>
          <Face className="team-avatar" name={teammate.name} captioned/>
          <div className="teammate-identity">
            <span className="teammate-name"><strong><bdi>{teammate.name}</bdi></strong>{teammate.enabled && teammate.two_step && <span className="teammate-two-step" title="Two-step sign-in on"><Icon name="shield"/><span className="sr-only">Two-step sign-in on</span></span>}</span>
            {facts.length > 0 && <span className="teammate-facts">{facts.map((fact, index) => <span key={index}>{fact}</span>)}</span>}
          </div>
          {!teammate.enabled ? <span className="teammate-role">Removed</span>
            : teammate.must_change_password ? <span className="teammate-role is-waiting">Must choose a password</span>
            : <span className="teammate-role">Member</span>}
          {teammate.enabled && !removing && !resettingTwoStep && <>
            <IconButton icon="more" label={`Actions for ${teammate.name}`} title={`Actions for ${teammate.name}`} popoverTarget={`actions-${teammate.username}`} ref={at(`actions:${teammate.username}`)}/>
            <div className="team-actions" popover="auto" id={`actions-${teammate.username}`}>
            <button type="button" className="secondary" popoverTarget={`actions-${teammate.username}`} popoverTargetAction="hide" aria-disabled={busy !== ''} onClick={() => { if (busy === '') void reset(teammate); }}>{inProgress && busy.startsWith('reset:') ? 'Resetting...' : 'Reset password'}</button>
            {teammate.two_step && <button type="button" className="secondary" aria-disabled={busy !== ''} onClick={() => {
              if (busy !== '') return;
              setConfirming(`two-step:${teammate.username}`);
              setActionError('');
              setNotice('');
              focusAfterRender('confirm');
            }}>Reset two-step sign-in</button>}
            <button type="button" className="github-danger" aria-label={`Remove ${teammate.name}`} aria-disabled={busy !== ''} onClick={() => {
              if (busy !== '') return;
              setConfirming(`remove:${teammate.username}`);
              setActionError('');
              setNotice('');
              focusAfterRender('confirm');
            }}>Remove</button>
            </div>
          </>}
          {teammate.enabled && resettingTwoStep && <div className="teammates-confirm" role="group" aria-label={`Reset two-step sign-in for ${teammate.name}`}>
            <p>Reset two-step sign-in for <bdi>{teammate.name}</bdi>? Do this only when you are sure it is them, for example if they lost their phone. They will be signed out, their password alone will sign them in, and their recovery codes stop working.</p>
            {actionError && <p className="github-field-error" data-message="error">{actionError}</p>}
            <div className="actions">
              <button type="button" className="danger" ref={at('confirm')} aria-disabled={busy !== ''} onClick={() => { if (busy === '') void resetTwoStep(teammate); }}>{inProgress && busy.startsWith('two-step:') ? 'Resetting...' : 'Reset two-step sign-in'}</button>
              <button type="button" className="secondary" aria-disabled={busy !== ''} onClick={() => {
                if (busy !== '') return;
                setConfirming('');
                setActionError('');
                focusAfterRender(`actions:${teammate.username}`);
              }}>Cancel</button>
            </div>
          </div>}
          {teammate.enabled && removing && <div className="teammates-confirm" role="group" aria-label={`Remove ${teammate.name}`}>
            <p>Remove <bdi>{teammate.name}</bdi>? They will be signed out and cannot sign in again. Their past tickets keep their name.{openLinksOf(teammate) > 0 && ` ${openLinks(openLinksOf(teammate))} they made will stop working.`}</p>
            <div className="actions">
              <button type="button" className="danger" ref={at('confirm')} aria-disabled={busy !== ''} onClick={() => { if (busy === '') void remove(teammate); }}>{inProgress && busy.startsWith('remove:') ? 'Removing...' : <>Remove <bdi>{teammate.name}</bdi></>}</button>
              <button type="button" className="secondary" aria-disabled={busy !== ''} onClick={() => {
                if (busy !== '') return;
                setConfirming('');
                focusAfterRender(`actions:${teammate.username}`);
              }}>Keep teammate</button>
            </div>
          </div>}
          {issued?.kind === 'reset' && issued.username === teammate.username && issuedPanel('reset')}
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
          <button type="button" className="github-danger" aria-disabled={busy !== ''} aria-label={`Revoke invite${pending.name ? ` for ${pending.name}` : ''}`} onClick={() => { if (busy === '') void revoke(pending); }}>{busy === `revoke:${pending.id}` ? 'Revoking...' : 'Revoke'}</button>
        </li>)}
      </ul>
    </>}
    {answer('invites')}

  </>;

  const settings = manage && !member && <>
    {invites !== null && <div className="member-invites">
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
    {teamName !== undefined && <NameForm name={teamName} csrf={csrf} saved={setTeamName} id="team-name" label={<label htmlFor="team-name">Team name (optional)</label>} path={`${base}/team-name`} action="Save team name" done="Team name saved." failure="The team name was not saved. Try again."/>}
  </>;

  return <Page id="teammates" title="Teammates" className="settings-page agents-page teammates-page" tools={member ? inviteButton : <button className="page-create" onClick={() => { location.hash = newAgent; }}>New agent</button>}
    back={<IconLink className="settings-back" icon="back" label={member ? 'Back to the Board' : 'Back to Settings'} href={member ? '#workbench' : '#settings'}/>}>
    {failure && <ListError message={failure} retry={() => { if (loadError) reload(); if (agentsFailed) void retryAgents(); }}/>}
    <section className="teammates-settings" aria-labelledby="people-heading">
      <div className="people-head"><h2 id="people-heading">People</h2>{!member && inviteButton}</div>
      {(member || hidden || signInOff) && (people.length ? <ul className="teammates-list" aria-label="People">
        {people.map(person => <li key={person.id}>
          <Face className="team-avatar" name={person.name} captioned/>
          <strong><bdi>{person.name}</bdi></strong>
        </li>)}
      </ul> : <p className="muted">{signInOff ? 'Sign-in is off.' : 'No people listed.'}</p>)}
      {refused && <p data-message="note" tabIndex={-1} ref={at('refused')}>The admin turned off invites from members. Any open links you made no longer work.</p>}
      {!readOnly && !hidden && !refused && !teammates && !loadError && <p data-message="note">{loading}...</p>}
      {forms}
      {accounts}
      {settings && <details className="team-options">
        <summary>Team settings</summary>
        {settings}
      </details>}
    </section>
    {children}
  </Page>;
}
