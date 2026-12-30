import { useEffect, useState } from 'react';
import { threadAgentLabel } from './agent-field';
import { useClockWords } from './card-clock';
import { date } from './dates';
import { Comma } from './details';
import { Face } from './face';
import { readNotebooksOnce, type PageList } from './notebook-api';
import { notebookHref } from './notebook-links';
import { leftNoteSaved } from './live/leaving';
import { requestStatus, StatusChip } from './status';
import { updatedAgo } from './dates';
import { threadLabel, type Thread } from './thread-card';

type ChangedNotebook = { name: string; title: string; updated: string };
type Work = { notebooks: ChangedNotebook[]; requests: Thread[] };

const shown = 3;
// Each notebook's change time comes from its own page list, so only this many notebooks are asked, within one wait.
// The weekly digest asks as many notebooks, for as long.
const notebooksAsked = 20;
const waitMs = 3000;

async function read<T>(path: string, signal: AbortSignal): Promise<T> {
  const response = await fetch(`/ui/api/v1${path}`, { credentials: 'same-origin', cache: 'no-store', signal });
  if (!response.ok) throw new Error('This list could not be read.');
  return await response.json() as T;
}

// recentNotebooks returns the notebooks whose pages changed last. A notebook that has no pages or cannot be read is left out.
// A note just left is saved first, so its change counts.
async function recentNotebooks(signal: AbortSignal): Promise<ChangedNotebook[]> {
  await leftNoteSaved();
  const notebooks = (await readNotebooksOnce(signal)).slice(0, notebooksAsked);
  const changed = await Promise.all(notebooks.map(async ({ name, title }) => {
    const pages = await read<PageList>(`/folder/notebooks/${encodeURIComponent(name)}/pages`, signal).then((list) => list.pages, () => []);
    const updated = pages.map((page) => page.updated_at).sort((a, b) => Date.parse(b) - Date.parse(a))[0];
    return updated ? [{ name, title: title || name, updated }] : [];
  }));
  const recent = changed.flat().sort((a, b) => Date.parse(b.updated) - Date.parse(a.updated)).slice(0, shown);
  return recent.map(item => recent.some(other => other.name !== item.name && other.title === item.title)
    ? { ...item, title: item.name + ' · ' + item.title } : item);
}

// othersRequests returns the newest unfinished requests of other people, from the list behind Everyone.
async function othersRequests(signal: AbortSignal): Promise<Thread[]> {
  const { threads } = await read<{ threads?: Thread[] }>('/threads?scope=project', signal);
  return (threads ?? []).filter((thread) => thread.mine === false && !thread.completed_at).slice(0, shown);
}

// TeamWork shows a member with no requests of their own what the team is doing. It reads once and shows both groups
// together. A list that fails or is empty is left out without a message.
export function TeamWork() {
  const [work, setWork] = useState<Work>({ notebooks: [], requests: [] });
  useEffect(() => {
    const controller = new AbortController();
    const timer = window.setTimeout(() => controller.abort(), waitMs);
    let active = true;
    void Promise.all([
      recentNotebooks(controller.signal).catch(() => []),
      othersRequests(controller.signal).catch(() => []),
    ]).then(([notebooks, requests]) => {
      window.clearTimeout(timer);
      if (active) setWork({ notebooks, requests });
    });
    return () => { active = false; window.clearTimeout(timer); controller.abort(); };
  }, []);
  if (!work.notebooks.length && !work.requests.length) return null;
  return <section className="team-work" aria-labelledby="team-work-title">
    <h2 id="team-work-title">Your team is working on</h2>
    {work.notebooks.length > 0 && <>
      <h3 id="team-work-notebooks">Notes</h3>
      <ul className="notebook-list" aria-labelledby="team-work-notebooks">
        {work.notebooks.map((notebook) => <li key={notebook.name}><a className="notebook-link" href={notebookHref(notebook.name)}>
          <span className="team-work-name two-lines" title={notebook.title}>{notebook.title}<Comma/></span>
          <Changed at={notebook.updated}/>
        </a></li>)}
      </ul>
    </>}
    {work.requests.length > 0 && <>
      <h3 id="team-work-requests">Latest tickets</h3>
      <ul className="notebook-list" aria-labelledby="team-work-requests">
        {work.requests.map((thread) => {
          const who = requestPerson(thread);
          return <li key={thread.id}><a className="notebook-link" href={`#request/${encodeURIComponent(thread.id)}`}>
            <span className="team-work-name two-lines" title={threadLabel(thread)}>{threadLabel(thread)}<Comma/></span>
            <span><StatusChip status={requestStatus(thread)}/>{who && <Comma/>}</span>
            {who && <span className="team-work-person">
              <Face name={who} agent={!thread.owner}/>
              <span className="two-lines" title={who} aria-hidden="true">{who}</span>
            </span>}
          </a></li>;
        })}
      </ul>
    </>}
  </section>;
}

function Changed({ at }: { at: string }) {
  const ago = useClockWords(() => updatedAgo(new Date(at)));
  return <time className="muted" dateTime={at} title={`Changed ${date(at)}`}>{ago}</time>;
}

// requestPerson names the person assigned to the request, or else the agent that ran it.
function requestPerson(thread: Thread) {
  return thread.owner ? thread.owner_name || thread.owner : threadAgentLabel(undefined, thread);
}
