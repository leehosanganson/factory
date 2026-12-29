import { useEffect, useId, useState } from 'react';
import { readProfile, type Profile } from './agent-name';
import type { ApiError } from './api';
import { useClockWords } from './card-clock';
import { updatedAgo } from './thread-card';

const result = { available: 'Available', missing: 'Missing', reported: 'Reported', unknown: 'Unknown' };

const resultLifetime = 15000;
type ToolsRead = { report: Profile['capabilities']; setup?: string; until: number; late: boolean };

export function ToolsAndSkills({ report, failed, loading, compact = false }: { compact?: boolean; report: Profile['capabilities']; failed: boolean; loading: boolean }) {
  const heading = useId();
  const [expanded, setExpanded] = useState(false);
  const items = [...(report?.items ?? [])];
  if (!failed && !report?.stale) items.sort((a, b) => Number(b.state === 'missing') - Number(a.state === 'missing'));
  const time = report?.reported_at;
  const ago = useClockWords(() => time ? updatedAgo(new Date(time)) : '');
  return <section className="agent-tools" aria-labelledby={heading} tabIndex={compact ? 0 : undefined}>
    <div className="agent-row"><h3 id={heading}>Tools and skills</h3>
      <span className="muted">{failed ? 'Unknown' : time ? <time dateTime={time}>{ago}</time> : report?.stale ? 'Unknown' : loading ? 'Loading' : 'Not reported'}</span>
    </div>
    {!!items.length && <ul className="agent-rows">
      {items.slice(0, compact || expanded ? items.length : 5).map(item => {
        const state = failed || report?.stale ? 'unknown' : item.state;
        return <li className="agent-row" key={item.id}>
          <div><bdi>{item.label}</bdi> <small className="muted">{item.kind === 'tool' ? 'Tool' : 'Skill'}</small></div>
          <span data-result={state}>{result[state]}{state === 'reported' && <span className="visually-hidden"> Listed by the owner, not checked</span>}</span>
        </li>;
      })}
    </ul>}
    {!compact && items.length > 5 && <button type="button" className="quiet" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>{expanded ? 'Show fewer' : 'Show ' + (items.length - 5) + ' more'}</button>}
  </section>;
}

export function useAgentProfile(name: string, active: boolean, place?: string, revision?: string, onDenied?: () => void) {
  const [profile, setProfile] = useState<Profile>();
  const [profileFailed, setProfileFailed] = useState(false);
  const [read, setRead] = useState<ToolsRead>();
  const [expired, setExpired] = useState<ToolsRead>();
  const [attempt, reload] = useState(0);
  useEffect(() => {
    if (!active) return;
    const controller = new AbortController();
    let running = false;
    const refresh = async () => {
      if (running) return;
      running = true;
      const started = performance.now();
      const done = (value?: Profile) => {
        setProfile(value);
        // Clocks can disagree. Use the Controller's remaining time, counting the whole request against it.
        const report = value?.capabilities;
        const until = started + Math.min(report?.remaining_ms ?? resultLifetime, resultLifetime);
        setRead({ report, setup: place, until, late: performance.now() >= until });
      };
      try {
        const value = await readProfile(name, controller.signal);
        if (!controller.signal.aborted) { done(value); setProfileFailed(false); }
      } catch (cause) {
        if (controller.signal.aborted) return;
        const { status } = cause as ApiError;
        setProfileFailed(status !== 404 || !!revision);
        const denied = status === 401 || status === 403;
        if (status === 404 || denied) done();
        if (denied) onDenied?.();
      } finally { running = false; }
    };
    void refresh();
    const timer = window.setInterval(() => void refresh(), 5000);
    const focused = () => void refresh();
    window.addEventListener('focus', focused);
    return () => { controller.abort(); window.clearInterval(timer); window.removeEventListener('focus', focused); };
  }, [active, name, revision, place, attempt, onDenied]);
  useEffect(() => {
    if (!read) return;
    const timer = window.setTimeout(() => setExpired(read), read.until - performance.now());
    return () => window.clearTimeout(timer);
  }, [read]);
  // A list read for another setup says nothing about this one.
  const tools = read?.setup === place ? read : undefined;
  const report = tools?.report && (tools.late || tools === expired) ? { ...tools.report, stale: true } : tools?.report;
  return { profile, setProfile, profileFailed, report, loading: !tools, reload: () => reload(attempt + 1) };
}
