import assert from 'node:assert/strict';
import test from 'node:test';
import { timelineRows } from '../src/timeline-data.ts';

const session = (ID, overrides = {}) => ({
  ID, Agent: 'codex', Credential: 'Team token', Profile: 'Read only',
  Action: 'pull-request', Method: 'HEAD', Events: [], ...overrides,
});
const event = (At, Decision = 'approved') => ({ At, Decision, Reason: '', Attempt: 0 });
const all = { agent: '', decision: '', query: '' };

test('sorts all recorded events by instant and breaks ties by event index', () => {
  const at = '2026-12-30T00:00:00';
  const first = session('first', {
    Events: [
      event(at + '.100000001Z'),
      event(at + '.100000002Z'),
      event(at + '.100000002Z', 'allowed'),
    ],
  });
  const second = session('second', {
    Events: [event('2026-12-30T05:30:00.100000002+05:30'), event(at + 'Z')],
  });
  const empty = session('empty', { Events: null });
  const input = [first, second, empty];
  const before = structuredClone(input);

  assert.deepEqual(timelineRows(input, all).map(({ key }) => key), [
    'first:2', 'first:1', 'second:0', 'first:0', 'second:1',
  ]);
  assert.deepEqual(input, before);
  assert.equal(timelineRows(input, all)[0].event, first.Events[2]);
});

test('combines exact agent and decision filters with case-insensitive session search', () => {
  const approved = event('2026-12-30T00:00:00Z');
  const denied = event('2026-12-30T00:01:00Z', 'denied');
  const first = session('session-01', { Events: [approved, denied] });
  const second = session('session-02', { Agent: 'claude', Events: [denied] });
  const input = [first, second];

  for (const query of [' TEAM ', 'read ON', 'PULL-', 'heAD', 'session-01']) {
    assert.deepEqual(timelineRows(input, { agent: 'codex', decision: 'denied', query }), [
      { session: first, event: denied, key: 'session-01:1' },
    ]);
  }
  assert.deepEqual(timelineRows(input, { ...all, agent: 'code' }), []);
  assert.deepEqual(timelineRows(input, { ...all, decision: 'DENIED' }), []);
  assert.deepEqual(timelineRows(input, { ...all, query: 'denied' }), []);
});
