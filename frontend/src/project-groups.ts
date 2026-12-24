import { api, type ApiError } from './api';

// A project a person made. folders are only those this person may open, the main one first; there may be others.
export type StoredProject = { id: string; name: string; picture: string; main: string | null; folders: string[]; can_manage: boolean; revision: number };
export type StoredProjects = { editable: boolean; projects: StoredProject[] };

export const projectHref = (id: string) => '#project/' + encodeURIComponent(id);

// Each refusal in one plain sentence. moving says the change was of a folder's place, not of the project itself.
function refusal(error: ApiError, moving: boolean) {
  switch (error.code) {
    case 'revision_conflict': return moving ? 'Someone moved it first. Look again.' : 'Someone changed this project first. Try again.';
    case 'main_folder': return 'Choose another main folder first.';
    case 'forbidden': return 'Only the maker of this project or an admin can do this.';
    case 'project_limit': return 'You have as many projects as one person can make. Delete one first.';
    case 'not_found': return moving ? 'The project or the folder is not available.' : 'This project is not available.';
    case 'durable_store_required': return 'This server cannot keep projects.';
    case 'projects_unavailable': return 'Projects cannot be changed now. Try again.';
  }
  return error.status ? error.message : 'Factory could not be reached. Try again.';
}

async function send<T>(path: string, method: string, csrf: string, body?: object, moving = false) {
  try {
    return await api<T>(path, { method, headers: body && { 'Content-Type': 'application/json' }, body: body && JSON.stringify(body) }, csrf);
  } catch (error) {
    throw new Error(refusal(error as ApiError, moving), { cause: error });
  }
}

const path = (id: string) => '/v1/project-groups/' + encodeURIComponent(id);
export const createProject = (project: { name: string; picture: string; folder?: string }, csrf: string) => send<StoredProject>('/v1/project-groups', 'POST', csrf, project);
export const changeProject = (id: string, change: { name: string; revision: number; picture?: string; main?: string }, csrf: string) => send<StoredProject>(path(id), 'PUT', csrf, change);
export const deleteProject = (id: string, csrf: string) => send<null>(path(id), 'DELETE', csrf);
// moveFolder puts a folder into a project, or takes it out with project null. from is where this person sees it now.
export const moveFolder = (alias: string, project: string | null, from: string | null, csrf: string) =>
  send<unknown>('/v1/project-folders/' + encodeURIComponent(alias), 'PUT', csrf, { project, from }, true);
