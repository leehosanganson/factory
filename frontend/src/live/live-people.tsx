import { Fragment, useEffect, useLayoutEffect, useRef, useState, useSyncExternalStore, type ReactNode, type RefObject } from 'react';
import { flushSync } from 'react-dom';
import { Icon } from '../icons';
import { announce, useAnnounce } from '../announcer';
import { date, shortAgo } from '../dates';
import type { User } from './contract';
import type { Decision, FinishedDelegation, LivePeople, LiveSession } from './session';
import { CardPopover, moveFocus } from '../card-popover';
import { Face } from '../face';
import { plainInline } from '../markdown';
import { statusEntry } from '../status';
import { outdatedWords, whoLabel, type SuggestionSpot } from './tracked';

// Who is on a live page and what they suggest: the faces in the page header, the line for an agent at work, the bar
// for the suggestions waiting, and the Keep and Drop offer for one suggestion.

const noSubscribe = () => () => {};

// useLivePeople follows a live session's people, agents and suggestions, or answers null without one.
export function useLivePeople(session: LiveSession | null): LivePeople | null {
  return useSyncExternalStore(session ? session.subscribePeople : noSubscribe, () => session?.getPeople() ?? null);
}

// The page header shows at most this many faces, and a phone one; the rest are counted.
const facesShown = 3;
const facesShownPhone = 1;

// id is the person's tab or the agent's work, and place the heading it is under; see LivePeople. An agent has activity.
type ShownFace = { key: string; id: string; user: User; colorClass?: string; activity?: string; queued?: boolean; place: string | null };

// shownFaces lists each person once, however many tabs they have, and then each agent at work. A tab with a place comes
// before their other ones. People come first, so a phone's one face is a person's when a person is here.
function shownFaces(people: LivePeople): ShownFace[] {
  const agents = new Map<string, ShownFace>();
  for (const { id, agent, activity, queued, place } of people.agents) {
    if (!agents.has(agent.id)) agents.set(agent.id, { key: `a-${id}`, id, user: agent, activity, queued, place: place && plainInline(place) });
  }
  const others = new Map<string, ShownFace>();
  for (const { clientID, user, colorClass, place } of people.people) {
    const known = others.get(user.id);
    if (agents.has(user.id) || (known && (known.place !== null || place === null))) continue;
    others.set(user.id, { key: clientID, id: clientID, user, colorClass, place: place && plainInline(place) });
  }
  return [...others.values(), ...agents.values()];
}

const PageFace = ({ face }: { face: ShownFace }) => <Face name={face.user.name} agent={face.user.kind === 'agent'} mood={face.activity && !face.queued ? 'working' : 'idle'} className={`live-face ${face.colorClass ?? ''}`} captioned/>;

// LivePeopleStack shows the others on the page in its header, and opens a list that says where each one is. Choosing a
// name scrolls there. A phone shows one face and counts the rest, so the title keeps its room.
export function LivePeopleStack({ session, people }: { session: LiveSession; people: LivePeople }) {
  const [open, setOpen] = useState(false);
  // placed is true once the places are being read, so the list opens with its rows ready to choose.
  const [placed, setPlaced] = useState(false);
  const button = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    if (!open) return;
    const stop = session.watchPlaces();
    setPlaced(true);
    return () => { stop(); setPlaced(false); };
  }, [session, open]);
  const faces = shownFaces(people);
  if (!faces.length) {
    // The list closes when the last one leaves, so it does not open by itself when someone comes back.
    if (open) setOpen(false);
    return null;
  }
  const wide = faces.length > facesShown ? facesShown - 1 : faces.length;
  const narrow = faces.length > facesShownPhone + 1 ? facesShownPhone : faces.length;
  function show(face: ShownFace) {
    setOpen(false);
    if (session.showPlace(face.id)) announce(`Showing where ${face.user.name} is${face.place ? `: ${face.place}` : ''}.`);
  }
  const names = `Who is here: ${faces.map((face) => whoLabel(face.user)).join(', ')}`;
  return <>
    <button ref={button} type="button" className="live-roster" aria-haspopup="dialog" aria-expanded={open} aria-label={names} title={names} onClick={() => setOpen(!open)}>
      {/* A face is shown at both widths, at the wide width only (and counted on a phone), or only counted. */}
      {faces.slice(0, wide).map((face, index) => <span key={face.key} className={index >= narrow ? 'live-people-wide' : undefined}><PageFace face={face}/></span>)}
      {wide < faces.length && <span className={narrow < wide ? 'live-face live-face-more live-people-wide' : 'live-face live-face-more'}>+{faces.length - wide}</span>}
      {narrow < wide && <span className="live-face live-face-more live-people-narrow">+{faces.length - narrow}</span>}
      <Icon name="chevronDown"/>
    </button>
    {open && placed && <CardPopover label="Who is here" anchor={() => button.current} returnFocus={() => button.current} onClose={() => setOpen(false)}>
      <Roster faces={faces} show={show}/>
    </CardPopover>}
  </>;
}

// Roster is the open list. A row can be chosen when its place is known; an agent's row ends with its status mark.
function Roster({ faces, show }: { faces: ShownFace[]; show: (face: ShownFace) => void }) {
  const list = useRef<HTMLUListElement>(null);
  // Someone who leaves takes their row away; the keyboard goes on from the first row that is left.
  useEffect(() => {
    if (!document.activeElement || document.activeElement === document.body) list.current?.querySelector('button')?.focus({ preventScroll: true });
  }, [faces]);
  return <ul ref={list} className="live-roster-names" aria-label="Who is here" onKeyDown={(event) => moveFocus(event, 'button')}>
    {faces.map((face) => {
      const status = statusEntry(face.queued ? 'queued' : 'working');
      const row = <>
        <PageFace face={face}/>
        <span className="live-roster-who"><span className="live-roster-name">{whoLabel(face.user)}</span>{face.place && <> <span className="live-roster-place">in {face.place}</span></>}</span>
        {face.activity && <span className="row-mark" data-tone={status.tone} role="img" aria-label={face.activity} title={face.activity}><Icon name={status.icon}/></span>}
      </>;
      return <li key={face.key}>{face.place === null ? <span className="live-roster-row">{row}</span>
        : <button type="button" className="live-roster-row" onClick={() => show(face)}>{row}</button>}</li>;
    })}
  </ul>;
}

// withOpenSuggestions is true for finished work whose suggestions are still waiting. The suggestion bar shows it, so
// its count is said once.
function withOpenSuggestions(done: FinishedDelegation, people: LivePeople): boolean {
  return done.status === 'done' && people.suggestions.some((suggestion) => done.suggestionIDs.includes(suggestion.id));
}

// noteOf is what the server says about an agent's work beside how many suggestions it made, which the page counts.
const noteOf = (done: FinishedDelegation) => done.message.replace(/^(One change|\d+ changes) to review\.\s*/, '');

// firstWords is the start of a text as a reader sees it, cut to whole words.
function firstWords(text: string): string {
  const words = [...plainInline(text).replace(/\s+/g, ' ').trim()];
  return words.length > 40 ? `${words.slice(0, 40).join('').replace(/\s+\S*$/, '')}…` : words.join('');
}

// toldApart ends the names of work whose agent has more than one on the page: the part it was asked about, or its
// instruction when another has the same part.
function toldApart(done: FinishedDelegation, shown: FinishedDelegation[]): string {
  const others = shown.filter((other) => other.id !== done.id && other.agent.name === done.agent.name);
  if (!others.length) return '';
  const part = firstWords(done.about);
  return `: “${part && others.every((other) => firstWords(other.about) !== part) ? part : firstWords(done.instruction)}”`;
}

// Replies is the finished work the page shows, who its one reply box is for, and the text typed for each work. apart is
// the end of a work's names; see toldApart.
export type Replies = { shown: FinishedDelegation[]; apart: (done: FinishedDelegation) => string; to: string; draft: (id: string) => string; write: (id: string, text: string) => void; stay: (id: string) => void; open: (id: string) => void; close: () => void };

// settled is true for work with nothing left for the person: every suggestion is kept or dropped, the server said
// nothing else, and no reply is typed for it. Such work leaves the page by itself.
const settled = (done: FinishedDelegation, people: LivePeople, draft = '') =>
  done.status === 'done' && done.suggestionIDs.length > 0 && !withOpenSuggestions(done, people) && !noteOf(done) && !draft.trim();

// useReplies gives the page's one reply box to the newest work whose suggestions wait. It stays with work the person
// chose or is writing to, so a result that arrives meanwhile never moves their text, until that work leaves the page.
export function useReplies(people: LivePeople | null): Replies {
  const [chosen, setChosen] = useState('');
  const [drafts, setDrafts] = useState<Record<string, string>>({});
  const shown = (people?.finished ?? []).filter((done) => !settled(done, people!, drafts[done.id]));
  const newest = shown.filter((done) => withOpenSuggestions(done, people!)).at(-1)?.id ?? '';
  // An empty box gives way to newer work, unless the person is in it.
  useEffect(() => {
    setChosen((id) => (drafts[id]?.trim() || document.activeElement?.id === `live-reply-${id}` ? id : ''));
    // Only newer work moves an empty box, never typing in it.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [newest]);
  return {
    shown,
    apart: (done) => toldApart(done, shown),
    to: shown.some((done) => done.id === chosen) ? chosen : newest,
    draft: (id) => drafts[id] ?? '',
    write: (id, text) => setDrafts((all) => ({ ...all, [id]: text })),
    stay: setChosen,
    open: (id) => {
      flushSync(() => setChosen(id));
      document.getElementById(`live-reply-${id}`)?.focus();
    },
    close: () => setChosen(''),
  };
}

// Reply is the reply box for an agent's finished work.
type Reply = (done: FinishedDelegation) => ReactNode;

// LiveAgents says what each agent working on the page is doing now, in its own words and about which text, with
// Cancel for people who can edit. Nothing is typed for it: its changes arrive as suggestions when it finishes, and the
// suggestion bar takes over. Work that ended without suggestions shows why on one line until it is dismissed, and its
// reply box opens from there.
export function LiveAgents({ session, people, replies, reply }: { session: LiveSession; people: LivePeople; replies: Replies; reply: Reply }) {
  const [stopping, setStopping] = useState('');
  const [error, setError] = useState('');
  const latest = people.finished[people.finished.length - 1];
  useAnnounce(latest && replies.shown.includes(latest) ? `${latest.agent.name}: ${outcomeWords(latest, people)}` : '');
  useAnnounce(error, 'assertive');
  const ended = replies.shown.filter((done) => !withOpenSuggestions(done, people));
  if (!people.agents.length && !ended.length && !error) return null;
  async function cancel(id: string) {
    setStopping(id);
    setError(await session.cancelDelegation(id));
    setStopping('');
  }
  return (
    <div className="live-agent-area">
      <div className="live-agent-rows">
        {people.agents.length > 0 && <ul className="live-agents is-working" aria-label="Agents at work">
          {people.agents.map((agent) => (
            <li key={agent.id}>
              <Face name={agent.agent.name} agent={agent.agent.kind === 'agent'} mood="working" className="live-face" captioned/>
              <span className="live-agent-name">{agent.agent.name}</span>
              <span className="live-agent-activity"><span className="live-agent-words">{agent.activity}{agent.about && <span className="live-agent-about"> on “{agent.about}”</span>}</span></span>
              {people.canEdit && <span className="live-agent-tools">
                <button type="button" className="live-ghost" disabled={stopping === agent.id} aria-label={`Cancel ${agent.agent.name}'s work`} onClick={() => void cancel(agent.id)}>Cancel</button>
              </span>}
            </li>
          ))}
        </ul>}
        {ended.length > 0 && <ul className="live-agents" aria-label="Agent results">
          {ended.map((done) => (
            <li key={done.id} data-status={done.status}>
              <Face name={done.agent.name} agent={done.agent.kind === 'agent'} className="live-face" captioned/>
              <span className="live-agent-name">{done.agent.name}</span>
              <span className="live-agent-activity"><span className="live-agent-words">{outcomeWords(done, people)}</span></span>
              <span className="live-agent-tools">
                {people.canEdit && <button type="button" className="live-ghost live-agent-icon" aria-label={replyWords(done, replies)} title={replyWords(done, replies)} aria-expanded={replies.to === done.id}
                  onClick={() => (replies.to === done.id ? replies.close() : replies.open(done.id))}><Icon name="reply" /></button>}
                <Dismiss done={done} apart={replies.apart(done)} session={session} />
              </span>
              {people.canEdit && replies.to === done.id && reply(done)}
            </li>
          ))}
        </ul>}
        {error && <p data-message="error" className="notebook-error">{error}</p>}
      </div>
    </div>
  );
}

const replyWords = (done: FinishedDelegation, replies: Replies) => `Tell ${done.agent.name} what to change${replies.apart(done)}`;

function Dismiss({ done, apart, session }: { done: FinishedDelegation; apart: string; session: LiveSession }) {
  return <button type="button" className="live-ghost live-agent-icon" aria-label={`Dismiss ${done.agent.name}'s result${apart}`} title={`Dismiss${apart}`} onClick={() => session.dismissDelegation(done.id)}><Icon name="close" /></button>;
}

// outcomeWords says how an agent's work ended: the suggestions it made, the server's line in short when it made none, or why it
// stopped.
function outcomeWords(done: FinishedDelegation, people: LivePeople): string {
  if (done.status === 'cancelled') return 'Cancelled';
  if (done.status === 'failed') return done.activity || "The agent couldn't finish this";
  if (!done.suggestionIDs.length) return done.message.replace(/^No changes: the agent left the page as it was\./, 'No changes.') || 'Done, with no changes';
  return withOpenSuggestions(done, people) ? count(done.suggestionIDs.length) : noteOf(done) || 'All decided';
}

const count = (n: number) => `${n} ${n === 1 ? 'suggestion' : 'suggestions'}`;

// SuggestionBar counts the suggestions waiting, and the outdated ones among them, and offers Keep all (the ones that can
// still be kept) and Drop all, for exactly the ones it shows.
// Finished agent work whose suggestions are waiting has the one reply box under the bar; the faces of the other agents
// beside it move the box to their work.
export function SuggestionBar({ session, people, replies, reply, reviewOne }: { reviewOne: RefObject<HTMLButtonElement | null>; session: LiveSession; people: LivePeople; replies: Replies; reply: Reply }) {
  useAnnounce(people.error, 'assertive');
  const shown = people.suggestions;
  // The place of the change last offered: once it is decided, the one after it has that place.
  const place = useRef(0);
  const index = shown.findIndex((suggestion) => suggestion.id === people.active);
  useEffect(() => { if (index >= 0) place.current = index; }, [index]);
  if (!shown.length && !people.error) return null;
  const authors = [...new Set(shown.map((suggestion) => suggestion.author.name))];
  const outdated = shown.filter((suggestion) => suggestion.outdated).length;
  // While one change is offered, the bar says which one it is.
  const counted = (index >= 0 && shown.length > 1 ? `${index + 1} of ` : '') + count(shown.length);
  const words = (authors.length === 1 ? `${counted} from ${authors[0]}` : counted) + (outdated ? ` · ${outdated} outdated` : '');
  const author = shown[0]?.author;
  const oldest = shown.map((suggestion) => suggestion.createdAt).sort()[0];
  const waiting = people.canEdit ? people.finished.filter((done) => withOpenSuggestions(done, people)) : [];
  const answering = waiting.find((done) => done.id === replies.to);
  const keepable = shown.filter((suggestion) => !suggestion.outdated).map((suggestion) => suggestion.id);
  return (
    <section className="live-suggest-bar" aria-label="Suggestions">
      {shown.length > 0 && <>
        <p className="live-suggest-count">{author && authors.length === 1 && <Face name={author.name} agent={author.kind === 'agent'} className="live-face" captioned/>}<span>{words}</span>{oldest && <When at={oldest} />}</p>
        <div className="live-suggest-actions">
          <button ref={reviewOne} type="button" className="secondary" onClick={() => shown.length && session.showSuggestion(shown[(index >= 0 ? index + 1 : place.current) % shown.length].id)}>
            {!people.canEdit ? 'Next suggestion' : index >= 0 && shown.length > 1 ? 'Review next' : 'Review one'}
          </button>
          {people.canEdit && <>
            <button type="button" className="live-ghost" disabled={people.busy} onClick={() => void session.decide('drop', shown.map((suggestion) => suggestion.id))}>Drop all</button>
            <button type="button" disabled={people.busy || !keepable.length} onClick={() => void session.decide('keep', keepable)}>Keep all</button>
          </>}
        </div>
      </>}
      {people.error && <p data-message="error" className="notebook-error">{people.error}</p>}
      {waiting.length > 0 && <div className="live-suggest-reply">
        {answering && <Fragment key={answering.id}>{reply(answering)}<Dismiss done={answering} apart={replies.apart(answering)} session={session} /></Fragment>}
        {waiting.filter((done) => done !== answering).map((done) => (
          <button key={done.id} type="button" className="live-ghost live-agent-icon" aria-label={replyWords(done, replies)} title={replyWords(done, replies)} onClick={() => replies.open(done.id)}>
            <Face name={done.agent.name} agent={done.agent.kind === 'agent'} className="live-face" captioned/>
          </button>
        ))}
      </div>}
    </section>
  );
}

// When is how long ago a suggestion was made, with the full time in its tooltip. A new one shows no time.
export function When({ at }: { at: string }) {
  const ago = shortAgo(at);
  return ago === 'now' ? null : <time className="live-suggest-when" dateTime={at} title={date(at)}>{ago}</time>;
}

export type Place = { sheet: true } | { sheet: false; top: number; left: number };

// Use the page margin, never the next line of text. With no margin, use the bottom sheet.
export function placeBeside(spot: SuggestionSpot, box: HTMLElement): Place {
  const gap = 12;
  if (box.closest('.with-preview') || window.innerWidth - box.getBoundingClientRect().right < 240 + 2 * gap) return { sheet: true };
  return { sheet: false, top: Math.round(spot.top), left: box.clientWidth + gap };
}

export const samePlace = (a: Place | null, b: Place | null) =>
  a === b || (!!a && !!b && (a.sheet || b.sheet ? a.sheet === b.sheet : a.top === b.top && a.left === b.left));

// SuggestionPopover offers Keep and Drop for the suggestion under the caret or clicked. It sits right after the editor,
// so Tab from the text reaches it, and Escape goes back to the text.
export function SuggestionPopover({ session, people, container, reviewOne }: { reviewOne: RefObject<HTMLButtonElement | null>; session: LiveSession; people: LivePeople; container: RefObject<HTMLElement | null> }) {
  const suggestion = people.suggestions.find((entry) => entry.id === people.active);
  const ref = useRef<HTMLDivElement>(null);
  const [place, setPlace] = useState<Place | null>(null);
  useAnnounce(suggestion ? `${suggestion.label}.${people.canEdit ? ' Press Tab to keep or drop it.' : ''}` : '');

  const id = suggestion?.id;
  const at = people.activeAt;
  useLayoutEffect(() => {
    if (!id || at < 0 || !container.current) {
      setPlace(null);
      return;
    }
    const measure = () => {
      const box = container.current;
      const spot = box && session.popoverAt(id, box);
      let next: Place | null = null;
      if (box && spot) next = placeBeside(spot, box);
      setPlace((previous) => (samePlace(previous, next) ? previous : next));
    };
    measure();
    window.addEventListener('resize', measure);
    return () => window.removeEventListener('resize', measure);
  }, [session, container, id, at]);

  // The sheet covers the bottom of the screen, so the suggestion is scrolled clear of it.
  const sheet = place?.sheet ?? false;
  useLayoutEffect(() => {
    if (sheet && id) session.revealActive((ref.current?.offsetHeight ?? 0) + 16);
  }, [session, sheet, id]);

  if (!suggestion) return null;
  async function decide(decision: Decision) {
    if (!await session.decide(decision, suggestion!.id)) return;
    session.dismiss();
    if (people.suggestions.length > 1) reviewOne.current?.focus({ preventScroll: true });
  }
  return (
    <div ref={ref} className={`live-suggest-pop${sheet ? ' is-sheet' : ''}`} role="group" aria-label={suggestion.label} data-outdated={suggestion.outdated || undefined}
      style={!place ? { visibility: 'hidden' } : place.sheet ? undefined : { top: place.top, left: place.left }}
      onKeyDown={(event) => {
        if (event.key !== 'Escape') return;
        event.preventDefault();
        session.dismiss();
      }}>
      <p className="live-suggest-by"><Face name={suggestion.author.name} agent={suggestion.author.kind === 'agent'} className="live-face" captioned/><span>{suggestion.author.name}</span><When at={suggestion.createdAt} />{suggestion.outdated && <span className="live-suggest-tag">Outdated</span>}</p>
      {suggestion.outdated && <p className="live-suggest-why">{outdatedWords}. It can only be dropped.</p>}
      {people.canEdit && <div className="live-suggest-pop-actions">
        {!suggestion.outdated && <button type="button" aria-disabled={people.busy} onClick={() => void decide('keep')}>Keep</button>}
        <button type="button" className="secondary" aria-disabled={people.busy} onClick={() => void decide('drop')}>Drop</button>
      </div>}
    </div>
  );
}
