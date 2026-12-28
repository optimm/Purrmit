import React from 'react';
import { at, minutesIn, scopeText, words, type AppConfig, type Grant, type Policy, type ReadResult } from './control';
import { Badge, Card, Empty, Heading, Icon, Note, Repo, Roles, Scope } from './ui';

export type TransientRead = { id: string; value: ReadResult };

function ReadPanel({result, dismiss}: {result: ReadResult; dismiss: () => void}) {
  return <Card title="Read result" aside={<button className="btn icon-button" aria-label="Dismiss read result" onClick={dismiss}><Icon name="close"/></button>}>
    {result.pr && <dl className="result">
      {result.pr.title !== undefined && <><dt>Pull request title</dt><dd>{result.pr.title}</dd></>}
      {result.pr.draft !== undefined && <><dt>Draft</dt><dd>{result.pr.draft ? 'Yes' : 'No'}</dd></>}
      {result.pr.head !== undefined && <><dt>Pinned head</dt><dd><code>{result.pr.head}</code></dd></>}
    </dl>}
    {(result.checks ?? []).length > 0 && <div className="table-wrap"><table>
      <thead><tr><th>Check</th><th>Status</th></tr></thead>
      <tbody>{result.checks?.map((check, index) => <tr key={index}><td>{check.name ?? '—'}</td><td>{check.status ?? '—'}</td></tr>)}</tbody>
    </table></div>}
    <p className="small result-caption">This result is temporary. Dismiss it or leave Sessions to clear it.</p>
  </Card>;
}

export function Sessions({grants, runtime, operation, read, readID, dismiss, act, review, activity}: {
  grants: Grant[]; runtime: boolean; operation: {name: 'Run' | 'Revoke'; id: string} | null;
  read: TransientRead | null; readID: string | null; dismiss: () => void;
  act: (name: 'Run' | 'Read' | 'Revoke', id: string) => void;
  review: (version: number) => void; activity: () => void;
}) {
  return <>
    <Heading kicker="Granted access" title="Sessions" action={<button className="btn" onClick={activity}><Icon name="activity"/>View activity</button>}>
      Start a scoped run or read, track its shared budget, and revoke access.
    </Heading>
    {grants.length === 0 && <Empty title="No approved sessions">Approving a request creates a session here.</Empty>}
    {grants.map(({Receipt: receipt, HumanOnly: humanOnly, Run: run}) => {
      const id = receipt.RootGrantID;
      const reading = readID === id;
      const active = receipt.EndReason === 'active' && Date.parse(receipt.ExpiresAt) > Date.now();
      const status = !active && receipt.EndReason === 'active' ? 'expired' : receipt.EndReason;
      const reason = !runtime && !humanOnly && !run ? 'Worker runtime is disabled on this broker.' : run?.reason;
      return <React.Fragment key={id}>
        <Card title={<Repo resource={receipt.Resource}>Request {receipt.Version} · Approved by {receipt.Approver}</Repo>}
          aside={<Badge tone={active ? 'green' : status === 'revoked' ? 'red' : 'neutral'}>{words(status)}</Badge>}>
          <div className="scope-grid">
            <Scope label="Access mode" title={humanOnly ? 'Human only' : 'Delegated workers'}>
              {reading ? 'Reading…' : run ? words(run.state) : 'Ready to start'}
            </Scope>
            <Scope label="Shared request cap" title={`${receipt.Used} of ${receipt.Cap} requests used`}>
              <progress aria-label="Shared requests used" value={receipt.Used} max={receipt.Cap}/>
            </Scope>
            <Scope label={active ? 'Expires' : 'Ended'} title={at(active ? receipt.ExpiresAt : receipt.EndTime)}>
              {humanOnly ? 'One read per grant' : 'One run per grant'}
            </Scope>
          </div>
          {(reason || (run?.roles ?? []).length > 0) && <div className="session-summary"><Note>
            {reason}{reason && (run?.roles ?? []).length > 0 && <br/>}
            {(run?.roles ?? []).length > 0 && <>Reported roles · <code>{run?.roles?.join(', ')}</code></>}
          </Note></div>}
          {(active || run?.preview) && <div className="actions">
            <span className="small">{id}</span><span className="spacer"/>
            {run?.preview && <button className="btn" onClick={() => review(run.preview!.Version)}>Open request {run.preview.Version}</button>}
            {active && <>
              <button className="btn danger" disabled={!!operation} onClick={() => act('Revoke', id)}>
                {operation?.name === 'Revoke' && operation.id === id ? 'Revoking…' : 'Revoke session'}
              </button>
              {(!run || reading) && <button className="btn primary" disabled={!!operation || !!readID || (!humanOnly && !runtime)} onClick={() => act(humanOnly ? 'Read' : 'Run', id)}>
                {reading ? 'Reading…' : operation?.name === 'Run' && operation.id === id ? 'Starting…' : humanOnly ? 'Read pull request' : 'Run workers'}
              </button>}
            </>}
          </div>}
        </Card>
        {read?.id === id && active && <ReadPanel result={read.value} dismiss={dismiss}/>}
      </React.Fragment>;
    })}
  </>;
}

export function Vault({app, policy}: {app?: AppConfig; policy: Policy}) {
  return <>
    <Heading kicker="Credential boundary" title="Vault" action={<Badge tone={app ? 'green' : 'amber'}>{app ? 'GitHub App configured' : 'Offline adapter'}</Badge>}>
      Inspect the broker’s GitHub connection metadata.
    </Heading>
    <Card title="GitHub connection" aside={<span className="small">Read only</span>}>
      <div className="scope-grid">
        <Scope label="Adapter" title={app ? 'GitHub App' : 'Offline fixture'}>{app ? `App ID ${app.AppID}` : 'Uses data provided by the broker'}</Scope>
        <Scope label="Installation" title={app ? String(app.InstallationID) : '—'}>{app && `Repository ID ${app.RepositoryID}`}</Scope>
        <Scope label="Repository scope" title={scopeText(policy.Resource)}>Configured broker boundary</Scope>
      </div>
    </Card>
    <Card title="Action schemas">
      <div className="role-list">{(policy.Actions ?? []).map(action => <div className="role" key={action.Name}><strong><code>{action.Name}</code></strong><span className="small">{action.Version} · {(action.Fields ?? []).join(', ')}</span></div>)}</div>
    </Card>
    <Note>The broker manages credentials. The desktop receives connection IDs and policy metadata.</Note>
  </>;
}

export function Profiles({policy}: {policy: Policy}) {
  return <>
    <Heading kicker="Delegation policy" title="Profiles">Inspect the maximum permissions available under the current broker policy.</Heading>
    <Card title="Worker roles" aside={<span className="small">Policy ceilings</span>}><Roles roles={policy.Roles ?? []}/></Card>
    <Card title="Human policy" aside={<span className="small">{policy.Human}</span>}>
      <div className="scope-grid">
        <Scope label="May perform" title={<code>{(policy.HumanPerform ?? []).join(', ') || '—'}</code>}/>
        <Scope label="May delegate" title={<code>{(policy.HumanDelegate ?? []).join(', ') || '—'}</code>}/>
        <Scope label="Repository scope" title={scopeText(policy.Resource)}/>
      </div>
    </Card>
    <Card title="Shared limits">
      <div className="scope-grid">
        <Scope label="Maximum request cap" title={`${policy.MaxCap} upstream requests`}/>
        <Scope label="Maximum lifetime" title={`${minutesIn(policy.MaxDuration)} minutes`}/>
      </div>
    </Card>
  </>;
}

export function Activity({grants}: {grants: Grant[]}) {
  return <>
    <Heading kicker="Audit trail" title="Activity">Review approvals, session outcomes, and recorded broker calls.</Heading>
    {grants.length === 0 && <Empty title="No receipts yet">Approving a request creates an audit receipt.</Empty>}
    {grants.map(({Receipt: receipt}) => <Card key={receipt.RootGrantID} title={<Repo resource={receipt.Resource}>Receipt · Request {receipt.Version}</Repo>}
      aside={<Badge tone={receipt.EndReason === 'active' ? 'green' : 'neutral'}>{words(receipt.EndReason)}</Badge>}>
      <div className="scope-grid">
        <Scope label="Approved by" title={receipt.Approver}>{at(receipt.ApprovedAt)}</Scope>
        <Scope label="Baseline" title={receipt.Baseline.Version ? `Request ${receipt.Baseline.Version}` : 'Initial approval'}/>
        <Scope label={receipt.EndReason === 'active' ? 'Expires' : 'Ended'} title={at(receipt.EndTime)}>{receipt.Used} of {receipt.Cap} requests used</Scope>
      </div>
      <details className="audit-detail"><summary>Receipt details</summary>
        <dl className="result">
          <dt>Grant ID</dt><dd><code>{receipt.RootGrantID}</code></dd>
          <dt>Digest</dt><dd><code>{receipt.Digest}</code></dd>
          {receipt.Baseline.Digest && <><dt>Baseline digest</dt><dd><code>{receipt.Baseline.Digest}</code></dd></>}
          {receipt.Pin && <><dt>Pinned head</dt><dd><code>{receipt.Pin}</code></dd></>}
        </dl>
      </details>
      {(receipt.Calls ?? []).length > 0 ? <div className="table-wrap"><table>
        <thead><tr><th>Action / actor</th><th>Decision</th><th>Time</th></tr></thead>
        <tbody>{receipt.Calls?.map((call, index) => <tr key={index}>
          <td><strong><code>{call.Action}</code></strong><div className="small">{call.ActorID}</div></td>
          <td>{words(call.Decision)}{call.Replay ? ' · Replay' : ''}{call.Suppressed ? ' · Result suppressed' : ''}
            {call.Reason && <div className="small">{call.Reason}</div>}
            {(call.Attempts ?? []).length > 0 && <details><summary>{call.Attempts?.length} recorded attempt(s)</summary>
              {call.Attempts?.map((attempt, number) => <div className="small attempt" key={number}>
                Page {attempt.Page} · {words(attempt.Outcome)}{attempt.Reason ? ` · ${attempt.Reason}` : ''}<br/>{at(attempt.FinishedAt || attempt.ReservedAt)}
              </div>)}</details>}
          </td>
          <td>{at(call.FinishedAt)}</td>
        </tr>)}</tbody>
      </table></div> : <p className="small no-calls">No broker calls recorded.</p>}
    </Card>)}
  </>;
}
