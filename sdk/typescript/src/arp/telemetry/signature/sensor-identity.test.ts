import { describe, it, expect, beforeEach, afterEach } from 'vitest';
import {
  chmodSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  statSync,
  writeFileSync,
} from 'fs';
import { tmpdir } from 'os';
import { join } from 'path';
import * as ed25519 from '@noble/ed25519';
import {
  loadSensorId,
  loadSensorPrivateKey,
  peekSensorId,
  peekSensorPublicKey,
  persistSensorId,
  publicKeyHex,
  signCanonicalHex,
} from './sensor-identity';
import { SENSOR_ID_FILE, SENSOR_KEY_FILE } from './paths';

// RFC 8032 section 7.1, TEST 1: a fixed private key, its public key, and the
// signature of the empty message. A stored key that the module hands back as
// stored must produce exactly these.
const RFC_PRIVATE_HEX = '9d61b19deffd5a60ba844af492ec2cc44449c5697b326919703bac031cae7f60';
const RFC_PUBLIC_HEX = 'd75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a';
const RFC_EMPTY_MESSAGE_SIGNATURE_HEX =
  'e5564300c360ac729086e2cc806e828a84877f1eb8e5d974d873e065224901555fb8821590a33bacc61e39701cf9b46bd25bf5f0595bbe24655141438e7a100b';

const RE_KEY_HEX = /^[0-9a-f]{64}$/;
const RE_UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;

// File modes mean nothing on Windows, where every file reads back as 0666.
const POSIX = process.platform !== 'win32';

let scratch: string;
let home: string;
beforeEach(() => {
  scratch = mkdtempSync(join(tmpdir(), 'arp-sensor-id-'));
  home = join(scratch, 'home');
  mkdirSync(home);
  process.env.OPENA2A_HOME = home;
  delete process.env.OPENA2A_SENSOR_ID;
});
afterEach(() => {
  delete process.env.OPENA2A_HOME;
  delete process.env.OPENA2A_SENSOR_ID;
  rmSync(scratch, { recursive: true, force: true });
});

const keyPath = (): string => join(home, SENSOR_KEY_FILE);
const idPath = (): string => join(home, SENSOR_ID_FILE);
const modeOf = (p: string): number => statSync(p).mode & 0o777;
const hexOf = (bytes: Uint8Array): string => Buffer.from(bytes).toString('hex');

/** Store a value the way the module stores its own files: mode 0600. */
function store(p: string, content: string): void {
  writeFileSync(p, content, { mode: 0o600 });
}

/** Point the module at a home folder that does not exist yet. */
function useMissingHome(): string {
  home = join(scratch, 'not', 'made', 'yet');
  process.env.OPENA2A_HOME = home;
  return home;
}

function expectMode0600(p: string): void {
  if (POSIX) expect(modeOf(p)).toBe(0o600);
}

describe('loadSensorPrivateKey — a stored 32-byte key is the sensor key', () => {
  it('returns a stored 32-byte key as stored and does not replace it', () => {
    store(keyPath(), RFC_PRIVATE_HEX);

    const priv = loadSensorPrivateKey();

    expect(priv).toBeInstanceOf(Uint8Array);
    expect(priv.length).toBe(32);
    expect(hexOf(priv)).toBe(RFC_PRIVATE_HEX);
    expect(readFileSync(keyPath(), 'utf8')).toBe(RFC_PRIVATE_HEX);
  });

  it('returns the same stored key on every call: the sensor keeps one identity', () => {
    store(keyPath(), RFC_PRIVATE_HEX);

    expect(hexOf(loadSensorPrivateKey())).toBe(RFC_PRIVATE_HEX);
    expect(hexOf(loadSensorPrivateKey())).toBe(RFC_PRIVATE_HEX);
    expect(readFileSync(keyPath(), 'utf8')).toBe(RFC_PRIVATE_HEX);
  });

  it('reads a stored key with whitespace around it, and leaves the file as it was', () => {
    const stored = `\n  ${RFC_PRIVATE_HEX}  \n`;
    store(keyPath(), stored);

    expect(hexOf(loadSensorPrivateKey())).toBe(RFC_PRIVATE_HEX);
    expect(readFileSync(keyPath(), 'utf8')).toBe(stored);
  });

  it('reads a stored key written in uppercase hex, and leaves the file as it was', () => {
    const stored = RFC_PRIVATE_HEX.toUpperCase();
    store(keyPath(), stored);

    expect(hexOf(loadSensorPrivateKey())).toBe(RFC_PRIVATE_HEX);
    expect(readFileSync(keyPath(), 'utf8')).toBe(stored);
  });

  it('the stored key it returns signs as that key: its public key is the one stored key gives', async () => {
    store(keyPath(), RFC_PRIVATE_HEX);

    expect(await publicKeyHex(loadSensorPrivateKey())).toBe(RFC_PUBLIC_HEX);
  });
});

describe('loadSensorPrivateKey — a stored value that is not a 32-byte key is replaced', () => {
  it.each([
    ['31 bytes, one short', RFC_PRIVATE_HEX.slice(0, 62)],
    ['33 bytes, one over', RFC_PRIVATE_HEX + 'ab'],
    ['64 bytes, a doubled key', RFC_PRIVATE_HEX + RFC_PRIVATE_HEX],
    ['one byte', 'ab'],
    ['an empty file', ''],
    ['only whitespace', '  \n'],
    ['text that is not hex', 'this is not a key'],
    ['hex cut short by a character that is not hex', RFC_PRIVATE_HEX.slice(0, 40) + 'zz' + RFC_PRIVATE_HEX.slice(42)],
  ])('%s: generates a new 32-byte key and writes it over the stored value', (_name, stored) => {
    store(keyPath(), stored);

    const priv = loadSensorPrivateKey();

    expect(priv).toBeInstanceOf(Uint8Array);
    expect(priv.length).toBe(32);
    // The file now holds the returned key, as 64 lowercase hex characters,
    // and nothing of the stored value.
    const written = readFileSync(keyPath(), 'utf8');
    expect(written).toMatch(RE_KEY_HEX);
    expect(written).toBe(hexOf(priv));
    expect(written).not.toBe(stored);
    expect(written).not.toBe(RFC_PRIVATE_HEX);
    expectMode0600(keyPath());
  });

  it('the replacement is then the stored key: the next load returns it and writes nothing', () => {
    store(keyPath(), RFC_PRIVATE_HEX.slice(0, 62));

    const first = loadSensorPrivateKey();
    const afterFirst = readFileSync(keyPath(), 'utf8');
    const second = loadSensorPrivateKey();

    expect(hexOf(second)).toBe(hexOf(first));
    expect(readFileSync(keyPath(), 'utf8')).toBe(afterFirst);
  });
});

describe('loadSensorPrivateKey — no stored key yet', () => {
  it('generates a 32-byte key and writes it as lowercase hex with mode 0600', () => {
    expect(existsSync(keyPath())).toBe(false);

    const priv = loadSensorPrivateKey();

    expect(priv).toBeInstanceOf(Uint8Array);
    expect(priv.length).toBe(32);
    const written = readFileSync(keyPath(), 'utf8');
    expect(written).toMatch(RE_KEY_HEX);
    expect(written).toBe(hexOf(priv));
    expectMode0600(keyPath());
  });

  it('writes only the key file: no sensor id is made by loading the key', () => {
    loadSensorPrivateKey();

    expect(readdirSync(home)).toEqual([SENSOR_KEY_FILE]);
  });

  it('returns the generated key again on the next load', () => {
    const first = loadSensorPrivateKey();
    const second = loadSensorPrivateKey();

    expect(hexOf(second)).toBe(hexOf(first));
  });

  it('generates a different key for each install', () => {
    const first = loadSensorPrivateKey();
    rmSync(keyPath());
    const second = loadSensorPrivateKey();

    expect(hexOf(second)).not.toBe(hexOf(first));
  });

  it('the generated key is a usable signing key', async () => {
    const priv = loadSensorPrivateKey();
    const signature = await signCanonicalHex(priv, 'telemetry-sig-v1|payload');

    const ok = await ed25519.verifyAsync(
      Buffer.from(signature, 'hex'),
      new TextEncoder().encode('telemetry-sig-v1|payload'),
      Buffer.from(await publicKeyHex(priv), 'hex'),
    );
    expect(ok).toBe(true);
  });

  it('makes the home folder, parents included, when it does not exist', () => {
    const missing = useMissingHome();
    expect(existsSync(missing)).toBe(false);

    const priv = loadSensorPrivateKey();

    expect(statSync(missing).isDirectory()).toBe(true);
    expect(readFileSync(keyPath(), 'utf8')).toBe(hexOf(priv));
    expectMode0600(keyPath());
  });

  it('keeps what is already in an existing home folder', () => {
    store(join(home, 'someone-elses-file'), 'kept');

    loadSensorPrivateKey();

    expect(readFileSync(join(home, 'someone-elses-file'), 'utf8')).toBe('kept');
    expect(readdirSync(home).sort()).toEqual(['someone-elses-file', SENSOR_KEY_FILE].sort());
  });
});

describe('loadSensorPrivateKey — a key path that cannot be read', () => {
  it('a folder where the key file belongs is an error that names the path, not a new key', () => {
    mkdirSync(keyPath());

    let thrown: NodeJS.ErrnoException | undefined;
    try {
      loadSensorPrivateKey();
    } catch (err) {
      thrown = err as NodeJS.ErrnoException;
    }

    expect(thrown?.code).toBe('EISDIR');
    expect(thrown?.path).toBe(keyPath());
    expect(statSync(keyPath()).isDirectory()).toBe(true);
  });

  // Root reads a file of mode 0000, so the case does not exist for root.
  it.skipIf(!POSIX || process.getuid?.() === 0)(
    'a key file the user may not read is an error, and the file is not replaced',
    () => {
      store(keyPath(), RFC_PRIVATE_HEX);
      chmodSync(keyPath(), 0o000);
      try {
        expect(() => loadSensorPrivateKey()).toThrowError(/EACCES/);
        expect(modeOf(keyPath())).toBe(0o000);
      } finally {
        chmodSync(keyPath(), 0o600);
      }
      expect(readFileSync(keyPath(), 'utf8')).toBe(RFC_PRIVATE_HEX);
    },
  );
});

describe('loadSensorId — OPENA2A_SENSOR_ID pins the id', () => {
  it('returns the pinned id, trimmed, and writes no id file', () => {
    process.env.OPENA2A_SENSOR_ID = '  pinned-by-operator \n';

    expect(loadSensorId()).toBe('pinned-by-operator');
    expect(existsSync(idPath())).toBe(false);
  });

  it('the pin wins over a stored id, and the stored id is left as it was', () => {
    store(idPath(), 'stored-id');
    process.env.OPENA2A_SENSOR_ID = 'pinned-by-operator';

    expect(loadSensorId()).toBe('pinned-by-operator');
    expect(readFileSync(idPath(), 'utf8')).toBe('stored-id');
  });

  it('does not make the home folder when the id is pinned', () => {
    const missing = useMissingHome();
    process.env.OPENA2A_SENSOR_ID = 'pinned-by-operator';

    expect(loadSensorId()).toBe('pinned-by-operator');
    expect(existsSync(missing)).toBe(false);
  });

  it.each([
    ['empty', ''],
    ['only whitespace', '  \t '],
  ])('a pin that is %s is no pin: the stored id is returned', (_name, pin) => {
    store(idPath(), 'stored-id');
    process.env.OPENA2A_SENSOR_ID = pin;

    expect(loadSensorId()).toBe('stored-id');
  });

  it.each([
    ['empty', ''],
    ['only whitespace', '  \t '],
  ])('a pin that is %s is no pin: with nothing stored, a uuid is generated and stored', (_name, pin) => {
    process.env.OPENA2A_SENSOR_ID = pin;

    const id = loadSensorId();

    expect(id).toMatch(RE_UUID);
    expect(readFileSync(idPath(), 'utf8')).toBe(id);
  });
});

describe('loadSensorId — the stored id', () => {
  it('returns a stored id and does not replace it', () => {
    store(idPath(), 'b0a1c2d3-stored-id');

    expect(loadSensorId()).toBe('b0a1c2d3-stored-id');
    expect(readFileSync(idPath(), 'utf8')).toBe('b0a1c2d3-stored-id');
  });

  it('returns a stored id without the whitespace around it, and leaves the file as it was', () => {
    store(idPath(), '\n  stored-id \n');

    expect(loadSensorId()).toBe('stored-id');
    expect(readFileSync(idPath(), 'utf8')).toBe('\n  stored-id \n');
  });

  it.each([
    ['an empty file', ''],
    ['only whitespace', ' \n\t'],
  ])('%s is no id: a uuid is generated and written over it with mode 0600', (_name, stored) => {
    store(idPath(), stored);

    const id = loadSensorId();

    expect(id).toMatch(RE_UUID);
    expect(readFileSync(idPath(), 'utf8')).toBe(id);
    expectMode0600(idPath());
  });

  it('a folder where the id file belongs is an error that names the path, not a new id', () => {
    mkdirSync(idPath());

    let thrown: NodeJS.ErrnoException | undefined;
    try {
      loadSensorId();
    } catch (err) {
      thrown = err as NodeJS.ErrnoException;
    }

    expect(thrown?.code).toBe('EISDIR');
    expect(thrown?.path).toBe(idPath());
  });
});

describe('loadSensorId — no stored id yet', () => {
  it('generates a uuid and writes it with mode 0600', () => {
    const id = loadSensorId();

    expect(id).toMatch(RE_UUID);
    expect(readFileSync(idPath(), 'utf8')).toBe(id);
    expectMode0600(idPath());
  });

  it('writes only the id file: no key is made by loading the id', () => {
    loadSensorId();

    expect(readdirSync(home)).toEqual([SENSOR_ID_FILE]);
  });

  it('returns the generated id again on the next load', () => {
    const first = loadSensorId();

    expect(loadSensorId()).toBe(first);
  });

  it('generates a different id for each install', () => {
    const first = loadSensorId();
    rmSync(idPath());

    expect(loadSensorId()).not.toBe(first);
  });

  it('makes the home folder, parents included, when it does not exist', () => {
    const missing = useMissingHome();

    const id = loadSensorId();

    expect(statSync(missing).isDirectory()).toBe(true);
    expect(readFileSync(idPath(), 'utf8')).toBe(id);
  });
});

describe('peekSensorId — reads the id and never makes one', () => {
  it('returns null when nothing is stored, and writes nothing', () => {
    expect(peekSensorId()).toBeNull();
    expect(readdirSync(home)).toEqual([]);
  });

  it('returns null and does not make the home folder when it does not exist', () => {
    const missing = useMissingHome();

    expect(peekSensorId()).toBeNull();
    expect(existsSync(missing)).toBe(false);
  });

  it('returns the stored id, without the whitespace around it', () => {
    store(idPath(), '  stored-id\n');

    expect(peekSensorId()).toBe('stored-id');
    expect(readFileSync(idPath(), 'utf8')).toBe('  stored-id\n');
  });

  it.each([
    ['an empty file', ''],
    ['only whitespace', ' \n\t'],
  ])('%s is no id: returns null and leaves the file as it was', (_name, stored) => {
    store(idPath(), stored);

    expect(peekSensorId()).toBeNull();
    expect(readFileSync(idPath(), 'utf8')).toBe(stored);
  });

  it('returns the pinned OPENA2A_SENSOR_ID, trimmed, with nothing stored', () => {
    process.env.OPENA2A_SENSOR_ID = ' pinned-by-operator ';

    expect(peekSensorId()).toBe('pinned-by-operator');
    expect(readdirSync(home)).toEqual([]);
  });

  it('the pin wins over a stored id', () => {
    store(idPath(), 'stored-id');
    process.env.OPENA2A_SENSOR_ID = 'pinned-by-operator';

    expect(peekSensorId()).toBe('pinned-by-operator');
  });

  it.each([
    ['empty', ''],
    ['only whitespace', '  \t '],
  ])('a pin that is %s is no pin: the stored id is returned, or null with nothing stored', (_name, pin) => {
    process.env.OPENA2A_SENSOR_ID = pin;

    expect(peekSensorId()).toBeNull();
    store(idPath(), 'stored-id');
    expect(peekSensorId()).toBe('stored-id');
  });

  it('gives the id loadSensorId made', () => {
    const id = loadSensorId();

    expect(peekSensorId()).toBe(id);
  });
});

describe('persistSensorId — adopts the id the registry assigned', () => {
  it('writes the id, trimmed, with mode 0600', () => {
    persistSensorId('  registry-assigned-id \n');

    expect(readFileSync(idPath(), 'utf8')).toBe('registry-assigned-id');
    expectMode0600(idPath());
  });

  it('replaces the id stored before, so the next load returns the adopted one', () => {
    const local = loadSensorId();

    persistSensorId('registry-assigned-id');

    expect(local).not.toBe('registry-assigned-id');
    expect(readFileSync(idPath(), 'utf8')).toBe('registry-assigned-id');
    expect(loadSensorId()).toBe('registry-assigned-id');
    expect(peekSensorId()).toBe('registry-assigned-id');
  });

  it.each([
    ['empty', ''],
    ['only whitespace', '  \n\t'],
  ])('an id that is %s is not written: no file is made', (_name, id) => {
    persistSensorId(id);

    expect(readdirSync(home)).toEqual([]);
  });

  it.each([
    ['empty', ''],
    ['only whitespace', '  \n\t'],
  ])('an id that is %s does not erase the id stored before', (_name, id) => {
    store(idPath(), 'stored-id');

    persistSensorId(id);

    expect(readFileSync(idPath(), 'utf8')).toBe('stored-id');
  });

  it('does not make the home folder for an id it will not write', () => {
    const missing = useMissingHome();

    persistSensorId('   ');

    expect(existsSync(missing)).toBe(false);
  });

  it('makes the home folder, parents included, when it does not exist', () => {
    const missing = useMissingHome();

    persistSensorId('registry-assigned-id');

    expect(statSync(missing).isDirectory()).toBe(true);
    expect(readFileSync(idPath(), 'utf8')).toBe('registry-assigned-id');
    expectMode0600(idPath());
  });

  it('an OPENA2A_SENSOR_ID pin still wins after an id is persisted', () => {
    process.env.OPENA2A_SENSOR_ID = 'pinned-by-operator';

    persistSensorId('registry-assigned-id');

    expect(readFileSync(idPath(), 'utf8')).toBe('registry-assigned-id');
    expect(loadSensorId()).toBe('pinned-by-operator');
  });
});

describe('publicKeyHex', () => {
  it('gives the Ed25519 public key of the private key (RFC 8032 test 1)', async () => {
    expect(await publicKeyHex(Buffer.from(RFC_PRIVATE_HEX, 'hex'))).toBe(RFC_PUBLIC_HEX);
  });

  it('gives 64 lowercase hex characters', async () => {
    expect(await publicKeyHex(ed25519.utils.randomPrivateKey())).toMatch(RE_KEY_HEX);
  });
});

describe('peekSensorPublicKey — reads the public key and never makes a key', () => {
  it('returns null when no key is stored, and writes nothing', async () => {
    expect(await peekSensorPublicKey()).toBeNull();
    expect(readdirSync(home)).toEqual([]);
  });

  it('returns null and does not make the home folder when it does not exist', async () => {
    const missing = useMissingHome();

    expect(await peekSensorPublicKey()).toBeNull();
    expect(existsSync(missing)).toBe(false);
  });

  it('returns the public key of a stored 32-byte key, and leaves the file as it was', async () => {
    store(keyPath(), RFC_PRIVATE_HEX);

    expect(await peekSensorPublicKey()).toBe(RFC_PUBLIC_HEX);
    expect(readFileSync(keyPath(), 'utf8')).toBe(RFC_PRIVATE_HEX);
  });

  it('reads a stored key with whitespace around it', async () => {
    store(keyPath(), `\n ${RFC_PRIVATE_HEX} \n`);

    expect(await peekSensorPublicKey()).toBe(RFC_PUBLIC_HEX);
  });

  it.each([
    ['31 bytes, one short', RFC_PRIVATE_HEX.slice(0, 62)],
    ['33 bytes, one over', RFC_PRIVATE_HEX + 'ab'],
    ['64 bytes, a doubled key', RFC_PRIVATE_HEX + RFC_PRIVATE_HEX],
    ['an empty file', ''],
    ['text that is not hex', 'this is not a key'],
  ])('%s is not a key: returns null and does not replace the stored value', async (_name, stored) => {
    store(keyPath(), stored);

    expect(await peekSensorPublicKey()).toBeNull();
    expect(readFileSync(keyPath(), 'utf8')).toBe(stored);
  });

  it('gives the public key of the key loadSensorPrivateKey made', async () => {
    const priv = loadSensorPrivateKey();

    expect(await peekSensorPublicKey()).toBe(await publicKeyHex(priv));
  });

  it('gives a new public key once loadSensorPrivateKey has replaced a value that was not a key', async () => {
    store(keyPath(), RFC_PRIVATE_HEX.slice(0, 62));
    expect(await peekSensorPublicKey()).toBeNull();

    const priv = loadSensorPrivateKey();

    const pub = await peekSensorPublicKey();
    expect(pub).toMatch(RE_KEY_HEX);
    expect(pub).toBe(await publicKeyHex(priv));
  });
});

describe('signCanonicalHex', () => {
  it('gives the Ed25519 signature of the string (RFC 8032 test 1, the empty message)', async () => {
    const signature = await signCanonicalHex(Buffer.from(RFC_PRIVATE_HEX, 'hex'), '');

    expect(signature).toBe(RFC_EMPTY_MESSAGE_SIGNATURE_HEX);
  });

  it('signs the UTF-8 bytes of the string: the signature verifies under the public key', async () => {
    const priv = Buffer.from(RFC_PRIVATE_HEX, 'hex');
    const canonical = 'telemetry-sig-v1|capteur-é|1234567890';

    const signature = await signCanonicalHex(priv, canonical);

    expect(signature).toMatch(/^[0-9a-f]{128}$/);
    const verifies = (message: string): Promise<boolean> =>
      ed25519.verifyAsync(
        Buffer.from(signature, 'hex'),
        new TextEncoder().encode(message),
        Buffer.from(RFC_PUBLIC_HEX, 'hex'),
      );
    expect(await verifies(canonical)).toBe(true);
    expect(await verifies(canonical + ' ')).toBe(false);
  });

  it('a different key gives a signature that does not verify under the first key', async () => {
    const other = ed25519.utils.randomPrivateKey();

    const signature = await signCanonicalHex(other, 'canonical');

    const ok = await ed25519.verifyAsync(
      Buffer.from(signature, 'hex'),
      new TextEncoder().encode('canonical'),
      Buffer.from(RFC_PUBLIC_HEX, 'hex'),
    );
    expect(ok).toBe(false);
  });
});
