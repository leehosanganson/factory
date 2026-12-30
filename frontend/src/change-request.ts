import { createContext, useContext } from 'react';

export type PublishingProvider = 'github' | 'gitlab' | '';

export const gitLabSetup = 'Your administrator set up GitLab publishing in the server configuration.';

function wording(gitlab: boolean) {
  const title = gitlab ? 'Merge request' : 'Pull request';
  const noun = title.toLowerCase();
  const prefix = gitlab ? '!' : '#';
  return {
    gitlab, title, noun, prefix,
    missing: (reason: 'missing' | 'change_missing') => reason === 'change_missing'
      ? 'The pull request does not include this change.'
      : gitlab ? 'No merge request found on GitLab' : 'No pull request found on GitHub',
    label: (number: number) => `${title} ${prefix}${number}`,
    open: (number: number) => `Open ${noun} ${prefix}${number}`,
    review: (number: number, base?: string) => `Review changes, ${noun} ${prefix}${number}${base ? ` into ${base}` : ''}`,
  };
}

const pull = wording(false);
const merge = wording(true);
export const ChangeRequestContext = createContext(pull);
export const changeRequest = (provider?: PublishingProvider) => provider === 'gitlab' ? merge : pull;
export const useChangeRequest = () => useContext(ChangeRequestContext);
