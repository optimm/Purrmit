import type { CredentialReminder } from './control';

const dayMilliseconds = 86_400_000;

export function localCalendarDate(date: Date): string {
  const year = String(date.getFullYear()).padStart(4, '0');
  const month = String(date.getMonth() + 1).padStart(2, '0');
  const day = String(date.getDate()).padStart(2, '0');
  return `${year}-${month}-${day}`;
}

export function reminderStatus(date: string, today: string): 'Overdue' | 'Due today' | 'Due soon' | '' {
  if (!date) return '';
  // ISO date-only values parse as UTC, so a calendar day stays one unit across DST.
  const daysAway = (Date.parse(date) - Date.parse(today)) / dayMilliseconds;
  if (daysAway < 0) return 'Overdue';
  if (daysAway === 0) return 'Due today';
  if (daysAway <= 7) return 'Due soon';
  return '';
}

export function countDueCredentials(reminders: Iterable<CredentialReminder>, today: string): number {
  const due = new Set<string>();
  for (const reminder of reminders) {
    if (reminderStatus(reminder.ExpiresOn, today) || reminderStatus(reminder.RotateOn, today)) {
      due.add(reminder.Credential);
    }
  }
  return due.size;
}
