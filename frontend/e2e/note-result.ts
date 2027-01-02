import type { Route } from './fixture.js';

// noteChange is one note in an agent's result, as the server answers it. Without a before the agent added the note, and
// without an after it removed the note.
export function noteChange(title: string, before: string | null, after: string | null, fields: object = {}) {
  const path = `pages/${title.toLowerCase().replaceAll(' ', '-')}.md`;
  const now = before === null ? null : { path, text: before };
  return { id: title, seen: 'seen-' + title, path, title, status: before === null ? 'added' : after === null ? 'removed' : 'changed',
    choice: false, original: now, current: now, proposed: after, combined: after, ...fields };
}
export type NoteChange = ReturnType<typeof noteChange>;

export const noteReview = (pages: NoteChange[], fields: object = {}) => ({ agent: 'Pip', checks_skipped: true, kept: false, truncated: false, pages, pictures: [], ...fields });

export type Decisions = { id: string; seen: string; pick: string }[];
// receipt is what the server answers to a Confirm. The result is discarded when nothing of it was picked.
export function receipt(route: Route) {
  const { decisions } = route.request().postDataJSON() as { decisions: Decisions };
  return { kept: decisions.some(({ pick }) => pick === 'keep' || pick === 'agent'), decisions };
}
