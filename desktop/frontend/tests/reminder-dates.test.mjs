import assert from 'node:assert/strict';
import test from 'node:test';
import { countDueCredentials, localCalendarDate, reminderStatus } from '../src/reminder-dates.ts';

test('classifies dates through seven calendar days away in the local date window', () => {
  const today = '2026-12-28';
  assert.equal(reminderStatus('', today), '');
  assert.equal(reminderStatus('2026-12-27', today), 'Overdue');
  assert.equal(reminderStatus(today, today), 'Due today');
  assert.equal(reminderStatus('2027-01-04', today), 'Due soon');
  assert.equal(reminderStatus('2027-01-05', today), '');
});

test('uses the local date and counts calendar days across daylight saving changes', () => {
  const previous = process.env.TZ;
  process.env.TZ = 'America/Los_Angeles';
  try {
    const spring = localCalendarDate(new Date('2026-03-08T07:30:00Z'));
    assert.equal(spring, '2026-03-07');
    assert.equal(reminderStatus('2026-03-14', spring), 'Due soon');
    assert.equal(reminderStatus('2026-03-15', spring), '');

    const fall = localCalendarDate(new Date('2026-11-01T06:30:00Z'));
    assert.equal(fall, '2026-10-31');
    assert.equal(reminderStatus('2026-11-07', fall), 'Due soon');
    assert.equal(reminderStatus('2026-11-08', fall), '');
  } finally {
    if (previous === undefined) delete process.env.TZ;
    else process.env.TZ = previous;
  }
});

test('counts each credential once if either date is due', () => {
  const reminders = [
    { Credential: 'both', ExpiresOn: '2026-12-20', RotateOn: '2027-01-02' },
    { Credential: 'rotation', ExpiresOn: '2027-01-05', RotateOn: '2026-12-28' },
    { Credential: 'expiry', ExpiresOn: '2027-01-04', RotateOn: '' },
    { Credential: 'future', ExpiresOn: '2027-01-05', RotateOn: '' },
  ];
  assert.equal(countDueCredentials(reminders, '2026-12-28'), 3);
  assert.equal(countDueCredentials([], '2026-12-28'), 0);
});
