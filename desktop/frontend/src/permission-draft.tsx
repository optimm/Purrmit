import React, { useRef, useState, type FormEvent, type ReactNode } from 'react';
import {
  agentLabels, errorText, interpretAgentPermissions, reviewAgentPermissions, validatePermissionSuggestion,
  type AgentPermissionDraft, type DraftQuestion, type PermissionDraftReview, type PermissionSuggestion,
} from './control';
import { apiTemplates } from './integration-templates';
import { LocalModel } from './local-model';

const examples = [
  ['OpenAI models', 'Let Codex list OpenAI models for 5 minutes with 3 attempts.'],
  ['GitHub login', 'Let Claude read the GitHub login for 5 minutes with 3 attempts.'],
  ['GitLab username', 'Let Codex read the GitLab username for 5 minutes with 3 attempts.'],
  ['Cloudflare token', 'Let Claude verify the Cloudflare token for 5 minutes with 3 attempts.'],
] as const;

const conversationalExample = 'I want to see which models OpenAI offers. Can Codex handle that for me? A cap of three attempts sounds right.';
const modes = [[false, 'Strict wording'], [true, 'Conversational request']] as const;

const draftErrors = new Map([
  ['Use a supported action with one named agent, 1–10 attempts, and 1–15 minutes, or fill in the form manually.',
    'Use one of the example phrases with one agent, 1 to 10 attempts, and 1 to 15 minutes.'],
  ['The local model is unavailable. Fill in the form manually.',
    'Start the local model above or check your own offline llama-server, then try again. You can also continue with manual setup.'],
  ['A local draft is already in progress. Try again or fill in the form manually.',
    'A local draft is already in progress. Try again shortly or continue with manual setup.'],
  ['Use one English permission request of up to 280 bytes. Leave out credentials, saved names, URLs, and unrelated details.',
    'Use one English request for a supported action. Leave out credentials, saved names, URLs, and unrelated details.'],
]);

const questionLabels: Record<DraftQuestion['field'], string> = {
  agent: 'Agent', action: 'Permitted action', attempts: 'Upstream attempt cap', minutes: 'Session lifetime',
  instruction: 'Permission request',
};

type Field = keyof PermissionSuggestion;
type Confirmation = Record<Field, { value: string; confirmed: boolean }>;
type Request = { agentRevision: number; review?: PermissionDraftReview; confirmation?: Confirmation; error?: string };

const actionOptions = [
  { id: 'openai', label: 'OpenAI models', endpoint: 'https://api.openai.com/v1/models', field: null },
  ...apiTemplates,
] as const;

function validLimit(value: string, max: number) {
  const number = Number(value);
  return Number.isInteger(number) && number >= 1 && number <= max;
}

function startConfirmation(suggestion: PermissionSuggestion): Confirmation {
  const entry = (field: Field) => ({value: String(suggestion[field] ?? ''), confirmed: false});
  return {
    agent: entry('agent'), action: entry('action'), attempts: entry('attempts'), minutes: entry('minutes'),
  };
}

function confirmedDraft(confirmation: Confirmation): AgentPermissionDraft | undefined {
  if (Object.values(confirmation).some(entry => !entry.confirmed)) return;
  const {agent, action, attempts, minutes} = confirmation;
  const integration = actionOptions.find(item => item.id === action.value)?.id;
  if ((agent.value !== 'codex' && agent.value !== 'claude') || !integration ||
      !validLimit(attempts.value, 10) || !validLimit(minutes.value, 15)) return;
  return {Agent: agent.value, Integration: integration, Cap: Number(attempts.value), Minutes: Number(minutes.value)};
}

function ActionScope({action}: {action: (typeof actionOptions)[number]}) {
  return <>
    <code>GET {action.endpoint}</code>
    <span>{action.field ? <>Top-level JSON field <code>{action.field}</code></> : 'Returns model IDs'}</span>
  </>;
}

function ConfirmField({field, entry, onConfirm, disabled, invalid, children}: {
  field: Field;
  entry: Confirmation[Field];
  onConfirm: () => void;
  disabled: boolean;
  invalid?: boolean;
  children: ReactNode;
}) {
  const label = questionLabels[field];
  return <div className="onboarding-draft-field">
    <label>
      <span className="label">{label}</span>
      {children}
    </label>
    <div className="onboarding-draft-field-status" id={`setup-suggestion-${field}-status`}>
      <small className="field-hint">{invalid ? 'Enter a whole number in range' : entry.confirmed
        ? 'Confirmed' : entry.value ? 'Unverified suggestion' : 'No suggestion'}</small>
      {!invalid && !entry.confirmed && entry.value && <button type="button" className="text-button" disabled={disabled}
        aria-label={`Confirm suggestion for ${label.toLowerCase()}`} onClick={onConfirm}>Confirm suggestion</button>}
    </div>
  </div>;
}

export function PermissionDraft({agentRevision, onUse}: {
  agentRevision: number;
  onUse: (draft: AgentPermissionDraft) => void;
}) {
  const [open, setOpen] = useState(false);
  const [conversational, setConversational] = useState(false);
  const [text, setText] = useState('');
  const [request, setRequest] = useState<Request | null>(null);
  const [operation, setOperation] = useState<'generate' | 'validate' | null>(null);
  const textarea = useRef<HTMLTextAreaElement>(null);
  const pending = useRef(false);
  const textRevision = useRef(0);
  const result = request?.agentRevision === agentRevision ? request : null;
  const review = result?.review;
  const draft = review?.status === 'ready' ? review.draft : undefined;
  const questions = review?.status === 'clarify' ? review.questions : undefined;
  const proposedAction = actionOptions.find(item => item.id === draft?.Integration);
  const confirmation = result?.confirmation;
  const editedAction = actionOptions.find(item => item.id === confirmation?.action.value);
  const candidate = confirmation && confirmedDraft(confirmation);

  const tooLong = new TextEncoder().encode(text).length > 280;

  function editText(value: string, keepQuestions = false) {
    textRevision.current += 1;
    setText(value);
    setRequest(keepQuestions && questions ? result : null);
  }

  function updateField(field: Field, value: string) {
    if (!confirmation || !result) return;
    textRevision.current += 1;
    const confirmed = field === 'attempts' ? validLimit(value, 10) : field === 'minutes' ? validLimit(value, 15) : value !== '';
    setRequest({agentRevision, confirmation: {...confirmation, [field]: {value, confirmed}}});
  }

  async function generate(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!text.trim() || tooLong || pending.current) return;
    const revision = textRevision.current;
    pending.current = true;
    setOperation('generate');
    setRequest(null);
    try {
      const next: Request = conversational
        ? {agentRevision, confirmation: startConfirmation(await interpretAgentPermissions(text.trim()))}
        : {agentRevision, review: await reviewAgentPermissions(text.trim())};
      if (revision === textRevision.current) setRequest(next);
    } catch (error) {
      if (revision === textRevision.current) {
        const message = draftErrors.get(errorText(error)) ??
          (conversational ? 'Couldn’t interpret this request. Try the example, switch to strict wording, or continue with manual setup.'
            : 'Couldn’t generate a matching draft. Try the example wording or continue with manual setup.');
        setRequest({agentRevision, error: message});
      }
    } finally {
      pending.current = false;
      setOperation(null);
    }
  }

  async function validate(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!candidate || !confirmation || pending.current) return;
    const revision = textRevision.current;
    pending.current = true;
    setOperation('validate');
    setRequest({agentRevision, confirmation});
    try {
      await validatePermissionSuggestion(candidate);
      if (revision === textRevision.current) {
        setRequest({agentRevision, confirmation, review: {status: 'ready', draft: candidate}});
      }
    } catch {
      if (revision === textRevision.current) {
        setRequest({agentRevision, confirmation, error: 'Couldn’t validate the confirmed permissions. Check the fields and try again.'});
      }
    } finally {
      pending.current = false;
      setOperation(null);
    }
  }

  return <details className="onboarding-draft" onToggle={event => setOpen(event.currentTarget.open)}>
    <summary>Draft permissions with local AI <span className="small">Experimental</span></summary>
    <div className="onboarding-draft-content">
      <LocalModel open={open}/>
      <fieldset className="onboarding-draft-modes">
        <legend className="label">Request format</legend>
        {modes.map(([mode, label]) => <label key={label}>
          <input type="radio" name="setup-draft-mode" checked={conversational === mode} onChange={() => {
            editText('');
            setConversational(mode);
          }}/>
          {label}
        </label>)}
      </fieldset>
      <p className="sub" id="setup-draft-privacy">{conversational
        ? <>When you select Send to local model, Purrmit will send your request text to the local model at <code>127.0.0.1:18473</code>. Review and confirm each suggested value on this device.</>
        : <>When you submit your request, Purrmit may send its text to the local model at <code>127.0.0.1:18473</code>. You can also run your own trusted offline llama-server there.</>}
        {' '}Leave out credentials, Vault labels, profile names, and URLs.</p>
      <form onSubmit={generate}>
        <label htmlFor="setup-draft-request"><span className="label">Permission request</span></label>
        <textarea id="setup-draft-request" ref={textarea} value={text} rows={3} required spellCheck={false}
          autoComplete="off" aria-describedby="setup-draft-privacy setup-draft-hint" aria-invalid={tooLong}
          onChange={event => editText(event.target.value, true)}/>
        <small id="setup-draft-hint" className="field-hint">{tooLong
          ? 'Shorten your request to 280 bytes or fewer.'
          : conversational
            ? 'Describe one supported action. You can fill in any missing values after the model responds.'
            : 'Use one English request. You can change the agent, attempt cap, and lifetime in these examples.'}</small>
        <div className="onboarding-draft-actions" aria-label="Fill with an example" role="group">
          {conversational
            ? <button className="text-button" type="button" onClick={() => editText(conversationalExample)}>Try an example</button>
            : examples.map(([label, example]) => <button className="text-button" key={label} type="button"
              onClick={() => editText(example)}>{label}</button>)}
        </div>
        <div role="status" aria-atomic="true">
          {questions && <div className="onboarding-draft-clarify">
            <p className="label">Clarify your request</p>
            <ul>
              {questions.map(({field, text}) => <li key={field}><strong>{questionLabels[field]}</strong><span>{text}</span></li>)}
            </ul>
            <p className="small">Edit your request and select Review updated request.</p>
          </div>}
        </div>
        <div className="onboarding-draft-actions">
          {questions && <button className="text-button" type="button" onClick={() => textarea.current?.focus()}>Edit request</button>}
          <button className="btn" type="submit" disabled={operation !== null || tooLong || !text.trim()}>{conversational
            ? 'Send to local model' : questions ? 'Review updated request' : 'Draft permissions'}</button>
          {operation === 'generate' && <span className="small" role="status">Reviewing your request…</span>}
        </div>
      </form>
      {confirmation && <form className="onboarding-draft-proposal" onSubmit={validate}>
        <p className="label" role="status">Confirm suggested permissions</p>
        <p className="sub">Confirm each suggestion that matches your request. Edit any incorrect value and fill in missing values.</p>
        <div className="onboarding-draft-fields">
          <ConfirmField field="agent" entry={confirmation.agent} disabled={operation !== null}
            onConfirm={() => updateField('agent', confirmation.agent.value)}>
            <select value={confirmation.agent.value} aria-describedby="setup-suggestion-agent-status"
              onChange={event => updateField('agent', event.target.value)}>
              <option value="">Choose an agent</option>
              {Object.entries(agentLabels).map(([id, label]) => <option value={id} key={id}>{label}</option>)}
            </select>
          </ConfirmField>
          <ConfirmField field="action" entry={confirmation.action} disabled={operation !== null}
            onConfirm={() => updateField('action', confirmation.action.value)}>
            <select value={confirmation.action.value} aria-describedby={editedAction
              ? 'setup-suggestion-action-status setup-suggestion-action-scope' : 'setup-suggestion-action-status'}
              onChange={event => updateField('action', event.target.value)}>
              <option value="">Choose an action</option>
              {actionOptions.map(action => <option value={action.id} key={action.id}>{action.label}</option>)}
            </select>
          </ConfirmField>
          {editedAction && <div className="onboarding-draft-scope" id="setup-suggestion-action-scope">
            <ActionScope action={editedAction}/>
          </div>}
          {([['attempts', 10], ['minutes', 15]] as const).map(([field, max]) => {
            const {value} = confirmation[field];
            const invalid = value !== '' && !validLimit(value, max);
            return <ConfirmField key={field} field={field} entry={confirmation[field]} disabled={operation !== null}
              invalid={invalid} onConfirm={() => updateField(field, value)}>
              <input type="number" min={1} max={max} step={1} value={value} aria-invalid={invalid}
                aria-describedby={`setup-suggestion-${field}-status`}
                placeholder={`1–${max}${field === 'minutes' ? ' min' : ''}`}
                onChange={event => updateField(field, event.target.value)}/>
            </ConfirmField>;
          })}
        </div>
        <div className="onboarding-draft-actions">
          <button className="btn" type="submit" disabled={!candidate || operation !== null || !!draft}>Review confirmed permissions</button>
          {operation === 'validate' && <span className="small" role="status">Validating confirmed permissions…</span>}
        </div>
      </form>}
      {result?.error && <p className="feedback error" role="alert">{result.error}</p>}
      {draft && proposedAction && <div className="onboarding-draft-proposal">
        <p className="label" role="status">Review proposed permissions</p>
        <dl className="onboarding-summary">
          <div><dt>Agent</dt><dd>{agentLabels[draft.Agent]}</dd></div>
          <div><dt>Integration</dt><dd>{proposedAction.label}</dd></div>
          <div className="onboarding-integration-wide">
            <dt>Permitted action</dt>
            <dd className="onboarding-draft-scope"><ActionScope action={proposedAction}/></dd>
          </div>
          <div><dt>Upstream attempt cap</dt><dd>{draft.Cap}</dd></div>
          <div><dt>Session lifetime</dt><dd>{draft.Minutes} min</dd></div>
        </dl>
        <p className="small">Check the action and limits against your request. Using the draft prefills the setup form so you can choose a credential and review before saving.</p>
        <button className="btn primary" type="button" disabled={operation !== null}
          onClick={() => { if (!pending.current) onUse(draft); }}>Use draft</button>
      </div>}
    </div>
  </details>;
}
