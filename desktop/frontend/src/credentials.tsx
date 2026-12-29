import React, { useCallback, useEffect, useRef, useState, type FormEvent } from 'react';
import { changeCredential, errorText, listCredentials } from './control';
import { Badge, Card, Icon } from './ui';

const credentialName = /^[a-z][a-z0-9_-]{0,62}$/;

export function LocalCredentials({active}: {active: boolean}) {
  const [name, setName] = useState('');
  const [names, setNames] = useState<string[] | null>(null);
  const [loadError, setLoadError] = useState('');
  const [busy, setBusy] = useState('');
  const [feedback, setFeedback] = useState<{message: string; error?: boolean} | null>(null);
  const pending = useRef(false);
  const validName = credentialName.test(name);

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

  async function change(method: 'AddCredential' | 'RemoveCredential', target: string) {
    if (pending.current || !credentialName.test(target)) return;
    const adding = method === 'AddCredential';
    pending.current = true;
    setBusy(adding ? 'add' : `remove:${target}`);
    setFeedback(null);
    try {
      await changeCredential(method, target);
      if (adding) setName('');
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
    if (validName) void change('AddCredential', name);
  }

  return <Card title="Local credentials" aside={<Badge>macOS Keychain</Badge>}>
    <p className="key-description">Store a secret in your default Keychain. The Vault displays public names only. Saving a credential grants no access. CLI model listing uses a CLI-added credential and requires separate approval.</p>
    <form className="credential-form" onSubmit={submit}>
      <label>
        <span className="label">Credential name</span>
        <input type="text" value={name} disabled={!!busy} autoComplete="off" autoCapitalize="none"
          spellCheck={false} required maxLength={63} aria-describedby="credential-name-help"
          aria-invalid={name !== '' && !validName}
          onChange={event => { setName(event.target.value); setFeedback(null); }}/>
      </label>
      <button className="btn primary" type="submit" disabled={!validName || !!busy}>
        <Icon name="plus"/>{busy === 'add' ? 'Adding…' : 'Add credential…'}
      </button>
      <p id="credential-name-help" className={name !== '' && !validName ? 'small key-invalid' : 'small'}>
        Use up to 63 lowercase letters, digits, hyphens or underscores. Start with a letter. Enter the secret in the native dialog.
      </p>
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
