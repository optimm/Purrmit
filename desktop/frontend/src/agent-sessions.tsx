import React, { useEffect, useRef, useState } from 'react';
import { agentLabels, at, errorText, listAgentSessions, revokeAgentSession, words, type AgentSession } from './control';
import { Badge, Card } from './ui';
import { AgentTimeline } from './timeline';
import { ActivityReview } from './activity-review';

const statusTone: Record<AgentSession['Status'], string> = {
  active: 'green', revoked: 'red', denied: 'red', expired: 'neutral', exhausted: 'amber', closed: 'neutral',
};

function SessionRecord({session, history, revoking, revoke}: {
  session: AgentSession; history: boolean; revoking: string | null; revoke: (id: string) => void;
}) {
  const events = session.Events ?? [];
  const shortID = session.ID.slice(-8);
  return <li className="agent-session">
    <div className="agent-session-heading">
      <div>
        <h3>{session.Profile || 'Manual MCP session'}</h3>
        <p className="small">{session.Agent === 'unverified' ? 'Unverified MCP client' : `Verified ${agentLabels[session.Agent]} launcher`}</p>
      </div>
      <Badge tone={statusTone[session.Status]}>{words(session.Status)}</Badge>
    </div>
    <dl className="agent-session-facts">
      <div><dt>Action</dt><dd><code>{session.Method ? `${session.Method} ` : ''}{session.Action}</code></dd></div>
      <div><dt>Credential</dt><dd><code>{session.Credential}</code></dd></div>
      <div><dt>Upstream attempts</dt><dd>{session.Attempts} of {session.Cap} used
        <progress aria-label="Upstream attempts used" value={session.Attempts} max={session.Cap}/>
      </dd></div>
      <div><dt>{session.Status === 'active' ? 'Expires' : 'Approval deadline'}</dt>
        <dd><time dateTime={session.ExpiresAt}>{at(session.ExpiresAt)}</time></dd></div>
    </dl>
    <div className="agent-session-footer">
      <span className="small">Started <time dateTime={session.StartedAt}>{at(session.StartedAt)}</time> · Session <code>{shortID}</code></span>
      {!history && <button className="btn danger" type="button" disabled={revoking !== null}
        onClick={() => revoke(session.ID)} aria-label={`Revoke ${session.Profile || session.Credential} session ${shortID}`}>
        {revoking === session.ID ? 'Revoking…' : 'Revoke session…'}
      </button>}
    </div>
    {history && <details className="agent-session-history">
      <summary>Request history ({events.length})</summary>
      {events.length === 0 ? <p className="small">No request decisions recorded.</p> :
        <ol className="agent-event-list">
          {events.map((event, index) => <li key={`${event.At}-${index}`}>
            <div><strong>{words(event.Decision)}</strong>
              {event.Reason && <p className="small">{words(event.Reason)}</p>}</div>
            <div className="small">
              {event.Attempt > 0 && <span>Attempt {event.Attempt}</span>}
              <time dateTime={event.At}>{at(event.At)}</time>
            </div>
          </li>)}
        </ol>}
    </details>}
  </li>;
}

export function AgentSessions({history}: {history: boolean}) {
  const [activityView, setActivityView] = useState<'timeline' | 'session'>('timeline');
  const [sessions, setSessions] = useState<AgentSession[] | null>(null);
  const [error, setError] = useState('');
  const [revision, setRevision] = useState(0);
  const [revoking, setRevoking] = useState<string | null>(null);
  const [notice, setNotice] = useState<{text: string; error: boolean} | null>(null);
  const revocationPending = useRef(false);

  useEffect(() => {
    let live = true;
    let timer: number;
    let inFlight = false;
    async function poll() {
      if (document.hidden || inFlight) return;
      inFlight = true;
      try {
        const next = await listAgentSessions();
        if (!live) return;
        setSessions(next);
        setError('');
      } catch (cause) {
        if (!live) return;
        setSessions(null);
        setError(errorText(cause));
      } finally {
        inFlight = false;
        if (live && !document.hidden) timer = window.setTimeout(() => void poll(), 2000);
      }
    }
    const visibilityChanged = () => {
      window.clearTimeout(timer);
      if (!document.hidden) void poll();
    };
    document.addEventListener('visibilitychange', visibilityChanged);
    void poll();
    return () => {
      live = false;
      document.removeEventListener('visibilitychange', visibilityChanged);
      window.clearTimeout(timer);
    };
  }, [revision]);

  async function revoke(id: string) {
    if (revocationPending.current) return;
    revocationPending.current = true;
    setRevoking(id);
    setNotice(null);
    try {
      await revokeAgentSession(id);
      setSessions(previous => previous?.filter(session => session.ID !== id) ?? null);
      setNotice({text: 'Agent session revoked.', error: false});
    } catch (cause) {
      const message = errorText(cause);
      setNotice({text: message, error: message !== 'Agent session revocation canceled'});
    } finally {
      revocationPending.current = false;
      setRevoking(null);
      setRevision(current => current + 1);
    }
  }

  const visible = (sessions ?? []).filter(session => history || session.Status === 'active');
  const activityTitle = activityView === 'timeline' ? 'Agent access timeline' : 'Recent local MCP activity by session';
  return <Card title={history ? activityTitle : 'Active local MCP sessions'}
    aside={history && <div className="agent-activity-view" role="group" aria-label="Activity view">
      <button className="btn" type="button" aria-pressed={activityView === 'timeline'} onClick={() => setActivityView('timeline')}>Timeline</button>
      <button className="btn" type="button" aria-pressed={activityView === 'session'} onClick={() => setActivityView('session')}>By session</button>
    </div>}>
    {notice && <p className={`feedback agent-session-notice ${notice.error ? 'error' : ''}`} role={notice.error ? 'alert' : 'status'}>{notice.text}</p>}
    {history && !error && sessions !== null && <ActivityReview sessions={sessions}/>}
    {error ? <div className="agent-session-feedback">
      <p className="sub" role="alert">Could not load local MCP sessions. {error}</p>
      <button className="btn" type="button" onClick={() => setRevision(current => current + 1)}>Retry</button>
    </div> : sessions === null ? <p className="sub" role="status">Loading local MCP sessions…</p> :
      history && activityView === 'timeline' ? <AgentTimeline sessions={sessions}/> :
      visible.length === 0 ? <div className="agent-session-empty">
        <p className="sub">{history ? 'No approved MCP sessions have been recorded yet.' : 'No local MCP sessions are active.'}</p>
        {!history && <p className="small">Call a Purrmit tool from your connected launcher and review the native approval. Completed sessions appear in Activity.</p>}
      </div> :
        <ul className="agent-session-list">
          {visible.map(session => <SessionRecord key={session.ID} session={session} history={history} revoking={revoking} revoke={id => void revoke(id)}/>)}
        </ul>}
  </Card>;
}
