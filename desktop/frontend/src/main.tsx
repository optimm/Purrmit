import React, { useCallback, useEffect, useRef, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { AgentSessions } from './agent-sessions';
import { AgentProfiles } from './agent-profiles';
import { Approvals } from './approvals';
import { AgentOnboarding } from './onboarding';
import { brokerFlag, call, errorText, listAgentProfiles, scopeText, type AccessProfile, type AppConfig, type Overview, type Preview } from './control';
import { useCredentialReminders } from './credential-reminders';
import { countDueCredentials, localCalendarDate } from './reminder-dates';
import { Badge, Card, Empty, Heading, Icon, Repo } from './ui';
import { Activity, Profiles, Sessions, Vault, type TransientRead } from './workspace';
import './style.css';

const views = {
  approvals: { label: 'Approvals', section: 'Access' },
  sessions: { label: 'Sessions', section: 'Access' },
  vault: { label: 'Vault', section: 'Access' },
  profiles: { label: 'Profiles', section: 'Oversight' },
  activity: { label: 'Activity', section: 'Oversight' },
} as const;
type View = keyof typeof views;
type Mutation = 'Preview' | 'Approve' | 'Reject' | 'Run' | 'Revoke' | 'CreateProfile' | 'DeleteProfile';
type Operation = { name: Mutation; id: string };
type Workspace = { overview: Overview; managedOffline: boolean; app?: AppConfig };

const externalBrokerCommand = 'CGO_ENABLED=1 go install github.com/optimm/Purrmit/cmd/purrmit@v0.1.0-alpha.1\npurrmit serve --repo acme/widget --pr 42';

function WorkspaceSetup({starting, error, start, retry, secondary}: {
  starting: boolean; error: string; start: () => void; retry: () => void; secondary: boolean;
}) {
  return <>
    {!secondary && <Heading kicker="Workspace setup" title="GitHub workspace">
      Start a local example to try the approval and read workflow.
    </Heading>}
    <Card title="Try an offline GitHub example">
      <Repo resource={{Repo: 'acme/widget', PR: 42}}>Example pull request with fixture data</Repo>
      <p className="sub setup-description">Preview and approve a sample pull request read without credentials or network access.</p>
      {error && <p className="feedback error setup-error" role="alert">{error}</p>}
      <div className="actions">
        <button className={secondary ? 'btn' : 'btn primary'} disabled={starting} onClick={start}>{starting ? 'Starting offline workspace…' : 'Start offline workspace'}</button>
      </div>
    </Card>
    <Card title="External broker">
      <p className="sub">Already running a broker on this Mac? Retry the connection.</p>
      <div className="actions"><button className="btn" disabled={starting} onClick={retry}>Retry connection</button></div>
    </Card>
  </>;
}

function FirstRun({primary, starting, onSetup}: {primary: boolean; starting: boolean; onSetup: () => void}) {
  const Title = primary ? 'h1' : 'h2';
  return <section className="first-run" aria-labelledby="first-run-title">
    <div className="kicker">Get started with Purrmit</div>
    <Title id="first-run-title">Give your agent limited access</Title>
    <p className="sub">Connect Codex CLI or Claude Code using a credential you keep in your Mac’s Keychain.</p>
    <ol className="first-run-path">
      <li><Icon name="vault"/><div><strong>Add a credential</strong><p>Enter the secret in a native macOS dialog.</p></div></li>
      <li><Icon name="profiles"/><div><strong>Limit access</strong><p>Set one action, an attempt cap, and a session lifetime.</p></div></li>
      <li><Icon name="sessions"/><div><strong>Connect and review</strong><p>Approve the first tool call and review it in Sessions.</p></div></li>
    </ol>
    <div className="first-run-actions">
      <button className="btn primary" type="button" disabled={starting} onClick={onSetup}>Set up an agent</button>
      <span className="small">Setup works without a GitHub workspace.</span>
    </div>
  </section>;
}

function activeGrant(overview: Overview, id: string) {
  return (overview.Grants ?? []).some(({ Receipt }) => Receipt.RootGrantID === id
    && Receipt.EndReason === 'active' && Date.parse(Receipt.ExpiresAt) > Date.now());
}

function App() {
  const [view, setView] = useState<View>('approvals');
  const [agentSetup, setAgentSetup] = useState(false);
  const [agentSetupBusy, setAgentSetupBusy] = useState(false);
  const [noAgentProfiles, setNoAgentProfiles] = useState(false);
  const setupEntry = useRef<HTMLButtonElement>(null);
  const restoreSetupFocus = useRef(false);
  const focusSessions = useRef(false);
  const sessionsTitle = useRef<HTMLHeadingElement>(null);
  const currentView = useRef<View>('approvals');
  const [workspace, setWorkspace] = useState<Workspace | null>(null);
  const [connectionError, setConnectionError] = useState('');
  const [setupAvailable, setSetupAvailable] = useState(false);
  const [setupError, setSetupError] = useState('');
  const [starting, setStarting] = useState(false);
  const [feedback, setFeedback] = useState<{message: string; error?: boolean} | null>(null);
  const [connecting, setConnecting] = useState(true);
  const [operation, setOperation] = useState<Operation | null>(null);
  const lock = useRef(false);
  const [open, setOpen] = useState(false);
  const [selection, setSelection] = useState<{Version: number; Digest: string} | null>(null);
  const [menuReview, setMenuReview] = useState<'idle' | 'refreshing' | 'ready'>('idle');
  const reviewPending = useRef(false);
  const [readID, setReadID] = useState<string | null>(null);
  const reading = useRef<string | null>(null);
  const [readResult, setReadResult] = useState<TransientRead | null>(null);
  const readGeneration = useRef(0);
  const snapshotGeneration = useRef(0);
  const refreshInFlight = useRef(false);
  const [clock, setClock] = useState(Date.now);
  const today = localCalendarDate(new Date(clock));
  const reminders = useCredentialReminders(view === 'vault', today);
  const dueCredentials = reminders.byName ? countDueCredentials(reminders.byName.values(), today) : 0;
  const vaultCountLabel = dueCredentials === 1 ? '1 credential' : `${dueCredentials} credentials`;
  const viewport = useRef<HTMLDivElement>(null);

  const clearRead = useCallback(() => {
    readGeneration.current++;
    setReadResult(null);
  }, []);

  const refresh = useCallback(async (manual = false): Promise<Overview | null> => {
    const generation = ++snapshotGeneration.current;
    const selectLatest = reviewPending.current && !lock.current;
    refreshInFlight.current = true;
    if (manual) setConnecting(true);
    try {
      const response = await call('Overview');
      if (!response.overview) throw new Error('The broker did not return its workspace policy.');
      const managedOffline = await brokerFlag('ManagedOffline');
      if (generation !== snapshotGeneration.current) return null;
      const overview = response.overview;
      setWorkspace({ overview, app: response.github_app, managedOffline });
      const latest = overview.Pending?.[0];
      const latestRef = latest ? { Version: latest.Version, Digest: latest.Digest } : null;
      if (selectLatest) setSelection(latestRef);
      else if (!reviewPending.current) setSelection(previous => previous ?? latestRef);
      setReadResult(result => result && activeGrant(overview, result.id) ? result : null);
      setConnectionError('');
      return overview;
    } catch (error) {
      const available = await brokerFlag('SetupAvailable');
      if (generation === snapshotGeneration.current) {
        setWorkspace(null);
        clearRead();
        setConnectionError(errorText(error));
        setSetupAvailable(available);
      }
      return null;
    } finally {
      if (generation === snapshotGeneration.current) {
        refreshInFlight.current = false;
        setConnecting(false);
        if (selectLatest) {
          reviewPending.current = false;
          setMenuReview('ready');
        }
      }
    }
  }, [clearRead]);

  const connected = !!workspace;
  useEffect(() => {
    if (view !== 'approvals') return;
    let active = true;
    void listAgentProfiles().then(profiles => {
      if (active) setNoAgentProfiles(profiles.length === 0);
    }, () => {
      if (active) setNoAgentProfiles(false);
    });
    return () => { active = false; };
  }, [view]);
  useEffect(() => { void refresh(true); }, [refresh]);
  useEffect(() => {
    if (!connected) return;
    const timer = window.setInterval(() => { if (!lock.current && !refreshInFlight.current) void refresh(); }, 3000);
    return () => window.clearInterval(timer);
  }, [connected, refresh]);
  useEffect(() => {
    const timer = window.setInterval(() => setClock(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, []);

  const navigate = useCallback((next: View) => {
    if (next === currentView.current) return;
    setAgentSetup(false);
    setNoAgentProfiles(false);
    clearRead();
    setFeedback(null);
    currentView.current = next;
    setView(next);
    viewport.current?.scrollTo(0, 0);
  }, [clearRead]);

  function openAgentSetup() {
    navigate('profiles');
    setAgentSetup(true);
    viewport.current?.scrollTo(0, 0);
  }

  useEffect(() => {
    if (view === 'profiles' && !agentSetup && restoreSetupFocus.current) {
      restoreSetupFocus.current = false;
      setupEntry.current?.focus();
    }
  }, [view, agentSetup]);

  useEffect(() => {
    if (view === 'sessions' && focusSessions.current) {
      focusSessions.current = false;
      sessionsTitle.current?.focus();
    }
  }, [view]);

  useEffect(() => {
    const review = () => {
      reviewPending.current = true;
      setMenuReview('refreshing');
      clearRead();
      setFeedback(null);
      setOpen(false);
      setSelection(null);
      navigate('approvals');
      viewport.current?.scrollTo(0, 0);
      if (!lock.current) void refresh();
    };
    const visibilityChanged = () => {
      if (document.hidden) clearRead();
    };
    const stopReview = window.runtime?.EventsOn('desk:review', review);
    const stopHidden = window.runtime?.EventsOn('desk:hidden', clearRead);
    document.addEventListener('visibilitychange', visibilityChanged);
    return () => {
      stopReview?.();
      stopHidden?.();
      document.removeEventListener('visibilitychange', visibilityChanged);
    };
  }, [clearRead, navigate, refresh]);

  async function startOffline() {
    if (lock.current || refreshInFlight.current) return;
    lock.current = true;
    setStarting(true);
    setSetupError('');
    try {
      const response = await call('StartOffline');
      if (!response.overview) throw new Error('The offline broker did not return its workspace policy.');
      navigate('approvals');
      await refresh();
    } catch (error) {
      setSetupError(errorText(error));
    } finally {
      lock.current = false;
      setStarting(false);
      if (reviewPending.current) void refresh();
    }
  }

  async function mutate(name: Mutation, id: string, perform: () => Promise<string>) {
    if (lock.current) return false;
    lock.current = true;
    setOperation({ name, id });
    setFeedback(null);
    try {
      setFeedback({ message: await perform() });
      return true;
    } catch (error) {
      setFeedback({ message: errorText(error), error: true });
      return false;
    } finally {
      await refresh();
      lock.current = false;
      setOperation(null);
      if (reviewPending.current) void refresh();
    }
  }

  function create(checks: boolean, humanOnly: boolean, minutes: number, cap: number, profileName?: string) {
    void mutate('Preview', '', async () => {
      const response = profileName ? await call('PreviewProfile', profileName, checks, humanOnly, minutes, cap) :
        await call('Preview', checks, humanOnly, minutes, cap);
      if (!response.preview) throw new Error('The broker did not return a request preview.');
      if (!reviewPending.current) setSelection(response.preview);
      setOpen(false);
      return `Request ${response.preview.Version} is ready for review.`;
    });
  }

  function createProfile(profile: AccessProfile) {
    return mutate('CreateProfile', profile.Name, async () => {
      const response = await call('CreateProfile', profile.Name, profile.HumanOnly, profile.Checks, profile.Minutes, profile.Cap, profile.Credential);
      if (!response.overview?.Profiles?.some(item => item.Name === profile.Name)) throw new Error('The broker did not confirm the saved profile.');
      return `Profile ${profile.Name} saved.`;
    });
  }

  function deleteProfile(name: string) {
    return mutate('DeleteProfile', name, async () => {
      const response = await call('DeleteProfile', name);
      if (!response.overview || response.overview.Profiles?.some(item => item.Name === name)) throw new Error('The broker did not confirm the deletion.');
      return `Profile ${name} deleted.`;
    });
  }

  function decide(decision: 'Approve' | 'Reject', preview: Preview) {
    if (reviewPending.current) return;
    void mutate(decision, '', async () => {
      const response = await call(decision, preview.Version, preview.Digest);
      if (decision === 'Approve' && response.receipt) {
        setOpen(false);
        if (!reviewPending.current) navigate('sessions');
        return `Request ${response.receipt.Version} approved. The session is ready to start.`;
      }
      if (decision === 'Reject' && response.rejected === preview.Version) {
        return `Request ${response.rejected} rejected.`;
      }
      throw new Error('The broker did not confirm the decision.');
    });
  }

  async function read(id: string) {
    if (reading.current || lock.current || document.hidden) return;
    clearRead();
    const generation = readGeneration.current;
    reading.current = id;
    setReadID(id);
    setFeedback(null);
    try {
      const response = await call('Read', id);
      const snapshot = await refresh();
      if (readGeneration.current === generation && currentView.current === 'sessions' && !document.hidden) {
        if (response.read && response.receipt?.EndReason === 'active' && snapshot && activeGrant(snapshot, id)) {
          setReadResult({ id, value: response.read });
          setFeedback({ message: 'Read completed.' });
        } else if (snapshot) {
          setFeedback({ message: 'The broker released no data. Review the session receipt in Activity.', error: true });
        }
      }
    } catch (error) {
      if (readGeneration.current === generation) setFeedback({ message: errorText(error), error: true });
      await refresh();
    } finally {
      reading.current = null;
      setReadID(null);
    }
  }

  function act(name: 'Run' | 'Read' | 'Revoke', id: string) {
    if (name === 'Read') {
      void read(id);
      return;
    }
    if (name === 'Revoke') clearRead();
    void mutate(name, id, async () => {
      const response = await call(name, id);
      if (name === 'Run' && response.run) return 'Worker run started.';
      if (name === 'Revoke' && response.receipt?.EndReason === 'revoked') return 'Session revoked.';
      throw new Error('The broker did not confirm the session action.');
    });
  }

  const { overview, app, managedOffline } = workspace ?? {};
  const pending = overview?.Pending ?? [];
  const showFirstRun = view === 'approvals' && noAgentProfiles && pending.length === 0 && !open && menuReview !== 'refreshing';
  const grants = overview?.Grants ?? [];
  const profiles = overview?.Profiles ?? [];
  const selected = pending.find(preview => preview.Version === selection?.Version && preview.Digest === selection.Digest);
  function select(version: number) {
    const preview = pending.find(item => item.Version === version);
    if (preview) setSelection(preview);
  }
  const sessionOperation = operation?.name === 'Run' || operation?.name === 'Revoke'
    ? {name: operation.name, id: operation.id} : null;
  const visibleRead = readResult && overview && activeGrant(overview, readResult.id) && clock < Date.parse(
    grants.find(grant => grant.Receipt.RootGrantID === readResult.id)?.Receipt.ExpiresAt ?? ''
  ) ? readResult : null;

  function section(name: 'Access' | 'Oversight') {
    return <div className="nav-group">
      <div className="group-label">{name}</div>
      {(Object.keys(views) as View[]).filter(key => views[key].section === name).map(key => <button
        key={key} className={`nav ${view === key ? 'active' : ''}`}
        aria-label={key === 'approvals' && pending.length > 0 ? `Approvals, ${pending.length} pending`
          : key === 'vault' && dueCredentials > 0 ? `Vault, ${vaultCountLabel} due within 7 days or overdue` : views[key].label}
        aria-current={view === key ? 'page' : undefined} disabled={agentSetupBusy} onClick={() => navigate(key)}>
        <Icon name={key}/><span className="nav-label">{views[key].label}</span>
        {key === 'approvals' && pending.length > 0 && <span className="count">{pending.length}</span>}
        {key === 'vault' && dueCredentials > 0 && <span className="count vault-count" aria-hidden="true">{dueCredentials}</span>}
      </button>)}
    </div>;
  }

  return <div className="app">
    <aside className="sidebar">
      <div className="workspace"><span className="brand-mark"><Icon name="star"/></span>
        <div className="workspace-copy"><strong>Purrmit</strong><span>Access desk</span></div>
      </div>
      <nav aria-label="Workspace">{section('Access')}{section('Oversight')}</nav>
      <div className="nav-footer">
        {window.runtime && <p className="small menu-hint">Closing hides this window. Use the menu bar shield or bring the app forward from the Dock and use Access.</p>}
        <div className="userchip"><span className="avatar">{overview?.Policy.Human.slice(0, 2).toUpperCase() || 'LW'}</span>
          <div><strong>{overview?.Policy.Human ?? 'Local workspace'}</strong>
            <span>{managedOffline ? 'Local fixture account' : overview ? 'Broker policy account' : 'Broker connection'}</span></div>
        </div>
      </div>
    </aside>
    <main className="content">
      <header className="topline">
        <span className="eyebrow">{!overview && setupAvailable && view === 'approvals' ? 'Workspace setup' : <>{views[view].section} <span aria-hidden="true">/</span> {views[view].label}</>}</span>
        <div className="top-actions">
          <Badge tone={connected ? app ? 'green' : 'amber' : 'neutral'}>{connected ? app ? 'GitHub App' : managedOffline ? 'Offline workspace' : 'Offline broker' : connecting ? 'Connecting' : starting ? 'Starting' : 'GitHub disconnected'}</Badge>
          <button type="button" className="btn icon-button" aria-label="Refresh workspace" title="Refresh workspace" disabled={connecting || starting || !!operation || !!readID || menuReview === 'refreshing'} onClick={() => void refresh(true)}><Icon name="refresh"/></button>
        </div>
      </header>
      <div className="view" ref={viewport}>
        <div className="page">
          {showFirstRun && <FirstRun primary={!overview} starting={starting} onSetup={openAgentSetup}/>}
          <div hidden={view !== 'vault'}><Vault active={view === 'vault'} app={app} policy={overview?.Policy} reminders={reminders} today={today}/></div>
          {view === 'profiles' && agentSetup && <AgentOnboarding onBusy={setAgentSetupBusy} onCredentialChange={reminders.refresh}
            onClose={() => {
              restoreSetupFocus.current = true;
              setAgentSetup(false);
              viewport.current?.scrollTo(0, 0);
            }}
            onSessions={() => { focusSessions.current = true; navigate('sessions'); }}/>}
          {view === 'profiles' && !agentSetup && <>
            <Heading kicker="Reusable limits" title="Profiles" action={<button ref={setupEntry} className="btn primary" type="button" disabled={agentSetupBusy}
              onClick={openAgentSetup}><Icon name="plus"/>Set up an agent</button>}/>
            <AgentProfiles/>
            {!overview && <Card title="GitHub access profiles">
              <p className="sub">{connecting ? 'Connecting to the workspace broker…' : 'Connect to a GitHub workspace broker to manage its access profiles.'}</p>
            </Card>}
          </>}
          {(view === 'sessions' || view === 'activity') && <>
            {view === 'sessions'
              ? <Heading kicker="Granted access" title="Sessions" titleRef={sessionsTitle} action={<button className="btn" onClick={() => navigate('activity')}><Icon name="activity"/>View activity</button>}/>
              : <Heading kicker="Audit trail" title="Activity"/>}
            <AgentSessions key={view} history={view === 'activity'}/>
            {!overview && <Card title={view === 'sessions' ? 'GitHub sessions' : 'GitHub receipts'}>
              <p className="sub">{connecting ? 'Connecting to the workspace broker…' : 'Connect to the workspace broker to view its GitHub records.'}</p>
            </Card>}
          </>}
          {view === 'vault' || agentSetup || (view !== 'approvals' && !overview) ? null : !overview ? connecting ? <Empty title="Connecting to the broker">Loading workspace policy and receipts.</Empty> :
            setupAvailable ? <WorkspaceSetup secondary={showFirstRun} starting={starting} error={setupError} start={() => void startOffline()} retry={() => void refresh(true)}/> :
            <Empty title="Broker disconnected">
              <p>{connectionError || 'The access desk could not load the broker.'}</p>
              <p>Install Purrmit with Go and a C compiler, then start an offline broker in a terminal. Use the same state directory as the desktop.</p>
              <pre className="command"><code>{externalBrokerCommand}</code></pre>
              <button className="btn primary" onClick={() => void refresh(true)}>Retry connection</button>
            </Empty> : <>
              {feedback && <div className={`feedback ${feedback.error ? 'error' : ''}`} role={feedback.error ? 'alert' : 'status'}>
                <Icon name="info"/><span>{feedback.message}</span><button className="btn icon-button" aria-label="Dismiss message" onClick={() => setFeedback(null)}><Icon name="close"/></button>
              </div>}
              {view === 'approvals' && (menuReview === 'refreshing' ? <Empty title="Refreshing approvals">Checking for pending requests.</Empty> :
                <Approvals policy={overview.Policy} profiles={profiles} runtime={overview.RuntimeEnabled} managedOffline={!!managedOffline}
                firstRequest={menuReview === 'idle' && grants.length === 0} pending={pending} selected={selected} select={select}
                busy={!!operation} open={open} setOpen={setOpen} create={create} decide={decide} manageProfiles={() => navigate('profiles')}/>)}
              {view === 'sessions' && <Sessions grants={grants} runtime={overview.RuntimeEnabled} operation={sessionOperation}
                read={visibleRead} readID={readID} dismiss={clearRead} act={act}
                review={version => {
                  if (!pending.some(preview => preview.Version === version)) {
                    setFeedback({ message: `Request ${version} is no longer pending.`, error: true });
                    return;
                  }
                  select(version);
                  navigate('approvals');
                }}/>}
              {view === 'profiles' && <Profiles policy={overview.Policy} profiles={profiles} credential={overview.Credential}
                runtime={overview.RuntimeEnabled} busy={!!operation} create={createProfile} remove={deleteProfile}
                request={() => { setOpen(true); navigate('approvals'); }}/>}
              {view === 'activity' && <Activity grants={grants}/>}
              {overview.More && (view === 'approvals' || view === 'sessions' || view === 'activity') &&
                <p className="small more">The broker returned a limited set of recent records for {scopeText(overview.Policy.Resource)}.</p>}
            </>}
        </div>
      </div>
    </main>
  </div>;
}

const target = document.getElementById('root');
if (target) createRoot(target).render(<App/>);
