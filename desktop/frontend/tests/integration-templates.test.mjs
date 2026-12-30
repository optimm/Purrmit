import assert from 'node:assert/strict';
import test from 'node:test';
import { validEndpoint } from '../src/api-endpoint.ts';
import { apiTemplates } from '../src/integration-templates.ts';

test('maps integration choices to the exact endpoint and response field', () => {
  assert.deepEqual(
    apiTemplates.map(({ id, label, endpoint, field }) => [id, label, endpoint, field]),
    [
      ['github', 'GitHub login', 'https://api.github.com/user', 'login'],
      ['gitlab', 'GitLab.com username', 'https://gitlab.com/api/v4/user', 'username'],
      ['cloudflare', 'Cloudflare user token verification', 'https://api.cloudflare.com/client/v4/user/tokens/verify', 'success'],
    ],
  );
});

test('supplies valid fixed HTTPS endpoints, top-level fields, and display hints', () => {
  for (const { endpoint, field, hint } of apiTemplates) {
    assert.ok(validEndpoint(endpoint), endpoint);
    assert.match(field, /^[a-z][a-z0-9_]*$/);
    assert.ok(hint.trim());
  }
});
