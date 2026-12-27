'use client';

import { useState, useEffect } from 'react';
import { Card } from '@/components/ui/card';
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Download, RefreshCw } from 'lucide-react';
import { ViolationSeverityBadge } from './violation-severity-badge';
import { api } from '@/lib/api';
import { formatDistanceToNow } from 'date-fns';
import {
  causeKindLabel,
  describeAppliedPenalty,
  describeCause,
  normalizeAppliedPenalty,
  normalizeCause,
  type ViolationCause,
} from '@/lib/violations';

interface Violation {
  id: string;
  attemptedCapability: string;
  severity: 'critical' | 'high' | 'medium' | 'low' | 'warning' | 'info'; // Support legacy values
  // The change the violation made to the stored trust score (0 to 1 scale):
  // 0 when nothing landed, null when the record does not say.
  appliedPenalty: number | null;
  // Where the attempt came from, as the request stated it.
  cause: ViolationCause;
  isBlocked: boolean;
  sourceIp?: string;
  createdAt: string;
}

// Raw API response interface - handles both camelCase and snake_case from backend
interface RawViolationResponse {
  id: string;
  attemptedCapability?: string;
  attempted_capability?: string;
  severity?: Violation['severity'];
  appliedPenalty?: number | null;
  applied_penalty?: number | null;
  cause?: unknown;
  isBlocked?: boolean;
  is_blocked?: boolean;
  sourceIp?: string;
  source_ip?: string;
  createdAt?: string;
  created_at?: string;
}

// Default fallback values
const UNKNOWN_CAPABILITY = 'unknown_capability';
const DEFAULT_SEVERITY: Violation['severity'] = 'info';

interface ViolationsTabProps {
  agentId: string;
}

const safeFormatTimestamp = (timestamp?: string) => {
  if (!timestamp) return 'Unknown';
  const date = new Date(timestamp);
  if (Number.isNaN(date.getTime())) return 'Unknown';
  return formatDistanceToNow(date, { addSuffix: true });
};

export function ViolationsTab({ agentId }: ViolationsTabProps) {
  const [violations, setViolations] = useState<Violation[]>([]);
  const [total, setTotal] = useState(0);
  const [loading, setLoading] = useState(true);
  const [page, setPage] = useState(1);
  const limit = 10;

  const normalizeViolation = (raw: RawViolationResponse): Violation => ({
    id: raw.id,
    attemptedCapability: raw.attemptedCapability ?? raw.attempted_capability ?? UNKNOWN_CAPABILITY,
    severity: raw.severity ?? DEFAULT_SEVERITY,
    appliedPenalty: normalizeAppliedPenalty(raw.appliedPenalty !== undefined ? raw.appliedPenalty : raw.applied_penalty),
    cause: normalizeCause(raw.cause),
    isBlocked: raw.isBlocked ?? raw.is_blocked ?? false,
    sourceIp: raw.sourceIp ?? raw.source_ip,
    createdAt: raw.createdAt ?? raw.created_at ?? '',
  });

  const fetchViolations = async () => {
    setLoading(true);
    try {
      const response = await api.getAgentViolations(agentId, limit, (page - 1) * limit);
      const normalized = (response.violations || []).map(normalizeViolation);
      setViolations(normalized);
      setTotal(response.total || 0);
    } catch (error) {
      console.error('Failed to fetch violations:', error);
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    fetchViolations();
    // Auto-refresh every 30 seconds
    const interval = setInterval(fetchViolations, 30000);
    return () => clearInterval(interval);
  }, [agentId, page]);

  const exportToCSV = () => {
    const csv = [
      ['Timestamp', 'Capability', 'Severity', 'Applied Penalty', 'Cause', 'Blocked', 'Source IP'],
      ...violations.map(v => [
        v.createdAt,
        v.attemptedCapability,
        v.severity,
        describeAppliedPenalty(v.appliedPenalty),
        `"${describeCause(v.cause).replace(/"/g, '""')}"`,
        v.isBlocked ? 'Yes' : 'No',
        v.sourceIp || 'N/A'
      ])
    ].map(row => row.join(',')).join('\n');

    const blob = new Blob([csv], { type: 'text/csv' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = `violations-${agentId}-${Date.now()}.csv`;
    a.click();
  };

  return (
    <Card className="p-6">
      <div className="flex flex-wrap justify-between items-center gap-3 mb-6">
        <div>
          <h3 className="text-xl font-semibold">Capability Violations</h3>
          <p className="text-sm text-muted-foreground">
            Total violations: {total}
          </p>
        </div>
        <div className="flex gap-2">
          <Button variant="outline" size="sm" onClick={fetchViolations}>
            <RefreshCw className="h-4 w-4 mr-2" />
            Refresh
          </Button>
          <Button variant="outline" size="sm" onClick={exportToCSV} disabled={violations.length === 0}>
            <Download className="h-4 w-4 mr-2" />
            Export CSV
          </Button>
        </div>
      </div>

      {loading ? (
        <div className="text-center py-8">Loading violations...</div>
      ) : violations.length === 0 ? (
        <div className="text-center py-8 text-muted-foreground">
          No violations found. This agent has a clean record!
        </div>
      ) : (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>Timestamp</TableHead>
              <TableHead>Attempted Capability</TableHead>
              <TableHead>Severity</TableHead>
              <TableHead>Applied Penalty</TableHead>
              <TableHead>Cause</TableHead>
              <TableHead>Status</TableHead>
              <TableHead>Source IP</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {violations.map((violation) => (
              <TableRow key={violation.id}>
                <TableCell className="text-sm">
                  {safeFormatTimestamp(violation.createdAt)}
                </TableCell>
                <TableCell className="font-mono text-sm">
                  {violation.attemptedCapability}
                </TableCell>
                <TableCell>
                  <ViolationSeverityBadge severity={violation.severity} />
                </TableCell>
                <TableCell className="text-sm">
                  <span
                    className={
                      violation.appliedPenalty !== null && violation.appliedPenalty < 0
                        ? 'text-red-600'
                        : 'text-muted-foreground'
                    }
                  >
                    {describeAppliedPenalty(violation.appliedPenalty)}
                  </span>
                </TableCell>
                <TableCell className="text-sm">
                  {violation.cause.kind === 'not_stated' ? (
                    <span className="text-muted-foreground">{causeKindLabel(violation.cause)}</span>
                  ) : (
                    <div className="flex flex-wrap items-center gap-2">
                      <span>{causeKindLabel(violation.cause)}</span>
                      {violation.cause.ref && (
                        <span className="font-mono text-xs break-all">{violation.cause.ref}</span>
                      )}
                      <Badge variant={violation.cause.standing === 'verified' ? 'default' : 'secondary'}>
                        {violation.cause.standing === 'verified' ? 'Verified' : 'Unproven'}
                      </Badge>
                    </div>
                  )}
                </TableCell>
                <TableCell>
                  <Badge variant={violation.isBlocked ? 'destructive' : 'secondary'}>
                    {violation.isBlocked ? 'Blocked' : 'Allowed'}
                  </Badge>
                </TableCell>
                <TableCell className="font-mono text-xs">
                  {violation.sourceIp || 'N/A'}
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}

      {total > limit && (
        <div className="flex justify-center gap-2 mt-4">
          <Button
            variant="outline"
            size="sm"
            onClick={() => setPage(p => Math.max(1, p - 1))}
            disabled={page === 1}
          >
            Previous
          </Button>
          <span className="py-2 px-4 text-sm">
            Page {page} of {Math.ceil(total / limit)}
          </span>
          <Button
            variant="outline"
            size="sm"
            onClick={() => setPage(p => p + 1)}
            disabled={page >= Math.ceil(total / limit)}
          >
            Next
          </Button>
        </div>
      )}
    </Card>
  );
}
