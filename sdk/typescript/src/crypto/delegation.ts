/**
 * Ed25519 delegation chain creation, signing, and cross-engine verification.
 *
 * Implements the interop surface documented in:
 * https://github.com/kanoniv/agent-auth/blob/main/spec/CROSS-ENGINE-VERIFICATION.md
 *
 * Canonical form: JSON.stringify with sorted keys, compact separators (no spaces).
 * DID method: did:key with Ed25519 multicodec prefix 0xed01.
 * Signature/key encoding: base64url.
 */

import * as ed from '@noble/ed25519';
import { type KeyPair } from './ed25519';
import { normalizePrivateKey } from './private-key';

// --- Base58btc (used for did:key encoding) ---

const BASE58_ALPHABET = '123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz';
const BASE58N = BigInt(58);
const BIG_ZERO = BigInt(0);
const BIG_FF = BigInt(0xff);
const BIG_8 = BigInt(8);

function base58btcEncode(bytes: Uint8Array): string {
  let leadingZeros = 0;
  for (const b of bytes) {
    if (b === 0) leadingZeros++;
    else break;
  }
  let num = BIG_ZERO;
  for (const b of bytes) {
    num = (num << BIG_8) | BigInt(b);
  }
  let result = '';
  while (num > BIG_ZERO) {
    const remainder = Number(num % BASE58N);
    num = num / BASE58N;
    result = BASE58_ALPHABET[remainder] + result;
  }
  return BASE58_ALPHABET[0].repeat(leadingZeros) + result;
}

function base58btcDecode(str: string): Uint8Array {
  let leadingZeros = 0;
  for (const char of str) {
    if (char === BASE58_ALPHABET[0]) leadingZeros++;
    else break;
  }
  let num = BIG_ZERO;
  for (const char of str) {
    const index = BASE58_ALPHABET.indexOf(char);
    if (index === -1) throw new Error(`Invalid base58 character: ${char}`);
    num = num * BASE58N + BigInt(index);
  }
  const byteArray: number[] = [];
  while (num > BIG_ZERO) {
    byteArray.unshift(Number(num & BIG_FF));
    num = num >> BIG_8;
  }
  const result = new Uint8Array(leadingZeros + byteArray.length);
  for (let i = 0; i < byteArray.length; i++) {
    result[leadingZeros + i] = byteArray[i];
  }
  return result;
}

// --- Base64url encoding ---

function toBase64url(data: Uint8Array): string {
  const b64 = Buffer.from(data).toString('base64');
  return b64.replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

function fromBase64url(str: string): Uint8Array {
  // Restore standard base64
  let b64 = str.replace(/-/g, '+').replace(/_/g, '/');
  while (b64.length % 4 !== 0) b64 += '=';
  return new Uint8Array(Buffer.from(b64, 'base64'));
}

// --- did:key ---

const ED25519_MULTICODEC_PREFIX = new Uint8Array([0xed, 0x01]);

export function publicKeyToDidKey(publicKey: Uint8Array): string {
  if (publicKey.length !== 32) {
    throw new Error(`Ed25519 public key must be 32 bytes, got ${publicKey.length}`);
  }
  const prefixed = new Uint8Array(2 + 32);
  prefixed.set(ED25519_MULTICODEC_PREFIX, 0);
  prefixed.set(publicKey, 2);
  return `did:key:z${base58btcEncode(prefixed)}`;
}

export function didKeyToPublicKey(did: string): Uint8Array {
  if (!did.startsWith('did:key:z')) {
    throw new Error(`Invalid did:key format: ${did}`);
  }
  const decoded = base58btcDecode(did.slice(9)); // skip "did:key:z" (9 chars)
  if (decoded[0] !== 0xed || decoded[1] !== 0x01) {
    throw new Error('did:key does not use Ed25519 multicodec prefix (0xed01)');
  }
  return decoded.slice(2);
}

// --- Canonical JSON ---

/**
 * Produce canonical JSON: sorted keys, compact separators, no spaces.
 * Matches Python's json.dumps(obj, sort_keys=True, separators=(',', ':'))
 */
export function canonicalJSON(obj: Record<string, unknown>): string {
  return JSON.stringify(obj, Object.keys(obj).sort());
}

/**
 * Deep sort: recursively sorts all object keys for canonical serialization.
 * Arrays are preserved in order (values are not sorted).
 */
function deepSortKeys(value: unknown): unknown {
  if (Array.isArray(value)) {
    return value.map(deepSortKeys);
  }
  if (value !== null && typeof value === 'object') {
    const sorted: Record<string, unknown> = {};
    for (const key of Object.keys(value as Record<string, unknown>).sort()) {
      sorted[key] = deepSortKeys((value as Record<string, unknown>)[key]);
    }
    return sorted;
  }
  return value;
}

/**
 * Produce canonical JSON with deep key sorting.
 * This handles nested objects correctly.
 */
export function canonicalJSONDeep(obj: unknown): string {
  return JSON.stringify(deepSortKeys(obj));
}

// --- Delegation types ---

/**
 * A signed delegation. These are all the keys a delegation object may carry:
 * {@link delegationSignablePayload} throws for any other, and the verifiers
 * refuse the object.
 */
export interface Delegation {
  delegator: string;
  delegate: string;
  scopes: string[];
  createdAt: string;
  expiresAt: string;
  signature: string;
  publicKey: string;
  parentDelegation?: string;
  // Interop metadata, outside the signed payload. verifyDelegationChain() applies
  // neither: the verifier passes the factor and the floor in its options, and a
  // chain that carries one is refused unless the matching option is set.
  trustAttenuation?: number;  // Multiplier per hop (0.0-1.0)
  minDelegatedTrust?: number; // Floor below which chain is invalid (0.0-1.0)
}

/**
 * The fields of a delegation its signature covers, each with the one name it is
 * signed under (the interop spec signs snake_case). The signed payload is built
 * from this list and from nothing else an object carries.
 */
const SIGNED_FIELDS = [
  ['delegator', 'delegator'],
  ['delegate', 'delegate'],
  ['scopes', 'scopes'],
  ['createdAt', 'created_at'],
  ['expiresAt', 'expires_at'],
  ['parentDelegation', 'parent_delegation'],
] as const satisfies ReadonlyArray<readonly [keyof Delegation, string]>;

const SIGNED_NAME_OF: ReadonlyMap<string, string> = new Map(SIGNED_FIELDS);

/**
 * The known fields outside the signed payload (per interop spec section 4.3):
 * the signature and its key, and the trust attenuation fields, which are
 * metadata about the trust relationship that no verifier applies.
 */
const UNSIGNED_FIELDS: ReadonlySet<string> = new Set(['signature', 'publicKey', 'trustAttenuation', 'minDelegatedTrust']);

/** The snake_case name a key was signed under before the payload was built from SIGNED_FIELDS. */
function snakeCase(key: string): string {
  return key.replace(/[A-Z]/g, (m) => `_${m.toLowerCase()}`);
}

/**
 * The values that went into a delegation's signed payload, parsed back from the
 * signed bytes. Every check a verifier makes reads these and not the object.
 */
interface SignedDelegationFields {
  delegator?: unknown;
  delegate?: unknown;
  scopes?: unknown;
  createdAt?: unknown;
  expiresAt?: unknown;
  parentDelegation?: unknown;
}

/** A delegation object read once: its signed bytes, what they hold, and the signature and key it carries. */
interface ReadDelegation {
  payload: Uint8Array;
  signed: SignedDelegationFields;
  signature: unknown;
  publicKey: unknown;
}

/**
 * Read a delegation object once. Throws when it is not an object, when it
 * carries a key that is not a known field of {@link Delegation}, or when two of
 * its keys map to one signed name (`expiresAt` and `expires_at`): which of the
 * two was signed cannot be told from the object. Only the object's own
 * enumerable keys are read, each one time, and the signed fields are returned
 * as parsed from the signed bytes, so a value that is checked is the value
 * that was signed.
 */
function readDelegation(delegation: unknown): ReadDelegation {
  if (delegation === null || typeof delegation !== 'object' || Array.isArray(delegation)) {
    throw new Error('A delegation must be an object');
  }
  const source = delegation as Record<string, unknown>;
  const keys = Object.keys(source);
  const payload: Record<string, unknown> = {};
  let signature: unknown;
  let publicKey: unknown;
  for (const key of keys) {
    const signedName = SIGNED_NAME_OF.get(key);
    if (signedName !== undefined) {
      const value = source[key];
      if (value !== undefined) payload[signedName] = value;
    } else if (key === 'signature') {
      signature = source[key];
    } else if (key === 'publicKey') {
      publicKey = source[key];
    } else if (!UNSIGNED_FIELDS.has(key)) {
      const twin = SIGNED_FIELDS.find(([field, name]) => name === snakeCase(key) && keys.includes(field));
      if (twin !== undefined) {
        throw new Error(`Delegation keys "${twin[0]}" and "${key}" both map to the signed name "${twin[1]}"`);
      }
      throw new Error(`Delegation carries a key outside its known fields: "${key}"`);
    }
  }
  const canonical = canonicalJSONDeep(payload);
  const signedValues = JSON.parse(canonical) as Record<string, unknown>;
  const signed: Record<string, unknown> = {};
  for (const [field, name] of SIGNED_FIELDS) {
    if (Object.prototype.hasOwnProperty.call(signedValues, name)) signed[field] = signedValues[name];
  }
  return { payload: new TextEncoder().encode(canonical), signed, signature, publicKey };
}

/**
 * Extract the signable payload from a delegation object.
 * Returns the canonical JSON bytes to sign/verify: the known signed fields of
 * {@link Delegation} that are set, each under its snake_case name.
 *
 * Throws for an object that carries a key outside the known fields of
 * {@link Delegation}, or two keys that map to one signed name (`expiresAt` and
 * `expires_at`). The verifiers return false / `valid: false` for such an object.
 */
export function delegationSignablePayload(delegation: Omit<Delegation, 'signature' | 'publicKey'> & Partial<Pick<Delegation, 'signature' | 'publicKey'>>): Uint8Array {
  return readDelegation(delegation).payload;
}

/** Whether the signature a delegation carries is one its own `publicKey` made over its signed bytes. */
async function signatureCoversPayload(read: ReadDelegation): Promise<boolean> {
  try {
    if (typeof read.signature !== 'string' || typeof read.publicKey !== 'string') return false;
    return await ed.verifyAsync(fromBase64url(read.signature), read.payload, fromBase64url(read.publicKey));
  } catch {
    return false;
  }
}

/** Whether the `publicKey` a delegation carries is the key of the did:key it signed as `delegator`. */
function keyIsDelegators(read: ReadDelegation): boolean {
  try {
    if (typeof read.publicKey !== 'string' || typeof read.signed.delegator !== 'string') return false;
    return read.signed.delegator === publicKeyToDidKey(fromBase64url(read.publicKey));
  } catch {
    return false;
  }
}

/**
 * The signed fields of a delegation whose signature holds under the key of its
 * delegator, or null: the object is refused by {@link readDelegation}, the
 * signature is not one its `publicKey` made, or that key is not the delegator's.
 */
async function authenticatedFields(delegation: unknown): Promise<SignedDelegationFields | null> {
  let read: ReadDelegation;
  try {
    read = readDelegation(delegation);
  } catch {
    return null;
  }
  // The key first: a signature under a key that is not the delegator's proves nothing.
  if (!keyIsDelegators(read)) return null;
  return (await signatureCoversPayload(read)) ? read.signed : null;
}

export interface DelegationChainEntry {
  delegation: Delegation;
  label: string;
  effectiveTrust?: number;
}

export interface DelegationChainExport {
  engine: string;
  sdk: string;
  didMethod: string;
  chain: DelegationChainEntry[];
  verification: {
    algorithm: string;
    encoding: string;
    signedPayload: string;
    didResolution: string;
    canonicalForm: string;
  };
}

// --- Signing and verification ---

/**
 * Create a signed delegation.
 */
export async function createDelegation(params: {
  delegatorKeyPair: KeyPair;
  delegatePublicKey: Uint8Array;
  scopes: string[];
  createdAt?: string;
  expiresAt?: string;
  parentDelegation?: string;
  /**
   * The parent delegation's `expiresAt`, supplied when creating a
   * sub-delegation. A child must not outlive its delegator: when this is set,
   * the default child expiry is capped at the parent's, and an explicit
   * `expiresAt` beyond the parent's is rejected. Enforced symmetrically by
   * {@link verifyDelegationChain}.
   */
  parentExpiresAt?: string;
}): Promise<Delegation> {
  const now = new Date();
  const oneWeek = new Date(now.getTime() + 7 * 24 * 60 * 60 * 1000);

  // A child must not outlive its parent. When the parent's expiry is known,
  // cap the default and reject an explicit expiry that exceeds it.
  let expiresAt = params.expiresAt ?? oneWeek.toISOString();
  if (params.parentExpiresAt !== undefined) {
    const parentMs = Date.parse(params.parentExpiresAt);
    if (Number.isNaN(parentMs)) {
      throw new Error('createDelegation: parentExpiresAt is not a valid timestamp');
    }
    const childMs = Date.parse(expiresAt);
    if (Number.isNaN(childMs)) {
      throw new Error('createDelegation: expiresAt is not a valid timestamp');
    }
    if (params.expiresAt === undefined) {
      // Default path: cap the child at the parent's expiry.
      if (parentMs < childMs) expiresAt = params.parentExpiresAt;
    } else if (childMs > parentMs) {
      // Explicit path: a child cannot be asked to outlive its parent.
      throw new Error(
        'createDelegation: expiresAt exceeds parentExpiresAt (a delegation cannot outlive its delegator)',
      );
    }
  }

  const delegation: Omit<Delegation, 'signature' | 'publicKey'> & { publicKey?: string; signature?: string } = {
    delegator: publicKeyToDidKey(params.delegatorKeyPair.publicKey),
    delegate: publicKeyToDidKey(params.delegatePublicKey),
    scopes: params.scopes,
    createdAt: params.createdAt ?? now.toISOString(),
    expiresAt,
  };

  if (params.parentDelegation) {
    delegation.parentDelegation = params.parentDelegation;
  }

  const payload = delegationSignablePayload(delegation);
  const signatureBytes = await ed.signAsync(payload, normalizePrivateKey(params.delegatorKeyPair.privateKey));

  return {
    ...delegation,
    signature: toBase64url(signatureBytes),
    publicKey: toBase64url(params.delegatorKeyPair.publicKey),
  } as Delegation;
}

/**
 * Verify a single delegation's Ed25519 signature, without the clock.
 *
 * Returns true only when the delegation was signed by its delegator and has not
 * been tampered with: the signature holds under the `publicKey` the delegation
 * carries, and that key is the key of the did:key named as `delegator`. A
 * signature that holds under some other key returns false, as the key is read
 * from the delegation itself and anyone can sign with a key of their own. An
 * object that carries a key outside the known fields of {@link Delegation}, or
 * two keys that map to one signed name, returns false.
 *
 * It deliberately ignores temporal validity — an authentic but expired
 * delegation returns true. Prefer {@link verifyDelegation}, which also enforces
 * the signed `createdAt`/`expiresAt` window. Use this only when you need
 * signature authenticity independent of time (e.g. archival/audit inspection).
 */
export async function verifyDelegationSignature(delegation: Delegation): Promise<boolean> {
  return (await authenticatedFields(delegation)) !== null;
}

/**
 * Options controlling temporal (expiry) evaluation.
 */
export interface DelegationTemporalOptions {
  /**
   * The instant to evaluate temporal validity against. Accepts a Date or an
   * ISO-8601 string; defaults to the current time. Supply it to keep tests
   * deterministic and to support offline / as-of verification. If provided but
   * unparseable, verification fails closed.
   */
  verifyAt?: Date | string;
}

export interface DelegationTemporalResult {
  valid: boolean;
  error?: string;
}

/**
 * Resolve a verifyAt option to epoch milliseconds. Returns NaN when the caller
 * supplied a value that cannot be parsed, so callers can fail closed.
 */
function resolveVerifyAtMs(verifyAt?: Date | string): number {
  if (verifyAt === undefined) return Date.now();
  if (verifyAt instanceof Date) return verifyAt.getTime();
  return Date.parse(verifyAt);
}

/**
 * Evaluate a delegation's signed temporal window (`createdAt`/`expiresAt`)
 * against an evaluation time. Fails closed: a missing or unparseable timestamp,
 * an inverted window (createdAt after expiresAt), or an unparseable evaluation
 * time all return `{ valid: false }`. Both bounds are enforced: an evaluation
 * instant before `createdAt` is not yet valid (lower bound inclusive), and the
 * expiry bound is exclusive — a delegation is valid strictly before
 * `expiresAt`.
 */
export function checkDelegationTemporalValidity(
  delegation: Pick<Delegation, 'createdAt' | 'expiresAt'>,
  verifyAt?: Date | string,
): DelegationTemporalResult {
  const atMs = resolveVerifyAtMs(verifyAt);
  if (Number.isNaN(atMs)) return { valid: false, error: 'Unparseable verifyAt evaluation time' };
  return temporalAtMs(delegation, atMs);
}

/** Epoch milliseconds of an ISO-8601 string, NaN for anything else. */
function instantMs(value: unknown): number {
  return typeof value === 'string' ? Date.parse(value) : NaN;
}

/**
 * Core temporal check against a resolved epoch-ms evaluation time. Kept private
 * so a chain can evaluate every hop against one shared instant.
 */
function temporalAtMs(
  delegation: Pick<SignedDelegationFields, 'createdAt' | 'expiresAt'>,
  atMs: number,
): DelegationTemporalResult {
  const createdMs = instantMs(delegation.createdAt);
  const expiresMs = instantMs(delegation.expiresAt);
  if (Number.isNaN(createdMs)) return { valid: false, error: 'Missing or unparseable createdAt timestamp' };
  if (Number.isNaN(expiresMs)) return { valid: false, error: 'Missing or unparseable expiresAt timestamp' };
  if (createdMs > expiresMs) return { valid: false, error: 'Invalid window: createdAt is after expiresAt' };
  if (atMs < createdMs) return { valid: false, error: 'Delegation is not yet valid (before createdAt)' };
  if (atMs >= expiresMs) return { valid: false, error: 'Delegation has expired' };
  return { valid: true };
}

/**
 * Verify a single delegation: Ed25519 signature, delegator identity AND
 * temporal validity.
 *
 * Returns true only when the signature holds under the `publicKey` the
 * delegation carries, that key is the key of the did:key named as `delegator`
 * (see {@link verifyDelegatorIdentity}), and the delegation is within its
 * signed `createdAt`/`expiresAt` window at the evaluation time (default: now).
 * Expired, not-yet-parseable, or malformed-window delegations return false, and
 * so does an object that carries a key outside the known fields of
 * {@link Delegation} or two keys that map to one signed name. The window is
 * read from the values that were signed. Pass `options.verifyAt` for
 * deterministic or offline checks.
 */
export async function verifyDelegation(
  delegation: Delegation,
  options?: DelegationTemporalOptions,
): Promise<boolean> {
  const signed = await authenticatedFields(delegation);
  if (signed === null) return false;
  const atMs = resolveVerifyAtMs(options?.verifyAt);
  if (Number.isNaN(atMs)) return false;
  return temporalAtMs(signed, atMs).valid;
}

/**
 * Verify that the delegation's publicKey matches the delegator DID: the
 * `delegator` that goes into the signed payload is the did:key of `publicKey`.
 * False for an object the signed payload cannot be built from.
 */
export function verifyDelegatorIdentity(delegation: Delegation): boolean {
  try {
    return keyIsDelegators(readDelegation(delegation));
  } catch {
    return false;
  }
}

/** Whether every one of `child` is in `parent`. False unless both are arrays. */
function scopesNarrow(parent: unknown, child: unknown): boolean {
  if (!Array.isArray(parent) || !Array.isArray(child)) return false;
  return child.every((scope) => parent.includes(scope));
}

/**
 * Verify scope narrowing: child scopes must be a strict subset of parent scopes.
 */
export function verifyScopeNarrowing(parent: Delegation, child: Delegation): boolean {
  return scopesNarrow(parent.scopes, child.scopes);
}

export interface DelegationChainVerificationOptions extends DelegationTemporalOptions {
  /**
   * The delegator DIDs a chain may start from. When set, a chain whose first
   * delegation has any other delegator is invalid; an empty list trusts none.
   * When unset the root is not checked and the result says `rootChecked: false`.
   */
  trustedRoots?: string[];
  /**
   * The DID the last delegation must name as its delegate. When set, a chain
   * that ends in any other delegate is invalid. Set it to the DID whose control
   * the presenter of the chain has proven.
   */
  expectedDelegate?: string;
  /**
   * Trust score of the root delegator (0.0-1.0, default 1.0). The default says
   * nothing about the root: it is applied to an unknown one as well.
   */
  rootTrustScore?: number;
  /**
   * Factor each later delegation's effective trust is the previous one's
   * multiplied by (0.0-1.0, default 0.8). Set by the verifier: a delegation's
   * own `trustAttenuation` is outside its signature and is never applied, and a
   * chain in which a delegation carries one is refused while this is unset.
   */
  trustAttenuation?: number;
  /**
   * Floor a later delegation's effective trust must not fall below
   * (0.0-1.0, default 0.3). Set by the verifier: a delegation's own
   * `minDelegatedTrust` is outside its signature and is never applied, and a
   * chain in which a delegation carries one is refused while this is unset.
   */
  minDelegatedTrust?: number;
}

function isUnitInterval(value: number): boolean {
  return typeof value === 'number' && Number.isFinite(value) && value >= 0 && value <= 1;
}

function isSet(value: unknown): boolean {
  return value !== undefined && value !== null;
}

/**
 * Names of the attenuation fields that some delegation in the chain carries
 * while the verifier's options leave them unset. Only whether a field is there
 * is looked at: its value is outside the signature and is never applied.
 */
function carriedTrustFieldsWithoutOption(
  chain: Delegation[],
  options: DelegationChainVerificationOptions | undefined,
): string[] {
  const names: string[] = [];
  if (!isSet(options?.trustAttenuation) && chain.some((d) => isSet(d?.trustAttenuation))) {
    names.push('trustAttenuation');
  }
  if (!isSet(options?.minDelegatedTrust) && chain.some((d) => isSet(d?.minDelegatedTrust))) {
    names.push('minDelegatedTrust');
  }
  return names;
}

function refusedChain(error: string): { valid: false; rootChecked: false; results: DelegationChainResult[] } {
  return { valid: false, rootChecked: false, results: [{ index: 0, label: 'root', signatureValid: false, identityValid: false, scopeValid: false, temporalValid: false, effectiveTrust: 0, error }] };
}

export interface DelegationChainResult {
  index: number;
  label: string;
  signatureValid: boolean;
  identityValid: boolean;
  scopeValid: boolean;
  temporalValid: boolean;
  effectiveTrust: number;
  error?: string;
}

/**
 * Verify a delegation chain (array of delegations from root to leaf).
 *
 * SECURITY: without `trustedRoots` a valid result proves consistency, not
 * authority. Anyone can generate a key and sign a consistent chain from it, so
 * the result then says only that each delegation follows from the one before,
 * and carries `rootChecked: false`. To authorize on a chain, pass the DIDs of
 * the delegators you trust as `trustedRoots`, and as `expectedDelegate` the DID
 * of the party that presents the chain.
 *
 * Checks:
 * 0. Each delegation carries only the known fields of {@link Delegation}, each
 *    under one name: one that carries another key, or two keys that map to one
 *    signed name, is refused, and so is the delegation after it
 * 1. Each delegation's signature is valid
 * 2. Each delegator's publicKey matches their DID
 * 3. Each sub-delegation's delegator matches the parent's delegate
 * 4. Scope narrowing is enforced
 * 5. Temporal validity: every hop must be within its signed createdAt/expiresAt
 *    window, evaluated against one shared instant for the whole chain, AND each
 *    child's expiresAt must not exceed its parent's (a child cannot outlive its
 *    delegator, even before the parent expires)
 *    Checks 3 to 5 read the values that went into each signed payload.
 * 6. Trust attenuation: effective trust decays per hop by the verifier's
 *    `trustAttenuation` and must stay at or above the verifier's
 *    `minDelegatedTrust`. The fields of the same names on a delegation are left
 *    out of its signed payload, so whoever passes the chain on could set them;
 *    their values are never applied, and a chain that carries either one is
 *    refused unless the verifier passes the matching option.
 * 7. With `trustedRoots`, the first delegation's delegator is one of them
 * 8. With `expectedDelegate`, the last delegation's delegate is that DID
 *    Checks 7 and 8 read the signed values too.
 */
export async function verifyDelegationChain(
  chain: Delegation[],
  options?: DelegationChainVerificationOptions,
): Promise<{
  valid: boolean;
  /**
   * Whether the root delegator was compared with `trustedRoots`. False when that
   * option is not set, and for a chain refused before its delegations were read.
   * While it is false, `valid` proves consistency, not authority.
   */
  rootChecked: boolean;
  results: DelegationChainResult[];
}> {
  if (chain.length === 0) {
    return refusedChain('Empty delegation chain');
  }

  // A string here would match any DID it contains, so only an array is a list of
  // roots. Anything else that is set refuses the chain, and is never read as unset.
  const trustedRoots: unknown = options?.trustedRoots;
  const rootChecked = trustedRoots !== undefined;
  if (rootChecked && !Array.isArray(trustedRoots)) {
    return refusedChain('trustedRoots must be an array of delegator DIDs');
  }
  const expectedDelegate = options?.expectedDelegate;

  // Capture ONE evaluation instant for the whole chain so every hop is judged
  // against the same clock. Fail closed if a supplied verifyAt is unparseable.
  const evalAtMs = resolveVerifyAtMs(options?.verifyAt);
  if (Number.isNaN(evalAtMs)) {
    return refusedChain('Unparseable verifyAt evaluation time');
  }

  // The factor and the floor come from the verifier, never from the chain.
  // Fail closed on a value outside 0 to 1: a factor above 1 would raise trust
  // at each hop, and NaN would pass every floor. The root trust is held to the
  // same range, since NaN there would pass every floor too.
  const attenuation = options?.trustAttenuation ?? 0.8;
  const minTrust = options?.minDelegatedTrust ?? 0.3;
  if (!isUnitInterval(attenuation) || !isUnitInterval(minTrust)) {
    return refusedChain('trustAttenuation and minDelegatedTrust must be numbers from 0 to 1');
  }
  let effectiveTrust = options?.rootTrustScore ?? 1.0;
  if (!isUnitInterval(effectiveTrust)) {
    return refusedChain('rootTrustScore must be a number from 0 to 1');
  }

  // A factor or a floor carried on a delegation is never applied. Refuse the
  // chain unless the verifier set the matching option, so that a verifier who
  // still sets the fields on each delegation is told to pass them in the
  // options instead of being held to the defaults without notice.
  const carriedWithoutOption = carriedTrustFieldsWithoutOption(chain, options);
  if (carriedWithoutOption.length > 0) {
    const fields = carriedWithoutOption.join(' and ');
    const verb = carriedWithoutOption.length === 1 ? 'is' : 'are';
    return refusedChain(`${fields} on a delegation ${verb} outside its signature and never applied: pass ${fields} in the options to verify this chain`);
  }

  const results: DelegationChainResult[] = [];

  // The signed fields of the delegation before the current one, null while it
  // was refused. A delegation is compared with its parent through these only.
  let previous: SignedDelegationFields | null = null;

  for (let i = 0; i < chain.length; i++) {
    const label = i === 0 ? 'root' : `subdelegation-${i}`;
    const parent = previous;

    // Read the object once. Everything below checks what its signed bytes hold.
    let read: ReadDelegation;
    try {
      read = readDelegation(chain[i]);
    } catch (err) {
      previous = null;
      results.push({ index: i, label, signatureValid: false, identityValid: false, scopeValid: false, temporalValid: false, effectiveTrust, error: (err as Error).message });
      continue;
    }
    const delegation = read.signed;
    previous = delegation;

    const signatureValid = await signatureCoversPayload(read);
    const identityValid = keyIsDelegators(read);
    const temporal = temporalAtMs(delegation, evalAtMs);
    let temporalValid = temporal.valid;
    let temporalError = temporal.error;

    if (i > 0 && parent === null) {
      results.push({ index: i, label, signatureValid, identityValid, scopeValid: false, temporalValid, effectiveTrust, error: 'Chain broken: the parent delegation is refused' });
      continue;
    }

    // Temporal narrowing: a child must not outlive its parent. Enforced even
    // while the parent is still live, so a child cannot claim authority in time
    // beyond its delegator's. (The per-hop expiry check above already fails the
    // chain once the parent has actually expired; this closes the window before
    // that.) The own-window error, if any, takes precedence in the message.
    if (parent !== null) {
      const parentExpMs = instantMs(parent.expiresAt);
      const childExpMs = instantMs(delegation.expiresAt);
      if (!Number.isNaN(parentExpMs) && !Number.isNaN(childExpMs) && childExpMs > parentExpMs) {
        temporalValid = false;
        if (temporalError === undefined) {
          temporalError = 'Temporal narrowing violated: expiresAt exceeds parent expiresAt';
        }
      }
    }

    let scopeValid = true;
    if (parent !== null) {
      scopeValid = scopesNarrow(parent.scopes, delegation.scopes);
      // Also verify chain linkage: this delegator should be the parent's delegate
      if (typeof delegation.delegator !== 'string' || delegation.delegator !== parent.delegate) {
        results.push({ index: i, label, signatureValid, identityValid, scopeValid: false, temporalValid, effectiveTrust, error: 'Chain broken: delegator does not match parent delegate' });
        continue;
      }

      // Apply the verifier's trust attenuation, then its minimum trust threshold
      effectiveTrust = effectiveTrust * attenuation;
      if (effectiveTrust < minTrust) {
        results.push({
          index: i,
          label,
          signatureValid,
          identityValid,
          scopeValid,
          temporalValid,
          effectiveTrust,
          error: `Effective trust ${effectiveTrust.toFixed(4)} is below minimum threshold ${minTrust}`,
        });
        continue;
      }
    }

    // Surface an expiry/window/narrowing failure as the hop error when nothing worse
    // fired, then a root or a last delegate that is not the verifier's.
    let error = temporalValid ? undefined : temporalError;
    if (error === undefined && i === 0 && Array.isArray(trustedRoots) && !trustedRoots.includes(delegation.delegator)) {
      error = `Untrusted root: delegator ${String(delegation.delegator)} is not in trustedRoots`;
    }
    if (
      error === undefined &&
      i === chain.length - 1 &&
      expectedDelegate !== undefined &&
      delegation.delegate !== expectedDelegate
    ) {
      error = `Unexpected delegate: the chain ends in ${String(delegation.delegate)}, not in ${String(expectedDelegate)}`;
    }
    results.push({ index: i, label, signatureValid, identityValid, scopeValid, temporalValid, effectiveTrust, error });
  }

  return {
    valid: results.every((r) => r.signatureValid && r.identityValid && r.scopeValid && r.temporalValid && !r.error),
    rootChecked,
    results,
  };
}

/**
 * Export a delegation chain in the interop format for posting to the verification thread.
 * If verificationResults are provided, effective trust scores are included per entry.
 */
export function exportDelegationChain(
  chain: Delegation[],
  labels?: string[],
  verificationResults?: DelegationChainResult[],
): DelegationChainExport {
  return {
    engine: 'AIM',
    sdk: '@opena2a/aim-sdk (TypeScript)',
    didMethod: 'did:key (Ed25519)',
    chain: chain.map((d, i) => ({
      delegation: d,
      label: labels?.[i] ?? (i === 0 ? 'root' : `subdelegation_${i}`),
      effectiveTrust: verificationResults?.[i]?.effectiveTrust,
    })),
    verification: {
      algorithm: 'Ed25519',
      encoding: 'base64url',
      signedPayload: 'canonical JSON of delegation fields excluding signature and publicKey (sorted keys, compact separators)',
      didResolution: 'did:key multicodec 0xed01 prefix, base58btc encoded',
      canonicalForm: 'JSON.stringify with sorted keys, no spaces — equivalent to Python json.dumps(sort_keys=True, separators=(",",":"))',
    },
  };
}

// Re-export for convenience
export { toBase64url, fromBase64url, base58btcEncode, base58btcDecode };
