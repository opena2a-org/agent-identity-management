/**
 * Tests for the async joiner. Deterministic: a mutable clock is injected and
 * records are captured via a sink array, so no timers or filesystem are used.
 */
import { describe, it, expect } from 'vitest';
import { CorrelationJoiner, isHighConfidence, type EnforcementEvent } from './joiner';
import type { CorrelatedRecord } from './correlated-record';

const CID = 'cde_000000000_aabbccddeeff';

const enforcement = (correlationId = CID): EnforcementEvent => ({
  correlationId,
  agentId: 'agent-1',
  enforcement: {
    decision: 'deny',
    outcome: 'DENY_INTENT',
    capability: 'fs:write',
    resource: '/etc/x',
    occurredAt: '2026-06-06T00:00:00.000Z',
    source: 'aim-pdp',
  },
});

const intent = (correlationId = CID) => ({
  correlationId,
  intent: { intentClass: 'exfil', confidence: 0.7, blocked: true, source: 'nanomind-intent' },
});

const detection = (correlationId = CID) => ({
  correlationId,
  detection: {
    injectionDetected: true,
    techniqueId: 'T-2002',
    techniqueSource: 'interim-mapping' as const,
    confidence: 0.84,
    detector: 'nanomind-guard',
    detectedAt: '2026-06-06T00:00:00.000Z',
  },
});

function harness(windowMs = 5000) {
  let clock = 1000;
  const records: CorrelatedRecord[] = [];
  const joiner = new CorrelationJoiner({
    windowMs,
    now: () => clock,
    onRecord: (r) => records.push(r),
  });
  return {
    joiner,
    records,
    advance: (ms: number) => {
      clock += ms;
    },
    setClock: (v: number) => {
      clock = v;
    },
  };
}

describe('CorrelationJoiner', () => {
  it('emits a full record immediately when all parts arrive (any order)', () => {
    const h = harness();
    h.joiner.ingestDetection(detection());
    h.joiner.ingestEnforcement(enforcement());
    h.joiner.ingestIntent(intent());

    expect(h.records).toHaveLength(1);
    expect(h.records[0].assembly.completeness).toBe('full');
    expect(h.records[0].assembly.joinedBy).toBe('correlationId');
    expect(h.joiner.pending).toBe(0);
    expect(isHighConfidence(h.records[0])).toBe(true);
  });

  it('a second enforcement fact under one correlation ID does not replace the first', () => {
    const h = harness();
    const allowed = enforcement();
    allowed.enforcement = { ...allowed.enforcement, decision: 'allow', outcome: 'ALLOW' };

    h.joiner.ingestEnforcement(enforcement());
    h.joiner.ingestDetection(detection());
    h.joiner.ingestEnforcement(allowed);

    // The first fact is emitted with the parts it had, as its own record.
    expect(h.records).toHaveLength(1);
    expect(h.records[0].enforcement.decision).toBe('deny');
    expect(h.records[0].detection?.injectionDetected).toBe(true);
    expect(h.records[0].assembly.completeness).toBe('partial-missing-intent');
    expect(h.records[0].assembly.joinedBy).toBe('fallback:next-enforcement');
    expect(isHighConfidence(h.records[0])).toBe(false);
    expect(h.joiner.pending).toBe(1);

    // The second waits for its own parts and its own window.
    h.advance(5000);
    h.joiner.flushExpired();
    expect(h.records).toHaveLength(2);
    expect(h.records[1].enforcement.decision).toBe('allow');
    expect(h.records[1].detection).toBeUndefined();
    expect(h.records[1].recordId).not.toBe(h.records[0].recordId);
  });

  it('does not emit before the window when parts are missing', () => {
    const h = harness();
    h.joiner.ingestEnforcement(enforcement());
    h.joiner.ingestIntent(intent());
    h.advance(4999);
    h.joiner.flushExpired();
    expect(h.records).toHaveLength(0);
    expect(h.joiner.pending).toBe(1);
  });

  it('emits a partial record after the window elapses', () => {
    const h = harness();
    h.joiner.ingestEnforcement(enforcement());
    h.joiner.ingestIntent(intent());
    h.advance(5000);
    h.joiner.flushExpired();

    expect(h.records).toHaveLength(1);
    expect(h.records[0].assembly.completeness).toBe('partial-missing-detection');
    expect(h.records[0].assembly.joinedBy).toBe('fallback:window');
    expect(isHighConfidence(h.records[0])).toBe(false);
    expect(h.joiner.pending).toBe(0);
  });

  it('emits enforcement-only as partial-missing-both', () => {
    const h = harness();
    h.joiner.ingestEnforcement(enforcement());
    h.advance(5000);
    h.joiner.flushExpired();
    expect(h.records).toHaveLength(1);
    expect(h.records[0].assembly.completeness).toBe('partial-missing-both');
  });

  it('drops orphans that never receive an enforcement fact', () => {
    const h = harness();
    h.joiner.ingestIntent(intent());
    h.joiner.ingestDetection(detection());
    h.advance(5000);
    h.joiner.flushExpired();
    expect(h.records).toHaveLength(0);
    expect(h.joiner.droppedOrphans).toBe(1);
    expect(h.joiner.pending).toBe(0);
  });

  it('does not double-emit after a full join', () => {
    const h = harness();
    h.joiner.ingestEnforcement(enforcement());
    h.joiner.ingestIntent(intent());
    h.joiner.ingestDetection(detection());
    expect(h.records).toHaveLength(1);
    h.advance(10000);
    h.joiner.flushExpired();
    expect(h.records).toHaveLength(1);
  });

  it('keeps separate correlation IDs independent', () => {
    const h = harness();
    h.joiner.ingestEnforcement(enforcement('cde_000000000_aaaaaaaaaaaa'));
    h.joiner.ingestEnforcement(enforcement('cde_000000000_bbbbbbbbbbbb'));
    h.joiner.ingestIntent(intent('cde_000000000_aaaaaaaaaaaa'));
    h.joiner.ingestDetection(detection('cde_000000000_aaaaaaaaaaaa'));
    expect(h.records).toHaveLength(1); // first id completed
    expect(h.joiner.pending).toBe(1); // second id still waiting
  });

  it('caps buffered correlation IDs with oldest-eviction', () => {
    const records: CorrelatedRecord[] = [];
    const joiner = new CorrelationJoiner({
      windowMs: 60_000,
      maxBuffers: 3,
      onRecord: (r) => records.push(r),
    });
    const mk = (s: string) => `cde_000000000_${s}`;
    // Four distinct IDs into a cap of 3 — the oldest ('a') is evicted.
    ['aaaaaaaaaaaa', 'bbbbbbbbbbbb', 'cccccccccccc', 'dddddddddddd'].forEach((s) =>
      joiner.ingestEnforcement(enforcement(mk(s)))
    );
    expect(joiner.pending).toBe(3);
    expect(joiner.droppedOverflow).toBe(1);

    // The newest survivor ('d') still completes normally — eviction took the oldest.
    joiner.ingestIntent(intent(mk('dddddddddddd')));
    joiner.ingestDetection(detection(mk('dddddddddddd')));
    expect(records).toHaveLength(1);
  });
});
