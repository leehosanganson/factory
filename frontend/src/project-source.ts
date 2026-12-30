import { createContext, useEffect, useState } from 'react';

// GitHubReady is the operator's GitHub state: connected, not connected, or not set up on this copy of Factory.
export type GitHubReady = 'connected' | 'not_connected' | 'unavailable';
// ProjectSource tells the operator's finished-request note where a project comes from.
// linkURLs maps each public-link project's alias to its link; any other project is a configured or GitHub one.
// linksKnown is false when the public-link projects could not be read.
// githubAliases are the projects added in GitHub settings. notebooks names the operator's notebooks, and is
// undefined when they could not be read.
export type ProjectSource = { github: GitHubReady; githubFailed: boolean; login?: string; linkURLs: Record<string, string>; linksKnown: boolean; githubAliases: string[]; githubRepositories: Map<string, string>; notebooks?: string[] };

// ProjectSourceContext carries the operator's project sources to the request forms. It is undefined until they load, and null for
// other roles, who cannot read them.
export const ProjectSourceContext = createContext<ProjectSource | null | undefined>(undefined);

// readJSON returns the parsed body of a successful GET, or undefined when the Controller refuses it.
export async function readJSON<T>(path: string, signal: AbortSignal): Promise<T | undefined> {
  const response = await fetch(path, { credentials: 'same-origin', cache: 'no-store', signal });
  return response.ok ? (await response.json()) as T : undefined;
}

type GitHubInfo = { available?: boolean; connected?: boolean; login?: string; projects?: { alias?: string; repository?: string }[] };

// GitHubNotReady means Factory is starting or busy, not that the read failed.
export class GitHubNotReady extends Error {}

export async function readGitHub(signal: AbortSignal): Promise<GitHubInfo> {
  const response = await fetch('/ui/api/v1/github', { credentials: 'same-origin', cache: 'no-store', signal });
  if (response.ok) return response.json();
  if (response.status === 404) return { available: false };
  if (response.status === 503) {
    if ((await response.json().catch(() => ({}))).error?.code === 'github_unavailable') return { available: false };
    throw new GitHubNotReady();
  }
  throw new Error('Factory could not check GitHub.');
}

// loadProjectSource reads the GitHub connection and the public-link projects. A failed read leaves that part
// empty, so the note never offers a Settings link it cannot back up.
async function loadProjectSource(signal: AbortSignal): Promise<ProjectSource> {
  const [github, links, notebooks] = await Promise.all([
    readGitHub(signal).catch(() => undefined),
    readJSON<{ projects?: { alias?: string; url?: string }[] }>('/ui/api/v1/git/projects', signal).catch(() => undefined),
    readJSON<{ notebooks?: { name: string }[] }>('/ui/api/v1/folder/notebooks', signal).catch(() => undefined),
  ]);
  const linkURLs: Record<string, string> = {};
  for (const project of links?.projects ?? []) {
    if (project.alias && project.url) linkURLs[project.alias] = project.url;
  }
  let state: GitHubReady = 'unavailable';
  if (github?.available) state = github.connected ? 'connected' : 'not_connected';
  const githubAliases = (github?.projects ?? []).flatMap((project) => (project.alias ? [project.alias] : []));
  const githubRepositories = new Map<string, string>();
  for (const { alias, repository } of github?.projects ?? []) {
    if (alias && repository) githubRepositories.set(alias, repository);
  }
  return { github: state, githubRepositories, githubFailed: !github, login: github?.login, linkURLs, linksKnown: links !== undefined, githubAliases, notebooks: notebooks?.notebooks?.map((notebook) => notebook.name) };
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
