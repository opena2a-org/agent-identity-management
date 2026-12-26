import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, waitFor, cleanup } from '@testing-library/react';
import { TrustScoreBreakdown } from './trust-score-breakdown';
import { api } from '@/lib/api';

vi.mock('@/lib/api', () => ({
  api: {
    getTrustScoreBreakdown: vi.fn(),
    getAgentTrustScoreHistory: vi.fn(),
  },
}));

vi.mock('@/components/charts', () => ({
  TrendChart: () => null,
  chartSeries: { brand: '#000' },
}));

beforeEach(() => {
  vi.mocked(api.getTrustScoreBreakdown).mockReset();
  vi.mocked(api.getAgentTrustScoreHistory).mockReset();
  vi.mocked(api.getAgentTrustScoreHistory).mockResolvedValue({ agentId: 'agent-1', history: [] } as never);
});

afterEach(() => {
  cleanup();
});

describe('TrustScoreBreakdown missing factors', () => {
  it('renders the empty state for a {} response', async () => {
    vi.mocked(api.getTrustScoreBreakdown).mockResolvedValue({} as never);
    render(<TrustScoreBreakdown agentId="agent-1" />);
    await waitFor(() => {
      expect(screen.getByText('No trust score data available')).toBeTruthy();
    });
  });

  it('renders the empty state when factors is an empty object', async () => {
    vi.mocked(api.getTrustScoreBreakdown).mockResolvedValue({
      overall: 0.5,
      factors: {},
    } as never);
    render(<TrustScoreBreakdown agentId="agent-1" />);
    await waitFor(() => {
      expect(screen.getByText('No trust score data available')).toBeTruthy();
    });
  });
});

describe('TrustScoreBreakdown unscored agent', () => {
  const nine = (value: number) => ({
    verificationStatus: value,
    uptime: value,
    successRate: value,
    securityAlerts: value,
    compliance: value,
    age: value,
    driftDetection: value,
    userFeedback: value,
    executionIsolation: value,
  });

  it('says Unscored, shows no percentage for the overall score and passes no score on', async () => {
    vi.mocked(api.getTrustScoreBreakdown).mockResolvedValue({
      agentId: 'agent-1',
      agentName: 'billing-agent',
      overall: null,
      scoreStatus: 'unscored',
      unscoredReason: 'insufficient_data',
      algorithmVersion: 2,
      includedWeight: 0.33,
      factors: nine(0.5),
      weights: nine(0.1),
      contributions: nine(0.05),
      confidence: 0.4,
      calculatedAt: '2026-12-24T10:00:00Z',
    } as never);
    const onTrustScoreUpdate = vi.fn();
    render(<TrustScoreBreakdown agentId="agent-1" onTrustScoreUpdate={onTrustScoreUpdate} />);

    await waitFor(() => {
      expect(screen.getByText('Unscored')).toBeTruthy();
    });
    expect(screen.queryByText('0%')).toBeNull();
    expect(screen.queryByText(/^Confidence:/)).toBeNull();
    expect(onTrustScoreUpdate).not.toHaveBeenCalled();
  });
});
