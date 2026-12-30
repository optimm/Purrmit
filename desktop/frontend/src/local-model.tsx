import React, { useEffect, useRef, useState } from 'react';
import { errorText, localModelStatus, runLocalModelAction, type LocalModelAction, type LocalModelStatus } from './control';

const busyLabels = {
  downloading: 'Downloading model…',
  importing: 'Importing model…',
  starting: 'Starting local server…',
  stopping: 'Stopping…',
} as const;

function formatBytes(bytes: number) {
  return bytes >= 1e9 ? `${(bytes / 1e9).toFixed(2)} GB` : `${Math.floor(bytes / 1e6)} MB`;
}

export function LocalModel({open}: {open: boolean}) {
  const [status, setStatus] = useState<LocalModelStatus | null>(null);
  const [readError, setReadError] = useState('');
  const [actionError, setActionError] = useState('');
  const [pending, setPending] = useState(false);
  const [stopPending, setStopPending] = useState(false);
  const actionInFlight = useRef(false);
  const stopInFlight = useRef(false);

  useEffect(() => {
    if (!open) return;
    let active = true;
    let timer: number;
    async function refresh() {
      let delay = 1_500;
      try {
        const next = await localModelStatus();
        if (!active) return;
        setStatus(next);
        setReadError('');
        if (next.State !== 'idle' && next.State !== 'running') delay = 350;
      } catch (error) {
        if (!active) return;
        setStatus(null);
        setReadError(errorText(error));
      }
      timer = window.setTimeout(refresh, pending || stopPending ? 350 : delay);
    }
    void refresh();
    return () => {
      active = false;
      window.clearTimeout(timer);
    };
  }, [open, pending, stopPending]);

  async function act(action: LocalModelAction) {
    const stop = action === 'StopLocalModel';
    const inFlight = stop ? stopInFlight : actionInFlight;
    const setInFlight = stop ? setStopPending : setPending;
    if (inFlight.current || (!stop && stopInFlight.current)) return;
    inFlight.current = true;
    setInFlight(true);
    setActionError('');
    try {
      await runLocalModelAction(action);
    } catch (error) {
      setActionError(errorText(error));
    } finally {
      inFlight.current = false;
      setInFlight(false);
    }
  }

  const state = status?.State;
  const present = status?.Present;
  const transferring = status && (state === 'downloading' || state === 'importing');
  const busy = state && state in busyLabels;
  const error = readError || actionError || status?.Error;
  let label = 'Checking model cache…';
  if (readError) label = 'Status unavailable';
  else if (stopPending) label = 'Stopping…';
  else if (busy) label = busyLabels[state as keyof typeof busyLabels];
  else if (pending) label = 'Waiting for Purrmit…';
  else if (state === 'running') label = 'Purrmit server running';
  else if (state === 'idle') label = present ? 'Cached · Purrmit server stopped' : 'Model not cached';

  return <section className="onboarding-local-model" aria-labelledby="setup-local-model-title">
    <div className="onboarding-local-model-header">
      <div>
        <p className="label" id="setup-local-model-title">Local model</p>
        <p className="small">Qwen3.5 2B Q4_K_M · 1.28 GB</p>
      </div>
      <span className="onboarding-local-model-status" role="status">{label}</span>
    </div>
    {transferring && <div className="onboarding-local-model-progress">
      <progress aria-label={state === 'downloading' ? 'Model download progress' : 'Model import progress'}
        value={status.Total > 0 ? status.Bytes : undefined} max={status.Total || undefined}/>
      {status.Total > 0 && <small className="small">{formatBytes(status.Bytes)} of {formatBytes(status.Total)}</small>}
    </div>}
    {state === 'idle' && <div className="onboarding-draft-actions">
      {present && <button className="btn" type="button" disabled={pending || stopPending}
        onClick={() => void act('StartLocalModel')}>Start model</button>}
      {(!present || error) && <>
        <button className="btn" type="button" disabled={pending || stopPending}
          onClick={() => void act('DownloadLocalModel')}>{present ? 'Redownload from Hugging Face' : 'Download from Hugging Face'}</button>
        <button className="btn" type="button" disabled={pending || stopPending}
          onClick={() => void act('ImportLocalModel')}>Import GGUF…</button>
      </>}
    </div>}
    {(state === 'running' || state === 'starting' || transferring) && <div className="onboarding-draft-actions">
      <button className="btn" type="button" disabled={stopPending}
        onClick={() => void act('StopLocalModel')}>{state === 'running' ? 'Stop model' : 'Cancel'}</button>
    </div>}
    {error && <p className="feedback error" role="alert">{error}</p>}
    {state === 'idle' && <p className="small onboarding-local-model-hint">
      {present
        ? <>Starting checks the cached file and requires a trusted local <code>llama-server</code>. Install it with Homebrew or select a trusted copy when prompted.</>
        : <>Download the model or import the matching GGUF from your Mac. Purrmit verifies the file and saves it in its private cache.</>}
    </p>}
    {state === 'running' && <p className="small onboarding-local-model-hint">Stop the model here or quit Purrmit to free its memory.</p>}
  </section>;
}
