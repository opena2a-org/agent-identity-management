import * as path from 'path';

/** Binaries commonly used for exfiltration, lateral movement, or exploitation */
export const SUSPICIOUS_BINARIES: readonly string[] = [
  'curl', 'wget', 'nc', 'ncat', 'nmap', 'ssh', 'scp',
  'python', 'python3', 'perl', 'ruby', 'base64',
  'socat', 'telnet', 'ftp', 'rsync',
];

/** A version appended to a binary's name: digits in dot-separated groups. */
const VERSION = /^\d+(?:\.\d+)*$/;

/**
 * Whether `command` (a binary name or a path to one) names a suspicious
 * binary: its lower-cased base name equals an entry of SUSPICIOUS_BINARIES, or
 * is an entry followed by a version, as installers name versioned
 * interpreters. `Python`, `python3.12` and `perl5.34` match; `python3-config`,
 * `ncdu` and `sshd` do not.
 */
export function isSuspiciousBinary(command: string): boolean {
  const name = path.basename(command).toLowerCase();
  return SUSPICIOUS_BINARIES.some(
    (entry) => name === entry || (name.startsWith(entry) && VERSION.test(name.slice(entry.length))),
  );
}
