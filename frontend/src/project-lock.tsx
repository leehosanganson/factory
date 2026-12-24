import { createContext, useContext } from 'react';
import { Icon } from './icons';

// LimitedProjectsContext names the projects and notebooks the signed-in person may open and not everyone may.
export const LimitedProjectsContext = createContext<string[]>([]);

const text = 'Only some people can open this';

// ProjectLock is the small mark beside the name of such a project. It shows nothing for a project open to everyone.
export function ProjectLock({ name, id }: { name: string; id?: string }) {
  if (!useContext(LimitedProjectsContext).includes(name)) return null;
  return <span id={id} className="project-lock" role="img" aria-label={text} title={text}><Icon name="lock"/></span>;
}
