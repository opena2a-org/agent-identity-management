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
  const factors = {
    verificationStatus: 0.3, uptime: 0.75, successRate: 0.8, securityAlerts: 1, compliance: 0.5,
    age: 0.3, driftDetection: 1, userFeedback: 0.5, executionIsolation: 0.3,
  };
  const body = { agentId: 'agent-1', agentName: 'new-agent', factors, weights: factors, contributions: factors, confidence: 0.4, calculatedAt: '2026-01-01T00:00:00Z' };

  it('shows Unscored, not 0%, and passes no score on when overall is null', async () => {
    vi.mocked(api.getTrustScoreBreakdown).mockResolvedValue({ ...body, overall: null, scoreStatus: 'unscored' } as never);
    const onTrustScoreUpdate = vi.fn();
    render(<TrustScoreBreakdown agentId="agent-1" onTrustScoreUpdate={onTrustScoreUpdate} />);
    await waitFor(() => {
      expect(screen.getByText('Unscored')).toBeTruthy();
    });
    expect(screen.queryByText('0%')).toBeNull();
    expect(onTrustScoreUpdate).not.toHaveBeenCalled();
  });

  it('shows the percentage and passes the score on when overall is a number', async () => {
    vi.mocked(api.getTrustScoreBreakdown).mockResolvedValue({ ...body, overall: 0.81, scoreStatus: 'measured' } as never);
    const onTrustScoreUpdate = vi.fn();
    render(<TrustScoreBreakdown agentId="agent-1" onTrustScoreUpdate={onTrustScoreUpdate} />);
    await waitFor(() => {
      expect(screen.getByText('81%')).toBeTruthy();
    });
    expect(screen.queryByText('Unscored')).toBeNull();
    expect(onTrustScoreUpdate).toHaveBeenCalledWith(0.81);
  });
});
