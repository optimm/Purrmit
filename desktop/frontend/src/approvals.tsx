import React, { useState, type FormEvent } from 'react';
import { at, minutesIn, scopeText, type Policy, type Preview } from './control';
import { Badge, Card, Empty, Heading, Icon, Note, Repo, Roles, Scope } from './ui';

function RequestForm({policy, runtime, busy, create, cancel}: {
  policy: Policy; runtime: boolean; busy: boolean; create: (checks: boolean, humanOnly: boolean, minutes: number, cap: number) => void;
  cancel: () => void;
}) {
  const maxMinutes = Math.min(10, minutesIn(policy.MaxDuration));
  const maxCap = Math.min(6, policy.MaxCap);
  const [checks, setChecks] = useState(false);
  const [humanOnly, setHumanOnly] = useState(!runtime);
  const [minutes, setMinutes] = useState(String(Math.min(5, maxMinutes)));
  const [cap, setCap] = useState(String(Math.min(4, maxCap)));
  const actions = humanOnly ? policy.HumanPerform ?? [] : policy.HumanDelegate ?? [];
  const canCheck = actions.includes('github.checks.list');
  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    create(checks && canCheck, humanOnly, Number(minutes), Number(cap));
  }
  return <Card title="Request access" aside={<span className="small">Broker policy</span>}>
    <form onSubmit={submit}>
      <fieldset disabled={busy}>
        <div className="form-layout">
          <label className="form-resource"><span className="label">Repository scope</span><input readOnly value={scopeText(policy.Resource)}/></label>
          <label><span className="label">Lifetime (minutes)</span><input type="number" value={minutes} onChange={event => setMinutes(event.target.value)} required min={1} max={maxMinutes} step={1}/></label>
          <label><span className="label">Shared request cap</span><input type="number" value={cap} onChange={event => setCap(event.target.value)} required min={1} max={maxCap} step={1}/></label>
        </div>
        <div className="check-list">
          <label className="check"><input type="checkbox" checked={checks && canCheck} disabled={!canCheck} onChange={event => setChecks(event.target.checked)}/><span><strong>Include check results</strong><small>Read checks for the pull request’s pinned head.</small></span></label>
          <label className="check"><input type="checkbox" checked={humanOnly} onChange={event => setHumanOnly(event.target.checked)}/><span><strong>Human-only access</strong><small>{runtime ? 'Use a direct read from the access desk.' : 'Use a direct read. This broker has no worker runtime.'}</small></span></label>
        </div>
        <div className="actions"><span className="small">The lifetime starts when the preview is created.</span><span className="spacer"/><button className="btn" type="button" onClick={cancel}>Cancel</button><button className="btn primary" type="submit">{busy ? 'Creating…' : 'Create preview'}</button></div>
      </fieldset>
    </form>
  </Card>;
}

export function Approvals({policy, runtime, managedOffline, firstRequest, pending, selected, select, busy, open, setOpen, create, decide}: {
  policy: Policy; runtime: boolean; managedOffline: boolean; firstRequest: boolean; pending: Preview[]; selected?: Preview; select: (version: number) => void; busy: boolean;
  open: boolean; setOpen: (value: boolean) => void;
  create: (checks: boolean, humanOnly: boolean, minutes: number, cap: number) => void;
  decide: (decision: 'Approve' | 'Reject', preview: Preview) => void;
}) {
  const plan = selected?.Plan;
  const roles = plan?.Roles ?? [];
  const actions = plan?.Actions ?? [];
  const diff = selected?.Diff ?? [];
  const initial = diff.some(line => line.startsWith('+ schema '));
  const direct = roles.length === 1 && roles[0].ID === plan?.Creator;
  const access = actions.map(action => {
    if (action.Name === 'github.pr.read') return 'Pull request read';
    if (action.Name === 'github.checks.list') return 'Check results read';
    return action.Name;
  }).join(' + ');
  const expired = !!plan && Date.parse(plan.Deadline) <= Date.now();
  return <>
    <Heading kicker={selected ? `Human review · Request ${selected.Version}` : 'Human review'} title={selected ? 'Permission change' : 'Approvals'}
      action={!open && <button className="btn primary" disabled={busy} onClick={() => setOpen(true)}><Icon name="plus"/>New request</button>}>
      {selected ? 'Review the exact permissions before granting access.' : 'Review requests for access to the configured pull request.'}
    </Heading>
    {open && <RequestForm policy={policy} runtime={runtime} busy={busy} create={create} cancel={() => setOpen(false)}/>}
    {pending.length > 0 && <div className="selection">
        <label><span className="label">Pending request</span><select value={selected?.Version ?? ''} disabled={busy} onChange={event => select(Number(event.target.value))}>
          {!selected && <option value="" disabled>Choose a pending request</option>}
          {pending.map(item => <option key={item.Version} value={item.Version}>Request {item.Version} · {scopeText(item.Plan.Resource)}</option>)}
        </select></label>
        {selected && <Badge tone={expired ? 'red' : 'amber'}>{expired ? 'Preview expired' : 'Needs your review'}</Badge>}
      </div>}
    {selected && plan ? <>
      <Card title="Repository scope" aside={<code className="tag">PR #{plan.Resource.PR}</code>}>
        <Repo resource={plan.Resource}>GitHub · Requested by {plan.Creator}</Repo>
      </Card>
      <Card title="Access summary" aside={<span className="small">Applies to the full session</span>}>
        <div className="scope-grid">
          <Scope label="Access mode" title={direct ? 'Human only' : 'Delegated workers'}>{access}</Scope>
          <Scope label="Shared request cap" title={`${plan.Cap} upstream requests`}>Across all effective roles</Scope>
          <Scope label="Access expires" title={<time dateTime={plan.Deadline}>{at(plan.Deadline)}</time>}>{minutesIn(plan.Duration)} min from preview creation</Scope>
        </div>
      </Card>
      <Card title="Permission diff" aside={<span className="small">Compared with the last approved plan</span>}>
        {diff.length > 0 ? <details className="permission-diff" key={selected.Digest} open={!initial}>
          <summary>Exact changes · {diff.length}</summary>
          <ul className="diff-list">{diff.map((line, index) => <li key={index} className={line.startsWith('+') ? 'addition' : line.startsWith('-') ? 'removal' : 'change'}><code>{line}</code></li>)}</ul>
        </details> : <p className="sub">The broker returned no permission changes. The deadline above applies to this exact request.</p>}
        <div className="role-caption label">Effective actions and response fields</div>
        <div className="role-list">{actions.map(action => <div className="role" key={action.Name}>
          <strong><code>{action.Name}</code></strong><span className="small">{action.Version} · {(action.Fields ?? []).join(', ')}</span>
        </div>)}</div>
        <div className="role-caption label">Effective roles</div>
        <Roles roles={roles}/>
      </Card>
      <Note>Approval binds this version and digest and invalidates all other pending previews.<br/><code className="digest">{selected.Digest}</code></Note>
      <div className="actions decision-bar">
        <button className="btn danger" disabled={busy} onClick={() => decide('Reject', selected)}>Reject request</button>
        <span className="spacer"/>
        <span className="small">Request {selected.Version} · Plan schema {plan.Schema}</span>
        <button className="btn primary" disabled={busy || expired} onClick={() => decide('Approve', selected)}>Approve access</button>
      </div>
    </> : !open && managedOffline && firstRequest && pending.length === 0 ? <Card title="Read your first pull request">
      <ol className="onboarding-steps">
        <li><strong>Preview human-only access.</strong> Select <b>New request</b>, then <b>Create preview</b>.</li>
        <li><strong>Review and approve.</strong> Check the permissions and limits, then select <b>Approve access</b>.</li>
        <li><strong>Read the fixture.</strong> In Sessions, select <b>Read pull request</b> to see the approved fields.</li>
      </ol>
    </Card> : !open && <Empty title={pending.length > 0 ? "Select a pending request" : "No pending requests"}>
      {pending.length > 0 ? "Choose a request above to review its exact permissions." : "Create a preview to review permissions, limits, and roles before approval."}
    </Empty>}
  </>;
}
