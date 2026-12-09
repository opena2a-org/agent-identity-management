/**
 * Pins README/CHANGELOG claims to delivered behaviour: no automatic retries
 * (item 3), the delegation lower bound (item 7) and the release invariant.
 *
 * Item 3 resolution: the SDK implements no retry logic (measured: no retry
 * loop, no `retries` config key), so the README must not claim automatic
 * retries. If retries are ever implemented, rewrite the README and this pin
 * together, in the same release — a public claim and the code must never
 * disagree.
 */

import { describe, it, expect } from 'vitest';
import { readFileSync } from 'fs';
import { join } from 'path';

const ROOT = join(__dirname, '..');
const readme = readFileSync(join(ROOT, 'README.md'), 'utf-8');
const changelog = readFileSync(join(ROOT, 'CHANGELOG.md'), 'utf-8');
const clientSrc = readFileSync(join(ROOT, 'src', 'client', 'AIMClient.ts'), 'utf-8');
const typesSrc = readFileSync(join(ROOT, 'src', 'types', 'index.ts'), 'utf-8');

describe('README claims match the code (item 3)', () => {
  it('README does not claim automatic retries the client does not implement', () => {
    // The delivered client has no retry loop and no retry configuration...
    expect(clientSrc).not.toMatch(/exponential backoff/i);
    expect(typesSrc).not.toMatch(/\bretries\??:/);
    // ...so the README must not promise one.
    expect(readme).not.toMatch(/Automatic Retries/);
    expect(readme).not.toMatch(/Built-in retry logic/);
  });
});

describe('README delegation window claim (item 7)', () => {
  it('README documents the enforced not-yet-valid lower bound', () => {
    expect(readme).toMatch(/not yet valid|before its signed .?createdAt|before `createdAt`/i);
  });
});

describe('CHANGELOG release invariant', () => {
  it('the 1.4.0 release section carries an entry per shipped P2 item', () => {
    // The items shipped in 1.4.0, the first release after the 1.3.1 release test.
    const released = changelog.split(/^## \[1\.4\.0\]/m)[1]?.split(/^## \[/m)[0] ?? '';
    // One recognizable marker per shipped item (1-9 of the release-test P2 set).
    expect(released).toMatch(/RFC 6749/); // item 1: token shape
    expect(released).toMatch(/\/oauth\/token/); // item 2: typed token errors
    expect(released).toMatch(/Automatic Retries|retry/i); // item 3: claim corrected
    expect(released).toMatch(/Retry-After/); // item 4
    expect(released).toMatch(/403/); // item 5: telemetry on wire 403
    expect(released).toMatch(/ECONNREFUSED|errno/); // item 6: network context
    expect(released).toMatch(/createdAt/); // item 7: delegation lower bound
    expect(released).toMatch(/OPENA2A_REGISTRY_URL/); // item 8: GTIN destination
    expect(released).toMatch(/AIM_AGENT_ID|missing variable/); // item 9: loader naming
  });
});
