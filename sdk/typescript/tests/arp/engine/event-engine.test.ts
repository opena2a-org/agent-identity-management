import { describe, it, expect, afterEach, vi } from 'vitest';
import { EventEngine } from '../../../src/arp/engine/event-engine';
import type { ARPConfig, ARPEvent, EnforcementResult } from '../../../src/arp/types';

function makeConfig(rules?: ARPConfig['rules']): ARPConfig {
  return { agentName: 'test-agent', rules };
}

describe('EventEngine', () => {
  it('emits events and calls handlers', async () => {
    const engine = new EventEngine(makeConfig());
    const events: ARPEvent[] = [];

    engine.onEvent((e) => { events.push(e); });

    await engine.emit({
      source: 'process',
      category: 'normal',
      severity: 'info',
      description: 'Test event',
      data: {},
    });

    expect(events.length).toBe(1);
    expect(events[0].source).toBe('process');
    expect(events[0].id).toBeTruthy();
    expect(events[0].timestamp).toBeTruthy();
  });

  it('evaluates rules and triggers enforcement', async () => {
    const engine = new EventEngine(makeConfig([
      {
        name: 'test-rule',
        condition: { category: 'threat', minSeverity: 'high' },
        action: 'alert',
      },
    ]));

    const enforcements: { action: string }[] = [];
    engine.onEnforcement((r) => { enforcements.push({ action: r.action }); });

    // Normal event — should NOT trigger
    await engine.emit({
      source: 'process',
      category: 'normal',
      severity: 'info',
      description: 'Normal event',
      data: {},
    });
    expect(enforcements.length).toBe(0);

    // Threat event — should trigger
    await engine.emit({
      source: 'network',
      category: 'threat',
      severity: 'critical',
      description: 'Suspicious connection',
      data: {},
    });
    // At least 1 enforcement from the direct rule match; correlation may add more
    expect(enforcements.length).toBeGreaterThanOrEqual(1);
    expect(enforcements[0].action).toBe('alert');
  });

  it('handles threshold-based rules', async () => {
    const engine = new EventEngine(makeConfig([
      {
        name: 'burst-rule',
        condition: {
          source: 'network',
          threshold: { count: 3, windowMs: 60000 },
        },
        action: 'alert',
      },
    ]));

    const enforcements: { action: string }[] = [];
    engine.onEnforcement((r) => { enforcements.push({ action: r.action }); });

    // First 2 events — below threshold
    await engine.emit({ source: 'network', category: 'anomaly', severity: 'low', description: 'Event 1', data: {} });
    await engine.emit({ source: 'network', category: 'anomaly', severity: 'low', description: 'Event 2', data: {} });
    expect(enforcements.length).toBe(0);

    // 3rd event — threshold reached
    await engine.emit({ source: 'network', category: 'anomaly', severity: 'low', description: 'Event 3', data: {} });
    expect(enforcements.length).toBe(1);
  });

  it('returns recent events', async () => {
    const engine = new EventEngine(makeConfig());

    await engine.emit({ source: 'process', category: 'normal', severity: 'info', description: 'E1', data: {} });
    await engine.emit({ source: 'network', category: 'normal', severity: 'info', description: 'E2', data: {} });
    await engine.emit({ source: 'process', category: 'normal', severity: 'info', description: 'E3', data: {} });

    const recent = engine.getRecentEvents(60000);
    // 3 original events + possible correlation events from cross-source detection
    expect(recent.length).toBeGreaterThanOrEqual(3);

    const processOnly = engine.getRecentEvents(60000, 'process');
    expect(processOnly.length).toBeGreaterThanOrEqual(2);
  });

  it('rejects a malformed event (missing data) with a clear TypeError', async () => {
    const engine = new EventEngine(makeConfig());
    // JS callers can omit `data`; without validation this crashed deep in the
    // pipeline with "Cannot read properties of undefined (reading 'correlationKey')".
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    await expect(engine.emit({ source: 'process', category: 'normal', severity: 'info', description: 'no data' } as any))
      .rejects.toThrow(/event\.data must be an object/);
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    await expect(engine.emit(null as any)).rejects.toThrow(/event must be an object/);
  });

  it('reclassifies events', async () => {
    const engine = new EventEngine(makeConfig());

    const event = await engine.emit({
      source: 'process',
      category: 'normal',
      severity: 'info',
      description: 'Test',
      data: {},
    });

    expect(event.classifiedBy).toBe('L0-rules');

    engine.reclassify(event, 'anomaly', 'medium', 'L1-statistical');
    expect(event.category).toBe('anomaly');
    expect(event.severity).toBe('medium');
    expect(event.classifiedBy).toBe('L1-statistical');
  });
});

/**
 * The default rules against a process that keeps running for five minutes
 * under the process monitor's 5 s poll, before and after once-per-pid
 * reporting. Before, the monitor emitted each finding on every poll; now it
 * emits it once and sustains it on every later poll. Every rule that matched
 * before must still match, for the same event, at least once.
 */
describe('EventEngine default rules with a long-running process', () => {
  const POLL_MS = 5_000;
  const RUN_MS = 5 * 60_000;
  type Finding = Omit<ARPEvent, 'id' | 'timestamp' | 'classifiedBy'>;

  afterEach(() => {
    vi.useRealTimers();
  });

  const nc: Finding[] = [
    { source: 'process', category: 'violation', severity: 'high', description: 'Suspicious binary executed: nc (PID 2001)', data: { pid: 2001, binary: 'nc' } },
    { source: 'process', category: 'violation', severity: 'high', description: 'Child process running as root: PID 2001 — nc -l 4444', data: { pid: 2001, user: 'root' } },
  ];
  const hot: Finding[] = [
    { source: 'process', category: 'anomaly', severity: 'medium', description: 'High CPU usage: PID 2002 at 95% — node worker.js', data: { pid: 2002, cpu: 95 } },
  ];
  const outbound: Finding = {
    source: 'network', category: 'anomaly', severity: 'medium', description: 'Outbound connection to unknown host: 203.0.113.9:4444', data: { host: '203.0.113.9' },
  };

  /** Run the process for RUN_MS, polled every POLL_MS, then emit `later` if
   *  given. Returns each enforcement as "rule -> action: event description". */
  async function run(findings: Finding[], mode: 'every-poll' | 'once-and-sustain', later?: Finding): Promise<string[]> {
    vi.useFakeTimers({ toFake: ['Date'] });
    vi.setSystemTime(new Date('2026-01-01T00:00:00Z'));
    const engine = new EventEngine(makeConfig());
    const enforced: string[] = [];
    engine.onEnforcement((r: EnforcementResult) => {
      const rule = /^Rule "([^"]+)"/.exec(r.reason)?.[1];
      enforced.push(`${rule} -> ${r.action}: ${r.event.description.replace(/ within \d+s window$/, '')}`);
    });
    const emitted: ARPEvent[] = [];
    for (let t = 0; t <= RUN_MS; t += POLL_MS) {
      if (t > 0) vi.advanceTimersByTime(POLL_MS);
      if (mode === 'every-poll' || t === 0) {
        for (const f of findings) emitted.push(await engine.emit({ ...f, data: { ...f.data } }));
      } else {
        for (const e of emitted) await engine.sustain(e);
      }
    }
    if (later) await engine.emit(later);
    return enforced;
  }

  async function expectNotLowered(findings: Finding[], later: Finding | undefined, expected: string[]): Promise<void> {
    const before = await run(findings, 'every-poll', later);
    const after = await run(findings, 'once-and-sustain', later);
    expect([...new Set(after)].sort()).toEqual([...new Set(before)].sort());
    expect([...new Set(after)].sort()).toEqual([...expected].sort());
    // Each is carried out once now, where it was repeated on every poll before.
    expect(after).toHaveLength(expected.length);
    expect(before.length).toBeGreaterThan(after.length);
  }

  it('alerts once on a long-running suspicious binary run as root, and kills on its correlation with a later connection', async () => {
    await expectNotLowered(nc, outbound, [
      'high-violation -> alert: Suspicious binary executed: nc (PID 2001)',
      'high-violation -> alert: Child process running as root: PID 2001 — nc -l 4444',
      // The busy minute before the connection: the process's findings fill the threshold.
      'anomaly-burst -> alert: Outbound connection to unknown host: 203.0.113.9:4444',
      'critical-threat -> kill: Cross-monitor correlation: events detected from network, process',
    ]);
  });

  it('raises anomaly-burst once for a long-running process at high CPU', async () => {
    await expectNotLowered(hot, undefined, [
      'anomaly-burst -> alert: High CPU usage: PID 2002 at 95% — node worker.js',
    ]);
  });
});
