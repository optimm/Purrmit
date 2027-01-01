import { apiTemplates } from './integration-templates';
type List<T> = T[] | null;
export type Resource = { Repo: string; PR: number };
export type Role = { ID: string; Parent: string; Perform: List<string>; Delegate: List<string> };
export type Action = { Name: string; Version: string; Fields: List<string> };
export type Policy = {
  Human: string; Resource: Resource; HumanPerform: List<string>; HumanDelegate: List<string>;
  Roles: List<Role>; Actions: List<Action>; MaxDuration: number; MaxCap: number;
};
type Plan = {
  Schema: string; Service: string; Creator: string; Resource: Resource;
  Roles: List<Role>; Actions: List<Action>; Duration: number; Deadline: string; Cap: number;
  ProfileName?: string;
};
export type Preview = { Version: number; Digest: string; Plan: Plan; Diff: List<string> };
type VersionRef = { Version: number; Digest: string };
type Attempt = { Page: number; Outcome: string; Reason: string; ReservedAt: string; FinishedAt: string };
type Call = {
  ActorID: string; Action: string; Decision: string; Reason: string; Attempts: List<Attempt>;
  FinishedAt: string; Suppressed: boolean; Replay: boolean;
};
export type Receipt = {
  Version: number; Digest: string; Baseline: VersionRef; RootGrantID: string; Approver: string;
  ApprovedAt: string; Resource: Resource; Pin: string; Used: number; Cap: number;
  ExpiresAt: string; EndTime: string; EndReason: string; Calls: List<Call>;
};
export type ReadResult = {
  pr: { title?: string; draft?: boolean; head?: string } | null;
  checks?: { name?: string; status?: string }[] | null;
};
type RunStatus = { state: string; roles: List<string>; reason?: string; preview?: Preview };
export type Grant = { Receipt: Receipt; HumanOnly: boolean; Run?: RunStatus | null };
export type AccessProfile = { Name: string; HumanOnly: boolean; Checks: boolean; Minutes: number; Cap: number; Credential: string };
export const localNamePattern = /^[a-z][a-z0-9_-]{0,62}$/;
export type Agent = 'codex' | 'claude';
export type AgentPermissionDraft = {
  Agent: Agent;
  Integration: 'openai' | (typeof apiTemplates)[number]['id'];
  Cap: number;
  Minutes: number;
};
const draftQuestionFields = ['agent', 'action', 'attempts', 'minutes', 'instruction'] as const;
const draftQuestionReasons = ['missing', 'ambiguous', 'out_of_range', 'unsupported'] as const;
export type DraftQuestion = {
  field: (typeof draftQuestionFields)[number];
  reason: (typeof draftQuestionReasons)[number];
  text: string;
};
export type PermissionDraftReview =
  | { status: 'ready'; draft: AgentPermissionDraft }
  | { status: 'clarify'; questions: DraftQuestion[] };
export type PermissionSuggestion = {
  agent: Agent | null;
  action: AgentPermissionDraft['Integration'] | null;
  attempts: number | null;
  minutes: number | null;
};
export type LocalModelStatus = {
  State: 'idle' | 'downloading' | 'importing' | 'starting' | 'running' | 'stopping';
  Present: boolean;
  Bytes: number;
  Total: number;
  Error: string;
};
export type LocalModelAction = 'DownloadLocalModel' | 'ImportLocalModel' | 'StartLocalModel' | 'StopLocalModel';
export const agentLabels: Record<Agent, string> = { codex: 'Codex CLI', claude: 'Claude Code' };
export type APIMethod = 'GET' | 'HEAD';
export type AgentProfile = {
  Name: string; Agent: Agent; Credential: string; Cap: number; Minutes: number; RequireTouchID?: boolean;
} & (
  | { Action: 'openai.models.list' }
  | { Action: 'api.read'; Method: APIMethod; Endpoint: string; Field?: string }
);
export type CredentialReminder = { Credential: string; ExpiresOn: string; RotateOn: string };
export type CredentialPolicy = {
  Credential: string; Agent: Agent | 'either' | 'blocked'; Action: AgentProfile['Action'];
  Cap: number; Minutes: number; RequireTouchID: boolean;
};
export type AgentSessionEvent = { At: string; Decision: string; Reason: string; Attempt: number };
export type AgentSession = {
  ID: string; Agent: Agent | 'unverified'; Profile: string; Credential: string;
  Action: string; Method: string; StartedAt: string; ExpiresAt: string; Cap: number; Attempts: number;
  Status: 'active' | 'revoked' | 'expired' | 'exhausted' | 'denied' | 'closed';
  Events: List<AgentSessionEvent>;
};
export type Overview = {
  Policy: Policy; Pending: List<Preview>; Grants: List<Grant>; RuntimeEnabled: boolean; More: boolean;
  Profiles?: List<AccessProfile>; Credential: string;
};
export type AppConfig = { AppID: number; InstallationID: number; RepositoryID: number };
type Response = {
  overview?: Overview; github_app?: AppConfig; preview?: Preview; receipt?: Receipt;
  rejected?: number; run?: RunStatus; read?: ReadResult;
};
type Bridge = {
  Overview: () => Promise<string>;
  StartOffline: () => Promise<string>;
  Preview: (checks: boolean, humanOnly: boolean, minutes: number, cap: number) => Promise<string>;
  PreviewProfile: (name: string, checks: boolean, humanOnly: boolean, minutes: number, cap: number) => Promise<string>;
  CreateProfile: (name: string, humanOnly: boolean, checks: boolean, minutes: number, cap: number, credential: string) => Promise<string>;
  DeleteProfile: (name: string) => Promise<string>;
  Approve: (version: number, digest: string) => Promise<string>;
  Reject: (version: number, digest: string) => Promise<string>;
  Run: (grantID: string) => Promise<string>;
  Read: (grantID: string) => Promise<string>;
  Revoke: (grantID: string) => Promise<string>;
};
export type KeyOperation = 'AddAppKey' | 'VerifyAppKey' | 'RemoveAppKey';
declare global {
  interface Window {
    runtime?: {
      ClipboardSetText?: (text: string) => Promise<boolean>;
      EventsOn: (event: 'desk:review' | 'desk:hidden', listener: () => void) => () => void;
    };
    go?: { main?: { App?: Bridge & Record<KeyOperation, (id: string) => Promise<void>> & {
      ListCredentials: () => Promise<string[]>;
      AgentExecutable: () => Promise<string>;
      TouchIDAvailable: () => Promise<boolean>;
      AddAPICredential: (name: string, method: APIMethod, endpoint: string) => Promise<void>;
      AddCredential: (name: string) => Promise<void>;
      RemoveCredential: (name: string) => Promise<void>;
      ListCredentialReminders: () => Promise<CredentialReminder[] | null>;
      SaveCredentialReminder: (reminder: CredentialReminder) => Promise<void>;
      GetCredentialPolicy: (name: string) => Promise<CredentialPolicy | null>;
      SaveCredentialPolicy: (policy: CredentialPolicy) => Promise<void>;
      RemoveCredentialPolicy: (name: string) => Promise<void>;
      ListAgentSessions: () => Promise<AgentSession[] | null>;
      RevokeAgentSession: (id: string) => Promise<void>;
      ReviewAgentPermissions: (text: string) => Promise<PermissionDraftReview>;
      InterpretAgentPermissions: (text: string) => Promise<{ status: 'confirm'; fields: PermissionSuggestion }>;
      ValidatePermissionSuggestion: (draft: AgentPermissionDraft) => Promise<AgentPermissionDraft>;
      LocalModelStatus: () => Promise<LocalModelStatus>;
      DownloadLocalModel: () => Promise<void>;
      ImportLocalModel: () => Promise<void>;
      StartLocalModel: () => Promise<void>;
      StopLocalModel: () => Promise<void>;
      ListAgentProfiles: () => Promise<AgentProfile[] | null>;
      CreateAgentProfile: (profile: AgentProfile) => Promise<void>;
      CheckAgentProfile: (name: string) => Promise<'configured' | 'missing' | 'conflict'>;
      ConnectAgentProfile: (name: string) => Promise<boolean>;
      DeleteAgentProfile: (name: string) => Promise<void>;
      SetupAvailable: () => Promise<boolean>;
      ManagedOffline: () => Promise<boolean>;
    } } };
  }
}

export async function listAgentSessions(): Promise<AgentSession[]> {
  const bridge = window.go?.main?.App;
  if (!bridge?.ListAgentSessions) throw new Error('Open Purrmit in its native desktop window.');
  return (await bridge.ListAgentSessions()) ?? [];
}

export async function revokeAgentSession(id: string): Promise<void> {
  const bridge = window.go?.main?.App;
  if (!bridge?.RevokeAgentSession) throw new Error('Open Purrmit in its native desktop window.');
  await bridge.RevokeAgentSession(id);
}

export async function reviewAgentPermissions(text: string): Promise<PermissionDraftReview> {
  const bridge = window.go?.main?.App;
  if (!bridge?.ReviewAgentPermissions) throw new Error('The local draft assistant is unavailable.');
  const review = await bridge.ReviewAgentPermissions(text);
  if (review?.status === 'ready') {
    const draft = review.draft;
    if (draft && (draft.Agent === 'codex' || draft.Agent === 'claude') &&
        (draft.Integration === 'openai' || apiTemplates.some(template => template.id === draft.Integration)) &&
        Number.isInteger(draft.Cap) && draft.Cap >= 1 && draft.Cap <= 10 &&
        Number.isInteger(draft.Minutes) && draft.Minutes >= 1 && draft.Minutes <= 15) {
      return review;
    }
  } else if (review?.status === 'clarify' && Array.isArray(review.questions) &&
      review.questions.length > 0 && review.questions.length <= draftQuestionFields.length &&
      review.questions.every(question => question && draftQuestionFields.includes(question.field) &&
        draftQuestionReasons.includes(question.reason) && typeof question.text === 'string' && question.text.trim()) &&
      new Set(review.questions.map(({field}) => field)).size === review.questions.length) {
    return review;
  }
  throw new Error('The local draft is invalid.');
}

export async function interpretAgentPermissions(text: string): Promise<PermissionSuggestion> {
  const bridge = window.go?.main?.App;
  if (!bridge?.InterpretAgentPermissions) throw new Error('The conversational draft assistant is unavailable.');
  const result = await bridge.InterpretAgentPermissions(text);
  const fields = result?.fields;
  const validLimit = (value: number | null, max: number) =>
    value === null || (Number.isInteger(value) && value >= 1 && value <= max);
  if (result?.status !== 'confirm' || !fields ||
      (fields.agent !== null && fields.agent !== 'codex' && fields.agent !== 'claude') ||
      (fields.action !== null && fields.action !== 'openai' && !apiTemplates.some(item => item.id === fields.action)) ||
      !validLimit(fields.attempts, 10) || !validLimit(fields.minutes, 15)) {
    throw new Error('The local interpretation is invalid.');
  }
  return fields;
}

export async function validatePermissionSuggestion(draft: AgentPermissionDraft): Promise<void> {
  const bridge = window.go?.main?.App;
  if (!bridge?.ValidatePermissionSuggestion) throw new Error('Permission validation is unavailable.');
  const checked = await bridge.ValidatePermissionSuggestion({ ...draft });
  if (!checked || checked.Agent !== draft.Agent || checked.Integration !== draft.Integration ||
      checked.Cap !== draft.Cap || checked.Minutes !== draft.Minutes) {
    throw new Error('The confirmed permissions did not match the validation result.');
  }
}

export async function localModelStatus(): Promise<LocalModelStatus> {
  const bridge = window.go?.main?.App;
  if (!bridge?.LocalModelStatus) throw new Error('Local model controls require the native Purrmit window.');
  return bridge.LocalModelStatus();
}

export async function runLocalModelAction(action: LocalModelAction): Promise<void> {
  const bridge = window.go?.main?.App;
  if (!bridge?.[action]) throw new Error('Local model controls require the native Purrmit window.');
  await bridge[action]();
}

export async function listAgentProfiles(): Promise<AgentProfile[]> {
  const bridge = window.go?.main?.App;
  if (!bridge?.ListAgentProfiles) throw new Error('Open Purrmit in its native desktop window.');
  return (await bridge.ListAgentProfiles()) ?? [];
}

export async function touchIDAvailable(): Promise<boolean> {
  return (await window.go?.main?.App?.TouchIDAvailable?.()) === true;
}

export async function createAgentProfile(profile: AgentProfile): Promise<void> {
  const bridge = window.go?.main?.App;
  if (!bridge?.CreateAgentProfile) throw new Error('Open Purrmit in its native desktop window.');
  await bridge.CreateAgentProfile(profile);
}

export async function deleteAgentProfile(name: string): Promise<void> {
  const bridge = window.go?.main?.App;
  if (!bridge?.DeleteAgentProfile) throw new Error('Open Purrmit in its native desktop window.');
  await bridge.DeleteAgentProfile(name);
}

export async function checkAgentProfile(name: string): Promise<'configured' | 'missing' | 'conflict'> {
  const bridge = window.go?.main?.App;
  if (!bridge?.CheckAgentProfile) throw new Error('Open Purrmit in its native desktop window.');
  return await bridge.CheckAgentProfile(name);
}

export async function connectAgentProfile(name: string): Promise<boolean> {
  const bridge = window.go?.main?.App;
  if (!bridge?.ConnectAgentProfile) throw new Error('Open Purrmit in its native desktop window.');
  return await bridge.ConnectAgentProfile(name);
}

export async function listCredentials(): Promise<string[]> {
  const bridge = window.go?.main?.App;
  if (!bridge?.ListCredentials) throw new Error('Open Purrmit in its native desktop window.');
  return (await bridge.ListCredentials()) ?? [];
}

export async function listCredentialReminders(): Promise<CredentialReminder[]> {
  const bridge = window.go?.main?.App;
  if (!bridge?.ListCredentialReminders) throw new Error('Open Purrmit in its native desktop window.');
  return (await bridge.ListCredentialReminders()) ?? [];
}

export async function saveCredentialReminder(reminder: CredentialReminder): Promise<void> {
  const bridge = window.go?.main?.App;
  if (!bridge?.SaveCredentialReminder) throw new Error('Open Purrmit in its native desktop window.');
  await bridge.SaveCredentialReminder(reminder);
}

export async function getCredentialPolicy(name: string): Promise<CredentialPolicy | null> {
  const bridge = window.go?.main?.App;
  if (!bridge?.GetCredentialPolicy) throw new Error('Open Purrmit in its native desktop window.');
  return (await bridge.GetCredentialPolicy(name)) ?? null;
}

export async function saveCredentialPolicy(policy: CredentialPolicy): Promise<void> {
  const bridge = window.go?.main?.App;
  if (!bridge?.SaveCredentialPolicy) throw new Error('Open Purrmit in its native desktop window.');
  await bridge.SaveCredentialPolicy(policy);
}

export async function resetCredentialPolicy(name: string): Promise<void> {
  const bridge = window.go?.main?.App;
  if (!bridge?.RemoveCredentialPolicy) throw new Error('Open Purrmit in its native desktop window.');
  await bridge.RemoveCredentialPolicy(name);
}

export async function agentExecutable(): Promise<string> {
  const bridge = window.go?.main?.App;
  if (!bridge?.AgentExecutable) throw new Error('Open Purrmit in its native desktop window.');
  const path = await bridge.AgentExecutable();
  if (!path?.startsWith('/')) throw new Error('The desktop executable path is unavailable.');
  return path;
}

export async function addAPICredential(name: string, method: APIMethod, endpoint: string): Promise<void> {
  const bridge = window.go?.main?.App;
  if (!bridge?.AddAPICredential) throw new Error('Open Purrmit in its native desktop window.');
  await bridge.AddAPICredential(name, method, endpoint);
}

export async function changeCredential(method: 'AddCredential' | 'RemoveCredential', name: string): Promise<void> {
  const bridge = window.go?.main?.App;
  if (!bridge?.[method]) throw new Error('Open Purrmit in its native desktop window.');
  await bridge[method](name);
}

export async function manageAppKey(method: KeyOperation, id: string): Promise<void> {
  const bridge = window.go?.main?.App;
  if (!bridge?.[method]) throw new Error('Open Purrmit in its native desktop window.');
  await bridge[method](id);
}

export async function brokerFlag(method: 'SetupAvailable' | 'ManagedOffline'): Promise<boolean> {
  const bridge = window.go?.main?.App;
  try {
    return await bridge?.[method]?.() === true;
  } catch {
    return false;
  }
}

export async function call<K extends keyof Bridge>(method: K, ...args: Parameters<Bridge[K]>): Promise<Response> {
  const bridge = window.go?.main?.App;
  if (!bridge?.[method]) throw new Error('Open Purrmit in its native desktop window.');
  // The method name and its arguments are tied by the generic signature above.
  const invoke = bridge[method] as (...values: Parameters<Bridge[K]>) => Promise<string>;
  return JSON.parse(await invoke.apply(bridge, args)) as Response;
}

export const minutesIn = (duration: number) => duration / 60_000_000_000;
export const maxMinutesIn = (policy: Policy) => Math.floor(minutesIn(policy.MaxDuration));
export const permitsChecks = (policy: Policy, humanOnly: boolean) =>
  ((humanOnly ? policy.HumanPerform : policy.HumanDelegate) ?? []).includes('github.checks.list');
export const scopeText = (resource: Resource) => `${resource.Repo} · PR #${resource.PR}`;
export const errorText = (error: unknown) => error instanceof Error ? error.message : String(error);
export const at = (value: string) => new Date(value).getUTCFullYear() > 1
  ? new Date(value).toISOString().replace('T', ' ').replace(/\.\d{3}Z$/, ' UTC')
  : '—';
export const words = (value: string) => {
  const text = value.replaceAll('_', ' ');
  return text.charAt(0).toUpperCase() + text.slice(1);
};
