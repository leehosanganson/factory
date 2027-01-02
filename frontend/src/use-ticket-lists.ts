import { useMemo, useRef, useState } from 'react';
import type { Thread } from './thread-card';
import type { SavedFields } from './thread-reads';
import { useLatestCallback } from './use-latest-callback';
import type { SignedIn } from './use-session';
import { useOwnTickets } from './use-own-tickets';
import { useProjectTickets } from './use-project-tickets';

// Loaded history is several reads, so it rests between two refreshes.
const historyRestMs = 3000;

export type TicketLists = ReturnType<typeof useTicketLists>;

// useTicketLists joins the two lists of tickets: a person's own, and everyone's in the projects they may open.
export function useTicketLists(auth: SignedIn) {
  const threadReadOrder = useRef(0);
  const savedFields = useRef<SavedFields>(new Map());
  const order = { threadReadOrder, savedFields };
  const own = useOwnTickets(auth, order);
  const project = useProjectTickets(auth, order);
  const { threads, setThreadReads, threadPaginationRef, threadListRead, refreshThreads } = own;
  const { projectThreads, setProjectThreads, projectPagination, loadProjectThreads } = project;
  const [boardScope, setBoardScope] = useState<'mine' | 'project'>('mine');
  // A submitter's own list and the project list overlap.
  const teamThreads = useMemo(() => {
    const mine = new Set(threads.map(row => row.id));
    return [...threads, ...projectThreads.filter(row => !mine.has(row.id))];
  }, [threads, projectThreads]);
  // historyRest is when loaded history may be read again; Infinity while it is being read.
  const historyRest = useRef(0);
  const historyFailed = useRef(false);
  // imported is set when a project page sends the person to the tickets it just took from GitHub.
  const [imported, setImported] = useState(false);

  const historyOpen = () => !!threadPaginationRef.current.depth || boardScope === 'project' && !!projectPagination.current.depth;
  // readLists reads the loaded lists again: the newest page, or every page once older ones are loaded. It answers false
  // while the list is already being read or loaded history rests, so the caller can ask again.
  const readLists = useLatestCallback(() => {
    if (threadListRead.current || performance.now() < historyRest.current) return false;
    const reads = [refreshThreads('quiet')];
    if (boardScope === 'project') reads.push(loadProjectThreads(false, true));
    historyFailed.current = false;
    if (historyOpen()) {
      historyRest.current = Infinity;
      void Promise.all(reads).then((read) => {
        historyRest.current = performance.now() + historyRestMs;
        historyFailed.current = read.includes(false);
      });
    }
    return true;
  });

  function chooseScope(scope: 'mine' | 'project') {
    setBoardScope(scope);
    if (scope === 'project') void loadProjectThreads(false);
  }

  // dropClosed takes away the tickets of projects that closed and reads the lists again.
  function dropClosed(visible: (row: Thread) => boolean) {
    setThreadReads(rows => rows.filter(row => visible(row.thread)));
    setProjectThreads(rows => rows.filter(visible));
    void refreshThreads();
    if (boardScope === 'project') void loadProjectThreads();
    else {
      // A read started in Everyone before switching to Mine must not restore closed projects.
      project.drop();
    }
  }
  function reset() {
    savedFields.current.clear();
    own.reset();
    project.reset();
    setBoardScope('mine');
  }
  return { own, project, order, teamThreads, boardScope, chooseScope, historyOpen, historyFailed, readLists, imported, setImported, dropClosed, reset };
}
