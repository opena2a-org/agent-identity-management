/**
 * Reader of the stored sign-in, ~/.aim/sdk_credentials.json.
 *
 * The Python SDK's `aim-sdk login` writes that file and its reader
 * (aim_sdk/credentials.py) reads it afterwards. This module reads the same
 * file in the same format and returns the server address and the stored
 * tokens. It only reads: it creates no folder, writes and moves no file,
 * takes no lock, and sends nothing to a server.
 *
 * Nothing the file stores is put in a message: an error names the file and
 * what is wrong with it, never a token or the address, and it does not carry
 * the JSON parser's own error, whose text quotes the file.
 *
 * The address is returned as stored. A caller that sends a token to it holds
 * the checks the Python SDK makes before a request, such as refusing an
 * address with a user name or password.
 */

import { readFileSync } from 'fs';
import { homedir } from 'os';
import { join } from 'path';
import { ConfigurationError } from '../exceptions';

/** The command that stores a new sign-in over the one on this machine. It is the Python SDK's. */
export const SIGN_IN_COMMAND = 'aim-sdk login --force --url <server address>';

/** The stored sign-in of a signed-in developer. */
export interface StoredSignIn {
  signedIn: true;
  /** The file the sign-in was read from. */
  path: string;
  /** The server the sign-in is for, or null when the file stores none. */
  aimUrl: string | null;
  refreshToken: string;
  /** The access token of the sign-in, or null when the file stores none. */
  accessToken: string | null;
  /** The ID of the SDK token, or null when the file stores none. */
  sdkTokenId: string | null;
}

/** What the reader returns when this machine holds no sign-in. */
export interface NotSignedIn {
  signedIn: false;
  /** The file a sign-in would be stored in. */
  path: string;
  /** One line that says so and names the command to sign in. */
  message: string;
}

/**
 * The stored sign-in exists and cannot be used: the file cannot be read, is
 * not valid JSON, or holds a server address or token that is not a string.
 * The message names the file and the command to sign in again.
 */
export class SdkCredentialsError extends ConfigurationError {
  constructor(problem: string) {
    super(`${problem} Sign in again with the Python SDK's command: ${SIGN_IN_COMMAND}`);
    this.name = 'SdkCredentialsError';
  }
}

/** The place of the stored sign-in under `homeDir` (the user's home directory when not given). */
export function sdkCredentialsPath(homeDir: string = homedir()): string {
  return join(homeDir, '.aim', 'sdk_credentials.json');
}

/**
 * The text stored under the camelCase key or, as older files have it, the
 * snake_case one: the first of the two that holds text. A key that is present
 * with a value that is not a string fails with `words`; `allowNull` lets a
 * key hold null, as a sign-in stores for a value the server did not send.
 */
function storedText(
  data: Record<string, unknown>,
  keys: readonly [string, string],
  words: string,
  path: string,
  allowNull: boolean,
): string | null {
  let text: string | null = null;
  for (const key of keys) {
    if (!(key in data)) continue;
    const value = data[key];
    if (value === null && allowNull) continue;
    if (typeof value !== 'string') {
      throw new SdkCredentialsError(`The ${words} in ${path} is not valid.`);
    }
    text = text || value;
  }
  return text || null;
}

/**
 * Read the stored sign-in.
 *
 * A missing file, and a file with no refresh token (the Python reader does
 * not take one for a sign-in either), give the not-signed-in result. A file
 * that cannot be read or is not valid JSON, and a server address or token
 * that is not a string, throw SdkCredentialsError.
 */
export function readSdkCredentials(options: { homeDir?: string } = {}): StoredSignIn | NotSignedIn {
  const path = sdkCredentialsPath(options.homeDir);

  let text: string;
  try {
    text = readFileSync(path, 'utf8');
  } catch (error) {
    const code = (error as NodeJS.ErrnoException).code;
    if (code === 'ENOENT' || code === 'ENOTDIR') {
      return {
        signedIn: false,
        path,
        message: `Not signed in: ${path} does not exist. Sign in with the Python SDK's command: aim-sdk login --url <server address>`,
      };
    }
    throw new SdkCredentialsError(`The sign-in file ${path} could not be read (${code ?? 'unknown error'}).`);
  }

  let data: unknown;
  try {
    data = JSON.parse(text);
  } catch {
    throw new SdkCredentialsError(`The sign-in file ${path} is not valid JSON.`);
  }
  if (typeof data !== 'object' || data === null || Array.isArray(data)) {
    throw new SdkCredentialsError(`The sign-in file ${path} does not hold a JSON object.`);
  }
  const stored = data as Record<string, unknown>;

  if (!('refreshToken' in stored) && !('refresh_token' in stored)) {
    return {
      signedIn: false,
      path,
      message: `Not signed in: ${path} holds no sign-in. Sign in with the Python SDK's command: ${SIGN_IN_COMMAND}`,
    };
  }

  const aimUrl = storedText(stored, ['aimUrl', 'aim_url'], 'server address', path, false);
  const refreshToken = storedText(stored, ['refreshToken', 'refresh_token'], 'refresh token', path, false);
  if (refreshToken === null) {
    throw new SdkCredentialsError(`The refresh token in ${path} is not valid.`);
  }
  const accessToken = storedText(stored, ['accessToken', 'access_token'], 'access token', path, true);
  const sdkTokenId = storedText(stored, ['sdkTokenId', 'sdk_token_id'], 'SDK token ID', path, true);

  return { signedIn: true, path, aimUrl, refreshToken, accessToken, sdkTokenId };
}
