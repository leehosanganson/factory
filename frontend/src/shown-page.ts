import { settingsSection } from './settings';
import type { ShellPage } from './app-shell';
import type { Route } from './route';

// shownPage is the page a person gets for a route. A submitter has no Schedules and no Settings but Notifications.
export function shownPage(route: Route, hash: string, role?: string): Route {
  const submitterBlocked = route === 'operations' || (route === 'harness' && settingsSection(hash) !== 'notifications');
  return role === 'submitter' && submitterBlocked ? 'workbench' : route;
}

// A Goal page is listed under Goals in the navigation, notebooks under Assets, and This week under the Board.
// A submitter opens Notifications from the Inbox and has no Settings link, so the Inbox stays marked as the current page.
export function navigationPage(current: Route, role?: string): Route {
  return current === 'goal' ? 'goals' : current === 'notebook' || current === 'asset' ? 'everything' : current === 'digest' ? 'inbox'
    : current === 'harness' && role === 'submitter' ? 'inbox' : current;
}

// shellPages lists the pages of the navigation and the command menu. This week opens from Inbox or the command menu.
export function shellPages(role?: string): ShellPage[] {
  const operator = role !== 'submitter';
  return [
    ['inbox', 'Inbox', 'inbox-title'],
    ['workbench', 'Board', operator ? 'workbench' : 'threads-title'],
    ['everything', 'Assets', 'everything'],
    ['calendar', 'Calendar', 'calendar'],
    ['goals', 'Goals', 'goals'],
    ...(operator ? [['operations', 'Schedules', 'operations'], ['harness', 'Settings', 'settings', 'foot']] as ShellPage[] : []),
    ['digest', 'This week', 'digest', 'commands'],
  ];
}
