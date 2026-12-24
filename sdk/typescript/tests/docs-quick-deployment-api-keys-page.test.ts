import { describe, it, expect } from 'vitest';
import { readFileSync } from 'fs';
import { join } from 'path';

/**
 * docs/guides/QUICK_DEPLOYMENT_REFERENCE.md used to list the API keys page as
 * missing and tell its reader to create api-keys/page.tsx, while its own
 * checklist said the page exists. API keys are managed in Developers →
 * Credentials, at /dashboard/credentials. This test refuses the old wordings.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');
const GUIDE = 'docs/guides/QUICK_DEPLOYMENT_REFERENCE.md';

const OLD_WORDINGS = ['API Keys UI page', 'Missing API Keys UI Page', 'api-keys/page.tsx'];

describe('the API keys page in the deployment reference', () => {
  it('the deployment reference does not call the API keys page missing', () => {
    const guide = readFileSync(join(REPO_ROOT, GUIDE), 'utf8');
    expect(OLD_WORDINGS.filter((wording) => guide.includes(wording))).toEqual([]);
  });
});
