import React, { useRef, useState, type FormEvent } from 'react';
import { agentLabels, errorText, reviewAgentPermissions, type AgentPermissionDraft, type DraftQuestion, type PermissionDraftReview } from './control';
import { apiTemplates } from './integration-templates';
import { LocalModel } from './local-model';

const examples = [
  ['OpenAI models', 'Let Codex list OpenAI models for 5 minutes with 3 attempts.'],
  ['GitHub login', 'Let Claude read the GitHub login for 5 minutes with 3 attempts.'],
  ['GitLab username', 'Let Codex read the GitLab username for 5 minutes with 3 attempts.'],
  ['Cloudflare token', 'Let Claude verify the Cloudflare token for 5 minutes with 3 attempts.'],
] as const;

const draftErrors = new Map([
  ['Use a supported action with one named agent, 1–10 attempts, and 1–15 minutes, or fill in the form manually.',
    'Use one of the example phrases with one agent, 1 to 10 attempts, and 1 to 15 minutes.'],
  ['The local model is unavailable. Fill in the form manually.',
    'Start the local model above or check your own offline llama-server, then try again. You can also continue with manual setup.'],
  ['A local draft is already in progress. Try again or fill in the form manually.',
    'A local draft is already in progress. Try again shortly or continue with manual setup.'],
]);

const questionLabels: Record<DraftQuestion['field'], string> = {
  agent: 'Agent', action: 'Permitted action', attempts: 'Upstream attempt cap', minutes: 'Session lifetime',
  instruction: 'Permission request',
};

type Request = { agentRevision: number; review?: PermissionDraftReview; error?: string };

export function PermissionDraft({agentRevision, onUse}: {
  agentRevision: number;
  onUse: (draft: AgentPermissionDraft) => void;
}) {
  const [open, setOpen] = useState(false);
  const [text, setText] = useState('');
  const [request, setRequest] = useState<Request | null>(null);
  const [waiting, setWaiting] = useState(false);
  const textarea = useRef<HTMLTextAreaElement>(null);
  const pending = useRef(false);
  const textRevision = useRef(0);
  const result = request?.agentRevision === agentRevision ? request : null;
  const review = result?.review;
  const draft = review?.status === 'ready' ? review.draft : undefined;
  const questions = review?.status === 'clarify' ? review.questions : undefined;
  const template = apiTemplates.find(item => item.id === draft?.Integration);

  const tooLong = new TextEncoder().encode(text).length > 280;

  function editText(value: string, keepQuestions = false) {
    textRevision.current += 1;
    setText(value);
    setRequest(keepQuestions && questions ? result : null);
  }

  async function generate(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!text.trim() || tooLong || pending.current) return;
    const revision = textRevision.current;
    pending.current = true;
    setWaiting(true);
    setRequest(null);
    try {
      const review = await reviewAgentPermissions(text.trim());
      if (revision === textRevision.current) setRequest({agentRevision, review});
    } catch (error) {
      if (revision === textRevision.current) {
        const message = draftErrors.get(errorText(error)) ??
          'Couldn’t generate a matching draft. Try the example wording or continue with manual setup.';
        setRequest({agentRevision, error: message});
      }
    } finally {
      pending.current = false;
      setWaiting(false);
    }
  }

  return <details className="onboarding-draft" onToggle={event => setOpen(event.currentTarget.open)}>
    <summary>Draft permissions with local AI <span className="small">Experimental</span></summary>
    <div className="onboarding-draft-content">
      <LocalModel open={open}/>
      <p className="sub">When you submit your request, Purrmit may send its text to the local model at <code>127.0.0.1:18473</code>. You can also run your own trusted offline llama-server there. Leave out credentials, Vault labels, profile names, and URLs.</p>
      <form onSubmit={generate}>
        <label htmlFor="setup-draft-request"><span className="label">Permission request</span></label>
        <textarea id="setup-draft-request" ref={textarea} value={text} rows={3} required spellCheck={false}
          autoComplete="off" aria-describedby="setup-draft-hint" aria-invalid={tooLong}
          onChange={event => editText(event.target.value, true)}/>
        <small id="setup-draft-hint" className="field-hint">{tooLong
          ? 'Shorten your request to 280 bytes or fewer.'
          : 'Use one English request. You can change the agent, attempt cap, and lifetime in these examples.'}</small>
        <div className="onboarding-draft-actions" aria-label="Fill with an example" role="group">
          {examples.map(([label, example]) => <button className="text-button" key={label} type="button"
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
          <button className="btn" type="submit" disabled={waiting || tooLong || !text.trim()}>{questions
            ? 'Review updated request' : 'Draft permissions'}</button>
          {waiting && <span className="small" role="status">Reviewing your request…</span>}
        </div>
      </form>
      {result?.error && <p className="feedback error" role="alert">{result.error}</p>}
      {draft && <div className="onboarding-draft-proposal">
        <p className="label" role="status">Review proposed permissions</p>
        <dl className="onboarding-summary">
          <div><dt>Agent</dt><dd>{agentLabels[draft.Agent]}</dd></div>
          <div><dt>Integration</dt><dd>{template?.label ?? 'OpenAI models'}</dd></div>
          <div className="onboarding-integration-wide">
            <dt>Permitted action</dt>
            <dd>{template ? <code>GET {template.endpoint}</code> : 'List OpenAI models'}</dd>
            {template && <dd>Top-level JSON field <code>{template.field}</code></dd>}
          </div>
          <div><dt>Upstream attempt cap</dt><dd>{draft.Cap}</dd></div>
          <div><dt>Session lifetime</dt><dd>{draft.Minutes} min</dd></div>
        </dl>
        <p className="small">Check the action and limits against your request. Using the draft prefills the setup form so you can choose a credential and review before saving.</p>
        <button className="btn primary" type="button" onClick={() => onUse(draft)}>Use draft</button>
      </div>}
    </div>
  </details>;
}
