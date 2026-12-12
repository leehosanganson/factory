import { useEffect, useState } from 'react';

// GitHubReady is the operator's GitHub state: connected, not connected, or not set up on this copy of Factory.
export type GitHubReady = 'connected' | 'not_connected' | 'unavailable';
// ProjectSource tells the operator's finished-request note where a project comes from.
// linkURLs maps each public-link project's alias to its link; any other project is a configured or GitHub one.
export type ProjectSource = { github: GitHubReady; linkURLs: Record<string, string> };

// readJSON returns the parsed body of a successful GET, or undefined when the Controller refuses it.
async function readJSON<T>(path: string, signal: AbortSignal): Promise<T | undefined> {
  const response = await fetch(path, { credentials: 'same-origin', cache: 'no-store', signal });
  return response.ok ? (await response.json()) as T : undefined;
}

// loadProjectSource reads the GitHub connection and the public-link projects. A failed read leaves that part
// empty, so the note never offers a Settings link it cannot back up.
async function loadProjectSource(signal: AbortSignal): Promise<ProjectSource> {
  const [github, links] = await Promise.all([
    readJSON<{ available?: boolean; connected?: boolean }>('/ui/api/v1/github', signal).catch(() => undefined),
    readJSON<{ projects?: { alias?: string; url?: string }[] }>('/ui/api/v1/git/projects', signal).catch(() => undefined),
  ]);
  const linkURLs: Record<string, string> = {};
  for (const project of links?.projects ?? []) {
    if (project.alias && project.url) linkURLs[project.alias] = project.url;
  }
  let state: GitHubReady = 'unavailable';
  if (github?.available) state = github.connected ? 'connected' : 'not_connected';
  return { github: state, linkURLs };
}

// useProjectSource reads the operator's project sources once the operator is signed in. It reads again when the
// page changes, so a GitHub connection made in Settings shows on the next request.
export function useProjectSource(enabled: boolean, csrf: string, page: string): ProjectSource | undefined {
  const [source, setSource] = useState<ProjectSource>();
  useEffect(() => {
    if (!enabled) { setSource(undefined); return; }
    const controller = new AbortController();
    void loadProjectSource(controller.signal).then((value) => { if (!controller.signal.aborted) setSource(value); });
    return () => controller.abort();
  }, [enabled, csrf, page]);
  return source;
}
