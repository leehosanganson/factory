export const promiseSteps = [
  'Assign work to an agent.',
  'It runs on your own servers.',
  'Nothing changes until you approve it.',
] as const;

export const factoryPromise = promiseSteps.join(' ');
