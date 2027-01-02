import { useEffect, useState } from 'react';
import type { Session } from './request-review';
import { useIntakeStore } from './github-settings';
import { refreshNotebookRepositories } from './notebook-api';
import { useProjectSource } from './project-source';
import type { Address } from './use-address';

export type Sources = ReturnType<typeof useSources>;

// useSources reads where projects and notes come from.
export function useSources({ authenticated, role, csrf }: Session, { route, hash }: Address, threadID?: string) {
  // The operator's GitHub, public-link and notebook state decides what an open request's note offers and what the request forms say about where the result goes.
  // It is read again when GitHub settings connect or disconnect, so the setup checklist on the same page shows the change.
  const githubVersion = useIntakeStore().version;
  const [settingsAttempt, setSettingsAttempt] = useState(0);
  const retrySettings = () => setSettingsAttempt(value => value + 1);
  const projectSource = useProjectSource(!!authenticated && role === 'operator', csrf ?? '', `${route === 'harness' ? hash + settingsAttempt : route}|${threadID ?? ''}|${githubVersion}`);
  // Read notebook names when a request opens so a notebook job is labelled while it runs.
  const [, setNotebookListVersion] = useState(0);
  useEffect(() => {
    if (!authenticated || !threadID) return;
    let active = true;
    void refreshNotebookRepositories().then(() => { if (active) setNotebookListVersion((version) => version + 1); });
    return () => { active = false; };
  }, [authenticated, role, csrf, threadID]);
  return { projectSource, settingsAttempt, retrySettings };
}
