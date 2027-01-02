import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { follow, ticketNews } from './asset-news';
import { folderAddress } from './route';
import { api } from './api';
import { practiceProject } from './first-request';
import { NotebookError, readNotebooksOnce, type NotebookSummary } from './notebook-api';
import { nameFolders } from './folder-names';
import { projectHref, type StoredProject, type StoredProjects } from './project-groups';
import type { Mark } from './project-pictures';
import { previewLoad, type PreviewCache } from './project-preview';

// A folder is one notebook or code folder. there is false while no Worker reports it.
export type Folder = { alias: string; title: string; notebook: boolean; there: boolean; updated?: string; updatedBy?: string };
// A project is one a person made (stored), or a folder that stands alone and is its own main folder.
export type Project = { main: string; folders: string[]; name: string; href: string; mark: Mark; stored?: StoredProject };
export type ProjectLink = Pick<Project, 'href' | 'name' | 'mark'>;
const noProjects: StoredProject[] = [];
export const byTitle = (a: Folder, b: Folder) => a.title.localeCompare(b.title, undefined, { numeric: true });
const byName = (a: Project, b: Project) => a.name.localeCompare(b.name, undefined, { numeric: true });

export function useTabReturn(active: string) {
  const [version, setVersion] = useState(0);
  useEffect(() => {
    if (!active) return;
    let left: number | undefined;
    const leave = () => { left ??= Date.now(); };
    const resume = () => {
      if (document.hidden || left === undefined) return;
      if (Date.now() - left >= 60000) setVersion(value => value + 1);
      left = undefined;
    };
    const visibility = () => document.hidden ? leave() : resume();
    window.addEventListener('blur', leave);
    window.addEventListener('focus', resume);
    document.addEventListener('visibilitychange', visibility);
    return () => {
      window.removeEventListener('blur', leave);
      window.removeEventListener('focus', resume);
      document.removeEventListener('visibilitychange', visibility);
    };
  }, [active]);
  return version;
}

// useStoredProjects reads the projects people made: at sign-in, when the folders of the session change, on opening a
// project, after a change, and on a project's page also after a minute away. A failed read keeps what was read before.
function useStoredProjects(session: string, active: string, folders: string, version: number) {
  const [groups, setGroups] = useState<StoredProjects & { session: string; active: string; failed: boolean }>();
  const latest = useRef({ session, active });
  const turns = useRef(0);
  const read = useCallback(async () => {
    const turn = ++turns.current;
    const { session, active } = latest.current;
    if (!session) return;
    try {
      const { editable, projects, code } = await api<StoredProjects>('/v1/project-groups', { signal: AbortSignal.timeout(15000) });
      if (turn === turns.current) setGroups({ session, active, editable: editable === true, projects: projects ?? [], code, failed: false });
      return projects;
    } catch {
      if (turn === turns.current) setGroups(old => old?.session === session ? { ...old, active, failed: true } : { session, active, editable: false, projects: [], failed: true });
    }
  }, []);
  useEffect(() => {
    latest.current = { session, active };
    void read();
  }, [session, active, folders, version, read]);
  // signedIn is asked when a late answer comes: is it still the session it was asked in?
  const signedIn = () => latest.current.session === session;
  return { groups: groups?.session === session ? groups : undefined, read, signedIn };
}

// startFolder is where a request begun in a project starts: the folder this person used last there, else the main one, else
// the first. A folder no Worker reports is passed over.
export function startFolder({ main, folders, stored }: Project, folderOf: (alias: string) => Folder, recent: string[]) {
  const there = stored ? folders.filter(alias => folderOf(alias).there) : folders;
  return recent.find(alias => there.includes(alias)) ?? (there.includes(main) ? main : there[0]);
}

export type ProjectDirectory = ReturnType<typeof useProjects>;

// Only session aliases and the projects of the server's answer become destinations. Keep just the open folder during a Worker outage.
export function useProjects(names: string[], folders: string[], session: string, active: string, assets: boolean) {
  const version = useTabReturn(active);
  const [cache, setCache] = useState<PreviewCache>(() => new Map());
  const [lastOpened, setLastOpened] = useState<string>();
  const [last, setLast] = useState<{ session: string; project: Project }>();
  const [attempt, setAttempt] = useState(0);
  const [result, setResult] = useState<{ session: string; list: NotebookSummary[] | null; pending: boolean }>();
  const folderKey = JSON.stringify(folders);
  const hasFolders = folders.length > 0;
  useEffect(() => {
    setCache(new Map());
    setLastOpened(undefined);
    setLast(undefined);
    setResult(undefined);
  }, [session]);
  useEffect(() => {
    if (!session || !hasFolders) return;
    const controller = new AbortController();
    const timer = window.setTimeout(() => controller.abort(), 15000);
    let live = true;
    readNotebooksOnce(controller.signal).catch(() => null).then(list => {
      window.clearTimeout(timer);
      if (live) setResult(old => ({ session, list: list ?? old?.list ?? null, pending: false }));
    });
    return () => { live = false; window.clearTimeout(timer); controller.abort(); };
  }, [session, hasFolders, folderKey, attempt, version]);
  const list = result?.session === session ? result.list : undefined;
  const { groups, read, signedIn } = useStoredProjects(session, active, JSON.stringify(names), version);
  const watchingCode = !!session && (assets || !!active) && !!groups?.code?.length;
  useEffect(() => {
    if (!watchingCode) return;
    const stop = follow(ticketNews, read);
    const timer = window.setInterval(() => { if (!document.hidden) void read(); }, 30_000);
    return () => { stop(); window.clearInterval(timer); };
  }, [watchingCode, read]);
  const stored = groups?.projects;
  const folderOf = useCallback((alias: string): Folder => {
    const notebook = list?.find(item => item.name === alias);
    // Without the notebook list, a folder of the projects folder is tried as a notebook.
    const code = groups?.code?.find(item => item.folder === alias);
    return { alias, updated: code?.updated_at, updatedBy: code?.updated_by, title: notebook?.title || alias, notebook: !!notebook || (!list && folders.includes(alias)), there: names.includes(alias) };
  }, [list, names, folders, groups?.code]);
  // A folder is listed in the project that holds it, or on its own, never twice. Until the first answer nothing is.
  const projects = useMemo((): Project[] => {
    if (!stored) return [];
    const housed = new Set(stored.flatMap(project => project.folders));
    return [...stored.map((project): Project => ({
      main: project.main ?? '', folders: project.folders, name: project.name, href: projectHref(project.id), mark: { id: project.id, picture: project.picture, name: project.name }, stored: project,
    })), ...names.filter(alias => alias !== practiceProject && !housed.has(alias)).map((main): Project => {
      const notebook = list?.find(item => item.name === main);
      return { main, folders: [main], name: notebook?.title || main, href: folderAddress + encodeURIComponent(main), mark: { id: main, notebook: !!notebook } };
    })];
  }, [list, names, stored]);
  const nameOf = useMemo(() => nameFolders(stored ?? [], names, alias => folderOf(alias).title), [stored, names, folderOf]);
  const home = active.startsWith(folderAddress) ? stored?.find(project => project.folders.some(alias => folderAddress + encodeURIComponent(alias) === active)) : undefined;
  useEffect(() => { if (home) window.location.replace(projectHref(home.id)); }, [home]);
  const selected = projects.find(item => item.href === active);
  const current = home ? undefined : selected ?? (last?.session === session && last.project.href === active ? last.project : undefined);
  const missing = !selected && !!current;
  const folder = current && !current.stored && folders.includes(current.main);
  const [checking, setChecking] = useState(false);
  const [probe, setProbe] = useState(0);
  useEffect(() => {
    if (!missing || !current) return;
    const controller = new AbortController();
    const { signal } = controller;
    // For both kinds of folder, list_pages checks CanOpen before contacting the Worker, so pages, or the Worker's
    // 'unsupported' for a code folder, prove access. The session brings the project back soon after.
    const check = async () => {
      if (document.hidden) return;
      try {
        await previewLoad('/' + encodeURIComponent(current.main) + '/pages', signal);
        return;
      } catch (error) {
        if (signal.aborted || !(error instanceof NotebookError)) return;
        if (['unsupported', 'notebook_unavailable', 'folder_unavailable', 'notebook_timeout', 'notebook_busy'].includes(error.code)) return;
      } finally {
        if (!signal.aborted) setChecking(false);
      }
      if (!signal.aborted) setLast(undefined);
    };
    void check();
    const timer = window.setInterval(check, 30000);
    document.addEventListener('visibilitychange', check);
    return () => { window.clearInterval(timer); document.removeEventListener('visibilitychange', check); controller.abort(); };
  }, [missing, current, probe]);
  useEffect(() => {
    if (!selected) {
      if (!missing) setLast(undefined);
      return;
    }
    setChecking(false);
    setLast(folder ? { session, project: selected } : undefined);
    setLastOpened(active);
  }, [active, selected, session, missing, folder]);
  const links: ProjectLink[] = [...projects].sort(byName);
  function retry() {
    setResult(old => old && { ...old, pending: true });
    setAttempt(value => value + 1);
  }
  function retryAccess() {
    setChecking(true);
    setProbe(value => value + 1);
  }
  // An address nobody knows is said to be missing only after an answer asked for with that address open.
  const unread = !!active && !current && !active.startsWith(folderAddress) && !!groups?.failed;
  const waiting = !!active && !current && (!groups || !!home || (!active.startsWith(folderAddress) && groups.active !== active));
  const needsList = folder || current?.stored?.folders.some(alias => folders.includes(alias));
  return { session, signedIn, links, projects, lastOpened, current, waiting, unread, editable: !!groups?.editable, stored: stored ?? noProjects, code: groups?.code, read: groups && (groups.failed ? 'failed' as const : 'done' as const), nameOf, stale: !!groups?.failed && !!current?.stored, refresh: read,
    folderOf, aliases: names.filter(alias => alias !== practiceProject), missing, checking, retryAccess, cache, retry, version, reads: version + attempt,
    pending: result?.pending, loading: needsList && list === undefined, failed: needsList && list === null };
}
