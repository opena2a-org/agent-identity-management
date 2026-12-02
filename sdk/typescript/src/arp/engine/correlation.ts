import type { ARPEvent, EventSeverity, MonitorType } from '../types';

const SEVERITY_ORDER: EventSeverity[] = ['info', 'low', 'medium', 'high', 'critical'];

/**
 * Cross-monitor event correlation engine.
 * Maintains a sliding window of recent events and detects when events
 * from 2+ different monitor sources occur within the correlation window,
 * emitting a synthetic 'correlation' event with threat category.
 */
export class CorrelationEngine {
  /** Sliding window of recent events, oldest first, each with the time it was
   *  last seen: its timestamp, or the last `refresh` of it. */
  private readonly recentEvents: Array<{ event: ARPEvent; seenAt: number }> = [];
  /** Correlation window in ms (default: 60 seconds) */
  private readonly windowMs: number;
  /** Set of correlation IDs already emitted (to avoid duplicates within a window) */
  private readonly emittedCorrelations = new Set<string>();

  constructor(windowMs: number = 60000) {
    this.windowMs = windowMs;
  }

  /**
   * Process an incoming event and check for cross-monitor correlation.
   * Returns a synthetic correlation event if events from 2+ sources are
   * found within the window, or null if no correlation detected.
   */
  correlate(event: ARPEvent): ARPEvent | null {
    const now = Date.now();
    const cutoff = now - this.windowMs;

    // Prune old events and old correlation IDs
    this.prune(cutoff);

    // Also prune emitted correlations periodically (keep set small)
    if (this.emittedCorrelations.size > 1000) {
      this.emittedCorrelations.clear();
    }

    // Add the new event
    this.recentEvents.push({ event, seenAt: new Date(event.timestamp).getTime() });

    // Collect distinct sources in the window
    const sourceSet = new Set<MonitorType>();
    for (const { event: e } of this.recentEvents) {
      sourceSet.add(e.source);
    }

    if (sourceSet.size < 2) {
      return null; // Need events from at least 2 different sources
    }

    // Build a correlation key from sorted sources to avoid duplicate emissions
    const sortedSources = Array.from(sourceSet).sort();
    const correlationKey = sortedSources.join('+');

    if (this.emittedCorrelations.has(correlationKey)) {
      return null; // Already emitted this correlation within the window
    }

    this.emittedCorrelations.add(correlationKey);

    // Find the highest severity among correlated events
    let highestSeverity: EventSeverity = 'info';
    for (const { event: e } of this.recentEvents) {
      if (SEVERITY_ORDER.indexOf(e.severity) > SEVERITY_ORDER.indexOf(highestSeverity)) {
        highestSeverity = e.severity;
      }
    }

    // Escalate severity by one level for correlation (capped at critical)
    const escalatedIdx = Math.min(
      SEVERITY_ORDER.indexOf(highestSeverity) + 1,
      SEVERITY_ORDER.length - 1,
    );
    const escalatedSeverity = SEVERITY_ORDER[escalatedIdx];

    return {
      id: `corr-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
      timestamp: new Date().toISOString(),
      source: event.source,
      category: 'threat',
      severity: escalatedSeverity,
      description: `Cross-monitor correlation: events detected from ${sortedSources.join(', ')} within ${this.windowMs / 1000}s window`,
      data: {
        correlatedSources: sortedSources,
        eventCount: this.recentEvents.length,
        windowMs: this.windowMs,
        correlationKey,
      },
      classifiedBy: 'L1-statistical',
    };
  }

  /**
   * Mark an event passed to `correlate` earlier as still present now: a
   * finding that lasts, such as a suspicious process that keeps running, which
   * its monitor reports once. The event stays in the window until `windowMs`
   * after its last refresh, so an event from another source while it lasts is
   * correlated with it. It is counted once. An event already pruned from the
   * window is put back. Emits nothing; the next `correlate` call sees it.
   */
  refresh(event: ARPEvent): void {
    const now = Date.now();
    this.prune(now - this.windowMs);
    const idx = this.recentEvents.findIndex((entry) => entry.event.id === event.id);
    if (idx !== -1) this.recentEvents.splice(idx, 1);
    this.recentEvents.push({ event, seenAt: now });
  }

  /** Drop the events last seen before `cutoff`, oldest first. */
  private prune(cutoff: number): void {
    while (this.recentEvents.length > 0 && this.recentEvents[0].seenAt < cutoff) {
      this.recentEvents.shift();
    }
  }

  /** Reset correlation state */
  reset(): void {
    this.recentEvents.length = 0;
    this.emittedCorrelations.clear();
  }

  /** Get the number of events currently in the window */
  getWindowSize(): number {
    return this.recentEvents.length;
  }
}
