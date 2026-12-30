import type { AgentSession, AgentSessionEvent } from './control';

type TimelineFilters = { agent: string; decision: string; query: string };
type TimelineRow = { session: AgentSession; event: AgentSessionEvent; key: string };

function eventTime(at: string) {
  // Date.parse only retains milliseconds. Sort the full fractional second separately.
  const parts = /^(.*:\d{2})(?:\.(\d{1,9}))?(Z|[+-]\d{2}:\d{2})$/.exec(at);
  if (!parts) return { milliseconds: -Infinity, nanoseconds: 0 };
  const milliseconds = Date.parse(parts[1] + parts[3]);
  return {
    milliseconds: Number.isNaN(milliseconds) ? -Infinity : milliseconds,
    nanoseconds: Number((parts[2] ?? '').padEnd(9, '0')),
  };
}

export function timelineRows(sessions: AgentSession[], filters: TimelineFilters): TimelineRow[] {
  const query = filters.query.trim().toLowerCase();
  return sessions.flatMap((session) => {
    if (filters.agent && session.Agent !== filters.agent) return [];
    const searchable = [session.Credential, session.Profile, session.Action, session.Method, session.ID];
    if (query && !searchable.some((value) => value.toLowerCase().includes(query))) return [];

    return (session.Events ?? []).flatMap((event, index) => {
      if (filters.decision && event.Decision !== filters.decision) return [];
      return [{ session, event, key: session.ID + ':' + index, index, ...eventTime(event.At) }];
    });
  }).sort((left, right) =>
    right.milliseconds - left.milliseconds ||
    right.nanoseconds - left.nanoseconds ||
    right.index - left.index ||
    (left.session.ID < right.session.ID ? -1 : Number(left.session.ID > right.session.ID))
  ).map(({ session, event, key }) => ({ session, event, key }));
}
