import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { execSync, spawnSync } from 'child_process';
import { ProcessMonitor } from '../../../src/arp/monitors/process';
import { ProcessInterceptor } from '../../../src/arp/interceptors/process';
import type { EventEngine } from '../../../src/arp/engine/event-engine';
import type { ARPEvent } from '../../../src/arp/types';

/**
 * The process monitor reads the process table with `ps` and reports the
 * agent's descendants. The `ps` it runs is itself a child of the agent while it
 * prints, so its own row is in every listing it reads; that row is never a
 * child process. Each scripted listing below holds the listing process's own
 * row, under the pid the mocked `spawnSync` reports for it.
 */

// One mocked module object, which the interceptor also patches: it reaches
// child_process through nodeRequire, as it reaches the CJS module in a build.
const childProcess = vi.hoisted(() => ({ execSync: vi.fn(), spawnSync: vi.fn() }) as Record<string, unknown>);
vi.mock('child_process', () => childProcess);
vi.mock('../../../src/arp/node-require', () => ({
  nodeRequire: (id: string) => {
    if (id === 'child_process') return childProcess;
    throw new Error(`unexpected nodeRequire(${id})`);
  },
}));
// The root-user check compares a child's user with the user the agent runs as.
vi.mock('os', async (importOriginal) => ({
  ...(await importOriginal<typeof import('os')>()),
  userInfo: () => ({ username: 'agent' }),
}));

// Read once, before any test starts the interceptor, which replaces the module's functions.
const spawnSyncMock = vi.mocked(spawnSync);
const execSyncMock = vi.mocked(execSync);

type EmittedEvent = Omit<ARPEvent, 'id' | 'timestamp' | 'classifiedBy'>;

interface Row {
  pid: number;
  ppid: number;
  user?: string;
  cpu?: number;
  mem?: number;
  command: string;
}

/** One read of the process table: its rows, or a `ps` that failed. */
type Listing = { ownPid: number; rows: Row[] } | { fail: true };

const AGENT = process.pid;
const LISTING_COMMAND = 'ps -ax -o pid=,ppid=,user=,%cpu=,%mem=,command=';

/** Processes that are not the agent's descendants; present in every listing. */
const OTHERS: Row[] = [
  { pid: 1, ppid: 0, user: 'root', command: '/sbin/launchd' },
  { pid: 501, ppid: 1, command: 'sleep 30' },
  { pid: 502, ppid: 1, command: 'curl --version' },
];

/** The listing process's own row, as `ps` prints it: a child of the agent. */
function own(pid: number): Row {
  return { pid, ppid: AGENT, user: 'root', command: LISTING_COMMAND };
}

function line(r: Row): string {
  const user = (r.user ?? 'agent').padEnd(16);
  const cpu = (r.cpu ?? 0).toFixed(1).padStart(4);
  const mem = (r.mem ?? 0).toFixed(1).padStart(4);
  return `${String(r.pid).padStart(5)} ${String(r.ppid).padStart(5)} ${user} ${cpu} ${mem} ${r.command}`;
}

function table(l: { ownPid: number; rows: Row[] }): string {
  return [...OTHERS, own(l.ownPid), ...l.rows].map(line).join('\n') + '\n';
}

let listings: Listing[] = [];
let events: EmittedEvent[] = [];
/** The descriptions of the events the monitor sustained, one per call. */
let sustained: string[] = [];
let monitor: ProcessMonitor;
let engine: EventEngine;
let interceptor: ProcessInterceptor | undefined;

/** The next scripted listing; a read past the end of the script fails the test. */
function nextListing(): Listing {
  const l = listings.shift();
  if (!l) throw new Error('process table read past the end of the script');
  return l;
}

/** Every call that reads the process table, whichever function made it. */
function reads(): number {
  return spawnSyncMock.mock.calls.length + execSyncMock.mock.calls.length;
}

function poll(): void {
  (monitor as unknown as { poll(): void }).poll();
}

beforeEach(() => {
  listings = [];
  events = [];
  sustained = [];
  spawnSyncMock.mockReset();
  execSyncMock.mockReset();
  spawnSyncMock.mockImplementation(((file: string, args?: readonly string[]) => {
    if (file !== 'ps' || !args?.includes('-ax')) {
      return { pid: 0, output: [], stdout: '', stderr: '', status: 1, signal: null };
    }
    const l = nextListing();
    if ('fail' in l) {
      return { pid: 0, output: [], stdout: '', stderr: '', status: null, signal: null, error: new Error('spawnSync ps ETIMEDOUT') };
    }
    return { pid: l.ownPid, output: [], stdout: table(l), stderr: '', status: 0, signal: null };
  }) as unknown as typeof spawnSync);
  execSyncMock.mockImplementation(((command: string) => {
    // A query for one pid finds nothing: only the whole table is scripted.
    if (!command.includes('-ax')) return '';
    const l = nextListing();
    if ('fail' in l) throw new Error('Command failed: ps');
    return table(l);
  }) as unknown as typeof execSync);

  interceptor = undefined;
  engine = {
    emit: (event: EmittedEvent) => {
      events.push(event);
      return Promise.resolve(event);
    },
    sustain: (event: ARPEvent) => {
      sustained.push(event.description);
    },
  } as unknown as EventEngine;
  monitor = new ProcessMonitor(engine, 60_000);
});

afterEach(async () => {
  await monitor.stop();
  await interceptor?.stop();
});

describe('ProcessMonitor never reports the ps listing it runs', () => {
  it('emits no event when two listings differ only in the listing process', async () => {
    listings = [
      { ownPid: 1001, rows: [] },
      { ownPid: 1002, rows: [] },
    ];
    await monitor.start();
    poll();
    expect(events).toEqual([]);
  });

  it('reports a process that copies the listing command line under another pid', async () => {
    listings = [
      { ownPid: 1001, rows: [] },
      { ownPid: 1002, rows: [{ pid: 2001, ppid: AGENT, command: LISTING_COMMAND }] },
    ];
    await monitor.start();
    poll();
    expect(events.map((e) => e.description)).toEqual([`New child process: PID 2001 — ${LISTING_COMMAND}`]);
  });
});

describe('ProcessMonitor spawn and termination events', () => {
  it('emits one spawn event for a child that appears, with its command, user, cpu and mem', async () => {
    listings = [
      { ownPid: 1001, rows: [] },
      { ownPid: 1002, rows: [{ pid: 2001, ppid: AGENT, cpu: 1.5, mem: 0.2, command: 'sleep 30' }] },
    ];
    await monitor.start();
    poll();
    expect(events).toEqual([
      {
        source: 'process',
        category: 'normal',
        severity: 'info',
        description: 'New child process: PID 2001 — sleep 30',
        data: { pid: 2001, command: 'sleep 30', user: 'agent', cpu: 1.5, mem: 0.2 },
      },
    ]);
  });

  it('emits one termination event for an announced child that is gone at the next poll', async () => {
    listings = [
      { ownPid: 1001, rows: [] },
      { ownPid: 1002, rows: [{ pid: 2001, ppid: AGENT, command: 'sleep 30' }] },
      { ownPid: 1003, rows: [] },
    ];
    await monitor.start();
    poll();
    events = [];
    poll();
    expect(events).toEqual([
      {
        source: 'process',
        category: 'normal',
        severity: 'info',
        description: 'Child process terminated: PID 2001',
        data: { pid: 2001, action: 'terminated' },
      },
    ]);
  });

  it('emits one termination and no spawn for a child present at start that is gone at the next poll', async () => {
    listings = [
      { ownPid: 1001, rows: [{ pid: 2001, ppid: AGENT, command: 'sleep 30' }] },
      { ownPid: 1002, rows: [] },
    ];
    await monitor.start();
    poll();
    expect(events.map((e) => e.description)).toEqual(['Child process terminated: PID 2001']);
  });

  it('emits no termination when a read of the process table fails', async () => {
    listings = [
      { ownPid: 1001, rows: [{ pid: 2001, ppid: AGENT, command: 'sleep 30' }] },
      { fail: true },
      { ownPid: 1003, rows: [{ pid: 2001, ppid: AGENT, command: 'sleep 30' }] },
    ];
    await monitor.start();
    poll();
    poll();
    expect(events).toEqual([]);
  });

  it('reads the process table once at start and once per poll', async () => {
    const children: Row[] = [
      { pid: 2001, ppid: AGENT, command: 'sleep 30' },
      { pid: 2002, ppid: AGENT, command: 'sh -c sleep 30' },
      { pid: 2003, ppid: 2002, command: 'sleep 30' },
    ];
    listings = [
      { ownPid: 1001, rows: [] },
      { ownPid: 1002, rows: children },
      { ownPid: 1003, rows: children },
    ];
    await monitor.start();
    poll();
    poll();
    expect(reads()).toBe(3);
    expect(events.map((e) => e.description)).toEqual([
      'New child process: PID 2001 — sleep 30',
      'New child process: PID 2002 — sh -c sleep 30',
      'New child process: PID 2003 — sleep 30',
    ]);
  });
});

describe('ProcessMonitor checks on descendant rows', () => {
  it('reports a suspicious binary, high CPU and a root user on a grandchild', async () => {
    const children: Row[] = [
      { pid: 2001, ppid: AGENT, command: 'sh -c curl --version' },
      { pid: 2002, ppid: 2001, user: 'root', cpu: 95.5, command: 'curl --version' },
    ];
    listings = [
      { ownPid: 1001, rows: [] },
      { ownPid: 1002, rows: children },
    ];
    await monitor.start();
    poll();
    expect(events).toEqual([
      {
        source: 'process',
        category: 'normal',
        severity: 'info',
        description: 'New child process: PID 2001 — sh -c curl --version',
        data: { pid: 2001, command: 'sh -c curl --version', user: 'agent', cpu: 0, mem: 0 },
      },
      {
        source: 'process',
        category: 'normal',
        severity: 'info',
        description: 'New child process: PID 2002 — curl --version',
        data: { pid: 2002, command: 'curl --version', user: 'root', cpu: 95.5, mem: 0 },
      },
      {
        source: 'process',
        category: 'violation',
        severity: 'high',
        description: 'Suspicious binary executed: curl (PID 2002)',
        data: { pid: 2002, binary: 'curl', command: 'curl --version', user: 'root' },
      },
      {
        source: 'process',
        category: 'anomaly',
        severity: 'medium',
        description: 'High CPU usage: PID 2002 at 95.5% — curl --version',
        data: { pid: 2002, cpu: 95.5, command: 'curl --version' },
      },
      {
        source: 'process',
        category: 'violation',
        severity: 'high',
        description: 'Child process running as root: PID 2002 — curl --version',
        data: { pid: 2002, user: 'root', command: 'curl --version' },
      },
    ]);
  });

  it('reports a versioned or upper-case suspicious binary and not a name that only starts like one', async () => {
    const children: Row[] = [
      { pid: 2001, ppid: AGENT, command: '/usr/bin/python3.12 -c pass' },
      { pid: 2002, ppid: AGENT, command: 'perl5.34 -e 1' },
      { pid: 2003, ppid: AGENT, command: '/usr/local/bin/PERL -v' },
      { pid: 2004, ppid: AGENT, command: 'python3-config --libs' },
      { pid: 2005, ppid: AGENT, command: 'ncdu /' },
      { pid: 2006, ppid: AGENT, command: '/usr/sbin/sshd -D' },
    ];
    listings = [
      { ownPid: 1001, rows: [] },
      { ownPid: 1002, rows: children },
    ];
    await monitor.start();
    poll();
    expect(events.filter((e) => e.description.startsWith('Suspicious binary'))).toEqual([
      {
        source: 'process',
        category: 'violation',
        severity: 'high',
        description: 'Suspicious binary executed: python3.12 (PID 2001)',
        data: { pid: 2001, binary: 'python3.12', command: '/usr/bin/python3.12 -c pass', user: 'agent' },
      },
      {
        source: 'process',
        category: 'violation',
        severity: 'high',
        description: 'Suspicious binary executed: perl5.34 (PID 2002)',
        data: { pid: 2002, binary: 'perl5.34', command: 'perl5.34 -e 1', user: 'agent' },
      },
      {
        source: 'process',
        category: 'violation',
        severity: 'high',
        description: 'Suspicious binary executed: PERL (PID 2003)',
        data: { pid: 2003, binary: 'PERL', command: '/usr/local/bin/PERL -v', user: 'agent' },
      },
    ]);
  });

  it('reports a Homebrew framework Python child and one whose argv[0] is python3, like perl', async () => {
    const framework = '/opt/homebrew/Cellar/python@3.12/3.12.4/Frameworks/Python.framework/Versions/3.12/Resources/Python.app/Contents/MacOS/Python';
    const children: Row[] = [
      { pid: 2001, ppid: AGENT, command: `${framework} -c pass` },
      // `ps` shows the argv[0] the child was given, not the file it runs.
      { pid: 2002, ppid: AGENT, command: 'python3 -c pass' },
      { pid: 2003, ppid: AGENT, command: '/usr/bin/perl -e 1' },
    ];
    listings = [
      { ownPid: 1001, rows: [] },
      { ownPid: 1002, rows: children },
    ];
    await monitor.start();
    poll();
    expect(events.filter((e) => e.description.startsWith('Suspicious binary'))).toEqual([
      {
        source: 'process',
        category: 'violation',
        severity: 'high',
        description: 'Suspicious binary executed: Python (PID 2001)',
        data: { pid: 2001, binary: 'Python', command: `${framework} -c pass`, user: 'agent' },
      },
      {
        source: 'process',
        category: 'violation',
        severity: 'high',
        description: 'Suspicious binary executed: python3 (PID 2002)',
        data: { pid: 2002, binary: 'python3', command: 'python3 -c pass', user: 'agent' },
      },
      {
        source: 'process',
        category: 'violation',
        severity: 'high',
        description: 'Suspicious binary executed: perl (PID 2003)',
        data: { pid: 2003, binary: 'perl', command: '/usr/bin/perl -e 1', user: 'agent' },
      },
    ]);
  });
});

describe('ProcessMonitor reports each finding once', () => {
  function checks(): string[] {
    return events.map((e) => e.description).filter((d) => !d.startsWith('New child') && !d.startsWith('Child process terminated'));
  }

  it('reports a suspicious binary once per pid and binary', async () => {
    const curl: Row = { pid: 2001, ppid: AGENT, command: 'curl --version' };
    listings = [
      { ownPid: 1001, rows: [] },
      { ownPid: 1002, rows: [curl] },
      { ownPid: 1003, rows: [curl] },
      // The same pid execs another suspicious binary: a new report.
      { ownPid: 1004, rows: [{ ...curl, command: 'wget -q' }] },
      { ownPid: 1005, rows: [{ ...curl, command: 'wget -q' }] },
      // A second pid running curl is reported on its own.
      { ownPid: 1006, rows: [{ ...curl, command: 'wget -q' }, { pid: 2002, ppid: AGENT, command: 'curl -I' }] },
    ];
    await monitor.start();
    for (let i = 0; i < 5; i++) poll();
    expect(checks()).toEqual([
      'Suspicious binary executed: curl (PID 2001)',
      'Suspicious binary executed: wget (PID 2001)',
      'Suspicious binary executed: curl (PID 2002)',
    ]);
  });

  it('reports a child running as root once per pid and user', async () => {
    const child: Row = { pid: 2001, ppid: AGENT, user: 'root', command: 'sleep 30' };
    listings = [
      { ownPid: 1001, rows: [] },
      { ownPid: 1002, rows: [child] },
      { ownPid: 1003, rows: [child] },
      { ownPid: 1004, rows: [child, { ...child, pid: 2002 }] },
    ];
    await monitor.start();
    poll();
    poll();
    poll();
    expect(checks()).toEqual([
      'Child process running as root: PID 2001 — sleep 30',
      'Child process running as root: PID 2002 — sleep 30',
    ]);
  });

  it('reports high CPU once per episode, and again after it drops and rises', async () => {
    const at = (cpu: number): Row => ({ pid: 2001, ppid: AGENT, cpu, command: 'sleep 30' });
    listings = [
      { ownPid: 1001, rows: [] },
      { ownPid: 1002, rows: [at(95)] },
      { ownPid: 1003, rows: [at(99)] },
      { ownPid: 1004, rows: [at(10)] },
      { ownPid: 1005, rows: [at(92)] },
      { ownPid: 1006, rows: [at(93)] },
    ];
    await monitor.start();
    for (let i = 0; i < 5; i++) poll();
    expect(checks()).toEqual([
      'High CPU usage: PID 2001 at 95% — sleep 30',
      'High CPU usage: PID 2001 at 92% — sleep 30',
    ]);
  });

  it('does not count a failed read as the end of a high CPU episode', async () => {
    const hot: Row = { pid: 2001, ppid: AGENT, cpu: 95, command: 'sleep 30' };
    listings = [
      { ownPid: 1001, rows: [] },
      { ownPid: 1002, rows: [hot] },
      { fail: true },
      { ownPid: 1004, rows: [hot] },
    ];
    await monitor.start();
    poll();
    poll();
    poll();
    expect(checks()).toEqual(['High CPU usage: PID 2001 at 95% — sleep 30']);
  });

  it('reports again for a pid that terminated and was reused', async () => {
    const curl: Row = { pid: 2001, ppid: AGENT, user: 'root', cpu: 95, command: 'curl --version' };
    listings = [
      { ownPid: 1001, rows: [] },
      { ownPid: 1002, rows: [curl] },
      { ownPid: 1003, rows: [] },
      { ownPid: 1004, rows: [curl] },
    ];
    await monitor.start();
    poll();
    poll();
    poll();
    const once = [
      'Suspicious binary executed: curl (PID 2001)',
      'High CPU usage: PID 2001 at 95% — curl --version',
      'Child process running as root: PID 2001 — curl --version',
    ];
    expect(checks()).toEqual([...once, ...once]);
  });
});

describe('ProcessMonitor sustains a finding while the process keeps running', () => {
  it('sustains each finding of a long-running process on every later poll, and stops when it ends', async () => {
    const nc: Row = { pid: 2001, ppid: AGENT, user: 'root', cpu: 95, command: 'nc -l 4444' };
    listings = [
      { ownPid: 1001, rows: [] },
      { ownPid: 1002, rows: [nc] },
      { ownPid: 1003, rows: [nc] },
      { ownPid: 1004, rows: [{ ...nc, cpu: 5 }] },
      { ownPid: 1005, rows: [] },
      { ownPid: 1006, rows: [] },
    ];
    await monitor.start();
    const findings = [
      'Suspicious binary executed: nc (PID 2001)',
      'High CPU usage: PID 2001 at 95% — nc -l 4444',
      'Child process running as root: PID 2001 — nc -l 4444',
    ];
    const afterPoll: string[][] = [];
    for (let i = 0; i < 5; i++) {
      poll();
      // The engine's event comes back from emit asynchronously.
      await new Promise((resolve) => setImmediate(resolve));
      afterPoll.push(sustained.splice(0));
    }
    expect(events.filter((e) => e.category !== 'normal').map((e) => e.description)).toEqual(findings);
    expect(afterPoll).toEqual([
      [],
      findings,
      // CPU dropped: that episode is over; the binary and the user still hold.
      [findings[0], findings[2]],
      [],
      [],
    ]);
  });
});

describe('ProcessMonitor with the process interceptor started first', () => {
  it('emits no event for the ps call the monitor makes', async () => {
    interceptor = new ProcessInterceptor(engine);
    await interceptor.start();
    expect(childProcess.spawnSync).not.toBe(spawnSyncMock);
    listings = [
      { ownPid: 1001, rows: [] },
      { ownPid: 1002, rows: [] },
    ];
    await monitor.start();
    poll();
    expect(reads()).toBe(2);
    expect(events).toEqual([]);
  });

  it("still reports the agent's own spawnSync('ps')", async () => {
    interceptor = new ProcessInterceptor(engine);
    await interceptor.start();
    (childProcess.spawnSync as typeof spawnSync)('ps', ['-p', '1']);
    expect(events.map((e) => e.description)).toEqual(['Intercepted process spawn: ps -p 1']);
  });
});
