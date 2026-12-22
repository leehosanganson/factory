import { useChangeRequest } from './change-request';
import { useContext, useRef } from 'react';
import { FolderProjectsContext } from './repository-field';
import { ProjectSourceContext, type ProjectSource } from './project-source';
import { useFormProject } from './request-templates';

// resultDestination says where a finished request on this project comes back, or nothing when the page cannot tell.
// A notebook gets nothing, because its hand-offs come back separately.
export function resultDestination(project: string, folders: string[], source: ProjectSource | null | undefined, cr: ReturnType<typeof useChangeRequest>): string {
  // Folder projects include notebooks here, and both wait for a person before anything changes.
  if (source === null) return folders.includes(project) ? 'The result waits for your approval before anything in this project changes.' : '';
  if (!project || !source || source.notebooks?.includes(project)) return '';
  if (Object.prototype.hasOwnProperty.call(source.linkURLs, project)) return `No ${cr.noun}: you'll download the changed files from the result.`;
  if (source.notebooks && folders.includes(project)) return 'The result is saved in your projects folder. Choose Approve to copy the change into the project.';
  if (cr.gitlab ? source.linksKnown && !folders.includes(project) : source.github === 'connected' && source.githubAliases.includes(project)) return `Factory will open a ${cr.noun} for you to review.`;
  return '';
}

// ResultDestination sits in a request form, below its project, and says where the result will come back before the person sends.
// Only the operator can read the project settings, so other roles see a line for folder projects alone.
export function ResultDestination() {
  const anchor = useRef<HTMLParagraphElement | null>(null);
  const project = useFormProject(anchor);
  const text = resultDestination(project, useContext(FolderProjectsContext), useContext(ProjectSourceContext), useChangeRequest());
  return <p ref={anchor} className="muted result-destination" hidden={!text}>{text}</p>;
}
