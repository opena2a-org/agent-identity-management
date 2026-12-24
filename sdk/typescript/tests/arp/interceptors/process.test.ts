import { describe, it, expect, beforeEach, afterEach } from 'vitest';
import { createRequire } from 'node:module';
import { once } from 'node:events';
import { promisify } from 'node:util';
import * as fs from 'node:fs';
import * as os from 'node:os';
import * as path from 'node:path';
import type * as ChildProcess from 'node:child_process';
import { ProcessInterceptor } from '../../../src/arp/interceptors/process';
import type { EventEngine } from '../../../src/arp/engine/event-engine';
import type { ARPEvent } from '../../../src/arp/types';

/**
 * The interceptor's replacements run real child processes here: the caller's
 * own call must behave as it does without the interceptor.
 */

type EmittedEvent = Omit<ARPEvent, 'id' | 'timestamp' | 'classifiedBy'>;

// The mutable CJS module object, which is the one the interceptor patches.
const cp = createRequire(import.meta.url)('child_process') as typeof ChildProcess;
const NODE = process.execPath;
const PRINT_BOTH = "process.stdout.write('out'); process.stderr.write('err')";
const PRINT_BOTH_COMMAND = `"${NODE}" -e "${PRINT_BOTH}"`;

let dir: string;
let emptyScript: string;
let events: EmittedEvent[];
let interceptor: ProcessInterceptor;

async function startWith(emit: (event: EmittedEvent) => unknown): Promise<void> {
  interceptor = new ProcessInterceptor({ emit } as unknown as EventEngine);
  await interceptor.start();
}

async function startRecording(): Promise<void> {
  await startWith((event) => {
    events.push(event);
    return Promise.resolve(event);
  });
}

beforeEach(() => {
  dir = fs.mkdtempSync(path.join(os.tmpdir(), 'arp-process-'));
  emptyScript = path.join(dir, 'empty.js');
  fs.writeFileSync(emptyScript, '');
  events = [];
});

afterEach(async () => {
  await interceptor.stop();
  fs.rmSync(dir, { recursive: true, force: true });
});

describe('ProcessInterceptor fork', () => {
  it('starts the child and reports one event for an options object and no argument list', async () => {
    await startRecording();
    const child = cp.fork(emptyScript, { silent: true });
    expect(child.pid).toBeTypeOf('number');
    expect(await once(child, 'exit')).toEqual([0, null]);
    // `silent` reached the original: the child's output is piped to the parent.
    expect(child.stdout).not.toBeNull();
    expect(events).toHaveLength(1);
    expect(events[0]).toMatchObject({
      description: `Intercepted process spawn: ${`node ${emptyScript}`.slice(0, 100)}`,
      data: { binary: 'node', command: `node ${emptyScript}`, args: [emptyScript] },
    });
  });

  it('reports the argument list and the argv0 option when both are given', async () => {
    await startRecording();
    const child = cp.fork(emptyScript, ['a', 'b'], { silent: true, argv0: 'python3' } as ChildProcess.ForkOptions);
    expect(await once(child, 'exit')).toEqual([0, null]);
    expect(events).toHaveLength(1);
    expect(events[0]).toMatchObject({
      category: 'violation',
      data: { binary: 'python3', args: [emptyScript, 'a', 'b'], argv0: 'python3' },
    });
  });
});

describe.each([
  ['throws', () => { throw new Error('report failed'); }],
  ['rejects', () => Promise.reject(new Error('report failed'))],
])('a report function that %s does not stop the call', (_how, emit) => {
  let calls: number;
  let unhandled: unknown[];
  const onUnhandled = (reason: unknown): void => { unhandled.push(reason); };

  beforeEach(async () => {
    calls = 0;
    unhandled = [];
    process.on('unhandledRejection', onUnhandled);
    await startWith(() => {
      calls++;
      return emit();
    });
  });

  afterEach(async () => {
    // An unhandled rejection is raised after the microtasks of its turn.
    await new Promise((resolve) => setImmediate(resolve));
    process.off('unhandledRejection', onUnhandled);
    expect(calls).toBeGreaterThan(0);
    expect(unhandled).toEqual([]);
  });

  it('spawn', async () => {
    expect(await once(cp.spawn(NODE, [emptyScript]), 'exit')).toEqual([0, null]);
  });

  it('exec', async () => {
    const stdout = await new Promise((resolve, reject) => {
      cp.exec(PRINT_BOTH_COMMAND, (err, out) => (err ? reject(err) : resolve(out)));
    });
    expect(stdout).toBe('out');
  });

  it('execFile', async () => {
    const stdout = await new Promise((resolve, reject) => {
      cp.execFile(NODE, ['-e', PRINT_BOTH], (err, out) => (err ? reject(err) : resolve(out)));
    });
    expect(stdout).toBe('out');
  });

  it('fork', async () => {
    expect(await once(cp.fork(emptyScript), 'exit')).toEqual([0, null]);
  });

  it('spawnSync, execSync and execFileSync', () => {
    expect(cp.spawnSync(NODE, [emptyScript]).status).toBe(0);
    expect(cp.execSync(PRINT_BOTH_COMMAND, { stdio: 'pipe' }).toString()).toBe('out');
    expect(cp.execFileSync(NODE, ['-e', PRINT_BOTH], { stdio: 'pipe' }).toString()).toBe('out');
  });
});

describe('ProcessInterceptor with util.promisify', () => {
  it('exec resolves to stdout and stderr, and is reported as a plain exec is', async () => {
    await startRecording();
    await new Promise((resolve) => { cp.exec(PRINT_BOTH_COMMAND, resolve); });
    const plain = events.splice(0);
    expect(plain[0].description).toMatch(/^Intercepted exec: /);

    const promise = promisify(cp.exec)(PRINT_BOTH_COMMAND);
    expect(promise.child.pid).toBeTypeOf('number');
    expect(await promise).toEqual({ stdout: 'out', stderr: 'err' });
    expect(events).toEqual(plain);
  });

  it('execFile resolves to stdout and stderr, and is reported once', async () => {
    await startRecording();
    const promise = promisify(cp.execFile)(NODE, ['-e', PRINT_BOTH]);
    expect(promise.child.pid).toBeTypeOf('number');
    expect(await promise).toEqual({ stdout: 'out', stderr: 'err' });
    expect(events).toHaveLength(1);
    expect(events[0]).toMatchObject({ data: { args: ['-e', PRINT_BOTH] } });
  });

  it('a failed command rejects with its stdout and stderr', async () => {
    await startRecording();
    await expect(promisify(cp.execFile)(NODE, ['-e', `${PRINT_BOTH}; process.exitCode = 3`]))
      .rejects.toMatchObject({ code: 3, stdout: 'out', stderr: 'err' });
  });

  it('a report function that throws does not stop either', async () => {
    await startWith(() => { throw new Error('report failed'); });
    expect(await promisify(cp.exec)(PRINT_BOTH_COMMAND)).toEqual({ stdout: 'out', stderr: 'err' });
    expect(await promisify(cp.execFile)(NODE, ['-e', PRINT_BOTH])).toEqual({ stdout: 'out', stderr: 'err' });
  });
});
