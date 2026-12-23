import { ListError } from './page';
import { Select } from './select';
import { Face } from './face';
import { useEffect, useRef, useState } from 'react';
import { Hint } from './hint';
import { IconButton } from './icons';
import type { FormEvent } from 'react';
import { useAnnounce } from './announcer';
import { NameForm } from './account-name';

type Teammate = { username: string; name: string; principal_id: string; enabled: boolean; must_change_password: boolean; two_step?: boolean; sign_in_providers?: string[]; invited_by?: string };
type Issued = { name: string; username: string; password: string; kind: 'added' | 'reset' };
// Only the admin gets created_by_name, the maker's shown name, and from_member.
type Invite = { id: string; name: string; created_by: string; created_by_name?: string; from_member?: boolean; created_at: string; expires_at: string };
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

function statusOf(teammate: Teammate): { state: 'active' | 'choose' | 'removed'; words: string } {
  if (!teammate.enabled) return { state: 'removed', words: 'Removed' };
  return teammate.must_change_password ? { state: 'choose', words: 'Must choose a password' } : { state: 'active', words: 'Active' };
}

// TeammatesSettings lets the operator invite, add, reset and remove teammate accounts. The card is hidden on servers without teammates.
// A member the admin lets invite people gets only the invite form and their own open invites.
export function TeammatesSettings({ csrf, member = false }: { csrf: string; member?: boolean }) {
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

  const loadFailure = `Factory could not load ${member ? 'your invites' : 'teammates'}. Check your connection.`;
  useEffect(() => {
    const controller = new AbortController();
    const load = async () => {
      try {
        const read = async (path: string) => {
          const response = await fetch(path, { credentials: 'same-origin', cache: 'no-store', signal: controller.signal });
          return { status: response.status, ok: response.ok, value: await response.json().catch(() => ({})) };
        };
        // A server without teammate accounts has no such route, so the card does not appear.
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
  }, [csrf, attempt, member, loadFailure]);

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
    setNotice(`${teammate.name} was removed. Their requests keep their name.`);
  });

  const resetTwoStep = (teammate: Teammate) => run(`two-step:${teammate.username}`, async () => {
    await call(csrf, '/two-step/reset', 'POST', { username: teammate.username });
    setConfirming('');
    focusAfterRender('notice');
    setNotice(`Two-step sign-in is off for ${teammate.name}. They can sign in with their password and turn it on again.`);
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
    setNotice(`The invite${pending.name ? ` for ${pending.name}` : ''} was revoked. Its link no longer works.`);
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

  const copy = (text: string, what: string) => {
    void navigator.clipboard?.writeText(text).then(
      () => setCopied(true),
      () => setActionError(`Copy did not work. Select the ${what} and copy it by hand.`),
    );
  };

  // A notice gets focus when it appears, so it is read without an announcement.
  useAnnounce(loadError, 'assertive');
  const loading = member ? 'Loading your invites' : 'Loading teammates';
  useAnnounce(!teammates && !loadError && !hidden && !refused && loading, 'polite', 1000);
  useAnnounce(actionError, 'assertive');
  useAnnounce(inviteError, 'assertive');
  useAnnounce(formError, 'assertive');
  if (hidden) return <p>Teammate accounts aren't available on this server.</p>;
  if (refused) return <p className="narrow" data-message="note" tabIndex={-1} ref={at('refused')}>The admin turned off invites from members. Any open links you made no longer work.</p>;
  if (loadError && !teammates) return <ListError message={loadError} retry={reload}/>;

  return <section className="panel narrow github-settings teammates-settings" data-member={member || undefined} aria-labelledby="settings-title">
    {teamName !== undefined && <NameForm name={teamName} csrf={csrf} saved={setTeamName} id="team-name" label={<div className="label-hint"><label htmlFor="team-name">Team name (optional)</label><Hint id="team-name-hint" label="About the team name">People you invite see this name on their invite page.</Hint></div>} path={`${base}/team-name`} action="Save team name" done="Team name saved." failure="The team name was not saved. Try again."/>}
    {!member && <p>Teammates can send requests but can't change settings.</p>}
    {loopback && <div className="teammates-reach label-hint" role="note">Teammates can't connect here, so ask whoever set up Factory for a shared address.</div>}

    {loadError && <ListError message={loadError} retry={reload}/>}
    {!teammates && !loadError && <p data-message="note">{loading}...</p>}

    {issued && <section className="teammates-issued" role="region" tabIndex={-1} ref={at('issued')} aria-labelledby="teammates-issued-title">
      <h2 id="teammates-issued-title">{issued.kind === 'added' ? `${issued.name} was added` : `New starting password for ${issued.name}`}</h2>
      <p>Sign in as <code>{issued.username}</code> with this starting password:</p>
      <div className="teammates-password"><code>{issued.password}</code><button type="button" className="secondary" onClick={() => copy(issued.password, 'password')}>{copied ? 'Copied' : 'Copy'}</button></div>
      <p className="teammates-copy-now"><strong>Copy it now. It won't be shown again.</strong></p>
      <p className="teammates-pass-on">Pass this on privately, in person or in a message only {issued.name} will read. {issued.name} must choose a new password at first sign-in. When you select Done, the password is gone from this page.</p>
      <div className="actions"><button type="button" onClick={() => { setIssued(null); setCopied(false); focusAfterRender(issued.kind === 'reset' && invites !== null ? 'invite-name' : 'name'); }}>Done, I have passed it on</button></div>
    </section>}

    {link && <section className="teammates-issued teammates-link" role="region" tabIndex={-1} ref={at('link')} aria-labelledby="teammates-link-title">
      <h2 id="teammates-link-title">{link.name ? `Invite link for ${link.name}` : 'Invite link ready'}</h2>
      <p>Send this link to {link.name || 'your teammate'}. It works once, until {when(link.expiresAt)}.</p>
      <div className="teammates-password"><code>{link.url}</code><button type="button" className="secondary" onClick={() => copy(link.url, 'link')}>{copied ? 'Copied' : 'Copy link'}</button></div>
      <p className="teammates-link-once" role="note"><strong>Copy it now. It won't be shown again.</strong></p>
      <p className="teammates-pass-on">Anyone with the link can join, so send it privately, in a message only {link.name || 'your teammate'} will read. You can revoke it below until it is used.</p>
      <div className="actions"><button type="button" onClick={() => { setLink(null); setCopied(false); focusAfterRender('invite-name'); }}>Done, I have sent it</button></div>
    </section>}

    {!member && teammates && teammates.length === 0 && <p className="muted">No teammates yet. Invite one below.</p>}
    {teammates && teammates.length > 0 && <ul className="github-repositories teammates-list">
      {teammates.map((teammate) => {
        const removing = confirming === `remove:${teammate.username}`;
        const resettingTwoStep = confirming === `two-step:${teammate.username}`;
        const inProgress = busy.endsWith(`:${teammate.username}`);
        const status = statusOf(teammate);
        return <li key={teammate.username}>
          <Face className="team-avatar" name={teammate.name} captioned/>
          <div className="teammate-identity"><strong>{teammate.name}</strong> {teammate.username !== teammate.name && <code className="muted">{teammate.username}</code>} {status.state !== 'active' && <span className="teammate-status" data-state={status.state}>{status.words}</span>}{teammate.enabled && teammate.two_step && <span className="teammate-status" data-state="two-step">Two-step sign-in on</span>}{teammate.enabled && (teammate.sign_in_providers ?? []).map((provider) => <span key={provider} className="teammate-status" data-state="provider">{provider === 'github' ? 'GitHub' : provider === 'google' ? 'Google' : provider}</span>)}{teammate.invited_by && <span className="teammate-invited-by muted">Invited by {teammate.invited_by}</span>}</div>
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
            <p>Reset two-step sign-in for {teammate.name}? Do this only when you are sure it is them, for example if they lost their phone. They will be signed out, their password alone will sign them in, and their recovery codes stop working.</p>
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
            <p>Remove {teammate.name}? They will be signed out and cannot sign in again. Their past requests keep their name.{openLinksOf(teammate) > 0 && ` ${openLinks(openLinksOf(teammate))} they made will stop working.`}</p>
            <div className="actions">
              <button type="button" className="danger" ref={at('confirm')} aria-disabled={busy !== ''} onClick={() => { if (busy === '') void remove(teammate); }}>{inProgress && busy.startsWith('remove:') ? 'Removing...' : `Remove ${teammate.name}`}</button>
              <button type="button" className="secondary" aria-disabled={busy !== ''} onClick={() => {
                if (busy !== '') return;
                setConfirming('');
                focusAfterRender(`actions:${teammate.username}`);
              }}>Keep teammate</button>
            </div>
          </div>}
        </li>;
      })}
    </ul>}

    {notice && <p data-message="note" className="muted" tabIndex={-1} ref={at('notice')}>{notice}</p>}
    {actionError && !confirming.startsWith('two-step:') && <p className="github-field-error" data-message="error">{actionError}</p>}

    {invites !== null && <div className="teammates-invite-box">
    {member && invites && invites.length >= memberInviteLimit ? <p className="muted" tabIndex={-1} ref={at('invite-name')}>You have {memberInviteLimit} open invites, the most you can have. Revoke one to make another.</p>
    : <form className="github-form teammates-form teammates-invite-form" onSubmit={invite} noValidate>
      {!member && <div className="label-hint"><h2 className="github-subheading">Invite a teammate</h2><Hint id="invite-link-info" label="About invite links">A one-time link lets a teammate choose a username and password. You never see their password.</Hint></div>}
      <div className="label-hint"><label htmlFor="invite-name">Their name (optional)</label><Hint id="invite-name-hint" label="About display names">Shown on the team board. They can change it when they join. Without a name, their username is used.</Hint></div>
      <input id="invite-name" ref={at('invite-name')} value={inviteName} onChange={(event) => setInviteName(event.target.value)} autoComplete="off" maxLength={200} readOnly={busy !== ''} aria-describedby="invite-name-hint"/>

      <label htmlFor="invite-days">Link works for</label>
      <Select listboxLabel="Link works for" id="invite-days" value={days} onChange={(event) => setDays(Number(event.target.value))} disabled={busy !== ''}>
        {inviteDays.filter((count) => !member || count <= memberInviteDays).map((count) => <option key={count} value={count}>{count === 1 ? '1 day' : `${count} days`}</option>)}
      </Select>
      {inviteError && <p className="github-field-error" data-message="error">{inviteError}</p>}
      <div className="actions"><button type="submit" aria-describedby={member ? undefined : 'invite-link-info'} aria-disabled={busy !== ''}>{busy === 'invite' ? 'Creating link...' : 'Create invite link'}</button></div>
    </form>}

    {invites && invites.length > 0 && <>
      <h2 className="github-subheading teammates-invites-title" id="teammates-invites-title">{member ? 'Your open invites' : 'Pending invites'}</h2>
      <ul className="github-repositories teammates-list teammates-invites" aria-labelledby="teammates-invites-title">
        {invites.map((pending) => <li key={pending.id} className="teammates-invite-row">
          <div className="teammates-invite-identity">
            <strong>{pending.name || 'Unnamed invite'}</strong>
            <span className="muted">{membersCanInvite && pending.created_by_name && `From ${pending.created_by_name} · `}Expires {when(pending.expires_at)}</span>
          </div>
          <button type="button" className="github-danger" aria-disabled={busy !== ''} aria-label={`Revoke invite${pending.name ? ` for ${pending.name}` : ''}`} onClick={() => { if (busy === '') void revoke(pending); }}>{busy === `revoke:${pending.id}` ? 'Revoking...' : 'Revoke'}</button>
        </li>)}
      </ul>
    </>}

    {!member && teammates && <div className="member-invites">
      <label className="issue-intake-toggle">
        <input type="checkbox" role="switch" className="issue-intake-switch" ref={at('member-invites')} checked={membersCanInvite} aria-disabled={busy !== ''} aria-describedby="member-invites-about"
          onChange={(event) => { if (busy === '' && confirming !== 'member-invites') void switchMemberInvites(event.target.checked); }}/>
        Members can invite people
      </label>
      <p className="muted" id="member-invites-about">Up to {memberInviteLimit} open links each, for up to {memberInviteDays} days. They add members, never admins.</p>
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
    </div>}
    </div>}

    {!member && <details className="starting-password" open={invites === null}>
      <summary>{invites === null ? 'Add a teammate' : 'Add with a starting password'}</summary>
      <form className="github-form teammates-form" onSubmit={add} noValidate>
        {invites !== null && <p className="muted">Or create the account yourself and pass on a starting password. The teammate chooses their own password at first sign-in.</p>}
        <label htmlFor="teammate-name">Name</label>
        <input id="teammate-name" ref={at('name')} value={name} onChange={(event) => setName(event.target.value)} autoComplete="off" maxLength={200} readOnly={busy !== ''}/>
        <div className="label-hint"><label htmlFor="teammate-username">Username to sign in with</label><Hint id="teammate-username-hint" label="Username rules">Letters, numbers, dashes or underscores, starting with a letter or number. Up to 64 characters.</Hint></div>
        <input id="teammate-username" ref={at('username')} value={username} onChange={(event) => setUsername(event.target.value)} autoComplete="off" spellCheck={false} maxLength={200} readOnly={busy !== ''} aria-describedby="teammate-username-hint"/>

        {formError && <p className="github-field-error" data-message="error">{formError}</p>}
        <div className="actions"><button type="submit" className={invites === null ? undefined : 'secondary'} aria-disabled={busy !== ''}>{busy === 'add' ? 'Adding...' : 'Add teammate'}</button></div>
      </form>
    </details>}
  </section>;
}
