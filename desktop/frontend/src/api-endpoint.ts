const dnsLabel = '[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?';
const endpointPattern = new RegExp(
  `^https://(?:${dnsLabel}\\.)+([a-z](?:[a-z0-9-]{0,61}[a-z0-9])?)(/[A-Za-z0-9._~/-]*)$`,
);
const reservedSuffixes = new Set(['alt', 'arpa', 'example', 'internal', 'invalid', 'local', 'localhost', 'onion', 'test']);

export function validEndpoint(value: string) {
  const match = endpointPattern.exec(value);
  if (!match || match[0] !== value || value.length > 200 || reservedSuffixes.has(match[1])) return false;
  const path = match[2];
  const segments = path.slice(1, path.endsWith('/') ? -1 : undefined);
  return path === '/' || segments.split('/').every(part => part !== '' && part !== '.' && part !== '..');
}

export const endpointHint = 'Use a lowercase public HTTPS hostname and an explicit path, even if it is only /. Omit ports, queries and fragments.';
