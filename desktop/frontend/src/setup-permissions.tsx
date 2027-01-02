import React, { useCallback, useEffect, useRef, useState, type FormEvent } from 'react';
import { endpointHint, validEndpoint } from './api-endpoint';
import { apiTemplates } from './integration-templates';
import {
  addAPICredential, agentLabels, changeCredential, createAgentProfile, errorText, getCredentialPolicy,
  listAgentProfiles, listCredentials, localNamePattern, touchIDAvailable,
  type Agent, type AgentPermissionDraft, type AgentProfile, type APIMethod, type CredentialPolicy,
} from './control';
import { Card } from './ui';

type Scope = { Action: 'openai.models.list' } | { Action: 'api.read'; Method: APIMethod; Endpoint: string };
type Integration = Scope['Action'] | (typeof apiTemplates)[number]['id'];
type Selection = { credential: string; integration: Integration; scope: Scope };
type Feedback = { message: string; error?: boolean };
type Operation = 'loading' | 'continuing' | 'saving';

const nameHint = 'Start with a lowercase letter. Use up to 63 lowercase letters, digits, underscores or hyphens.';
const fieldPattern = /^[A-Za-z_][A-Za-z0-9_]{0,63}$/;

function policyBlock(policy: CredentialPolicy | null, selection: Selection, agent: Agent): string {
  if (!policy) return '';
  if (policy.Credential !== selection.credential) return 'Could not verify the usage policy for this credential.';
  if (policy.Agent === 'blocked') return 'The Vault usage policy blocks local MCP use of this credential.';
  if (policy.Agent !== 'either' && policy.Agent !== agent) return `The Vault usage policy does not allow ${agentLabels[agent]} to use this credential.`;
  if (policy.Action !== selection.scope.Action) return 'The Vault usage policy does not allow this action for the credential.';
  return '';
}

const inRange = (value: string, max: number) =>
  Number.isInteger(Number(value)) && Number(value) >= 1 && Number(value) <= max;

export function SetupPermissions({agent, draft, step, onStep, onSaved, onBusy, onCredentialChange}: {
  agent: Agent;
  draft: AgentPermissionDraft | null;
  step: 2 | 3;
  onStep: (step: 1 | 2 | 3) => void;
  onSaved: (profile: AgentProfile) => void;
  onBusy: (busy: boolean) => void;
  onCredentialChange: () => void;
}) {
  const [labels, setLabels] = useState<string[] | null>(null);
  const [loadError, setLoadError] = useState('');
  const [source, setSource] = useState<'existing' | 'new' | null>(null);
  const [label, setLabel] = useState('');
  const [newLabel, setNewLabel] = useState('');
  const [draftIntegration, setDraftIntegration] = useState<Integration | ''>(
    draft?.Integration === 'openai' ? 'openai.models.list' : draft?.Integration ?? ''
  );
  const [integration, setIntegration] = useState(draftIntegration);
  const [method, setMethod] = useState<APIMethod>('GET');
  const [endpoint, setEndpoint] = useState('');
  const [added, setAdded] = useState<ReadonlyMap<string, Selection>>(() => new Map());
  const [selection, setSelection] = useState<Selection | null>(null);
  const [policy, setPolicy] = useState<CredentialPolicy | null>(null);
  const [profileNames, setProfileNames] = useState<string[]>([]);
  const [name, setName] = useState('');
  const [cap, setCap] = useState(String(draft?.Cap ?? 3));
  const [minutes, setMinutes] = useState(String(draft?.Minutes ?? 5));
  const [field, setField] = useState('');
  const [touch, setTouch] = useState(false);
  const [hasTouch, setHasTouch] = useState(false);
  const [operation, setOperation] = useState<Operation | null>(null);
  const [feedback, setFeedback] = useState<Feedback | null>(null);
  const pending = useRef(false);

  const refresh = useCallback(async () => {
    if (pending.current) return;
    pending.current = true;
    setOperation('loading');
    setLoadError('');
    setFeedback(null);
    try {
      setLabels(await listCredentials());
    } catch (error) {
      setLabels(null);
      setLoadError(errorText(error));
    } finally {
      pending.current = false;
      setOperation(null);
    }
  }, []);
  useEffect(() => { void refresh(); }, [refresh]);

  const adding = (source ?? (labels?.length === 0 ? 'new' : 'existing')) === 'new';
  const credential = adding ? newLabel : label;
  const knownSelection = adding ? undefined : added.get(label);
  const knownScope = knownSelection?.scope;
  const chosenIntegration = knownSelection?.integration ?? integration;
  const template = apiTemplates.find(item => item.id === chosenIntegration);
  const chosenAction = template ? 'api.read' : chosenIntegration;
  const integrationHint = chosenAction === 'openai.models.list' ? 'Have a dedicated OpenAI API key ready.'
    : chosenAction === 'api.read' ? 'Have the integration’s bearer token ready.' : '';
  const chosenMethod = template ? 'GET' : knownScope?.Action === 'api.read' ? knownScope.Method : method;
  const chosenEndpoint = template?.endpoint ?? (knownScope?.Action === 'api.read' ? knownScope.Endpoint : endpoint);
  const duplicateCredential = adding && !!labels?.includes(credential);
  const validCredential = labels !== null && localNamePattern.test(credential) &&
    (adding ? !duplicateCredential : labels.includes(credential));
  const validScope = chosenAction === 'openai.models.list' ||
    (chosenAction === 'api.read' && validEndpoint(chosenEndpoint));

  const maxCap = policy?.Cap ?? 10;
  const maxMinutes = policy?.Minutes ?? 15;
  const requireTouch = touch || policy?.RequireTouchID === true;
  const blocked = selection ? policyBlock(policy, selection, agent) : '';
  const duplicateProfile = profileNames.includes(name);
  const readField = selection?.scope.Action === 'api.read' && selection.scope.Method === 'GET';
  const selectedTemplate = apiTemplates.find(item => item.id === selection?.integration);
  const fieldValid = field === '' || fieldPattern.test(field);
  const canSave = selection && !blocked && localNamePattern.test(name) && !duplicateProfile &&
    inRange(cap, maxCap) && inRange(minutes, maxMinutes) && (!readField || fieldValid) &&
    (!requireTouch || hasTouch);

  function back() {
    if (pending.current && operation !== 'loading') return;
    setFeedback(null);
    onStep(step === 3 ? 2 : 1);
  }

  function resetScope(nextIntegration: Integration | '' = '') {
    setIntegration(nextIntegration);
    setMethod('GET');
    setEndpoint('');
    setSelection(null);
    setField('');
    setFeedback(null);
  }

  async function advance(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (pending.current || !validCredential || !validScope || !chosenIntegration) return;
    const scope: Scope = chosenAction === 'api.read'
      ? { Action: 'api.read', Method: chosenMethod, Endpoint: chosenEndpoint }
      : { Action: 'openai.models.list' };
    const next = { credential, integration: chosenIntegration, scope };
    pending.current = true;
    onBusy(true);
    setOperation('continuing');
    setFeedback(null);
    try {
      if (adding) {
        if (scope.Action === 'api.read') await addAPICredential(credential, scope.Method, scope.Endpoint);
        else await changeCredential('AddCredential', credential);
        onCredentialChange();
        setAdded(previous => new Map(previous).set(credential, next));
        setLabels(previous => [...(previous ?? []), credential].sort());
        setLabel(credential);
        setNewLabel('');
        setSource('existing');
      }
      const [current, profiles, available] = await Promise.all([
        getCredentialPolicy(credential),
        listAgentProfiles(),
        touchIDAvailable().catch(() => false),
      ]);
      const message = policyBlock(current, next, agent);
      if (message) {
        setFeedback({ message, error: true });
        return;
      }
      setPolicy(current);
      setProfileNames(profiles.map(profile => profile.Name));
      setHasTouch(available);
      if (draft && current) {
        const reductions = [];
        if (Number(cap) > current.Cap) reductions.push(`upstream attempt cap from ${cap} to ${current.Cap}`);
        if (Number(minutes) > current.Minutes) reductions.push(`session lifetime from ${minutes} to ${current.Minutes} minutes`);
        if (reductions.length) setFeedback({message: `The Vault usage policy reduced the ${reductions.join(' and ')}. Review the new limits before saving.`});
      }
      setCap(value => Number(value) > (current?.Cap ?? 10) ? String(current?.Cap ?? 10) : value);
      setMinutes(value => Number(value) > (current?.Minutes ?? 15) ? String(current?.Minutes ?? 15) : value);
      const previous = selection?.scope;
      if (selection?.credential !== credential || selection.integration !== next.integration || previous?.Action !== scope.Action ||
          (scope.Action === 'api.read' && previous?.Action === 'api.read' &&
          (scope.Method !== previous.Method || scope.Endpoint !== previous.Endpoint))) setField(template?.field ?? '');
      setSelection(next);
      onStep(3);
    } catch (error) {
      const message = errorText(error);
      setFeedback({ message, error: message !== 'Keychain action canceled' });
    } finally {
      pending.current = false;
      setOperation(null);
      onBusy(false);
    }
  }

  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (pending.current || !canSave) return;
    pending.current = true;
    onBusy(true);
    setOperation('saving');
    setFeedback(null);
    try {
      const current = await getCredentialPolicy(selection.credential);
      setPolicy(current);
      const message = policyBlock(current, selection, agent);
      if (message) {
        setFeedback({ message, error: true });
        return;
      }
      if (!inRange(cap, current?.Cap ?? 10) || !inRange(minutes, current?.Minutes ?? 15) ||
          (current?.RequireTouchID && !requireTouch)) {
        setFeedback({ message: 'The Vault usage policy changed. Review the updated limits and Touch ID setting before saving.', error: true });
        return;
      }
      const limits = { Name: name, Agent: agent, Credential: selection.credential, Cap: Number(cap), Minutes: Number(minutes), RequireTouchID: requireTouch };
      const profile: AgentProfile = { ...limits, ...selection.scope, ...(readField && field ? { Field: field } : {}) };
      await createAgentProfile(profile);
      onSaved(profile);
    } catch (error) {
      setFeedback({ message: errorText(error), error: true });
    } finally {
      pending.current = false;
      setOperation(null);
      onBusy(false);
    }
  }

  const notice = feedback && <p className={`feedback${feedback.error ? ' error' : ''}`} role={feedback.error ? 'alert' : 'status'}>{feedback.message}</p>;
  const backButton = <button className="btn" type="button" disabled={operation === 'continuing' || operation === 'saving'} onClick={back}>Back</button>;

  if (step === 2) return <Card title="Desktop Vault">
    <p className="sub">Vault stores credentials in macOS Keychain. Choose the integration the credential is for.</p>
    <form onSubmit={advance}>
      <fieldset disabled={operation !== null || labels === null}>
        <div className="profile-fields">
          <label><span className="label">Credential source</span>
            <select value={adding ? 'new' : 'existing'} onChange={event => {
              setSource(event.target.value as 'existing' | 'new');
              resetScope(draftIntegration);
            }}>
              <option value="existing" disabled={!labels?.length}>Use a saved desktop Vault credential</option>
              <option value="new">Add a credential</option>
            </select>
          </label>
          {adding ? <label><span className="label">New credential label</span>
            <input value={newLabel} required maxLength={63} onChange={event => setNewLabel(event.target.value)}
              autoComplete="off" autoCapitalize="none" spellCheck={false} aria-describedby="setup-credential-name-hint"
              aria-invalid={duplicateCredential || (newLabel !== '' && !localNamePattern.test(newLabel))}/>
            <small className="field-hint" id="setup-credential-name-hint">{duplicateCredential ? 'This label already exists in Vault.' : nameHint}</small>
          </label> : <label><span className="label">Vault credential label</span>
            <select value={label} required onChange={event => { setLabel(event.target.value); resetScope(draftIntegration); }}>
              <option value="">Choose a label</option>
              {labels?.map(item => <option value={item} key={item}>{item}</option>)}
            </select>
          </label>}
        </div>
        <div className="profile-fields">
          <label className="onboarding-integration-wide"><span className="label" id="setup-integration-label">Integration</span>
            <select value={chosenIntegration} required disabled={knownSelection !== undefined}
              onChange={event => {
                setDraftIntegration('');
                resetScope(event.target.value as Integration | '');
              }} aria-labelledby="setup-integration-label" aria-describedby="setup-integration-hint">
              <option value="">Choose an integration</option>
              <option value="openai.models.list">OpenAI models</option>
              {apiTemplates.map(item => <option value={item.id} key={item.id}>{item.label}</option>)}
              <option value="api.read">Custom HTTPS API</option>
            </select>
            <small className="field-hint" id="setup-integration-hint">{adding
              ? <>{integrationHint && `${integrationHint} `}Purrmit asks for the secret in a native macOS dialog.</>
              : 'For CLI-added credentials, use Manual MCP configuration in Profiles.'}</small>
          </label>
        </div>
        {template && <dl className="onboarding-summary onboarding-integration-preview">
          <div><dt>Permitted action</dt><dd><code>GET {template.endpoint}</code></dd><dd className="field-hint">{template.hint}</dd></div>
        </dl>}
        {chosenIntegration === 'api.read' && <div className="profile-fields agent-api-fields">
          <label><span className="label">HTTP method</span>
            <select value={chosenMethod} disabled={knownScope !== undefined} onChange={event => setMethod(event.target.value as APIMethod)}>
              <option value="GET">GET</option><option value="HEAD">HEAD</option>
            </select>
          </label>
          <label><span className="label">Endpoint URL</span>
            <input value={chosenEndpoint} readOnly={knownScope !== undefined} required maxLength={200}
              onChange={event => setEndpoint(event.target.value)} placeholder="https://api.example.com/v1/status"
              autoComplete="off" autoCapitalize="none" spellCheck={false} aria-describedby="setup-endpoint-hint"
              aria-invalid={chosenEndpoint !== '' && !validEndpoint(chosenEndpoint)}/>
            <small className="field-hint" id="setup-endpoint-hint">{endpointHint} {!adding && 'Enter the exact method and URL saved in Vault.'}</small>
          </label>
        </div>}
      </fieldset>
      {operation === 'loading' && <p className="small" role="status">Loading Vault credentials…</p>}
      {loadError && <p className="feedback error" role="alert">Couldn’t load Vault credentials. {loadError}</p>}
      {notice}
      <div className="actions">
        {backButton}<span className="spacer"/>
        <button className="btn" type="button" disabled={operation !== null} onClick={() => void refresh()}>Refresh Vault</button>
        <button className="btn primary" type="submit" disabled={operation !== null || !validCredential || !validScope}>
          {operation === 'continuing' ? 'Checking…' : adding ? 'Add credential and continue…' : 'Continue'}
        </button>
      </div>
    </form>
  </Card>;

  if (!selection) return null;
  const scope = selection.scope;
  return <Card title="Agent profile">
    <p className="sub">Set limits for this single action. Purrmit asks for native approval when the agent first calls the tool in each session.</p>
    <dl className="onboarding-summary">
      <div><dt>Credential</dt><dd>{selection.credential}</dd></div>
      <div><dt>Launcher</dt><dd>{agentLabels[agent]}</dd></div>
      <div className="onboarding-integration-wide"><dt>Permitted action</dt><dd>{scope.Action === 'api.read' ? <code>{scope.Method} {scope.Endpoint}</code> : 'List OpenAI models'}</dd></div>
    </dl>
    <form onSubmit={save}>
      <fieldset disabled={operation !== null || !!blocked}>
        <div className="profile-fields">
          <label><span className="label">Profile name</span>
            <input value={name} required maxLength={63} autoComplete="off" autoCapitalize="none" spellCheck={false}
              onChange={event => setName(event.target.value)} aria-describedby="setup-profile-name-hint"
              aria-invalid={duplicateProfile || (name !== '' && !localNamePattern.test(name))}/>
            <small className="field-hint" id="setup-profile-name-hint">{duplicateProfile ? 'This profile name already exists.' : nameHint}</small>
          </label>
          <label><span className="label">Upstream attempt cap (1–{maxCap})</span>
            <input type="number" value={cap} required min={1} max={maxCap} step={1}
              onChange={event => setCap(event.target.value)} aria-invalid={cap !== '' && !inRange(cap, maxCap)}/>
          </label>
          <label><span className="label">Session lifetime (1–{maxMinutes} min)</span>
            <input type="number" value={minutes} required min={1} max={maxMinutes} step={1}
              onChange={event => setMinutes(event.target.value)} aria-invalid={minutes !== '' && !inRange(minutes, maxMinutes)}/>
          </label>
          {readField && !selectedTemplate && <label><span className="label">Top-level JSON field (optional)</span>
            <input value={field} maxLength={64} autoComplete="off" autoCapitalize="none" spellCheck={false}
              onChange={event => setField(event.target.value)} aria-describedby="setup-api-field-hint" aria-invalid={!fieldValid}/>
            <small className="field-hint" id="setup-api-field-hint">Start with a letter or underscore. Use up to 64 letters, digits or underscores. Leave blank to return only the HTTP status.</small>
          </label>}
        </div>
        <div className="check-list">
          {selectedTemplate && <label className="check">
            <input type="checkbox" checked={field !== ''} onChange={event => setField(event.target.checked ? selectedTemplate.field : '')}
              aria-describedby="setup-template-field-hint"/>
            <span><strong>Return the <code>{selectedTemplate.field}</code> JSON field</strong>
              <small id="setup-template-field-hint">Clear this option to return only the HTTP status.</small>
            </span>
          </label>}
          <label className="check">
            <input type="checkbox" checked={requireTouch} disabled={policy?.RequireTouchID || (!hasTouch && !touch)}
              onChange={event => setTouch(event.target.checked)} aria-describedby="setup-touch-id-hint"/>
            <span><strong>Require Touch ID</strong>
              <small id="setup-touch-id-hint">{policy?.RequireTouchID ? 'Required by the Vault usage policy. ' : ''}{hasTouch
                ? 'Use Touch ID after native approval on the first tool call in each session.'
                : 'Touch ID is unavailable. If you enroll a fingerprint in System Settings, go back and continue again to recheck.'}</small>
            </span>
          </label>
        </div>
      </fieldset>
      {policy && !blocked && <p className="small">The Vault usage policy caps each session at {maxCap} upstream {maxCap === 1 ? 'attempt' : 'attempts'} and {maxMinutes} {maxMinutes === 1 ? 'minute' : 'minutes'}.</p>}
      {notice}
      <div className="actions">{backButton}<span className="spacer"/>
        <button className="btn primary" type="submit" disabled={operation !== null || !canSave}>{operation === 'saving' ? 'Saving…' : 'Save profile'}</button>
      </div>
    </form>
  </Card>;
}
