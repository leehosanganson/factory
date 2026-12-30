import { api, type ApiError } from './api';

// A project a person made. folders are only those this person may open, the main one first; there may be others.
export type StoredProject = { id: string; name: string; picture: string; main: string | null; folders: string[]; can_manage: boolean; revision: number };
export type StoredProjects = { editable: boolean; projects: StoredProject[]; code?: { folder: string; asset_id?: string; updated_at?: string; updated_by?: string }[] };

export const projectHref = (id: string) => '#project/' + encodeURIComponent(id);

type Refusals = Partial<Record<string, string>>;
const moving: Refusals = { revision_conflict: 'Someone moved it first. Look again.', not_found: 'The project or the folder is not available.' };

// Each refusal in one plain sentence. words are those that mean something else for this change.
function refusal(error: ApiError, words: Refusals) {
  const own = error.code && words[error.code];
  if (own) return own;
  switch (error.code) {
    case 'revision_conflict': return 'Someone changed this project first. Try again.';
    case 'main_folder': return 'Choose another main folder first.';
    case 'forbidden': return 'Only the maker of this project or an admin can do this.';
    case 'project_limit': return 'You have as many projects as one person can make. Delete one first.';
    case 'not_found': return 'This project is not available.';
    case 'durable_store_required': return 'This server cannot keep projects.';
    case 'projects_unavailable': return 'Projects cannot be changed now. Try again.';
  }
  return error.status ? error.message : 'Factory could not be reached. Try again.';
}

async function send<T>(path: string, method: string, csrf: string, body?: object, words: Refusals = {}) {
  try {
    return await api<T>(path, { method, headers: body && { 'Content-Type': 'application/json' }, body: body && JSON.stringify(body) }, csrf);
  } catch (error) {
    throw new Error(refusal(error as ApiError, words), { cause: error });
  }
}

const path = (id: string) => '/v1/project-groups/' + encodeURIComponent(id);
// createProject makes a project with the folder that becomes its main one. A refusal is about that folder.
export const createProject = (project: { name: string; picture: string }, folder: { alias: string; title: string } | undefined, csrf: string) =>
  send<StoredProject>('/v1/project-groups', 'POST', csrf, { ...project, folder: folder?.alias },
    folder && { revision_conflict: `${folder.title} is in another project now.`, not_found: `${folder.title} is not available.` });
// changeProject is refused when the name, the picture or the main folder changed since revision. changed says that in
// other words.
export const changeProject = (id: string, change: { name: string; revision: number; picture?: string; main?: string }, csrf: string, changed?: string) =>
  send<StoredProject>(path(id), 'PUT', csrf, change, { revision_conflict: changed });
export const deleteProject = (id: string, csrf: string) => send<null>(path(id), 'DELETE', csrf);
// moveFolder puts a folder into a project, or takes it out with project null. from is where this person sees it now.
// left_revision is set only when this very move took out a main folder: the revision of the project it left.
export const moveFolder = (alias: string, project: string | null, from: string | null, csrf: string) =>
  send<{ left_revision?: number | null }>('/v1/project-folders/' + encodeURIComponent(alias), 'PUT', csrf, { project, from }, moving);
