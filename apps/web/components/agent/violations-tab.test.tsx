import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, cleanup } from '@testing-library/react';
import { ViolationsTab } from './violations-tab';
import { api } from '@/lib/api';

vi.mock('@/lib/api', () => ({
  api: {
    getAgentViolations: vi.fn(),
  },
}));

beforeEach(() => {
  vi.mocked(api.getAgentViolations).mockResolvedValue({ violations: [], total: 0 });
});

afterEach(() => {
  cleanup();
});

describe('ViolationsTab header', () => {
  // The title and the Refresh and Export CSV buttons share one row. On a 375px
  // screen the buttons need 253px beside the title and ran 12px past the
  // screen's edge; the row wraps them under the title instead.
  it('wraps its buttons under the title when the row is too narrow for both', async () => {
    render(<ViolationsTab agentId="agent-1" />);
    const title = await screen.findByRole('heading', { name: 'Capability Violations' });
    const row = title.parentElement?.parentElement;
    expect(row?.contains(screen.getByRole('button', { name: /Export CSV/ }))).toBe(true);
    expect(row?.classList.contains('flex-wrap')).toBe(true);
  });
});

describe('ViolationsTab rows', () => {
  const row = {
    id: 'v-1',
    attempted_capability: 'db:write',
    severity: 'high',
    is_blocked: true,
    created_at: '2026-08-24T20:00:00Z',
  };

  // The penalty column is what landed on the stored score, and the cause
  // column is where the request said the attempt came from.
  it('shows the applied penalty and the stated cause of a violation', async () => {
    vi.mocked(api.getAgentViolations).mockResolvedValue({
      violations: [
        {
          ...row,
          trust_score_impact: -10,
          applied_penalty: -0.1,
          cause: { kind: 'tool_result', ref: 'tool call 3: search_documents', standing: 'unproven' },
        },
      ],
      total: 1,
    });
    render(<ViolationsTab agentId="agent-1" />);

    expect(await screen.findByText('-10 points')).toBeTruthy();
    expect(screen.getByRole('columnheader', { name: 'Applied Penalty' })).toBeTruthy();
    expect(screen.getByRole('columnheader', { name: 'Cause' })).toBeTruthy();
    expect(screen.getByText('A tool result')).toBeTruthy();
    expect(screen.getByText('tool call 3: search_documents')).toBeTruthy();
    expect(screen.getByText('Unproven')).toBeTruthy();
  });

  it('shows a verified cause as verified', async () => {
    vi.mocked(api.getAgentViolations).mockResolvedValue({
      violations: [
        { ...row, applied_penalty: -0.05, cause: { kind: 'human_session', ref: 'user 7', standing: 'verified' } },
      ],
      total: 1,
    });
    render(<ViolationsTab agentId="agent-1" />);

    expect(await screen.findByText("A person's session")).toBeTruthy();
    expect(screen.getByText('Verified')).toBeTruthy();
    expect(screen.getByText('-5 points')).toBeTruthy();
  });

  // A record in monitoring mode names a deduction and applies none: the page
  // says none was applied, and that no cause was stated.
  it('says no penalty was applied and no cause was stated when the record carries neither', async () => {
    vi.mocked(api.getAgentViolations).mockResolvedValue({
      violations: [{ ...row, is_blocked: false, trust_score_impact: 0, applied_penalty: 0, cause: { kind: 'not_stated' } }],
      total: 1,
    });
    render(<ViolationsTab agentId="agent-1" />);

    expect(await screen.findByText('None applied')).toBeTruthy();
    expect(screen.getByText('Not stated')).toBeTruthy();
  });

  it('says the penalty was not recorded on a record written before it was', async () => {
    vi.mocked(api.getAgentViolations).mockResolvedValue({
      violations: [{ ...row, trust_score_impact: 0, applied_penalty: null }],
      total: 1,
    });
    render(<ViolationsTab agentId="agent-1" />);

    expect(await screen.findByText('Not recorded')).toBeTruthy();
    expect(screen.getByText('Not stated')).toBeTruthy();
  });
});
