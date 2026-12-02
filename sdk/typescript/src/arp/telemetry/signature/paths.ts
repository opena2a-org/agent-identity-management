/**
 * Local state paths for the signature telemetry producer.
 *
 * All producer state lives under the OpenA2A home (~/.opena2a by default,
 * overridable with OPENA2A_HOME). Secrets (org root secret, sensor private key)
 * are written 0600 and NEVER transmitted.
 */

import { accessSync, constants as fsConstants, readFileSync } from 'fs';
import { homedir } from 'os';
import { join } from 'path';

/** Resolve the OpenA2A home directory (OPENA2A_HOME or ~/.opena2a). */
export function opena2aHome(): string {
  return process.env.OPENA2A_HOME || join(homedir(), '.opena2a');
}

/** 0600 secret: per-install org root secret for pseudonym derivation. */
export const ORG_ROOT_SECRET_FILE = 'telemetry-org-root-secret';
/** Per-install org identity (opaque local uuid; never transmitted directly). */
export const ORG_ID_FILE = 'telemetry-org-id';
/** 0600 secret: Ed25519 sensor private key (hex). */
export const SENSOR_KEY_FILE = 'telemetry-sensor-key';
/** Registered/local sensor id (uuid). */
export const SENSOR_ID_FILE = 'telemetry-sensor-id';
/** Append-only local audit log (JSONL) of every payload that left the device. */
export const AUDIT_LOG_FILE = 'telemetry-audit.log';
/** One-time marker that the install-time disclosure has been shown. */
export const DISCLOSURE_MARKER_FILE = 'telemetry-disclosure-shown';
/** Opt-out marker file (presence = opted out, in addition to env/config). */
export const OPTOUT_MARKER_FILE = 'telemetry-optout';
/** Local record of the sensor's enrollment state (JSON: sensorId, state, updatedAt). */
export const SENSOR_ENROLLMENT_FILE = 'telemetry-enrollment';

/**
 * Why the OpenA2A home cannot be read (the errno code), or null when it can or
 * does not exist yet. A consent display that cannot read this directory must
 * say so: reporting defaults would hide an opt-out marker behind a permissions
 * problem.
 */
export function homeReadError(): string | null {
  try {
    accessSync(opena2aHome(), fsConstants.R_OK | fsConstants.X_OK);
    return null;
  } catch (err) {
    const code = (err as NodeJS.ErrnoException).code;
    return code === 'ENOENT' ? null : code ?? String(err);
  }
}

export function homePath(file: string): string {
  return join(opena2aHome(), file);
}

/**
 * Read a state file as UTF-8. When the path is a directory, Node opens it and
 * then fails the read with an EISDIR error that carries no path, so the caller
 * cannot say which file failed. Attach the path before rethrowing.
 */
export function readStateFile(p: string): string {
  try {
    return readFileSync(p, 'utf8');
  } catch (err) {
    const e = err as NodeJS.ErrnoException;
    if (e && typeof e === 'object' && typeof e.code === 'string' && typeof e.path !== 'string') {
      e.path = p;
    }
    throw err;
  }
}
