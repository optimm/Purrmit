import React, { useCallback, useEffect, useRef, useState, type FormEvent } from 'react';
import { addAPICredential, changeCredential, errorText, listCredentials, localNamePattern, type APIMethod } from './control';
import { endpointHint, validEndpoint } from './api-endpoint';
import { Badge, Card, Icon } from './ui';

export function LocalCredentials({active}: {active: boolean}) {
  const [name, setName] = useState('');
  const [kind, setKind] = useState('ordinary');
  const [method, setMethod] = useState<APIMethod>('GET');
  const [endpoint, setEndpoint] = useState('');
  const [names, setNames] = useState<string[] | null>(null);
  const [loadError, setLoadError] = useState('');
  const [busy, setBusy] = useState('');
  const [feedback, setFeedback] = useState<{message: string; error?: boolean} | null>(null);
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
          <button className="btn danger" type="button" disabled={!!busy} aria-label={`Remove credential ${target}`}
            onClick={() => void change('RemoveCredential', target)}>
            {busy === `remove:${target}` ? 'Removing…' : 'Remove…'}
          </button>
        </li>)}
      </ul>}
    </section>
  </Card>;
}
