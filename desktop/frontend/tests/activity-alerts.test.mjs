import assert from 'node:assert/strict';
import test from 'node:test';
import { activityAlerts } from '../src/activity-alerts.ts';

const now = Date.parse('2026-12-30T00:00:00Z');
const at = (secondsAgo) => new Date(now - secondsAgo * 1000).toISOString();
const event = (At, Decision = 'started', Reason = '') => ({ At, Decision, Reason, Attempt: 0 });
const session = (ID, Events, Agent = 'codex', Credential = 'Team token') => ({
  ID, Agent, Credential, Profile: 'Read only', Action: 'api.read', Method: 'GET',
  Status: 'closed', StartedAt: at(0), ExpiresAt: at(0), Cap: 3, Attempts: 0, Events,
});

const denial = (when, reason = 'policy_denied', decision = 'denied') => event(at(when), decision, reason);

test('counts distinct sessions in the latest matching policy-denial window', () => {
  const input = [
    session('one', [denial(900), denial(400), denial(300)]),
    session('two', [denial(899), denial(300, 'profile_unavailable', 'closed')]),
    session('three', [denial(898), denial(0, 'launcher_unverified')]),
    session('four', [denial(200, 'profile_changed', 'closed')]),
    session('outage', [denial(0, 'vault_unavailable', 'closed'), denial(0, 'activity_unavailable')]),
    session('incorrect decision', [denial(0, 'policy_denied', 'allowed')]),
    session('different agent', [denial(100)], 'claude'),
    session('different credential', [denial(0)], 'codex', 'Other token'),
  ];
  const snapshot = structuredClone(input);
  const expected = [{ kind: 'denials', agent: 'codex', credential: 'Team token', count: 4,
    firstAt: at(400), lastAt: at(0), sessionIDs: ['one', 'two', 'four', 'three'] }];
  assert.deepEqual(activityAlerts(input, now), expected);
  assert.deepEqual(activityAlerts([...input].reverse(), now), expected);
  assert.deepEqual(input, snapshot);
  assert.deepEqual(activityAlerts(input.slice(0, 2), now), []);
});

test('counts start events across an inclusive 60-second burst and returns unique IDs', () => {
  const starts = [event(at(64)), event(at(63)), event(at(62)), event(at(61)), event(at(4)), event(at(4)), event(at(4)), event(at(4))];
  assert.deepEqual(activityAlerts([session('one', starts.slice(0, 7))], now), []);
  assert.deepEqual(activityAlerts([session('one', starts), session('two', [event(at(3))])], now), [
    { kind: 'burst', agent: 'codex', credential: 'Team token', count: 8,
      firstAt: at(63), lastAt: at(3), sessionIDs: ['one', 'two'] },
  ]);
});

test('pairs verified and unverified starts on the same credential at an exact UTC boundary', () => {
  const early = session('unverified', [event('2026-12-30T05:20:00.123456789+05:30')], 'unverified');
  const edge = session('verified', [event('2026-12-30T00:00:00.123456789Z')], 'claude');
  const outside = session('outside', [event('2026-12-30T00:00:00.123456790Z')]);
  const nowMs = now + 124;
  assert.deepEqual(activityAlerts([early, outside], nowMs), []);
  assert.deepEqual(activityAlerts([early, { ...edge, Credential: 'Other token' }], nowMs), []);
  assert.deepEqual(activityAlerts([edge, outside], nowMs), []);
  assert.deepEqual(activityAlerts([outside, edge, early], nowMs), [
    { kind: 'mixed', agent: 'multiple', credential: 'Team token', count: 2,
      firstAt: early.Events[0].At, lastAt: edge.Events[0].At, sessionIDs: ['unverified', 'verified'] },
  ]);
});

test('limits evidence to 24 hours inclusive and rejects invalid and future timestamps', () => {
  const old = session('old', [event(at(86400)), event('2026-12-28T23:59:59.999999999Z')], 'unverified');
  const malformed = session('malformed', [event('2026-12-30'), event('2026-12-29T24:00:00Z'), event('2026-12-29T23:59:59')], 'unverified');
  const future = session('future', [event('2026-12-30T00:00:00.000000001Z')], 'unverified');
  const input = [old, malformed, future, session('old verified', [event(at(86400))]),
    session('new verified', [event(at(0))]), session('no events', null)];
  assert.deepEqual(activityAlerts(input, now), [
    { kind: 'mixed', agent: 'multiple', credential: 'Team token', count: 2,
      firstAt: at(86400), lastAt: at(86400), sessionIDs: ['old', 'old verified'] },
  ]);
});

test('sorts alerts by newest instant and breaks equal-time ties by credential', () => {
  const pair = (credential, prefix, timestamp) => [
    session(prefix + '1', [event(at(600))], 'unverified', credential),
    session(prefix + '2', [event(timestamp)], 'codex', credential),
  ];
  const input = [
    ...pair('Bravo', 'b', '2026-12-29T23:59:59.000000002Z'),
    ...pair('Zero', 'z', '2026-12-30T05:29:59.000000001+05:30'),
    ...pair('Alpha', 'a', '2026-12-30T05:29:59.000000002+05:30'),
  ];
  assert.deepEqual(activityAlerts(input, now).map(({ credential }) => credential), ['Alpha', 'Bravo', 'Zero']);
});
