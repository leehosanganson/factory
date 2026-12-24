import { useEffect, useMemo, useState } from 'react';
import { practiceProject } from './first-request';
import { NotebookError, readNotebooksOnce, type NotebookSummary } from './notebook-api';
import { previewLoad, type PreviewCache } from './project-preview';

type Project = { main: string; folders: string[]; name: string; href: string; notebook: boolean };
const byName = (a: Project, b: Project) => a.name.localeCompare(b.name, undefined, { numeric: true });

function useTabReturn(active: string) {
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

// Only session aliases become destinations. Keep just the open folder during a Worker outage.
export function useProjects(names: string[], folders: string[], session: string, active: string) {
  const version = useTabReturn(active);
  const [cache, setCache] = useState<PreviewCache>(() => new Map());
  const [recent, setRecent] = useState<string[]>([]);
  const [last, setLast] = useState<{ session: string; project: Project }>();
  const [attempt, setAttempt] = useState(0);
  const [result, setResult] = useState<{ session: string; list: NotebookSummary[] | null; pending: boolean }>();
  const folderKey = JSON.stringify(folders);
  const hasFolders = folders.length > 0;
  useEffect(() => {
    setCache(new Map());
    setRecent([]);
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
  const projects = useMemo(() => {
    const titles = new Map(list?.map(item => [item.name, item.title]));
    return names.filter(alias => alias !== practiceProject).map(main => ({
      main, folders: [main], name: titles.get(main) || main, href: '#project/folder/' + encodeURIComponent(main), notebook: titles.has(main),
    }));
  }, [list, names]);
  const selected = projects.find(item => item.href === active);
  const current = selected ?? (last?.session === session && last.project.href === active ? last.project : undefined);
  const missing = !selected && !!current;
  const folder = current && folders.includes(current.main);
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
    setRecent(prev => [active, ...prev.filter(item => item !== active)].slice(0, 6));
  }, [active, selected, session, missing, folder]);
  const order = [active, ...recent];
  const rank = (href: string) => order.includes(href) ? order.indexOf(href) : order.length;
  const ranked = [...projects].sort((a, b) => rank(a.href) - rank(b.href) || byName(a, b));
  const visible = ranked.slice(0, 6).sort(byName);
  const links = [...visible, ...ranked.slice(6)].map((item): [string, string, boolean] => [item.href, item.name, item.notebook]);
  function retry() {
    setResult(old => old && { ...old, pending: true });
    setAttempt(value => value + 1);
  }
  function retryAccess() {
    setChecking(true);
    setProbe(value => value + 1);
  }
  return { session, links, current, missing, checking, retryAccess, cache, retry, version,
    pending: result?.pending, loading: folder && list === undefined, failed: folder && list === null };
}
