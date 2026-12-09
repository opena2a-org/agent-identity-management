import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { createRequire } from 'module';
import { isSuspiciousBinary, SUSPICIOUS_BINARIES } from '../../src/arp/suspicious-binaries';
import { ProcessInterceptor } from '../../src/arp/interceptors/process';
import type { EventEngine } from '../../src/arp/engine/event-engine';
import type { ARPEvent } from '../../src/arp/types';

/**
 * One matcher decides whether a binary is suspicious, for the process monitor
 * and for the process interceptor's spawn and exec paths: the lower-cased base
 * name equals an entry, or is an entry followed by a version (digits in
 * dot-separated groups).
 */

describe('SUSPICIOUS_BINARIES', () => {
  it('is the list the monitor and interceptor have always used', () => {
    expect(SUSPICIOUS_BINARIES).toEqual([
      'curl', 'wget', 'nc', 'ncat', 'nmap', 'ssh', 'scp',
      'python', 'python3', 'perl', 'ruby', 'base64',
      'socat', 'telnet', 'ftp', 'rsync',
    ]);
  });
});

describe('isSuspiciousBinary', () => {
  it.each(SUSPICIOUS_BINARIES)('matches the entry %s itself', (entry) => {
    expect(isSuspiciousBinary(entry)).toBe(true);
  });

  it.each([
    'Python', 'PERL', 'CURL', 'python3.12', 'perl5.34', 'python2', 'ruby3.3.0', 'Python3.12',
    '/usr/bin/python3.12', '/opt/homebrew/bin/Perl5.34', 'nc6',
  ])('matches %s', (name) => {
    expect(isSuspiciousBinary(name)).toBe(true);
  });

  it.each([
    'python3-config', 'ncdu', 'sshd', 'python.', 'python3.', 'python3.12.', 'python..3',
    'python3.x', 'pythonw', 'rubyx', 'curl-config', 'xcurl', 'ls', '', '/usr/bin/ncdu',
  ])('does not match %s', (name) => {
    expect(isSuspiciousBinary(name)).toBe(false);
  });
});

type EmittedEvent = Omit<ARPEvent, 'id' | 'timestamp' | 'classifiedBy'>;

describe('ProcessInterceptor uses the matcher on its spawn and exec paths', () => {
  const cp = createRequire(import.meta.url)('child_process') as Record<string, unknown>;
  const NAMES = ['spawn', 'spawnSync', 'exec', 'execSync', 'execFile', 'execFileSync', 'fork'];
  let saved: Record<string, unknown>;
  let events: EmittedEvent[];
  let interceptor: ProcessInterceptor;

  beforeEach(async () => {
    // Stub every primitive before start, so the interceptor wraps stubs and nothing runs.
    saved = {};
    for (const name of NAMES) {
      saved[name] = cp[name];
      cp[name] = vi.fn();
    }
    events = [];
    const engine = {
      emit: (event: EmittedEvent) => {
        events.push(event);
        return Promise.resolve(event);
      },
    } as unknown as EventEngine;
    interceptor = new ProcessInterceptor(engine);
    await interceptor.start();
  });

  afterEach(async () => {
    await interceptor.stop();
    for (const name of NAMES) cp[name] = saved[name];
  });

  it.each([
    ['spawn', '/usr/bin/python3.12', 'python3.12'],
    ['spawnSync', 'PERL', 'PERL'],
    ['execFile', 'perl5.34', 'perl5.34'],
    ['execFileSync', '/usr/local/bin/Python', 'Python'],
  ])('%s of %s is a high violation', (fn, command, binary) => {
    (cp[fn] as (...a: unknown[]) => unknown)(command, ['-v']);
    expect(events).toHaveLength(1);
    expect(events[0]).toMatchObject({
      category: 'violation',
      severity: 'high',
      description: `Intercepted suspicious binary: ${binary} — ${command} -v`,
      data: { binary, suspicious: true },
    });
  });

  it('spawn of a Homebrew framework Python is a high violation', () => {
    const command = '/opt/homebrew/Cellar/python@3.12/3.12.4/Frameworks/Python.framework/Versions/3.12/Resources/Python.app/Contents/MacOS/Python';
    (cp.spawn as (...a: unknown[]) => unknown)(command, ['-c', 'pass']);
    expect(events).toHaveLength(1);
    expect(events[0]).toMatchObject({
      category: 'violation',
      severity: 'high',
      description: `Intercepted suspicious binary: Python — ${`${command} -c pass`.slice(0, 100)}`,
      data: { binary: 'Python', suspicious: true },
    });
  });

  it.each([
    ['spawn', ['-c', 'pass'], ' -c pass'],
    ['spawnSync', ['-c', 'pass'], ' -c pass'],
    ['execFile', ['-c', 'pass'], ' -c pass'],
    ['execFileSync', undefined, ''],
  ])('%s of a binary given argv[0] python3 is a high violation under that name', (fn, args, shown) => {
    const command = '/opt/homebrew/libexec/interp';
    const call = cp[fn] as (...a: unknown[]) => unknown;
    if (args) call(command, args, { argv0: 'python3' });
    else call(command, { argv0: 'python3' });
    expect(events).toHaveLength(1);
    expect(events[0]).toMatchObject({
      category: 'violation',
      severity: 'high',
      description: `Intercepted suspicious binary: python3 — ${command}${shown}`,
      data: { binary: 'python3', argv0: 'python3', suspicious: true },
    });
  });

  it('spawn of a suspicious binary keeps its own name whatever argv[0] it is given', () => {
    (cp.spawn as (...a: unknown[]) => unknown)('/usr/bin/curl', ['-V'], { argv0: 'Python' });
    expect(events[0]).toMatchObject({ category: 'violation', data: { binary: 'curl', argv0: 'Python', suspicious: true } });
  });

  it('spawn of a normal binary given a normal argv[0] is normal', () => {
    (cp.spawn as (...a: unknown[]) => unknown)('/usr/local/bin/node', ['-v'], { argv0: 'node' });
    expect(events).toHaveLength(1);
    expect(events[0]).toMatchObject({ category: 'normal', severity: 'info', data: { binary: 'node', suspicious: false } });
  });

  it.each(['python3-config', 'ncdu', 'sshd'])('spawn of %s is normal', (command) => {
    (cp.spawn as (...a: unknown[]) => unknown)(command, []);
    expect(events).toHaveLength(1);
    expect(events[0]).toMatchObject({ category: 'normal', severity: 'info', data: { suspicious: false } });
  });

  it.each([
    ['exec', 'python3.12 -c "print(1)"', 'python3.12'],
    ['execSync', '/usr/bin/Perl5.34 -e 1', 'Perl5.34'],
  ])('%s of %s is a high violation', (fn, command, binary) => {
    (cp[fn] as (...a: unknown[]) => unknown)(command);
    expect(events).toHaveLength(1);
    expect(events[0]).toMatchObject({
      category: 'violation',
      severity: 'high',
      description: `Intercepted suspicious exec: ${binary} -- ${command}`,
      data: { binary, suspicious: true },
    });
  });

  it.each(['python3-config --libs', 'ncdu /', 'sshd -t'])('exec of %s is normal', (command) => {
    (cp.exec as (...a: unknown[]) => unknown)(command);
    expect(events).toHaveLength(1);
    expect(events[0]).toMatchObject({ category: 'normal', severity: 'info', data: { suspicious: false } });
  });
});
