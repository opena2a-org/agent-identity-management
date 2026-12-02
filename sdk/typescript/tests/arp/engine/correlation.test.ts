import { describe, it, expect, afterEach, vi } from 'vitest';
import { CorrelationEngine } from '../../../src/arp/engine/correlation';
import type { ARPEvent } from '../../../src/arp/types';

function makeEvent(
  source: ARPEvent['source'],
  severity: ARPEvent['severity'] = 'medium',
  category: ARPEvent['category'] = 'anomaly',
): ARPEvent {
  return {
    id: 'test-' + Math.random().toString(36).slice(2),
    timestamp: new Date().toISOString(),
    source,
    category,
    severity,
    description: `Test ${source} event`,
    data: {},
    classifiedBy: 'L0-rules',
  };
}

describe('CorrelationEngine', () => {
  it('returns null when only one source is present', () => {
    const engine = new CorrelationEngine();

    const result1 = engine.correlate(makeEvent('process'));
    expect(result1).toBeNull();

    const result2 = engine.correlate(makeEvent('process'));
    expect(result2).toBeNull();
  });

  it('emits correlation event when events from 2+ sources appear', () => {
    const engine = new CorrelationEngine();

    engine.correlate(makeEvent('process'));
    const result = engine.correlate(makeEvent('network'));

    expect(result).not.toBeNull();
    expect(result!.category).toBe('threat');
    expect(result!.description).toContain('Cross-monitor correlation');
    expect(result!.description).toContain('network');
    expect(result!.description).toContain('process');
    expect(result!.data.correlatedSources).toContain('process');
    expect(result!.data.correlatedSources).toContain('network');
    expect(result!.classifiedBy).toBe('L1-statistical');
  });

  it('escalates severity by one level', () => {
    const engine = new CorrelationEngine();

    engine.correlate(makeEvent('process', 'medium'));
    const result = engine.correlate(makeEvent('network', 'high'));

    expect(result).not.toBeNull();
    // Highest component is 'high', escalated to 'critical'
    expect(result!.severity).toBe('critical');
  });

  it('caps escalation at critical', () => {
    const engine = new CorrelationEngine();

    engine.correlate(makeEvent('process', 'critical'));
    const result = engine.correlate(makeEvent('network', 'critical'));

    expect(result).not.toBeNull();
    expect(result!.severity).toBe('critical');
  });

  it('does not emit duplicate correlation for same source combination', () => {
    const engine = new CorrelationEngine();

    engine.correlate(makeEvent('process'));
    const first = engine.correlate(makeEvent('network'));
    expect(first).not.toBeNull();

    // Same two sources again — should not re-emit
    engine.correlate(makeEvent('process'));
    const duplicate = engine.correlate(makeEvent('network'));
    expect(duplicate).toBeNull();
  });

  it('emits new correlation when a third source appears', () => {
    const engine = new CorrelationEngine();

    engine.correlate(makeEvent('process'));
    const twoSource = engine.correlate(makeEvent('network'));
    expect(twoSource).not.toBeNull();

    // Third source appears — new combination
    const threeSource = engine.correlate(makeEvent('filesystem'));
    expect(threeSource).not.toBeNull();
    expect(threeSource!.data.correlatedSources).toContain('filesystem');
  });

  it('reset() clears state', () => {
    const engine = new CorrelationEngine();

    engine.correlate(makeEvent('process'));
    engine.correlate(makeEvent('network'));
    engine.reset();

    expect(engine.getWindowSize()).toBe(0);

    // After reset, same combination should trigger again
    engine.correlate(makeEvent('process'));
    const result = engine.correlate(makeEvent('network'));
    expect(result).not.toBeNull();
  });

  it('getWindowSize() reflects current event count', () => {
    const engine = new CorrelationEngine();

    expect(engine.getWindowSize()).toBe(0);
    engine.correlate(makeEvent('process'));
    expect(engine.getWindowSize()).toBe(1);
    engine.correlate(makeEvent('network'));
    expect(engine.getWindowSize()).toBe(2);
  });
});

describe('CorrelationEngine integrated with EventEngine', () => {
  it('EventEngine emits correlation events automatically', async () => {
    // Import EventEngine here to test integration
    const { EventEngine } = await import('../../../src/arp/engine/event-engine');

    const engine = new EventEngine({ agentName: 'test-agent', rules: [] });
    const events: ARPEvent[] = [];
    engine.onEvent((e) => { events.push(e); });

    // Emit from two different sources
    await engine.emit({
      source: 'process',
      category: 'anomaly',
      severity: 'medium',
      description: 'Suspicious process',
      data: {},
    });

    await engine.emit({
      source: 'network',
      category: 'anomaly',
      severity: 'high',
      description: 'Suspicious connection',
      data: {},
    });

    // Should have: process event, network event, and a correlation event
    const correlationEvents = events.filter((e) =>
      e.description.includes('Cross-monitor correlation')
    );
    expect(correlationEvents.length).toBe(1);
    expect(correlationEvents[0].category).toBe('threat');
    expect(correlationEvents[0].data.correlatedSources).toContain('process');
    expect(correlationEvents[0].data.correlatedSources).toContain('network');
  });
});

/**
 * A suspicious process that keeps running, such as `nc -l`, followed minutes
 * later by an event from another monitor. Before once-per-pid reporting the
 * process monitor reported it on every poll (every 5 s), so it was always in
 * the 60 s window; now it reports it once and sustains it on every later poll.
 * Both must correlate it with the later event.
 */
describe('CorrelationEngine with a long-running process', () => {
  const POLL_MS = 5_000;
  const LATER_MS = 5 * 60_000;
  const start = new Date('2026-01-01T00:00:00Z').getTime();

  afterEach(() => {
    vi.useRealTimers();
  });

  function at(ms: number): void {
    vi.setSystemTime(start + ms);
  }

  function nc(): ARPEvent {
    return { ...makeEvent('process', 'high', 'violation'), description: 'Suspicious binary executed: nc (PID 2001)' };
  }

  function expectCorrelated(result: ARPEvent | null): void {
    expect(result).not.toBeNull();
    expect(result!.data.correlatedSources).toEqual(['network', 'process']);
    // The process finding is high; the correlation escalates it to critical.
    expect(result!.severity).toBe('critical');
  }

  it('correlates a long-running process reported on every poll (before once-per-pid reporting)', () => {
    vi.useFakeTimers({ toFake: ['Date'] });
    const engine = new CorrelationEngine();
    for (let t = 0; t <= LATER_MS; t += POLL_MS) {
      at(t);
      expect(engine.correlate(nc())).toBeNull();
    }
    at(LATER_MS);
    expectCorrelated(engine.correlate(makeEvent('network')));
  });

  it('correlates a long-running process reported once and sustained on every poll (after once-per-pid reporting)', () => {
    vi.useFakeTimers({ toFake: ['Date'] });
    const engine = new CorrelationEngine();
    at(0);
    const reported = nc();
    expect(engine.correlate(reported)).toBeNull();
    for (let t = POLL_MS; t <= LATER_MS; t += POLL_MS) {
      at(t);
      engine.refresh(reported);
    }
    // Sustained, it is counted once.
    expect(engine.getWindowSize()).toBe(1);
    at(LATER_MS);
    expectCorrelated(engine.correlate(makeEvent('network')));
  });

  it('does not correlate a long-running process once it has stopped for longer than the window', () => {
    vi.useFakeTimers({ toFake: ['Date'] });
    const engine = new CorrelationEngine();
    at(0);
    const reported = nc();
    engine.correlate(reported);
    at(POLL_MS);
    engine.refresh(reported);
    at(POLL_MS + 60_001);
    expect(engine.correlate(makeEvent('network'))).toBeNull();
  });

  it('EventEngine correlates a long-running process the monitor sustains with a network event minutes later', async () => {
    vi.useFakeTimers({ toFake: ['Date'] });
    const { EventEngine } = await import('../../../src/arp/engine/event-engine');
    const engine = new EventEngine({ agentName: 'test-agent', rules: [] });
    const events: ARPEvent[] = [];
    engine.onEvent((e) => { events.push(e); });

    at(0);
    const reported = await engine.emit({
      source: 'process',
      category: 'violation',
      severity: 'high',
      description: 'Suspicious binary executed: nc (PID 2001)',
      data: { pid: 2001, binary: 'nc' },
    });
    for (let t = POLL_MS; t <= LATER_MS; t += POLL_MS) {
      at(t);
      engine.sustain(reported);
    }
    // Sustaining does not emit the finding again.
    expect(events).toHaveLength(1);

    at(LATER_MS);
    await engine.emit({ source: 'network', category: 'anomaly', severity: 'medium', description: 'Outbound connection', data: {} });
    const correlations = events.filter((e) => e.data.correlationKey);
    expect(correlations).toHaveLength(1);
    expect(correlations[0].data.correlatedSources).toEqual(['network', 'process']);
    expect(correlations[0].severity).toBe('critical');
  });
});
