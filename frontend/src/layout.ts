// Vite expands (--phone) and (--wide) in CSS from the same queries React uses.
export const smallScreen = '(max-width: 640px)';
export const narrowDiscussion = '(max-width: 680px)';
export const phoneLayout = '((width < 720px) or ((width < 941px) and (height < 500px) and (any-pointer: coarse)))';
export const wideLayout = `(not ${phoneLayout})`;
export const touchGrid = `${wideLayout} and (any-pointer: coarse)`;
export const compactNavigation = '(width < 941px)';
export const dockedReview = '(min-width: 1200px)';
