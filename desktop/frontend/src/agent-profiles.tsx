import React, { useCallback, useEffect, useRef, useState, type FormEvent } from 'react';
import { agentExecutable, agentLabels, checkAgentProfile, connectAgentProfile, createAgentProfile, deleteAgentProfile, errorText, listAgentProfiles, listCredentials, localNamePattern, touchIDAvailable, type AgentProfile, type Agent, type APIMethod } from './control';
import { validEndpoint, endpointHint } from './api-endpoint';
import { Badge, Card, Icon } from './ui';

const fieldPattern = /^[A-Za-z_][A-Za-z0-9_]{0,63}$/;

export function AgentProfiles() {
  const [profiles, setProfiles] = useState<AgentProfile[] | null>(null);
  const [credentials, setCredentials] = useState<string[] | null>(null);
  const [profileError, setProfileError] = useState('');
  const [credentialError, setCredentialError] = useState('');
  const [feedback, setFeedback] = useState<{message: string; error?: boolean} | null>(null);
  const [setupFeedback, setSetupFeedback] = useState<{name: string; message: string; error?: boolean} | null>(null);
  const [busy, setBusy] = useState('');
  const [creating, setCreating] = useState(false);
  const [name, setName] = useState('');
  const [credential, setCredential] = useState('');
  const [agent, setAgent] = useState<Agent>('codex');
  const [executable, setExecutable] = useState('');
  const [executableError, setExecutableError] = useState('');
  const [action, setAction] = useState<AgentProfile['Action']>('openai.models.list');
  const [method, setMethod] = useState<APIMethod>('GET');
  const [endpoint, setEndpoint] = useState('');
  const [field, setField] = useState('');
  const [cap, setCap] = useState('3');
  const [minutes, setMinutes] = useState('5');
  const [requireTouchID, setRequireTouchID] = useState(false);
  const [hasTouchID, setHasTouchID] = useState(false);
  const pending = useRef(false);
  const duplicate = profiles?.some(profile => profile.Name === name);
  const integerInRange = (value: string, max: number) =>
    Number.isInteger(Number(value)) && Number(value) >= 1 && Number(value) <= max;
  const canCreate = !!profiles && !profileError && !!credentials?.length && !credentialError;
  const customAPI = action === 'api.read';
  const endpointValid = validEndpoint(endpoint);
  const fieldValid = field === '' || fieldPattern.test(field);
  const valid = canCreate && localNamePattern.test(name) && !duplicate && credentials.includes(credential)
    && (!requireTouchID || hasTouchID) && integerInRange(cap, 10) && integerInRange(minutes, 15)
    && (!customAPI || (endpointValid && (method === 'HEAD' || fieldValid)));

  const loadProfiles = useCallback(async () => {
    setProfileError('');
    try {
      const saved = await listAgentProfiles();
      setProfiles(saved);
      return saved;
    } catch (error) {
      setProfileError(errorText(error));
      return null;
    }
  }, []);

  const refresh = useCallback(async () => {
    if (pending.current) return;
    pending.current = true;
    setBusy('list');
    setSetupFeedback(null);
    setCredentialError('');
    setExecutableError('');
    try {
      await Promise.all([
        loadProfiles(),
        touchIDAvailable().then(setHasTouchID, () => setHasTouchID(false)),
        listCredentials().then(setCredentials, error => setCredentialError(errorText(error))),
        agentExecutable().then(setExecutable, error => {
          setExecutable('');
          setExecutableError(errorText(error));
        }),
      ]);
    } finally {
      pending.current = false;
      setBusy('');
    }
  }, [loadProfiles]);

  useEffect(() => { void refresh(); }, [refresh]);

  function openForm() {
    setName('');
    setCredential('');
    setAgent('codex');
    setAction('openai.models.list');
    setMethod('GET');
    setEndpoint('');
    setField('');
    setCap('3');
    setMinutes('5');
    setRequireTouchID(false);
    setFeedback(null);
    setCreating(true);
  }

  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (pending.current || !valid) return;
    pending.current = true;
    setBusy('save');
    setFeedback(null);
    try {
      const limits = { Name: name, Agent: agent, Credential: credential, Cap: Number(cap), Minutes: Number(minutes), RequireTouchID: requireTouchID };
      await createAgentProfile(customAPI
        ? { ...limits, Action: 'api.read', Method: method, Endpoint: endpoint, ...(method === 'GET' && field ? { Field: field } : {}) }
        : { ...limits, Action: 'openai.models.list' });
      setCreating(false);
      setFeedback({message: `Saved ${name}.`});
      await loadProfiles();
    } catch (error) {
      setFeedback({message: errorText(error), error: true});
    } finally {
      pending.current = false;
      setBusy('');
    }
  }

  async function remove(target: string) {
    if (pending.current) return;
    pending.current = true;
    setBusy(`remove:${target}`);
    setSetupFeedback(null);
    setFeedback(null);
    try {
      await deleteAgentProfile(target);
      const saved = await loadProfiles();
      if (saved && !saved.some(profile => profile.Name === target)) setFeedback({message: `Removed ${target}.`});
    } catch (error) {
      const message = errorText(error);
      if (message !== 'Profile removal canceled') setFeedback({message, error: true});
    } finally {
      pending.current = false;
      setBusy('');
    }
  }

  async function connect(profile: AgentProfile) {
    if (pending.current) return;
    pending.current = true;
    setBusy(`connect:${profile.Name}`);
    setSetupFeedback(null);
    setFeedback(null);
    try {
      const added = await connectAgentProfile(profile.Name);
      const launcher = agentLabels[profile.Agent];
      const result = added
        ? `Added the MCP configuration for ${profile.Name} to ${launcher}.`
        : `The MCP configuration for ${profile.Name} is already present in ${launcher}.`;
      const trust = profile.Agent === 'claude' ? ' If prompted, enable the project MCP server in Claude Code.' : '';
      setFeedback({message: `${result} Restart or reload ${launcher} to apply it.${trust} The MCP session still requires approval.`});
    } catch (error) {
      const message = errorText(error);
      const canceled = message === 'MCP configuration canceled';
      setFeedback({message: canceled ? 'MCP configuration canceled.' : message, error: !canceled});
    } finally {
      pending.current = false;
      setBusy('');
    }
  }

  async function checkSetup(profile: AgentProfile) {
    if (pending.current) return;
    pending.current = true;
    setBusy(`check:${profile.Name}`);
    setFeedback(null);
    setSetupFeedback(null);
    const claude = profile.Agent === 'claude';
    const launcher = agentLabels[profile.Agent];
    const scope = claude ? 'the selected project’s .mcp.json' : 'the Codex CLI config.toml';
    try {
      const status = await checkAgentProfile(profile.Name);
      const messages = {
        configured: `Configured in ${scope}. Restart or reload ${launcher} if needed.${claude ? ' Enable the project MCP server if prompted.' : ''} This file check cannot verify client approval or activity. See Sessions for recorded activity.`,
        missing: `No MCP entry in ${scope}. Use Connect for a desktop Vault credential or follow Manual MCP configuration for a CLI-added credential.`,
        conflict: `The existing MCP entry in ${scope} differs from this desktop app’s setup. Review it against Manual MCP configuration. For a CLI-added credential, confirm the command points to the trusted CLI executable.`,
      };
      setSetupFeedback({name: profile.Name, message: messages[status]});
    } catch (error) {
      const message = errorText(error);
      const canceled = message === 'MCP configuration canceled';
      setSetupFeedback({name: profile.Name, message: canceled ? 'Setup check canceled.' : message, error: !canceled});
    } finally {
      pending.current = false;
      setBusy('');
    }
  }

  return <Card title="Agent permission profiles">
    <p className="sub">Set limits for OpenAI model listing or a custom HTTPS API read. Each profile applies to the selected launcher and requires native approval for each MCP session.</p>
    <div className="actions">
      <button className="btn" type="button" disabled={!!busy} onClick={() => void refresh()} aria-label="Refresh agent profiles and credentials">
        <Icon name="refresh"/>{busy === 'list' ? 'Refreshing…' : 'Refresh'}
      </button>
      {!creating && <button className="btn primary" type="button" disabled={!canCreate || !!busy} onClick={openForm}>
        <Icon name="plus"/>New agent profile
      </button>}
    </div>
    {credentialError ? <p className="feedback error profile-feedback" role="alert">Couldn’t load credentials. {credentialError}</p> :
      credentials?.length === 0 && <p className="small profile-feedback">Add a credential in Vault, then refresh.</p>}
    {creating && <form className="agent-profile-form" onSubmit={save}>
      <fieldset disabled={!!busy}>
        <div className="form-layout">
          <label className="form-resource"><span className="label">Profile name</span>
            <input value={name} onChange={event => setName(event.target.value)} required maxLength={63} placeholder="openai-models"
              autoComplete="off" autoCapitalize="none" spellCheck={false} aria-describedby="agent-profile-name-hint"
              aria-invalid={!!duplicate || (name !== '' && !localNamePattern.test(name))}/>
            <small className="field-hint" id="agent-profile-name-hint">{duplicate ? 'An agent profile with this name already exists.' :
              'Start with a lowercase letter. Use up to 63 lowercase letters, digits, underscores or hyphens.'}</small>
          </label>
          <label><span className="label">Request cap (1–10)</span>
            <input type="number" value={cap} onChange={event => setCap(event.target.value)} required min={1} max={10} step={1}/>
          </label>
          <label><span className="label">Lifetime (1–15 min)</span>
            <input type="number" value={minutes} onChange={event => setMinutes(event.target.value)} required min={1} max={15} step={1}/>
          </label>
        </div>
        <div className="profile-fields">
          <label><span className="label">Agent launcher</span>
            <select value={agent} onChange={event => setAgent(event.target.value as Agent)}>
              <option value="codex">{agentLabels.codex}</option>
              <option value="claude">{agentLabels.claude}</option>
            </select>
          </label>
          <label><span className="label">Action</span>
            <select value={action} onChange={event => {
              setAction(event.target.value as AgentProfile['Action']);
              setCredential('');
            }}>
              <option value="openai.models.list">List OpenAI models</option>
              <option value="api.read">Read a custom HTTPS API</option>
            </select>
          </label>
          <label><span className="label">{customAPI ? 'API credential' : 'OpenAI credential'}</span>
            <select value={credential} onChange={event => setCredential(event.target.value)} required aria-describedby="agent-profile-credential-hint">
              <option value="">Choose a credential</option>
              {credentials?.map(item => <option key={item} value={item}>{item}</option>)}
            </select>
          </label>
        </div>
        <p id="agent-profile-credential-hint" className="small profile-feedback">{customAPI
          ? 'Choose a custom API credential. Use the exact method and URL saved in Vault.'
          : 'Choose a credential containing an OpenAI API key.'}</p>
        {customAPI && <div className="profile-fields agent-api-fields">
          <label><span className="label">HTTP method</span>
            <select value={method} onChange={event => {
              setMethod(event.target.value as APIMethod);
              setField('');
            }}>
              <option value="GET">GET</option>
              <option value="HEAD">HEAD</option>
            </select>
          </label>
          <label><span className="label">Endpoint URL</span>
            <input value={endpoint} onChange={event => setEndpoint(event.target.value)} required maxLength={200}
              placeholder="https://api.example.com/v1/status" autoComplete="off" autoCapitalize="none" spellCheck={false}
              aria-describedby="agent-profile-endpoint-hint" aria-invalid={endpoint !== '' && !endpointValid}/>
            <small className="field-hint" id="agent-profile-endpoint-hint">{endpointHint}</small>
          </label>
          {method === 'GET' && <label className="agent-api-field"><span className="label">Top-level JSON field (optional)</span>
            <input value={field} onChange={event => setField(event.target.value)} maxLength={64} placeholder="state"
              autoComplete="off" autoCapitalize="none" spellCheck={false}
              aria-describedby="agent-profile-field-hint" aria-invalid={!fieldValid}/>
            <small className="field-hint" id="agent-profile-field-hint">Start with a letter or underscore. Use up to 64 letters, digits or underscores. Leave blank to return only the HTTP status.</small>
          </label>}
        </div>}
        <div className="check-list">
          <label className="check">
            <input type="checkbox" checked={requireTouchID} disabled={!hasTouchID && !requireTouchID}
              onChange={event => setRequireTouchID(event.target.checked)} aria-describedby="agent-profile-touch-id-hint"/>
            <span><strong>Require Touch ID</strong>
              <small id="agent-profile-touch-id-hint">{hasTouchID
                ? 'Ask for Touch ID after native approval on the first tool call in each session.'
                : 'Touch ID is unavailable. On a supported Mac, enroll a fingerprint in System Settings, then refresh.'}</small>
            </span>
          </label>
        </div>
        <div className="actions"><span className="spacer"/>
          <button className="btn" type="button" onClick={() => setCreating(false)}>Cancel</button>
          <button className="btn primary" type="submit" disabled={!valid}>{busy === 'save' ? 'Saving…' : 'Save agent profile'}</button>
        </div>
      </fieldset>
    </form>}
    {feedback && <div className={`feedback profile-feedback${feedback.error ? ' error' : ''}`} role={feedback.error ? 'alert' : 'status'}>
      <Icon name="info"/><span>{feedback.message}</span>
    </div>}
    <section className="credential-list" aria-labelledby="agent-profiles-heading">
      <div className="credential-list-header"><h3 id="agent-profiles-heading">Saved agent profiles</h3></div>
      {!!profiles?.length && <p className="small profile-feedback" id="agent-profile-connect-hint">Use Connect for credentials added in the desktop Vault. Use Manual MCP configuration for CLI-added credentials.</p>}
      {profileError && <p className="feedback error profile-feedback" role="alert">Couldn’t load agent profiles. {profileError}</p>}
      {executableError && <p className="feedback error profile-feedback" role="alert">Couldn’t load the desktop executable path. {executableError}</p>}
      {!profiles && !profileError && <p className="credential-empty small" role="status">Loading agent profiles…</p>}
      {profiles?.length === 0 && !profileError && <p className="credential-empty small">No agent profiles saved.</p>}
      {!!profiles?.length && <ul className="agent-profile-list">
        {profiles.map(profile => <li className="profile-row" key={profile.Name}>
          <div className="profile-row-main">
            <div><strong>{profile.Name}</strong> {profile.RequireTouchID && <Badge>Touch ID required</Badge>}
              <p className="small">{agentLabels[profile.Agent]} · {profile.Credential} · Up to {profile.Minutes} min · {profile.Cap} upstream {profile.Cap === 1 ? 'attempt' : 'attempts'}</p>
              <p className="small">{profile.Action === 'api.read'
                ? <><code>{profile.Method} {profile.Endpoint}</code> · {profile.Field ? <>Field <code>{profile.Field}</code></> : 'Status only'}</>
                : 'List OpenAI models'}</p>
            </div>
            <button className="btn" type="button" disabled={!!busy || !!profileError || !executable} aria-label={`Connect agent profile ${profile.Name}`}
              aria-describedby="agent-profile-connect-hint" onClick={() => void connect(profile)}>{busy === `connect:${profile.Name}` ? 'Connecting…' : 'Connect…'}</button>
            <button className="btn" type="button" disabled={!!busy || !!profileError || !executable} aria-label={`Check setup for ${profile.Name}`}
              onClick={() => void checkSetup(profile)}>{busy === `check:${profile.Name}` ? 'Checking…' : 'Check setup'}</button>
            <button className="btn danger" type="button" disabled={!!busy || !!profileError} aria-label={`Remove agent profile ${profile.Name}`}
              onClick={() => void remove(profile.Name)}>{busy === `remove:${profile.Name}` ? 'Removing…' : 'Remove…'}</button>
          </div>
          {setupFeedback?.name === profile.Name && <div className={`feedback profile-feedback${setupFeedback.error ? ' error' : ''}`} role={setupFeedback.error ? 'alert' : 'status'}>
            <Icon name="info"/><span>{setupFeedback.message}</span>
          </div>}
          {executable && <ProfileConfig profile={profile} executable={executable}/>}
        </li>)}
      </ul>}
    </section>
  </Card>;
}

function ProfileConfig({profile, executable}: {profile: AgentProfile; executable: string}) {
  const [notice, setNotice] = useState('');
  const args = ['agent', 'profile', profile.Name];
  const codex = profile.Agent === 'codex';
  // TOML basic strings share JSON escapes except that TOML also requires DEL to be escaped.
  const command = JSON.stringify(executable).replaceAll('\x7f', '\\u007F');
  const config = codex
    ? `[mcp_servers.${profile.Name}]\ncommand = ${command}\nargs = ${JSON.stringify(args)}`
    : JSON.stringify({ mcpServers: { [profile.Name]: { type: 'stdio', command: executable, args } } }, null, 2);

  async function copy() {
    try {
      if (!(await window.runtime?.ClipboardSetText?.(config))) throw new Error();
      setNotice('Copied MCP configuration.');
    } catch {
      setNotice('Couldn’t copy automatically. Select and copy the configuration below.');
    }
  }

  return <details className="agent-profile-config" onToggle={event => { if (!event.currentTarget.open) setNotice(''); }}>
    <summary>Manual MCP configuration</summary>
    <p className="small">{codex
      ? <>Add this to <code>~/.codex/config.toml</code> or to <code>config.toml</code> in your custom <code>CODEX_HOME</code>.</>
      : <>Add this server to your project’s <code>.mcp.json</code>.</>} The signed {agentLabels[profile.Agent]} process must launch Purrmit directly.</p>
    <p className="small">This path uses the desktop’s Keychain access. For a CLI-added credential, replace it with the absolute path to the <code>bin/purrmit</code> that added it.</p>
    <pre><code>{config}</code></pre>
    <button className="btn" type="button" onClick={() => void copy()}>Copy MCP configuration</button>
    {notice && <p className="small" role="status">{notice}</p>}
  </details>;
}
