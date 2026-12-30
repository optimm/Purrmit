import { useCallback, useEffect, useRef, useState } from 'react';
import { errorText, listCredentialReminders, type CredentialReminder } from './control';

export type ReminderState = {
  byName: ReadonlyMap<string, CredentialReminder> | null;
  error: string;
  refresh: () => Promise<void>;
};

export function useCredentialReminders(active: boolean, today: string): ReminderState {
  const [byName, setByName] = useState<ReminderState['byName']>(null);
  const [error, setError] = useState('');
  const latest = useRef(0);

  const refresh = useCallback(async () => {
    const request = ++latest.current;
    try {
      const reminders = await listCredentialReminders();
      if (request !== latest.current) return;
      setByName(new Map(reminders.map(reminder => [reminder.Credential, reminder])));
      setError('');
    } catch (error) {
      if (request !== latest.current) return;
      setByName(null);
      setError(errorText(error));
    }
  }, []);

  useEffect(() => {
    void refresh();
    const visible = () => { if (!document.hidden) void refresh(); };
    document.addEventListener('visibilitychange', visible);
    window.addEventListener('focus', visible);
    return () => {
      latest.current++;
      document.removeEventListener('visibilitychange', visible);
      window.removeEventListener('focus', visible);
    };
  }, [refresh, today]);
  useEffect(() => {
    if (active) void refresh();
  }, [refresh, active]);

  return { byName, error, refresh };
}
