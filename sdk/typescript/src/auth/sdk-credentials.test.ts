/**
 * The reader of the stored sign-in, ~/.aim/sdk_credentials.json.
 *
 * The Python SDK's `aim-sdk login` writes that file; `readSdkCredentials`
 * reads it and writes nothing. Every file here is written under a temporary
 * home made for the test, the values are made up, and `fetch` is replaced by
 * a stand-in that records calls: the reader makes none.
 */

import { afterEach, beforeEach, describe, expect, it, vi, type Mock } from 'vitest';
import { mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, statSync, writeFileSync } from 'fs';
import { homedir, tmpdir } from 'os';
import { join } from 'path';
import { ConfigurationError } from '../exceptions';
import { readSdkCredentials, sdkCredentialsPath, SdkCredentialsError, SIGN_IN_COMMAND } from './sdk-credentials';

const REFRESH = 'made-up-refresh-value';
const ACCESS = 'made-up-access-value';
const TOKEN_ID = 'made-up-token-id';
const SERVER = 'https://aim.example.com';

// `homedir` is a stand-in, so no test reads under the real home directory:
// it fails unless the test names the temporary home as the user's.
vi.mock('os', async (importOriginal) => ({
  ...(await importOriginal<typeof import('os')>()),
  homedir: vi.fn(),
}));

let home: string;
let fetchStandIn: Mock;

/** Write `text` as the stored sign-in of the temporary home and return its path. */
function store(text: string): string {
  mkdirSync(join(home, '.aim'), { recursive: true });
  const path = join(home, '.aim', 'sdk_credentials.json');
  writeFileSync(path, text);
  return path;
}

/** What `read` throws, which must be the reader's own error. */
function refusalOf(read: () => unknown): SdkCredentialsError {
  try {
    read();
  } catch (error) {
    expect(error).toBeInstanceOf(SdkCredentialsError);
    return error as SdkCredentialsError;
  }
  throw new Error('the reader returned a result where it should have failed');
}

beforeEach(() => {
  home = mkdtempSync(join(tmpdir(), 'aim-sdk-credentials-'));
  fetchStandIn = vi.fn().mockRejectedValue(new Error('the reader made an HTTP call'));
  vi.stubGlobal('fetch', fetchStandIn);
  vi.mocked(homedir).mockImplementation(() => {
    throw new Error('the reader asked for the home directory in a test that gave it one');
  });
});

afterEach(() => {
  expect(fetchStandIn).not.toHaveBeenCalled();
  vi.unstubAllGlobals();
  vi.mocked(homedir).mockReset();
  rmSync(home, { recursive: true, force: true });
});

describe('a well-formed file', () => {
  it('is read into the server address and the stored tokens', () => {
    const path = store(
      JSON.stringify({
        aimUrl: SERVER,
        refreshToken: REFRESH,
        accessToken: ACCESS,
        sdkTokenId: TOKEN_ID,
        userEmail: 'dev@example.com',
        schemaVersion: '1.0',
        type: 'sdk_oauth',
      }),
    );

    expect(readSdkCredentials({ homeDir: home })).toEqual({
      signedIn: true,
      path,
      aimUrl: SERVER,
      refreshToken: REFRESH,
      accessToken: ACCESS,
      sdkTokenId: TOKEN_ID,
    });
  });

  it('is found under the user\'s home directory when no home is given', () => {
    const path = store(JSON.stringify({ aimUrl: SERVER, refreshToken: REFRESH }));
    vi.mocked(homedir).mockReturnValue(home);

    expect(sdkCredentialsPath()).toBe(path);
    expect(readSdkCredentials()).toMatchObject({ signedIn: true, path, aimUrl: SERVER, refreshToken: REFRESH });
  });

  it('is read with the snake_case keys an older file holds', () => {
    store(JSON.stringify({ aim_url: SERVER, refresh_token: REFRESH, access_token: ACCESS, sdk_token_id: TOKEN_ID }));

    expect(readSdkCredentials({ homeDir: home })).toMatchObject({
      signedIn: true,
      aimUrl: SERVER,
      refreshToken: REFRESH,
      accessToken: ACCESS,
      sdkTokenId: TOKEN_ID,
    });
  });

  it('gives null for the address, the access token and the token ID it does not store', () => {
    store(JSON.stringify({ refreshToken: REFRESH, accessToken: null }));

    expect(readSdkCredentials({ homeDir: home })).toMatchObject({
      signedIn: true,
      aimUrl: null,
      refreshToken: REFRESH,
      accessToken: null,
      sdkTokenId: null,
    });
  });

  it('is left as it was, and nothing is written beside it', () => {
    const text = JSON.stringify({ aimUrl: SERVER, refreshToken: REFRESH }, null, 2);
    const path = store(text);
    const before = statSync(path);

    readSdkCredentials({ homeDir: home });

    expect(readFileSync(path, 'utf8')).toBe(text);
    expect(statSync(path).mtimeMs).toBe(before.mtimeMs);
    expect(statSync(path).mode).toBe(before.mode);
    expect(readdirSync(home)).toEqual(['.aim']);
    expect(readdirSync(join(home, '.aim'))).toEqual(['sdk_credentials.json']);
  });
});

describe('no stored sign-in', () => {
  it('a missing file gives the not-signed-in result, which names the file and the command to sign in', () => {
    const result = readSdkCredentials({ homeDir: home });

    expect(result.signedIn).toBe(false);
    if (result.signedIn) return;
    expect(result.path).toBe(join(home, '.aim', 'sdk_credentials.json'));
    expect(result.message).toContain('Not signed in');
    expect(result.message).toContain(result.path);
    expect(result.message).toContain('aim-sdk login');
    // Nothing was created to hold a sign-in.
    expect(readdirSync(home)).toEqual([]);
  });

  it('a file that holds no refresh token gives the not-signed-in result, as the Python reader gives none', () => {
    const path = store(JSON.stringify({ agent_id: 'made-up-agent', aimUrl: SERVER }));

    const result = readSdkCredentials({ homeDir: home });

    expect(result).toMatchObject({ signedIn: false, path });
    if (result.signedIn) return;
    expect(result.message).toContain('Not signed in');
    expect(result.message).toContain('aim-sdk login');
  });
});

describe('a file that cannot be used fails with one error that names the command to sign in again', () => {
  it('a file that is not valid JSON', () => {
    const path = store(`{"aimUrl": "${SERVER}", "refreshToken": "${REFRESH}", "accessToken": "${ACCESS}"`);

    const refusal = refusalOf(() => readSdkCredentials({ homeDir: home }));

    expect(refusal).toBeInstanceOf(ConfigurationError);
    expect(refusal.message).toBe(`The sign-in file ${path} is not valid JSON. Sign in again with the Python SDK's command: ${SIGN_IN_COMMAND}`);
    expect(SIGN_IN_COMMAND).toBe('aim-sdk login --force --url <server address>');
  });

  it.each([
    ['a list', '["made-up-refresh-value"]'],
    ['a string', '"made-up-refresh-value"'],
    ['null', 'null'],
  ])('a file that holds %s where the sign-in object belongs', (_name, text) => {
    const path = store(text);

    const refusal = refusalOf(() => readSdkCredentials({ homeDir: home }));

    expect(refusal.message).toContain(path);
    expect(refusal.message).toContain(SIGN_IN_COMMAND);
  });

  it.each([
    ['a number', 12345],
    ['null', null],
    ['a list', [SERVER]],
    ['an object', { url: SERVER }],
    ['a boolean', true],
  ])('a server address that is %s', (_name, address) => {
    const path = store(JSON.stringify({ aimUrl: address, refreshToken: REFRESH, accessToken: ACCESS }));

    const refusal = refusalOf(() => readSdkCredentials({ homeDir: home }));

    expect(refusal.message).toBe(`The server address in ${path} is not valid. Sign in again with the Python SDK's command: ${SIGN_IN_COMMAND}`);
  });

  it('a snake_case server address that is not a string, beside one that is', () => {
    const path = store(JSON.stringify({ aimUrl: SERVER, aim_url: 8080, refreshToken: REFRESH }));

    const refusal = refusalOf(() => readSdkCredentials({ homeDir: home }));

    expect(refusal.message).toContain(`The server address in ${path} is not valid.`);
  });

  it.each([
    ['refreshToken', 'refresh token', { refreshToken: 7 }],
    ['refreshToken', 'refresh token', { refreshToken: null }],
    ['refreshToken', 'refresh token', { refreshToken: '' }],
    ['accessToken', 'access token', { refreshToken: REFRESH, accessToken: { value: ACCESS } }],
    ['sdkTokenId', 'SDK token ID', { refreshToken: REFRESH, sdkTokenId: 7 }],
  ])('a %s that is not a string with text', (_key, words, fields) => {
    const path = store(JSON.stringify({ aimUrl: SERVER, ...fields }));

    const refusal = refusalOf(() => readSdkCredentials({ homeDir: home }));

    expect(refusal.message).toBe(`The ${words} in ${path} is not valid. Sign in again with the Python SDK's command: ${SIGN_IN_COMMAND}`);
  });

  it('a file that cannot be read', () => {
    // A folder where the file belongs: the read fails with EISDIR on every platform.
    mkdirSync(join(home, '.aim', 'sdk_credentials.json'), { recursive: true });

    const refusal = refusalOf(() => readSdkCredentials({ homeDir: home }));

    expect(refusal.message).toContain(join(home, '.aim', 'sdk_credentials.json'));
    expect(refusal.message).toContain('could not be read');
    expect(refusal.message).toContain(SIGN_IN_COMMAND);
  });

  it.each([
    ['not valid JSON', `{"aimUrl": 12345, "refreshToken": "${REFRESH}", "accessToken": "${ACCESS}", "sdkTokenId": "${TOKEN_ID}"`],
    ['a server address that is not a string', JSON.stringify({ aimUrl: 12345, refreshToken: REFRESH, accessToken: ACCESS, sdkTokenId: TOKEN_ID })],
    ['an access token that is not a string', JSON.stringify({ aimUrl: SERVER, refreshToken: REFRESH, accessToken: [ACCESS], sdkTokenId: TOKEN_ID })],
  ])('the error for %s holds nothing the file stores', (_name, text) => {
    store(text);

    const refusal = refusalOf(() => readSdkCredentials({ homeDir: home }));

    const shown = [refusal.message, String(refusal), refusal.stack ?? '', JSON.stringify(refusal), JSON.stringify(refusal.details ?? {})].join('\n');
    for (const stored of [REFRESH, ACCESS, TOKEN_ID, '12345']) {
      expect(shown).not.toContain(stored);
    }
    expect(refusal.cause).toBeUndefined();
  });
});
