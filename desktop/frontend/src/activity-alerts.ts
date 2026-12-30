import type { AgentSession } from './control';

type Agent = AgentSession['Agent'];
export type ActivityAlert = {
  kind: 'denials' | 'burst' | 'mixed';
  credential: string;
  agent: Agent | 'multiple';
  firstAt: string;
  lastAt: string;
  count: number;
  sessionIDs: string[];
};

type Activity = { at: string; time: bigint; sessionID: string; agent: Agent };
type AgentActivity = { denials: Activity[]; starts: Activity[] };
type CredentialActivity = { agents: Map<Agent, AgentActivity>; starts: Activity[] };
type RankedAlert = { alert: ActivityAlert; time: bigint };

const nanosecondsPerMs = 1_000_000n;
const minute = 60_000n * nanosecondsPerMs;
const denialReasons = new Set(['policy_denied', 'launcher_unverified', 'profile_changed', 'profile_unavailable']);

function eventTime(at: string): bigint | undefined {
  const parts = /^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2})(?:\.(\d{1,9}))?(Z|[+-]\d{2}:\d{2})$/.exec(at);
  if (!parts) return undefined;
  const [, date, fraction = '', zone] = parts;
  const localTime = Date.parse(date + 'Z');
  if (!Number.isFinite(localTime) || new Date(localTime).toISOString() !== date + '.000Z') return undefined;
  const milliseconds = Date.parse(date + zone);
  if (!Number.isFinite(milliseconds)) return undefined;
  return BigInt(milliseconds) * nanosecondsPerMs + BigInt(fraction.padEnd(9, '0'));
}

function compareText(left: string, right: string): number {
  return left < right ? -1 : Number(left > right);
}

function latestAlert(
  events: Activity[], kind: ActivityAlert['kind'], credential: string, agent: ActivityAlert['agent'],
): RankedAlert | undefined {
  if (!events.length) return undefined;
  events.sort((left, right) =>
    (left.time < right.time ? -1 : Number(left.time > right.time)) ||
    compareText(left.sessionID, right.sessionID) || compareText(left.at, right.at)
  );

  const duration = kind === 'burst' ? minute : 10n * minute;
  const sessions = new Map<string, number>();
  let unverified = 0;
  let start = 0;
  let latest: { start: number; end: number; count: number } | undefined;
  for (let end = 0; end < events.length; end++) {
    const current = events[end];
    sessions.set(current.sessionID, (sessions.get(current.sessionID) ?? 0) + 1);
    if (current.agent === 'unverified') unverified++;
    while (current.time - events[start].time > duration) {
      const expired = events[start++];
      const remaining = sessions.get(expired.sessionID)! - 1;
      if (remaining) sessions.set(expired.sessionID, remaining);
      else sessions.delete(expired.sessionID);
      if (expired.agent === 'unverified') unverified--;
    }
    const count = kind === 'denials' ? sessions.size : end - start + 1;
    const matches = kind === 'denials' ? count >= 3
      : kind === 'burst' ? count >= 8
      : unverified > 0 && unverified < count;
    if (matches) latest = { start, end, count };
  }

  if (!latest) return undefined;
  const first = events[latest.start];
  const last = events[latest.end];
  const sessionIDs = [...new Set(events.slice(latest.start, latest.end + 1).map((event) => event.sessionID))];
  return {
    time: last.time,
    alert: { kind, credential, agent, firstAt: first.at, lastAt: last.at, count: latest.count, sessionIDs },
  };
}

export function activityAlerts(sessions: AgentSession[], nowMs: number): ActivityAlert[] {
  if (!Number.isFinite(nowMs)) return [];
  const wholeMs = Math.floor(nowMs);
  const now = BigInt(wholeMs) * nanosecondsPerMs + BigInt(Math.floor((nowMs - wholeMs) * Number(nanosecondsPerMs)));
  const cutoff = now - 24n * 60n * minute;
  const credentials = new Map<string, CredentialActivity>();
  for (const session of sessions) {
    for (const event of session.Events ?? []) {
      const started = event.Decision === 'started';
      const denied = (event.Decision === 'denied' || event.Decision === 'closed') && denialReasons.has(event.Reason);
      if (!started && !denied) continue;
      const time = eventTime(event.At);
      if (time === undefined || time < cutoff || time > now) continue;

      let credential = credentials.get(session.Credential);
      if (!credential) {
        credential = { agents: new Map(), starts: [] };
        credentials.set(session.Credential, credential);
      }
      let agent = credential.agents.get(session.Agent);
      if (!agent) {
        agent = { denials: [], starts: [] };
        credential.agents.set(session.Agent, agent);
      }
      const activity = { at: event.At, time, sessionID: session.ID, agent: session.Agent };
      if (started) {
        agent.starts.push(activity);
        credential.starts.push(activity);
      } else {
        agent.denials.push(activity);
      }
    }
  }

  const alerts: RankedAlert[] = [];
  for (const [credential, activity] of credentials) {
    const mixed = latestAlert(activity.starts, 'mixed', credential, 'multiple');
    if (mixed) alerts.push(mixed);
    for (const [agent, { denials, starts }] of activity.agents) {
      const denial = latestAlert(denials, 'denials', credential, agent);
      const burst = latestAlert(starts, 'burst', credential, agent);
      if (denial) alerts.push(denial);
      if (burst) alerts.push(burst);
    }
  }

  return alerts.sort((left, right) =>
    (left.time > right.time ? -1 : Number(left.time < right.time)) ||
    compareText(left.alert.credential, right.alert.credential) ||
    compareText(left.alert.agent, right.alert.agent) || compareText(left.alert.kind, right.alert.kind)
  ).map(({ alert }) => alert);
}
