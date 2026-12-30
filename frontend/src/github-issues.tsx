import { useEffect, useRef, useState } from 'react';
import { announce, useAnnounce } from './announcer';
import { IconButton } from './icons';
import { Sheet } from './layer';
import { Markdown } from './markdown';
import { Select } from './select';

export type GitHubIssue = {
  id: number; number: number; repository: string; title: string; body: string; url: string;
  version: string; state: 'open' | 'closed' | 'unavailable'; changed?: boolean; labels?: string[]; ticket?: string;
};
type IssuePage = { repository: string; issues: GitHubIssue[]; has_more: boolean };
type Failure = { message: string; code?: string };
const failed = { message: 'Could not read GitHub issues.' };

async function call<T>(alias: string, page: number, signal: AbortSignal, submit?: { csrf: string; issue: GitHubIssue }): Promise<T> {
  const path = `/ui/api/v1/projects/${encodeURIComponent(alias)}/github-issues`;
  const response = await fetch(submit ? path : `${path}?page=${page}`, {
    signal, credentials: 'same-origin', cache: 'no-store',
    ...(submit && { method: 'POST', headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': submit.csrf },
      body: JSON.stringify({ repository: submit.issue.repository, number: submit.issue.number, id: submit.issue.id }) }),
  });
  const value = await response.json();
  if (!response.ok) throw value.error ?? failed;
  return value;
}

export function GitHubIssues({ projects, csrf, operator, empty, added }: {
  projects: string[]; csrf: string; operator: boolean; empty?: boolean; added: () => void;
}) {
  const trigger = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState(false);
  const [alias, setAlias] = useState('');
  const project = projects.length === 1 ? projects[0] : projects.includes(alias) ? alias : '';
  const close = () => setOpen(false);
  if (!projects.length) return null;
  return <>
    <button ref={trigger} type="button" className={empty ? undefined : 'secondary'} onClick={() => setOpen(true)}>{empty ? 'Bring from GitHub' : 'GitHub issues'}</button>
    {open && <Sheet open className="assignee-sheet github-picker" label="GitHub issues" onClose={close} returnFocus={() => trigger.current}>
      <header><h2>GitHub issues</h2><IconButton icon="close" label="Close" onClick={close}/></header>
      {projects.length > 1 && <Select projects listboxLabel="Project" id="issue-project" value={project} onChange={event => setAlias(event.target.value)}>
        <option value="">Choose project</option>
        {projects.map(name => <option key={name} value={name}>{name}</option>)}
      </Select>}
      {project && <IssueList key={project} alias={project} csrf={csrf} operator={operator} close={close} added={() => { close(); added(); }}/>}
    </Sheet>}
  </>;
}

function IssueList({ alias, csrf, operator, close, added }: { alias: string; csrf: string; operator: boolean; close: () => void; added: () => void }) {
  const [page, setPage] = useState(1);
  const [attempt, retry] = useState(0);
  const [data, setData] = useState<IssuePage>();
  const [problem, setProblem] = useState<Failure>();
  const [failedIssue, setFailedIssue] = useState<number>();
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [selected, setSelected] = useState<number[]>([]);
  const [expanded, expand] = useState<number>();
  const controller = useRef<AbortController | null>(null);
  useAnnounce(problem?.message, 'assertive');
  useAnnounce(loading && 'Loading issues', 'polite', 1000);
  useEffect(() => {
    const request = new AbortController();
    controller.current = request;
    setLoading(true);
    setProblem(undefined);
    call<IssuePage>(alias, page, request.signal).then(result => {
      if (request.signal.aborted) return;
      if (!Array.isArray(result.issues)) throw failed;
      setFailedIssue(id => result.issues.some(item => item.id === id) ? undefined : id);
      setSelected(ids => ids.filter(id => !result.issues.some(item => item.id === id && item.ticket)));
      setData(previous => {
        if (!previous || previous.repository !== result.repository) return result;
        // A retry may return a different page. Keep earlier rows until the person clears them.
        const rows = new Map(previous.issues.map(item => [item.id, item]));
        for (const item of result.issues) rows.set(item.id, item);
        return { ...result, issues: [...rows.values()] };
      });
    }).catch(error => { if (request.signal.aborted) return;
      if (['not_found', 'issues_forbidden', 'github_not_connected'].includes(error.code)) {
        setData(undefined);
        setSelected([]);
      }
      setProblem(error.code && error.message ? error : failed); })
      .finally(() => { if (!request.signal.aborted) setLoading(false); });
    return () => request.abort();
  }, [alias, page, attempt]);

  async function submit() {
    const signal = controller.current?.signal;
    if (!signal || !data || saving) return;
    setSaving(true);
    setProblem(undefined);
    let issue: GitHubIssue | undefined;
    try {
      for (const id of selected) {
        issue = data.issues.find(item => item.id === id);
        if (!issue) throw failed;
        const { ticket } = await call<{ ticket: string }>(alias, page, signal, { csrf, issue });
        if (!ticket) throw failed;
        setData(previous => previous && { ...previous, issues: previous.issues.map(item => item.id === id ? { ...item, ticket } : item) });
        setSelected(ids => ids.filter(other => other !== id));
        setFailedIssue(previous => previous === id ? undefined : previous);
      }
      if (!signal.aborted) added();
    } catch (error) {
      const refusal = error as Failure;
      if (signal.aborted) return;
      if (['not_found', 'issues_forbidden'].includes(refusal.code ?? '')) {
        setData(undefined);
        setSelected([]);
      }
      const message = refusal.code && refusal.message ? refusal.message : 'Could not add tickets.';
      setFailedIssue(issue?.id);
      setProblem({ code: refusal.code, message: issue ? `#${issue.number}: ${message}` : message });
    } finally { setSaving(false); }
  }
  const repair = operator && (problem?.code === 'github_token_refused' || problem?.code === 'github_not_connected');
  const replace = problem?.code === 'github_token_refused';
  return <>
    <span className="muted">{data?.repository ?? alias}</span>
    <h3>Open issues</h3>
    <div className="issue-scroll">
      {data?.issues.map(issue => <div className="issue-item" key={issue.id}>
        <div className="issue-row">
          {!issue.ticket && <label><input type="checkbox" aria-label={`Select #${issue.number}`} disabled={saving} checked={selected.includes(issue.id)} onChange={event => {
            const next = event.target.checked ? [...selected, issue.id] : selected.filter(id => id !== issue.id);
            setSelected(next);
            announce(`${next.length} selected`, 'polite');
          }}/></label>}
          <button type="button" className="quiet" aria-expanded={expanded === issue.id} onClick={() => expand(expanded === issue.id ? undefined : issue.id)}>{issue.title}</button>
          <span className="muted">#{issue.number}{failedIssue === issue.id && !issue.ticket && <span className="issue-failed">Not added</span>}</span>
          {issue.ticket && <a href={`#request/${encodeURIComponent(issue.ticket)}`} onClick={close}>Open ticket</a>}
        </div>
        {expanded === issue.id && <Markdown source={issue.body} shift={3} breaks/>}
      </div>)}
      {!problem && data?.has_more && <button type="button" className="secondary" disabled={saving || loading} onClick={() => setPage(page + 1)}>Load more</button>}
      {!problem && !loading && data && !data.has_more && !data.issues.length && <div className="issue-empty"><p>No open issues</p><button className="secondary" onClick={() => retry(attempt + 1)}>Refresh</button></div>}
    </div>
    {problem && <div className="issue-empty"><p data-message="error">{problem.message}</p>
      {repair ? <button onClick={() => window.open(replace ? '#settings/code/github-token' : '#github', '_blank', 'noopener')}>{replace ? 'Replace token' : 'Connect GitHub'}</button> : null}
      <button className="secondary" onClick={() => retry(attempt + 1)}>Try again</button>
    </div>}
    {!repair && !!data?.issues.length && <footer><span className="muted">{selected.length} selected</span>
      <button type="button" aria-busy={saving} disabled={!selected.length || saving || loading} onClick={() => void submit()}>Add to Backlog</button></footer>}
  </>;
}
