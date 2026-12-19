// The addresses of the notebook screens: a notebook, one page, its History and an old version, and an agent's result.

export function notebookHref(name: string): string {
  return `#notebook/${encodeURIComponent(name)}`;
}

// notebookPageHref links to one page of a notebook. file is the page file name, such as plan.md.
export function notebookPageHref(name: string, file: string): string {
  return `${notebookHref(name)}/${encodeURIComponent(file)}`;
}

// notebookResultHref links to one agent result's review.
export function notebookResultHref(name: string, jobID: string): string {
  return `${notebookHref(name)}/result/${encodeURIComponent(jobID)}`;
}

export function pageHref(name: string, file: string): string {
  return `#notebook/${encodeURIComponent(name)}/${encodeURIComponent(file)}`;
}

export function historyHref(name: string, file: string): string {
  return `${pageHref(name, file)}/history`;
}

export function versionHref(name: string, file: string, version: string): string {
  return `${historyHref(name, file)}/${encodeURIComponent(version)}`;
}
