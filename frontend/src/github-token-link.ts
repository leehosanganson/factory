// tokenPage is GitHub's fine-grained personal access token form, used as the plain fallback link.
export const tokenPage = 'https://github.com/settings/personal-access-tokens/new';

// githubTokenLink opens the token form with Factory's name, description, expiry and the three
// write permissions already chosen. Parameter names come from GitHub's "Pre-filling fine-grained
// personal access token details using URL parameters" section; write also grants read.
export function githubTokenLink(): string {
  const params = new URLSearchParams({
    name: 'Factory',
    description: 'Lets Factory read issues and open pull requests in the repositories you choose.',
    expires_in: '90',
    contents: 'write',
    issues: 'write',
    pull_requests: 'write',
  });
  return `${tokenPage}?${params.toString()}`;
}
