import React, { useLayoutEffect, useRef, useState } from 'react';
import { agentLabels, at, words, type AgentSession } from './control';
import { timelineRows } from './timeline-data';
import { Badge } from './ui';

const pageSize = 25;
const decisionTones = {
  approved: 'green', started: 'amber', allowed: 'green', denied: 'red',
  revoked: 'red', expired: 'neutral', closed: 'neutral',
};
const emptyFilters = { agent: '', decision: '', query: '' };

export function AgentTimeline({sessions}: {sessions: AgentSession[]}) {
  const [filters, setFilters] = useState(emptyFilters);
  const [limit, setLimit] = useState(pageSize);
  const list = useRef<HTMLOListElement>(null);
  const focusIndex = useRef<number | null>(null);
  const rows = timelineRows(sessions, filters);
  const visible = rows.slice(0, limit);
  const filtered = Boolean(filters.agent || filters.decision || filters.query.trim());

  useLayoutEffect(() => {
    if (focusIndex.current !== null) {
      list.current?.querySelectorAll('li')[focusIndex.current]?.focus();
      focusIndex.current = null;
    }
  }, [limit]);

  function updateFilters(next: typeof filters) {
    setFilters(next);
    setLimit(pageSize);
  }

  return <div className="agent-timeline">
    <div className="agent-timeline-filters" role="group" aria-label="Filter timeline">
      <label>
        <span className="label">Agent</span>
        <select value={filters.agent} onChange={event => updateFilters({...filters, agent: event.target.value})}>
          <option value="">All agents</option>
          {Object.entries(agentLabels).map(([agent, label]) => <option key={agent} value={agent}>{label}</option>)}
          <option value="unverified">Unverified MCP client</option>
        </select>
      </label>
      <label>
        <span className="label">Decision</span>
        <select value={filters.decision} onChange={event => updateFilters({...filters, decision: event.target.value})}>
          <option value="">All decisions</option>
          {Object.keys(decisionTones).map(decision => <option key={decision} value={decision}>{words(decision)}</option>)}
        </select>
      </label>
      <label className="agent-timeline-search">
        <span className="label">Search</span>
        <input type="search" placeholder="Credential, profile, or action"
          value={filters.query} onChange={event => updateFilters({...filters, query: event.target.value})}/>
      </label>
    </div>
    {visible.length === 0 ? <div className="agent-timeline-empty">
      <p className="sub" role="status">{filtered ? 'No access events match these filters.' : 'No local MCP access events have been recorded yet.'}</p>
      {filtered && <button type="button" className="btn" onClick={() => updateFilters(emptyFilters)}>Clear filters</button>}
    </div> : <>
      <ol className="agent-timeline-list" aria-label="Access events, newest first" role="list" ref={list}>
        {visible.map(({session, event, key}) => {
          const decision = event.Decision.toLowerCase();
          const tone = decisionTones[decision as keyof typeof decisionTones] ?? 'neutral';
          const hasAttempt = event.Attempt > 0 && (decision === 'started' || decision === 'allowed' || decision === 'denied');
          return <li className="agent-timeline-event" key={key} tabIndex={-1}>
            <div className="agent-timeline-when">
              <time className="small" dateTime={event.At}>{at(event.At)}</time>
              <Badge tone={tone}>{words(decision)}</Badge>
            </div>
            <div className="agent-timeline-title">
              <strong>{session.Profile || 'Manual MCP session'}</strong>
              <span className="small">{session.Agent === 'unverified' ? 'Unverified MCP client' : `Verified ${agentLabels[session.Agent]} launcher`}</span>
            </div>
            {event.Reason && <p className="agent-timeline-reason">{words(event.Reason)}</p>}
            <dl className="agent-timeline-facts">
              <div><dt>Credential</dt><dd><code>{session.Credential}</code></dd></div>
              <div><dt>Action</dt><dd><code>{session.Method && `${session.Method} `}{session.Action}</code></dd></div>
              <div><dt>Session</dt><dd><code>{session.ID.slice(-8)}</code></dd></div>
              {hasAttempt && <div><dt>Attempt</dt><dd>{event.Attempt}</dd></div>}
            </dl>
          </li>;
        })}
      </ol>
      <div className="agent-timeline-pagination">
        <p className="small">Showing {visible.length} of {rows.length} {rows.length === 1 ? 'event' : 'events'}</p>
        {visible.length < rows.length && <button type="button" className="btn" onClick={() => {
          focusIndex.current = visible.length;
          setLimit(current => current + pageSize);
        }}>Show more events</button>}
      </div>
    </>}
  </div>;
}
