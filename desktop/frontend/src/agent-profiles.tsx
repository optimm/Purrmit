import React, { useCallback, useEffect, useRef, useState, type FormEvent } from 'react';
import { createAgentProfile, deleteAgentProfile, errorText, listAgentProfiles, listCredentials, localNamePattern, type AgentProfile } from './control';
import { Badge, Card, Icon } from './ui';

const dnsLabel = '[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?';
const endpointPattern = new RegExp(
  `^https://(?:${dnsLabel}\\.)+([a-z](?:[a-z0-9-]{0,61}[a-z0-9])?)(/[A-Za-z0-9._~/-]*)$`,
);
const reservedSuffixes = new Set(['alt', 'arpa', 'example', 'internal', 'invalid', 'local', 'localhost', 'onion', 'test']);
const fieldPattern = /^[A-Za-z_][A-Za-z0-9_]{0,63}$/;

function validEndpoint(value: string) {
  const match = endpointPattern.exec(value);
  if (!match || match[0] !== value || value.length > 200 || reservedSuffixes.has(match[1])) return false;
  const path = match[2];
  const segments = path.slice(1, path.endsWith('/') ? -1 : undefined);
  return path === '/' || segments.split('/').every(part => part !== '' && part !== '.' && part !== '..');
}

export function AgentProfiles() {
  const [profiles, setProfiles] = useState<AgentProfile[] | null>(null);
  const [credentials, setCredentials] = useState<string[] | null>(null);
  const [profileError, setProfileError] = useState('');
  const [credentialError, setCredentialError] = useState('');
  const [feedback, setFeedback] = useState<{message: string; error?: boolean} | null>(null);
  const [busy, setBusy] = useState('');
  const [creating, setCreating] = useState(false);
  const [name, setName] = useState('');
  const [credential, setCredential] = useState('');
  const [action, setAction] = useState<AgentProfile['Action']>('openai.models.list');
  const [method, setMethod] = useState<'GET' | 'HEAD'>('GET');
  const [endpoint, setEndpoint] = useState('');
  const [field, setField] = useState('');
  const [cap, setCap] = useState('3');
  const [minutes, setMinutes] = useState('5');
  const pending = useRef(false);
  const duplicate = profiles?.some(profile => profile.Name === name);
  const integerInRange = (value: string, max: number) =>
    Number.isInteger(Number(value)) && Number(value) >= 1 && Number(value) <= max;
  const canCreate = !!profiles && !profileError && !!credentials?.length && !credentialError;
  const customAPI = action === 'api.read';
  const endpointValid = validEndpoint(endpoint);
  const fieldValid = field === '' || fieldPattern.test(field);
  const valid = canCreate && localNamePattern.test(name) && !duplicate && credentials.includes(credential)
    && integerInRange(cap, 10) && integerInRange(minutes, 15)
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
    setCredentialError('');
    try {
      await Promise.all([loadProfiles(), listCredentials().then(setCredentials, error => setCredentialError(errorText(error)))]);
    } finally {
      pending.current = false;
      setBusy('');
    }
  }, [loadProfiles]);

  useEffect(() => { void refresh(); }, [refresh]);

  function openForm() {
    setName('');
    setCredential('');
    setAction('openai.models.list');
    setMethod('GET');
    setEndpoint('');
    setField('');
    setCap('3');
    setMinutes('5');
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
      const limits = { Name: name, Agent: 'codex' as const, Credential: credential, Cap: Number(cap), Minutes: Number(minutes) };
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

  return <Card title="Agent permission profiles" aside={<Badge>Codex CLI</Badge>}>
    <p className="sub">Set reusable limits for OpenAI model listing or a custom HTTPS API read. The signed Codex CLI must launch Purrmit directly. Each MCP session requires native approval before it gets access.</p>
    <div className="actions">
      <button className="btn" type="button" disabled={!!busy} onClick={() => void refresh()} aria-label="Refresh agent profiles and credentials">
        <Icon name="refresh"/>{busy === 'list' ? 'Refreshing…' : 'Refresh'}
      </button>
      {!creating && <button className="btn primary" type="button" disabled={!canCreate || !!busy} onClick={openForm}>
        <Icon name="plus"/>New agent profile
      </button>}
    </div>
    {credentialError ? <p className="feedback error profile-feedback" role="alert">Couldn’t load credentials. {credentialError}</p> :
      credentials?.length === 0 && <p className="small profile-feedback">Enroll a credential with the Purrmit CLI, then refresh. Use <code>vault add NAME --stdin</code> for OpenAI or <code>vault add-api NAME METHOD URL --stdin</code> for a custom API.</p>}
    {creating && <form className="agent-profile-form" onSubmit={save}>
      <fieldset disabled={!!busy}>
        <div className="form-layout">
          <label className="form-resource"><span className="label">Profile name</span>
            <input value={name} onChange={event => setName(event.target.value)} required maxLength={63} placeholder="codex-models"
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
          ? <>Choose a name enrolled with <code>purrmit vault add-api NAME METHOD URL --stdin</code>. The selected method and URL must match enrollment exactly. The list may include credentials for other uses.</>
          : 'Choose an OpenAI key added using the Purrmit CLI. Keys created in Vault use the desktop’s Keychain access controls.'}</p>
        {customAPI && <div className="profile-fields agent-api-fields">
          <label><span className="label">HTTP method</span>
            <select value={method} onChange={event => {
              setMethod(event.target.value as 'GET' | 'HEAD');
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
            <small className="field-hint" id="agent-profile-endpoint-hint">Use a lowercase public hostname and include a path, even if it is only <code>/</code>. The whole URL can be up to 200 characters. Omit ports, queries and fragments.</small>
          </label>
          {method === 'GET' && <label className="agent-api-field"><span className="label">Top-level JSON field (optional)</span>
            <input value={field} onChange={event => setField(event.target.value)} maxLength={64} placeholder="state"
              autoComplete="off" autoCapitalize="none" spellCheck={false}
              aria-describedby="agent-profile-field-hint" aria-invalid={!fieldValid}/>
            <small className="field-hint" id="agent-profile-field-hint">Start with a letter or underscore. Use up to 64 letters, digits or underscores. Leave blank to return only the HTTP status.</small>
          </label>}
        </div>}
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
      {profileError && <p className="feedback error profile-feedback" role="alert">Couldn’t load agent profiles. {profileError}</p>}
      {!profiles && !profileError && <p className="credential-empty small" role="status">Loading agent profiles…</p>}
      {profiles?.length === 0 && !profileError && <p className="credential-empty small">No agent profiles saved.</p>}
      {!!profiles?.length && <ul className="agent-profile-list">
        {profiles.map(profile => <li className="profile-row" key={profile.Name}>
          <div className="profile-row-main">
            <div><strong>{profile.Name}</strong>
              <p className="small">{profile.Credential} · Up to {profile.Minutes} min · {profile.Cap} upstream {profile.Cap === 1 ? 'attempt' : 'attempts'}</p>
              <p className="small">{profile.Action === 'api.read'
                ? <><code>{profile.Method} {profile.Endpoint}</code> · {profile.Field ? <>Field <code>{profile.Field}</code></> : 'Status only'}</>
                : 'List OpenAI models'}</p>
              <code className="agent-profile-command">purrmit agent profile {profile.Name}</code>
            </div>
            <button className="btn danger" type="button" disabled={!!busy || !!profileError} aria-label={`Remove agent profile ${profile.Name}`}
              onClick={() => void remove(profile.Name)}>{busy === `remove:${profile.Name}` ? 'Removing…' : 'Remove…'}</button>
          </div>
        </li>)}
      </ul>}
    </section>
  </Card>;
}
