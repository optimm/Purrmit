import React, { useCallback, useEffect, useRef, useState } from 'react';
import { agentLabels, checkAgentProfile, connectAgentProfile, errorText, type Agent, type AgentPermissionDraft, type AgentProfile } from './control';
import { PermissionDraft } from './permission-draft';
import { SetupPermissions } from './setup-permissions';
import { Badge, Card, Heading, Icon } from './ui';
import './onboarding.css';

const steps = ['Agent', 'Credential', 'Permissions', 'Connect', 'Check'] as const;
const titles = ['Choose an agent', 'Choose a credential', 'Set permissions', 'Connect your agent', 'Check the launcher configuration'] as const;
const launchers = ['codex', 'claude'] as const;

type Step = 1 | 2 | 3 | 4 | 5;
type CheckStatus = Awaited<ReturnType<typeof checkAgentProfile>>;

export function AgentOnboarding({onClose, onSessions, onBusy, onCredentialChange}: {
  onClose: () => void; onSessions: () => void; onBusy: (busy: boolean) => void; onCredentialChange: () => void;
}) {
  const [step, setStep] = useState<Step>(1);
  const [agent, setAgent] = useState<Agent | null>(null);
  const [appliedDraft, setAppliedDraft] = useState<AgentPermissionDraft | null>(null);
  const [agentRevision, setAgentRevision] = useState(0);
  const [profile, setProfile] = useState<AgentProfile | null>(null);
  const [busy, setBusy] = useState(false);
  const [connected, setConnected] = useState(false);
  const [status, setStatus] = useState<CheckStatus | null>(null);
  const [feedback, setFeedback] = useState<{ message: string; error?: boolean } | null>(null);
  const pending = useRef(false);
  const stepHeading = useRef<HTMLHeadingElement>(null);

  useEffect(() => { stepHeading.current?.focus(); }, [step]);

  const updateBusy = useCallback((value: boolean) => {
    pending.current = value;
    setBusy(value);
    onBusy(value);
  }, [onBusy]);

  const goTo = useCallback((next: Step) => {
    setFeedback(null);
    setStatus(null);
    if (next === 1) setAppliedDraft(null);
    setStep(next);
  }, []);

  const profileSaved = useCallback((saved: AgentProfile) => {
    setProfile(saved);
    goTo(4);
  }, [goTo]);

  async function launcherAction(action: 'connect' | 'check') {
    if (!profile || pending.current) return;
    updateBusy(true);
    setFeedback(null);
    setStatus(null);
    try {
      if (action === 'connect') {
        setConnected(false);
        const added = await connectAgentProfile(profile.Name);
        setConnected(true);
        setFeedback({message: added ? 'MCP entry added.' : 'The matching MCP entry is already present.'});
      } else {
        setStatus(await checkAgentProfile(profile.Name));
      }
    } catch (error) {
      const message = errorText(error);
      const canceled = message === 'MCP configuration canceled';
      setFeedback({
        message: canceled ? (action === 'connect' ? 'Connection canceled. Choose Connect to retry.' : 'Setup check canceled. Choose Check setup to retry.') : message,
        error: !canceled,
      });
    } finally {
      updateBusy(false);
    }
  }

  const claude = agent === 'claude';
  const launcher = agent ? agentLabels[agent] : '';
  const file = claude ? 'the selected project’s .mcp.json' : 'the Codex CLI config.toml';
  const canTry = status === null || status === 'configured';

  return <div className="agent-onboarding">
    <Heading kicker="Profiles" title="Set up an agent"
      action={<button className="btn" type="button" disabled={busy} onClick={() => { if (!pending.current) onClose(); }}>Cancel setup</button>}/>
    <ol className="onboarding-progress" aria-label="Setup progress">
      {steps.map((label, index) => <li key={label} aria-current={index + 1 === step ? 'step' : undefined}
        className={index + 1 < step ? 'complete' : undefined}><span className="onboarding-step-number">{index + 1}</span><span>{label}</span></li>)}
    </ol>
    <div className="onboarding-step-header">
      <p className="small">Step {step} of {steps.length}</p>
      <h2 ref={stepHeading} tabIndex={-1}>{titles[step - 1]}</h2>
    </div>
    {step === 1 && <Card title="Agent launcher">
      <p className="sub">Choose the launcher you have installed. In the next step, use a credential from Vault or enter a new one in a native macOS dialog.</p>
      <fieldset className="onboarding-launchers" aria-label="Agent launcher">
        {launchers.map(launcherID => <label key={launcherID} className="onboarding-choice">
          <input type="radio" name="agent-launcher" checked={agent === launcherID} onChange={() => {
            setAgent(launcherID);
            setAgentRevision(revision => revision + 1);
          }}/>
          <span><strong>{agentLabels[launcherID]}</strong><small className="small">{launcherID === 'codex' ? 'Codex user configuration' : 'Claude Code project configuration'}</small></span>
        </label>)}
      </fieldset>
      <PermissionDraft agentRevision={agentRevision} onUse={draft => {
        setAgent(draft.Agent);
        setAppliedDraft(draft);
        goTo(2);
      }}/>
      <div className="actions"><span className="spacer"/>
        <button className="btn primary" type="button" disabled={!agent} onClick={() => goTo(2)}>Next</button>
      </div>
    </Card>}
    {agent && (step === 2 || step === 3) && <SetupPermissions agent={agent} draft={appliedDraft} step={step} onStep={goTo} onBusy={updateBusy}
      onSaved={profileSaved} onCredentialChange={onCredentialChange}/>}
    {step === 4 && profile && <Card title="Saved agent profile" aside={<Badge tone="green">Saved</Badge>}>
      <dl className="onboarding-summary">
        <div><dt>Profile</dt><dd>{profile.Name}</dd></div>
        <div><dt>Launcher</dt><dd>{launcher}</dd></div>
        <div><dt>Credential</dt><dd>{profile.Credential}</dd></div>
        <div><dt>Session limits</dt><dd>{profile.Cap} upstream {profile.Cap === 1 ? 'attempt' : 'attempts'} · {profile.Minutes} min</dd></div>
        <div><dt>Action</dt><dd>{profile.Action === 'api.read'
          ? <><code>{profile.Method} {profile.Endpoint}</code> · {profile.Field ? <>Field <code>{profile.Field}</code></> : 'Status only'}</>
          : 'List OpenAI models'}</dd></div>
        <div><dt>Session approval</dt><dd>{profile.RequireTouchID ? 'Native approval and Touch ID' : 'Native approval'}</dd></div>
      </dl>
      <p className="sub">{claude ? 'Choose your Claude Code project and confirm the change in the native dialog.' : 'Review and confirm the Codex CLI configuration change in the native dialog.'}</p>
      {feedback && <SetupFeedback {...feedback}/>}
      <div className="actions"><span className="spacer"/>
        {!connected && <button className="btn primary" type="button" disabled={busy} onClick={() => void launcherAction('connect')}>{busy ? 'Connecting…' : 'Connect…'}</button>}
        {connected && <button className="btn primary" type="button" disabled={busy} onClick={() => goTo(5)}>Next</button>}
      </div>
    </Card>}
    {step === 5 && profile && <Card title="Launcher configuration">
      <p className="sub">Check the saved MCP entry for <strong>{profile.Name}</strong>. {claude && 'Select the same Claude Code project you chose during Connect.'}</p>
      {status === 'configured' && <SetupFeedback message={`Configured in ${file}. The entry matches this desktop app.`}/>}
      {status === 'missing' && <SetupFeedback message={`Missing MCP entry in ${file}. Go back to Connect and add the entry.`}/>}
      {status === 'conflict' && <SetupFeedback error message={`Conflicting MCP entry in ${file}. Review the entry before running Connect again. Manual MCP configuration is available in Profiles.`}/>}
      {feedback && <SetupFeedback {...feedback}/>}
      <p className="small">Check setup inspects the configuration file. A tool call in {launcher} exercises the connection.</p>
      {canTry && <div className="onboarding-first-call">
        <h3>Try one tool call</h3>
        <ol className="onboarding-next">
          <li>Restart or reload {launcher}.{claude && ' If prompted, enable the project MCP server.'}</li>
          <li>Send this prompt in {launcher}<div className="onboarding-prompt">Use <code>{profile.Action}</code> from the <code>{profile.Name}</code> MCP server once.</div></li>
          <li>Review the native approval dialog. Approve only if the action and limits match your intent.</li>
          <li>Open Sessions to review active access. Open Activity for completed or expired sessions.</li>
        </ol>
      </div>}
      <div className="actions">
        <button className="btn" type="button" disabled={busy} onClick={() => { setConnected(false); goTo(4); }}>Back</button>
        <button className="btn" type="button" disabled={busy} onClick={() => void launcherAction('check')}>{busy ? 'Checking…' : 'Check setup'}</button>
        <span className="spacer"/>
        <button className="btn" type="button" disabled={busy} onClick={() => { if (!pending.current) onClose(); }}>Finish</button>
        <button className="btn primary" type="button" disabled={busy} onClick={() => { if (!pending.current) onSessions(); }}>View Sessions</button>
      </div>
    </Card>}
    <p className="small onboarding-retention">Saved credentials, profiles, and launcher entries stay in place when you leave setup.</p>
  </div>;
}

function SetupFeedback({message, error}: {message: string; error?: boolean}) {
  return <div className={`feedback${error ? ' error' : ''}`} role={error ? 'alert' : 'status'}><Icon name="info"/><span>{message}</span></div>;
}
