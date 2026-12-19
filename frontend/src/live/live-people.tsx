import { useLayoutEffect, useRef, useState, useSyncExternalStore, type RefObject } from 'react';
import { Icon } from '../icons';
import { useAnnounce } from '../announcer';
import type { User } from './contract';
import type { Decision, LivePeople, LiveSession } from './session';
import { initial, whoLabel } from './tracked';

// Who is on a live page and what they suggest: the faces in the page header, the line for an agent at work, the bar
// for the suggestions waiting, and the Keep and Drop offer for one suggestion.

const noSubscribe = () => () => {};

// useLivePeople follows a live session's people, agents and suggestions, or answers null without one.
export function useLivePeople(session: LiveSession | null): LivePeople | null {
  return useSyncExternalStore(session ? session.subscribePeople : noSubscribe, () => session?.getPeople() ?? null);
}

function Face({ user, colorClass }: { user: User; colorClass?: string }) {
  return <span className={`live-face${colorClass ? ' ' + colorClass : ''}`} data-kind={user.kind} aria-hidden="true">{initial(user.name)}</span>;
}

// The page header shows at most this many faces; the rest are counted.
const facesShown = 3;

// LivePeopleStack shows the others on the page: each person once, however many tabs they have, and each agent at work.
export function LivePeopleStack({ people }: { people: LivePeople }) {
  const seen = new Set<string>();
  const faces: { key: string; user: User; colorClass?: string; words: string }[] = [];
  for (const agent of people.agents) {
    if (seen.has(agent.agent.id)) continue;
    seen.add(agent.agent.id);
    faces.push({ key: `a-${agent.id}`, user: agent.agent, words: `${whoLabel(agent.agent)}: ${agent.activity}` });
  }
  for (const person of people.people) {
    if (seen.has(person.user.id)) continue;
    seen.add(person.user.id);
    faces.push({ key: person.clientID, user: person.user, colorClass: person.colorClass, words: whoLabel(person.user) });
  }
  if (!faces.length) return null;
  const more = faces.length - facesShown;
  return (
    <ul className="live-people" aria-label="Also on this page">
      {faces.slice(0, more > 0 ? facesShown - 1 : facesShown).map((face) => (
        <li key={face.key} title={face.words}><Face user={face.user} colorClass={face.colorClass} /><span className="sr-only">{face.words}</span></li>
      ))}
      {more > 0 && <li title={faces.slice(facesShown - 1).map((face) => face.user.name).join(', ')}>
        <span className="live-face live-face-more" aria-hidden="true">+{more + 1}</span>
        <span className="sr-only">{faces.slice(facesShown - 1).map((face) => face.words).join(', ')}</span>
      </li>}
    </ul>
  );
}

// LiveAgents says what each agent working on the page is doing now, in its own words. Nothing is typed for it: its
// changes arrive as suggestions when it finishes.
export function LiveAgents({ people }: { people: LivePeople }) {
  if (!people.agents.length) return null;
  return (
    <ul className="live-agents" aria-label="Agents at work">
      {people.agents.map((agent) => (
        <li key={agent.id}>
          <Face user={agent.agent} />
          <span className="live-agent-name">{agent.agent.name}</span>
          <span className="live-agent-activity"><Icon name="progress" />{agent.activity}</span>
        </li>
      ))}
    </ul>
  );
}

const count = (n: number) => `${n} ${n === 1 ? 'suggestion' : 'suggestions'}`;

// SuggestionBar counts the suggestions waiting and offers Keep all and Drop all for exactly the ones it shows.
export function SuggestionBar({ session, people }: { session: LiveSession; people: LivePeople }) {
  useAnnounce(people.error, 'assertive');
  const shown = people.suggestions;
  if (!shown.length && !people.error) return null;
  const authors = [...new Set(shown.map((suggestion) => suggestion.author.name))];
  const words = authors.length === 1 ? `${count(shown.length)} from ${authors[0]}` : count(shown.length);
  const author = shown[0]?.author;
  const keepable = shown.filter((suggestion) => !suggestion.outdated).map((suggestion) => suggestion.id);
  const index = shown.findIndex((suggestion) => suggestion.id === people.active);
  const next = shown[(index + 1) % Math.max(1, shown.length)];
  return (
    <section className="live-suggest-bar" aria-label="Suggestions">
      {shown.length > 0 && <>
        <p className="live-suggest-count">{author && authors.length === 1 && <Face user={author} />}<span>{words}</span></p>
        <div className="live-suggest-actions">
          <button type="button" className="secondary icon-only" aria-label="Next suggestion" title="Next suggestion" onClick={() => next && session.showSuggestion(next.id)}><Icon name="next" /></button>
          {people.canEdit && <>
            <button type="button" className="secondary" disabled={people.busy || !keepable.length} onClick={() => void session.decide('keep', keepable)}><Icon name="check" />Keep all</button>
            <button type="button" className="secondary" disabled={people.busy} onClick={() => void session.decide('drop', shown.map((suggestion) => suggestion.id))}><Icon name="close" />Drop all</button>
          </>}
        </div>
      </>}
      {people.error && <p data-message="error" className="notebook-error">{people.error}</p>}
    </section>
  );
}

// SuggestionPopover offers Keep and Drop for the suggestion under the caret or clicked. It sits right after the editor,
// so Tab from the text reaches it, and Escape goes back to the text.
export function SuggestionPopover({ session, people, container }: { session: LiveSession; people: LivePeople; container: RefObject<HTMLElement | null> }) {
  const suggestion = people.suggestions.find((entry) => entry.id === people.active);
  const ref = useRef<HTMLDivElement>(null);
  const [place, setPlace] = useState<{ top: number; left: number } | null>(null);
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
      if (!box || !spot) {
        setPlace(null);
        return;
      }
      const width = ref.current?.offsetWidth ?? 0;
      const next = { top: Math.round(spot.top), left: Math.round(Math.max(0, Math.min(spot.left, box.clientWidth - width))) };
      setPlace((previous) => (previous && previous.top === next.top && previous.left === next.left ? previous : next));
    };
    measure();
    window.addEventListener('resize', measure);
    return () => window.removeEventListener('resize', measure);
  }, [session, container, id, at]);

  if (!suggestion) return null;
  async function decide(decision: Decision) {
    if (await session.decide(decision, suggestion!.id)) session.focusEditor();
  }
  return (
    <div ref={ref} className="live-suggest-pop" role="group" aria-label={suggestion.label} data-outdated={suggestion.outdated || undefined}
      style={place ? { top: place.top, left: place.left } : { visibility: 'hidden' }}
      onKeyDown={(event) => {
        if (event.key !== 'Escape') return;
        event.preventDefault();
        session.activate(null);
        session.focusEditor();
      }}>
      <p className="live-suggest-by"><Face user={suggestion.author} /><span>{whoLabel(suggestion.author)}</span>{suggestion.outdated && <span className="live-suggest-stale">Text changed</span>}</p>
      {people.canEdit && <div className="live-suggest-pop-actions">
        {!suggestion.outdated && <button type="button" disabled={people.busy} onClick={() => void decide('keep')}><Icon name="check" />Keep</button>}
        <button type="button" className="secondary" disabled={people.busy} onClick={() => void decide('drop')}><Icon name="close" />Drop</button>
      </div>}
    </div>
  );
}
