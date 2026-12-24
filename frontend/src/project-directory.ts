import { useCallback, useEffect, useMemo, useState } from 'react';
import { practiceProject } from './first-request';
import { readNotebooksOnce, type NotebookSummary } from './notebook-api';
import type { PreviewCache } from './project-preview';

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

// Only session aliases become destinations. A stale Worker report can also remove an open
// notebook; keep that page alone until its access-checked page list answers.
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
  useEffect(() => {
    if (!selected) {
      if (!missing) setLast(undefined);
      return;
    }
    setLast(selected.notebook ? { session, project: selected } : undefined);
    setRecent(prev => [active, ...prev.filter(item => item !== active)].slice(0, 6));
  }, [active, selected, session, missing]);
  const order = [active, ...recent];
  const rank = (href: string) => order.includes(href) ? order.indexOf(href) : order.length;
  const ranked = [...projects].sort((a, b) => rank(a.href) - rank(b.href) || byName(a, b));
  const visible = ranked.slice(0, 6).sort(byName);
  const links = [...visible, ...ranked.slice(6)].map((item): [string, string, boolean] => [item.href, item.name, item.notebook]);
  const folder = current && folders.includes(current.main);
  function retry() {
    setResult(old => old && { ...old, pending: true });
    setAttempt(value => value + 1);
  }
  const unavailable = useCallback(() => setLast(undefined), []);
  return { session, links, current, missing, unavailable, cache, retry, version,
    pending: result?.pending, loading: folder && list === undefined, failed: folder && list === null };
}
