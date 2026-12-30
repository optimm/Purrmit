import React, { useCallback, useEffect, useRef, useState, type FormEvent } from 'react';
import {
  addAPICredential, changeCredential, errorText, getCredentialPolicy, listCredentials, localNamePattern,
  resetCredentialPolicy, saveCredentialPolicy, type APIMethod, type CredentialPolicy,
} from './control';
import { endpointHint, validEndpoint } from './api-endpoint';
import { Badge, Card, Icon } from './ui';

type PolicyEditor = { draft: CredentialPolicy; saved: boolean; edited: boolean };

function defaultPolicy(name: string): CredentialPolicy {
  return {Credential: name, Agent: 'blocked', Action: 'openai.models.list', Cap: 1, Minutes: 1, RequireTouchID: false};
}

export function LocalCredentials({active}: {active: boolean}) {
  const [name, setName] = useState('');
  const [kind, setKind] = useState('ordinary');
  const [method, setMethod] = useState<APIMethod>('GET');
  const [endpoint, setEndpoint] = useState('');
  const [names, setNames] = useState<string[] | null>(null);
  const [loadError, setLoadError] = useState('');
  const [busy, setBusy] = useState('');
  const [feedback, setFeedback] = useState<{message: string; error?: boolean} | null>(null);
  const [policy, setPolicy] = useState<PolicyEditor | null>(null);
  const pending = useRef(false);
  const validName = localNamePattern.test(name);
  const customAPI = kind === 'api';
  const endpointValid = validEndpoint(endpoint);
  const canAdd = validName && (!customAPI || endpointValid);

  const load = useCallback(async () => {
    setLoadError('');
    try {
      setNames(await listCredentials());
    } catch (error) {
      setLoadError(errorText(error));
    }
  }, []);

  const refresh = useCallback(async () => {
    if (pending.current) return;
    pending.current = true;
    setBusy('list');
    setFeedback(null);
    setPolicy(null);
    try {
      await load();
    } finally {
      pending.current = false;
      setBusy('');
    }
  }, [load]);

  useEffect(() => {
    if (active) void refresh();
  }, [active, refresh]);

  async function change(operation: 'AddCredential' | 'RemoveCredential', target: string) {
    if (pending.current || !localNamePattern.test(target)) return;
    const adding = operation === 'AddCredential';
    pending.current = true;
    setBusy(adding ? 'add' : `remove:${target}`);
    setFeedback(null);
    try {
      if (adding && customAPI) await addAPICredential(target, method, endpoint);
      else await changeCredential(operation, target);
      if (adding) {
        setName('');
        setEndpoint('');
      } else if (policy?.draft.Credential === target) {
        setPolicy(null);
      }
      setFeedback({message: adding ? `Added ${target}.` : `Removed ${target}.`});
      await load();
    } catch (error) {
      const message = errorText(error);
      setFeedback({message, error: message !== 'Keychain action canceled'});
    } finally {
      pending.current = false;
      setBusy('');
    }
  }

  async function openPolicy(target: string) {
    if (pending.current) return;
    setFeedback(null);
    setPolicy(null);
    if (policy?.draft.Credential === target) return;
    pending.current = true;
    setBusy(`policy:${target}`);
    try {
      const saved = await getCredentialPolicy(target);
      setPolicy({draft: saved ?? defaultPolicy(target), saved: saved !== null, edited: false});
    } catch (error) {
      setFeedback({message: errorText(error), error: true});
    } finally {
      pending.current = false;
      setBusy('');
    }
  }

  async function changePolicy(reset: boolean) {
    if (pending.current || !policy) return;
    const {draft} = policy;
    pending.current = true;
    setBusy(reset ? 'policy-reset' : 'policy-save');
    setFeedback(null);
    try {
      if (reset) await resetCredentialPolicy(draft.Credential);
      else await saveCredentialPolicy(draft);
      setPolicy({draft: reset ? defaultPolicy(draft.Credential) : draft, saved: !reset, edited: false});
      setFeedback({message: `Usage policy ${reset ? 'reset' : 'saved'} for ${draft.Credential}.`});
    } catch (error) {
      const message = errorText(error);
      setFeedback({message, error: message !== 'Credential usage policy change canceled'});
    } finally {
      pending.current = false;
      setBusy('');
    }
  }

  function submit(event: FormEvent) {
    event.preventDefault();
    if (canAdd) void change('AddCredential', name);
  }

  return <Card title="Local credentials" aside={<Badge>macOS Keychain</Badge>}>
    <p className="key-description">Enter secrets in the native macOS dialog. Saving a credential grants no access.</p>
    <form className="credential-form" onSubmit={submit}>
      <label>
        <span className="label">Credential type</span>
        <select value={kind} disabled={!!busy} onChange={event => { setKind(event.target.value); setFeedback(null); }}>
          <option value="ordinary">OpenAI key or other secret</option>
          <option value="api">Custom HTTPS API</option>
        </select>
      </label>
      <label>
        <span className="label">Credential name</span>
        <input type="text" value={name} disabled={!!busy} autoComplete="off" autoCapitalize="none"
          spellCheck={false} required maxLength={63} aria-describedby="credential-name-help"
          aria-invalid={name !== '' && !validName}
          onChange={event => { setName(event.target.value); setFeedback(null); }}/>
      </label>
      <p id="credential-name-help" className={name !== '' && !validName ? 'small key-invalid' : 'small'}>
        Use up to 63 lowercase letters, digits, hyphens or underscores. Start with a letter.
      </p>
      {customAPI && <>
        <label><span className="label">HTTP method</span>
          <select value={method} disabled={!!busy} onChange={event => setMethod(event.target.value as APIMethod)}>
            <option value="GET">GET</option>
            <option value="HEAD">HEAD</option>
          </select>
        </label>
        <label><span className="label">Endpoint URL</span>
          <input value={endpoint} disabled={!!busy} onChange={event => setEndpoint(event.target.value)} required maxLength={200}
            placeholder="https://api.example.com/v1/status" autoComplete="off" autoCapitalize="none" spellCheck={false}
            aria-describedby="credential-endpoint-help" aria-invalid={endpoint !== '' && !endpointValid}/>
        </label>
        <p id="credential-endpoint-help" className="small">{endpointHint} Use this exact method and URL in your profile.</p>
      </>}
      <div className="credential-submit">
        <button className="btn primary" type="submit" disabled={!canAdd || !!busy}>
          <Icon name="plus"/>{busy === 'add' ? 'Adding…' : 'Add credential…'}
        </button>
      </div>
    </form>
    {feedback && <div className={`feedback key-feedback${feedback.error ? ' error' : ''}`} role={feedback.error ? 'alert' : 'status'}>
      <Icon name="info"/><span>{feedback.message}</span>
    </div>}
    <section className="credential-list" aria-labelledby="credential-list-heading">
      <div className="credential-list-header">
        <h3 id="credential-list-heading">Saved credentials</h3>
        <button className="btn" type="button" disabled={!!busy} onClick={() => void refresh()} aria-label="Refresh credentials">
          <Icon name="refresh"/>{busy === 'list' ? 'Refreshing…' : 'Refresh'}
        </button>
      </div>
      {loadError && <div className="feedback key-feedback error" role="alert">
        <Icon name="info"/><span>Couldn’t load credentials. {loadError}</span>
      </div>}
      {names === null && !loadError && <p className="credential-empty small" role="status">Loading credentials…</p>}
      {names?.length === 0 && !loadError && <p className="credential-empty small">No saved credentials yet.</p>}
      {!!names?.length && <ul className="credential-rows">
        {names.map(target => <li className="credential-row" key={target}>
          <code>{target}</code>
          <button className="btn" type="button" disabled={!!busy} aria-label={`Usage policy for ${target}`}
            aria-expanded={policy?.draft.Credential === target} onClick={() => void openPolicy(target)}>
            {busy === `policy:${target}` ? 'Loading…' : 'Usage policy'}
          </button>
          <button className="btn danger" type="button" disabled={!!busy} aria-label={`Remove credential ${target}`}
            onClick={() => void change('RemoveCredential', target)}>
            {busy === `remove:${target}` ? 'Removing…' : 'Remove…'}
          </button>
          {policy?.draft.Credential === target && <CredentialPolicyForm editor={policy} busy={busy}
            onEdit={draft => { setFeedback(null); setPolicy({...policy, draft, edited: true}); }}
            onChange={reset => void changePolicy(reset)}/>}
        </li>)}
      </ul>}
    </section>
  </Card>;
}

function CredentialPolicyForm({editor, busy, onEdit, onChange}: {
  editor: PolicyEditor; busy: string; onEdit: (draft: CredentialPolicy) => void; onChange: (reset: boolean) => void;
}) {
  const {draft, saved, edited} = editor;
  return <form className="credential-policy-form" onSubmit={event => { event.preventDefault(); onChange(false); }}>
    <p className="small"><strong>{edited ? 'Unsaved changes.' : saved ? 'Policy saved.' : 'No usage policy saved.'}</strong> A saved policy applies to this Vault name in local Purrmit MCP sessions, including if you add the name again. It blocks manual and unverified use. Allowed sessions still need native approval.</p>
    {draft.Agent === 'blocked' && <p className="small">Block all overrides the action, limits, and Touch ID setting.</p>}
    <fieldset className="credential-policy-fields" disabled={!!busy} aria-label={`Usage policy for ${draft.Credential}`}>
      <label><span className="label">Allowed launcher</span>
        <select value={draft.Agent} onChange={event => onEdit({...draft, Agent: event.target.value as CredentialPolicy['Agent']})}>
          <option value="blocked">Block all local MCP use</option>
          <option value="codex">Verified Codex CLI</option>
          <option value="claude">Verified Claude Code</option>
          <option value="either">Either verified launcher</option>
        </select>
      </label>
      <label><span className="label">Allowed action</span>
        <select value={draft.Action} onChange={event => onEdit({...draft, Action: event.target.value as CredentialPolicy['Action']})}>
          <option value="openai.models.list">List OpenAI models</option>
          <option value="api.read">Read a custom HTTPS API</option>
        </select>
      </label>
      <label><span className="label">Max attempts per session</span>
        <input type="number" required min={1} max={10} step={1} value={draft.Cap || ''}
          onChange={event => onEdit({...draft, Cap: Number(event.target.value)})}/>
      </label>
      <label><span className="label">Max minutes per session</span>
        <input type="number" required min={1} max={15} step={1} value={draft.Minutes || ''}
          onChange={event => onEdit({...draft, Minutes: Number(event.target.value)})}/>
      </label>
      <label className="credential-policy-touch">
        <input type="checkbox" checked={draft.RequireTouchID}
          onChange={event => onEdit({...draft, RequireTouchID: event.target.checked})}/>
        <span>Require Touch ID in the managed profile</span>
      </label>
      <div className="credential-policy-buttons">
        <button className="btn primary" type="submit">{busy === 'policy-save' ? 'Saving…' : 'Save policy…'}</button>
        {saved && <button className="btn" type="button" onClick={() => onChange(true)}>
          {busy === 'policy-reset' ? 'Resetting…' : 'Reset policy…'}
        </button>}
      </div>
    </fieldset>
  </form>;
}
