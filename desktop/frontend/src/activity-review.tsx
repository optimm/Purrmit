import React, { useId, useState } from 'react';
import { activityAlerts, type ActivityAlert } from './activity-alerts';
import { agentLabels, type AgentSession } from './control';
import { Badge } from './ui';

const initialLimit = 3;
const alertCopy = {
  denials: {
    title: 'Repeated access denials',
    unit: 'sessions',
    guidance: 'Review the launcher setup and credential policy before retrying.',
  },
  burst: {
    title: 'Rapid request attempts',
    unit: 'attempts',
    guidance: 'Check the launcher for a retry loop or unexpected parallel requests.',
  },
  mixed: {
    title: 'Mixed launcher verification',
    unit: 'attempts',
    guidance: 'Check whether you expected a manual MCP client to use this credential.',
  },
} satisfies Record<ActivityAlert['kind'], {title: string; unit: string; guidance: string}>;

const utcTime = new Intl.DateTimeFormat(undefined, {
  dateStyle: 'medium', timeStyle: 'medium', timeZone: 'UTC',
});

function launcherLabel(agent: ActivityAlert['agent']) {
  if (agent === 'multiple') return 'Verified and unverified launchers';
  if (agent === 'unverified') return 'Unverified MCP client';
  return `Verified ${agentLabels[agent]} launcher`;
}

function AlertFinding({alert, sessions}: {alert: ActivityAlert; sessions: AgentSession[]}) {
  const copy = alertCopy[alert.kind];
  const launchers = alert.agent === 'multiple'
    ? Array.from(new Set(sessions.filter(session => alert.sessionIDs.includes(session.ID)).map(session => launcherLabel(session.Agent)))).join(', ')
    : launcherLabel(alert.agent);
  return <li>
    <details className="activity-review-finding">
      <summary>
        <span className="activity-review-finding-summary">
          <span className="activity-review-finding-title">
            <strong>{copy.title}</strong>
            <span className="small"><code>{alert.credential}</code> · {launcherLabel(alert.agent)}</span>
          </span>
          <span className="activity-review-count">{alert.count} {copy.unit}</span>
        </span>
      </summary>
      <div className="activity-review-evidence">
        <dl>
          <div><dt>Time range (UTC)</dt>
            <dd><time dateTime={alert.firstAt}>{utcTime.format(new Date(alert.firstAt))}</time>
              {' – '}
              <time dateTime={alert.lastAt}>{utcTime.format(new Date(alert.lastAt))}</time></dd>
          </div>
          <div><dt>Credential</dt><dd><code>{alert.credential}</code></dd></div>
          <div><dt>Launchers</dt><dd>{launchers}</dd></div>
          <div><dt>Contributing sessions</dt>
            <dd className="activity-review-ids">{alert.sessionIDs.map(id => <code key={id}>{id.slice(-8)}</code>)}</dd>
          </div>
        </dl>
        <p>{copy.guidance}</p>
      </div>
    </details>
  </li>;
}

export function ActivityReview({sessions}: {sessions: AgentSession[]}) {
  const titleId = useId();
  const findingsId = useId();
  const [showAll, setShowAll] = useState(false);
  const alerts = activityAlerts(sessions, Date.now());
  const remaining = alerts.length - initialLimit;
  return <section className="activity-review" aria-labelledby={titleId}>
    <header className="activity-review-header">
      <h3 id={titleId}>Activity alerts</h3>
      {alerts.length > 0 && <Badge tone="amber">{alerts.length} to review</Badge>}
    </header>
    <p className="small">Advisory only · Retained local MCP events from the past 24 hours</p>
    {alerts.length === 0 ? <p className="activity-review-quiet">No alert patterns found in the recorded activity.</p> :
      <ul className="activity-review-findings" id={findingsId}>
        {(showAll ? alerts : alerts.slice(0, initialLimit)).map(alert =>
          <AlertFinding key={JSON.stringify([alert.kind, alert.credential, alert.agent])} alert={alert} sessions={sessions}/>)}
      </ul>}
    {remaining > 0 && <button className="btn activity-review-more" type="button" aria-expanded={showAll}
      aria-controls={findingsId} onClick={() => setShowAll(value => !value)}>
      {showAll ? 'Show fewer alerts' : `Show ${remaining} more ${remaining === 1 ? 'alert' : 'alerts'}`}
    </button>}
    <details className="activity-review-rules">
      <summary>What triggers an alert?</summary>
      <ul>
        <li><strong>Repeated access denials.</strong> At least 3 sessions within 10 minutes for the same launcher and credential, with denials or closures tied to policy, launcher verification, or profile changes or availability.</li>
        <li><strong>Rapid request attempts.</strong> At least 8 started attempts within 60 seconds for the same launcher and credential.</li>
        <li><strong>Mixed launcher verification.</strong> Started attempts within 10 minutes for the same credential from both verified and unverified launchers.</li>
      </ul>
      <p>Only the latest matching window per group is shown. Manual MCP clients count as unverified, which can be expected. Denials before approval are outside the recorded history.</p>
    </details>
  </section>;
}
