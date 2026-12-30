export const apiTemplates = [
  {
    id: 'github',
    label: 'GitHub login',
    endpoint: 'https://api.github.com/user',
    field: 'login',
    hint: 'Returns the authenticated GitHub account’s login on success.',
  },
  {
    id: 'gitlab',
    label: 'GitLab.com username',
    endpoint: 'https://gitlab.com/api/v4/user',
    field: 'username',
    hint: 'Returns the authenticated GitLab.com account’s username on success.',
  },
  {
    id: 'cloudflare',
    label: 'Cloudflare user token verification',
    endpoint: 'https://api.cloudflare.com/client/v4/user/tokens/verify',
    field: 'success',
    hint: 'Returns the success flag for the verification request. Cloudflare reports token status in a separate field.',
  },
] as const;
