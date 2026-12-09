/**
 * Writes the `<group>.expected.json` files beside this script by running the
 * TypeScript ARP reference (sdk/typescript/src/arp) over the inputs in
 * `<group>.json`. The Python drift suite (sdk/python/tests/test_arp_drift.py)
 * replays the same inputs through the Python port and compares.
 *
 * Run from sdk/typescript, which has the dev dependencies:
 *
 *     cd sdk/typescript && npx vite-node ../python/tests/fixtures/ts_arp/generate.ts
 *
 * Nothing here is part of either SDK's test run; the Python suite reads only
 * the JSON this writes.
 */
import { createHash } from 'node:crypto';
import { readFileSync, writeFileSync } from 'node:fs';
import { createRequire, syncBuiltinESMExports } from 'node:module';
import * as path from 'node:path';
import { fileURLToPath } from 'node:url';

import { EventEngine } from '../../../../typescript/src/arp/engine/event-engine';
import { CorrelationEngine } from '../../../../typescript/src/arp/engine/correlation';
import { ProcessInterceptor } from '../../../../typescript/src/arp/interceptors/process';
import { NetworkInterceptor } from '../../../../typescript/src/arp/interceptors/network';
import { FilesystemInterceptor } from '../../../../typescript/src/arp/interceptors/filesystem';
import { ProcessMonitor } from '../../../../typescript/src/arp/monitors/process';
import { NetworkMonitor } from '../../../../typescript/src/arp/monitors/network';
import { FilesystemMonitor } from '../../../../typescript/src/arp/monitors/filesystem';

/* eslint-disable @typescript-eslint/no-explicit-any */

const HERE = path.dirname(fileURLToPath(import.meta.url));
const REPO = path.resolve(HERE, '../../../../..');
const nodeRequire = createRequire(import.meta.url);

/** The TS files each group's expectations are read from. */
const SOURCES: Record<string, string[]> = {
  engine: [
    'sdk/typescript/src/arp/engine/event-engine.ts',
    'sdk/typescript/src/arp/engine/correlation.ts',
  ],
  correlation: ['sdk/typescript/src/arp/engine/correlation.ts'],
  interceptors: [
    'sdk/typescript/src/arp/engine/event-engine.ts',
    'sdk/typescript/src/arp/engine/correlation.ts',
    'sdk/typescript/src/arp/interceptors/process.ts',
    'sdk/typescript/src/arp/suspicious-binaries.ts',
    'sdk/typescript/src/arp/interceptors/network.ts',
    'sdk/typescript/src/arp/interceptors/filesystem.ts',
    'sdk/typescript/src/arp/sensitive-paths.ts',
  ],
  monitors: [
    'sdk/typescript/src/arp/engine/event-engine.ts',
    'sdk/typescript/src/arp/engine/correlation.ts',
    'sdk/typescript/src/arp/monitors/process.ts',
    'sdk/typescript/src/arp/suspicious-binaries.ts',
    'sdk/typescript/src/arp/monitors/network.ts',
    'sdk/typescript/src/arp/monitors/filesystem.ts',
    'sdk/typescript/src/arp/sensitive-paths.ts',
  ],
};

function sourceHashes(group: string): Record<string, string> {
  const out: Record<string, string> = {};
  for (const rel of SOURCES[group]) {
    const text = readFileSync(path.join(REPO, rel), 'utf8').replace(/\r\n/g, '\n');
    out[rel] = createHash('sha256').update(text, 'utf8').digest('hex');
  }
  return out;
}

// --------------------------------------------------------------------------- //
// A clock the engine reads through Date
// --------------------------------------------------------------------------- //
const RealDate = Date;
let fakeNow = 0;
class FakeDate extends RealDate {
  constructor(...args: any[]) {
    if (args.length === 0) super(fakeNow);
    else super(...(args as [any]));
  }
  static now(): number {
    return fakeNow;
  }
}
(globalThis as any).Date = FakeDate;

const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;

const flush = async (): Promise<void> => {
  for (let i = 0; i < 5; i++) await new Promise((resolve) => setImmediate(resolve));
};

const clone = (value: unknown): any => JSON.parse(JSON.stringify(value));

// --------------------------------------------------------------------------- //
// Recording an engine
// --------------------------------------------------------------------------- //
class Recorder {
  readonly index = new Map<any, number>();
  private pending: Array<{ kind: 'event' | 'enforcement'; value: any }> = [];
  readonly executorCalls: Array<{ action: string; eventIndex: number }> = [];

  attach(engine: EventEngine): void {
    engine.onEvent((event) => {
      if (!UUID_RE.test(event.id)) throw new Error(`event id is not a v4 UUID: ${event.id}`);
      this.index.set(event, this.index.size);
      this.pending.push({ kind: 'event', value: event });
    });
    engine.onEnforcement((result) => {
      this.pending.push({ kind: 'enforcement', value: result });
    });
  }

  /** What happened since the last call, serialized now (after the step). */
  take(): any[] {
    const out = this.pending.map(({ kind, value }) =>
      kind === 'event' ? { kind, ...this.event(value) } : { kind, ...this.result(value) },
    );
    this.pending = [];
    return out;
  }

  event(e: any): any {
    return {
      index: this.index.get(e),
      timestamp: e.timestamp,
      source: e.source,
      category: e.category,
      severity: e.severity,
      description: e.description,
      data: clone(e.data),
      classifiedBy: e.classifiedBy,
    };
  }

  result(r: any): any {
    const out: any = {
      action: r.action,
      success: r.success,
      outcome: r.outcome,
      reason: r.reason,
      eventIndex: this.index.get(r.event),
    };
    if (r.targetPid !== undefined) out.targetPid = r.targetPid;
    return out;
  }
}

function makeExecutor(spec: any, recorder: Recorder): any {
  if (!spec) return undefined;
  return {
    async execute(action: string, event: any) {
      recorder.executorCalls.push({ action, eventIndex: recorder.index.get(event)! });
      if (spec.throws !== undefined) throw new Error(spec.throws);
      const r = spec.returns;
      const result: any = {
        action,
        success: r.success,
        reason: String(r.reason).replace('{action}', action),
        event,
      };
      if (r.outcome !== undefined) result.outcome = r.outcome;
      if (r.targetPid !== undefined) result.targetPid = r.targetPid;
      return result;
    },
  };
}

async function runEngineStep(engine: EventEngine, recorder: Recorder, step: any): Promise<any> {
  if ('advanceMs' in step) {
    fakeNow += step.advanceMs;
    return {};
  }
  if ('recent' in step) {
    const { windowMs, source } = step.recent;
    return { recent: engine.getRecentEvents(windowMs, source).map((e) => recorder.index.get(e)) };
  }
  const raw = 'emit' in step ? step.emit : step.emitRaw;
  try {
    const returned = await engine.emit(clone(raw));
    await flush();
    return { returned: recorder.index.get(returned), timeline: recorder.take() };
  } catch (err) {
    return { error: (err as Error).constructor.name, timeline: recorder.take() };
  }
}

// --------------------------------------------------------------------------- //
// Groups
// --------------------------------------------------------------------------- //
async function engineCase(c: any, clockStartMs: number): Promise<any> {
  fakeNow = clockStartMs;
  const recorder = new Recorder();
  const engine = new EventEngine(
    { agentName: 'drift-suite', rules: c.rules ?? undefined },
    makeExecutor(c.executor, recorder),
  );
  recorder.attach(engine);
  const steps = [];
  for (const step of c.steps) steps.push(await runEngineStep(engine, recorder, step));
  return { steps, executorCalls: recorder.executorCalls };
}

async function correlationCase(c: any, clockStartMs: number): Promise<any> {
  fakeNow = clockStartMs;
  const corr = c.windowMs === null ? new CorrelationEngine() : new CorrelationEngine(c.windowMs);
  const steps = [];
  let n = 0;
  for (const step of c.steps) {
    if ('advanceMs' in step) {
      fakeNow += step.advanceMs;
      steps.push({});
      continue;
    }
    if ('reset' in step) {
      corr.reset();
      steps.push({ windowSize: corr.getWindowSize() });
      continue;
    }
    const { source, severity } = step.correlate;
    const out = corr.correlate({
      id: `test-${n++}`,
      timestamp: new Date().toISOString(),
      source,
      category: 'anomaly',
      severity,
      description: `Test ${source} event`,
      data: {},
      classifiedBy: 'L0-rules',
    });
    let result: any = null;
    if (out) {
      const prefix = `corr-${fakeNow}-`;
      if (!out.id.startsWith(prefix) || !/^[a-z0-9]{1,6}$/.test(out.id.slice(prefix.length))) {
        throw new Error(`unexpected correlation id ${out.id}`);
      }
      result = {
        idPrefix: prefix,
        timestamp: out.timestamp,
        source: out.source,
        category: out.category,
        severity: out.severity,
        description: out.description,
        data: clone(out.data),
        classifiedBy: out.classifiedBy,
      };
    }
    steps.push({ result, windowSize: corr.getWindowSize() });
  }
  return { steps };
}

const CP_FUNCTIONS = ['spawn', 'spawnSync', 'exec', 'execSync', 'execFile', 'execFileSync', 'fork'];
const FS_FUNCTIONS = [
  'writeFile', 'writeFileSync', 'appendFile', 'appendFileSync',
  'readFile', 'readFileSync', 'mkdir', 'mkdirSync', 'unlink', 'unlinkSync',
];

/**
 * Put recording stubs where the interceptors find the originals, so a call
 * runs the real TS wrapper and then the stub, never the real primitive.
 */
function stubPrimitives(): { calls: string[]; restore: () => void } {
  const calls: string[] = [];
  const cp = nodeRequire('child_process');
  const fs = nodeRequire('fs');
  const net = nodeRequire('net');
  const saved: Array<[any, string, any]> = [];
  const stub = (owner: any, name: string, label: string) => {
    saved.push([owner, name, owner[name]]);
    owner[name] = function () {
      calls.push(label);
      return undefined;
    };
  };
  for (const fn of CP_FUNCTIONS) stub(cp, fn, `child_process.${fn}`);
  for (const fn of FS_FUNCTIONS) stub(fs, fn, `fs.${fn}`);
  stub(net.Socket.prototype, 'connect', 'net.connect');
  return {
    calls,
    restore: () => {
      for (const [owner, name, original] of saved.reverse()) owner[name] = original;
      // The filesystem interceptor copies fs into its ESM namespace on start and
      // stop, which leaves the stubs there; copy the real functions back.
      syncBuiltinESMExports();
    },
  };
}

function callPrimitive(ts: any): void {
  const args = clone(ts.args);
  if (ts.module === 'net') {
    const net = nodeRequire('net');
    net.Socket.prototype.connect.apply({}, args);
    return;
  }
  const mod = nodeRequire(ts.module);
  mod[ts.fn](...args);
}

async function interceptorCase(c: any, clockStartMs: number): Promise<any> {
  fakeNow = clockStartMs;
  const recorder = new Recorder();
  const engine = new EventEngine({ agentName: 'drift-suite', rules: c.rules ?? undefined });
  recorder.attach(engine);

  const cfg = c.interceptors;
  const interceptors: any[] = [];
  if (cfg.process) interceptors.push(new ProcessInterceptor(engine));
  if (cfg.network) interceptors.push(new NetworkInterceptor(engine, cfg.network.allowedHosts));
  if (cfg.filesystem) {
    interceptors.push(
      new FilesystemInterceptor(engine, cfg.filesystem.allowedPaths, cfg.filesystem.excludePaths),
    );
  }

  const stubs = stubPrimitives();
  const steps = [];
  try {
    for (const i of interceptors) await i.start();
    for (const step of c.steps) {
      if ('advanceMs' in step) {
        fakeNow += step.advanceMs;
        steps.push({});
        continue;
      }
      const before = stubs.calls.length;
      callPrimitive(step.call.ts);
      await flush();
      const passed = stubs.calls.slice(before);
      const label = step.call.ts.module === 'net' ? 'net.connect' : `${step.call.ts.module}.${step.call.ts.fn}`;
      if (passed.length !== 1 || passed[0] !== label) {
        throw new Error(`${c.name}: expected one call to ${label}, saw ${JSON.stringify(passed)}`);
      }
      steps.push({ passedThrough: passed.length, timeline: recorder.take() });
    }
  } finally {
    for (const i of interceptors.reverse()) await i.stop();
    stubs.restore();
  }
  return { steps };
}

/**
 * Drive one monitor without its timer: what it would read from `ps`, from
 * lsof/ss or from fs.watch is handed to it by the step, and its private poll
 * or handleEvent is called directly. The snapshot `start()` takes is set up
 * the same way, with the agent's pid fixed by the case.
 */
async function monitorCase(c: any, clockStartMs: number): Promise<any> {
  fakeNow = clockStartMs;
  const recorder = new Recorder();
  const engine = new EventEngine({ agentName: 'drift-suite', rules: c.rules ?? undefined });
  recorder.attach(engine);
  const opts = c.options ?? {};
  let monitor: any;
  let current: any = null;
  if (c.monitor === 'process') {
    monitor = new ProcessMonitor(engine);
    monitor.readProcessTable = () => (current === null ? null : clone(current));
    monitor.agentPid = opts.agentPid;
    current = c.initial;
    monitor.knownPids = new Set(current ? monitor.getDescendants(clone(current)).map((i: any) => i.pid) : []);
    monitor.reported = new Map();
  } else if (c.monitor === 'network') {
    monitor = new NetworkMonitor(engine, undefined, opts.allowedHosts, opts.burstThreshold);
    monitor.getConnections = () => clone(current ?? []);
    current = c.initial;
    for (const conn of current ?? []) monitor.knownDestinations.add(`${conn.remoteAddr}:${conn.remotePort}`);
  } else {
    monitor = new FilesystemMonitor(engine, opts.watchPaths, opts.allowedPaths);
  }
  const steps = [];
  try {
    for (const step of c.steps) {
      if ('advanceMs' in step) {
        fakeNow += step.advanceMs;
        steps.push({});
        continue;
      }
      if ('poll' in step) {
        current = step.poll;
        monitor.poll();
      } else {
        const { eventType, filename, basePath } = step.fsEvent;
        monitor.handleEvent(eventType, filename, basePath);
      }
      await flush();
      steps.push({ timeline: recorder.take() });
    }
  } finally {
    await monitor.stop();
  }
  return { steps };
}

const RUNNERS: Record<string, (c: any, t0: number) => Promise<any>> = {
  engine: engineCase,
  correlation: correlationCase,
  interceptors: interceptorCase,
  monitors: monitorCase,
};

async function main(): Promise<void> {
  for (const group of Object.keys(RUNNERS)) {
    const input = JSON.parse(readFileSync(path.join(HERE, `${group}.json`), 'utf8'));
    const cases: Record<string, any> = {};
    for (const c of input.cases) {
      if (c.name in cases) throw new Error(`duplicate case name ${c.name}`);
      cases[c.name] = await RUNNERS[group](c, input.clockStartMs);
    }
    const out: any = { group, tsSources: sourceHashes(group), cases };
    if (group === 'engine') {
      out.defaultRules = clone((new EventEngine({ agentName: 'drift-suite' }) as any).rules);
    }
    writeFileSync(path.join(HERE, `${group}.expected.json`), JSON.stringify(out, null, 2) + '\n');
    // eslint-disable-next-line no-console
    console.log(`${group}: ${input.cases.length} cases`);
  }
}

main().then(
  () => process.exit(0),
  (err) => {
    // eslint-disable-next-line no-console
    console.error(err);
    process.exit(1);
  },
);
