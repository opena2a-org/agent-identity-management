"use client";

import Link from "next/link";
import { AlertTriangle, ArrowRight } from "lucide-react";
import { CardTitle, EmptyNote, KpiTile, StatusChip, relativeTime, shortTime, trustDisplay } from "@/components/overview/shared";
import type { LensData, StatsData, VerificationStatistics } from "@/components/overview/types";
import type { UserRole } from "@/lib/permissions";
import { effectiveEdgeRoles } from "@/lib/route-permissions";
import { cn } from "@/lib/utils";
import { ALLOWED_WITH_WARNING, enforcementModeLabel, isAllowedWithWarning } from "@/lib/verification-outcome";

/**
 * Security practitioner lens of the overview: what needs attention first, the verification
 * stream, policy coverage. Same objects as the developer lens, reordered and emphasized.
 * Every value comes from /security/metrics, /security/violations, /verification-events/*.
 * A null section of the lens data means the endpoint failed or the role may not read it; it
 * renders as unavailable, never as empty. Violations carry no open/resolved state, so counts
 * are all-time. Links are rendered only for roles the edge gate lets through.
 */
export function SecurityLens({ stats, verification, lens, role }: { stats: StatsData; verification: VerificationStatistics | null; lens: LensData; role: UserRole }) {
  const m = lens.security;
  const violations = lens.violations?.violations ?? [];
  const violationCount = lens.violations ? lens.violations.total ?? violations.length : null;
  const events = lens.events ?? [];
  const canOpenSecurity = effectiveEdgeRoles("/dashboard/security").includes(role);
  const approved = verification && verification.totalVerifications > 0 ? Math.round((verification.successCount / verification.totalVerifications) * 1000) / 10 : null;
  const warned = verification?.allowedWithWarningCount ?? 0;
  const hero = violations[0] ?? null;
  const heroAgent = hero ? stats.agentsById?.[hero.agentId] : undefined;

  return (
    <div className="flex flex-col gap-4">
      <div className="grid grid-cols-2 gap-3 lg:grid-cols-4 lg:gap-4">
        <KpiTile
          label="Violations, all time"
          value={violationCount !== null ? violationCount.toLocaleString() : "–"}
          delta={m ? `${m.highSeverityCount.toLocaleString()} high severity` : violationCount === null ? "unavailable" : undefined}
          tone={violationCount ? "alert" : "default"}
          href={canOpenSecurity ? "/dashboard/security/violations" : undefined}
        />
        <KpiTile label="Verifications, last 24h" value={verification ? verification.totalVerifications.toLocaleString() : "–"} delta={approved !== null ? `${approved}% approved${warned > 0 ? `, ${warned.toLocaleString()} with a warning` : ""}` : verification ? "none yet" : "unavailable"} />
        <KpiTile label="Blocked today" value={m ? m.actionsBlockedToday.toLocaleString() : "–"} delta={m ? `${m.blockedThreats.toLocaleString()} of ${m.totalThreats.toLocaleString()} capability violations blocked, all time` : "unavailable"} />
        <KpiTile label="Avg trust" value={trustDisplay(m?.averageTrustScore ?? stats.avgTrustScore) ?? "–"} delta={`across ${stats.totalAgents.toLocaleString()} ${stats.totalAgents === 1 ? "agent" : "agents"}`} tone="accent" />
      </div>

      <div className="grid gap-4 lg:grid-cols-[1.7fr_1fr] [&>*]:min-w-0">
        <div className="flex min-w-0 flex-col gap-4">
          {hero ? (
            <div className="glass-alert flex flex-col gap-4 p-5 sm:p-6">
              <p className="inline-flex items-center gap-2 text-xs font-bold uppercase tracking-[0.06em] text-danger-text">
                <AlertTriangle className="h-4 w-4" aria-hidden="true" /> Most recent violation
              </p>
              <div className="flex flex-wrap items-center gap-4">
                <span className="inline-flex h-[52px] w-[52px] items-center justify-center rounded-inset bg-danger-fill text-xl font-bold text-danger-text">
                  {(hero.agentName || "?").slice(0, 1).toLowerCase()}
                </span>
                <div className="min-w-0 flex-1">
                  <p className="truncate text-xl font-bold tracking-[-0.02em] text-ink">{hero.agentName || hero.agentId}</p>
                  <p className="truncate text-xs font-semibold text-danger-text">
                    capability violation: {hero.attemptedCapability}
                    {hero.registeredCapabilities?.length ? ` (registered: ${hero.registeredCapabilities.join(", ")})` : ""}
                  </p>
                </div>
                {heroAgent && typeof heroAgent.trustScore === "number" && (
                  <div className="text-right">
                    <p className="text-base font-bold tracking-[-0.02em] text-danger-text">{trustDisplay(heroAgent.trustScore)}</p>
                    <p className="text-overline">Trust</p>
                  </div>
                )}
              </div>
              <div className="grid grid-cols-3 gap-2.5">
                {[
                  ["Severity", hero.severity],
                  ["Blocked", relativeTime(hero.createdAt)],
                  ["Status", hero.isBlocked ? "Contained" : "Not blocked"],
                ].map(([k, v]) => (
                  <div key={k} className="rounded-inset-sm border border-glass-inset-border bg-glass-inset-gray px-3 py-2.5">
                    <p className="text-overline">{k}</p>
                    <p className={cn("mt-0.5 text-sm font-bold", k === "Severity" && "capitalize", v === "Contained" ? "text-success-text" : "text-ink")}>{v}</p>
                  </div>
                ))}
              </div>
              <div className="flex flex-wrap items-center justify-between gap-3">
                <p className="text-xs font-medium text-ink-secondary">
                  {hero.isBlocked ? "The action was denied before it ran." : "The action was not blocked; review the agent's policy."}
                  {typeof hero.trustScoreImpact === "number" && Math.round(Math.abs(hero.trustScoreImpact) * 100) > 0 ? ` Trust impact ${hero.trustScoreImpact > 0 ? "+" : "-"}${Math.round(Math.abs(hero.trustScoreImpact) * 100)} points.` : ""}
                </p>
                {canOpenSecurity && (
                  <Link href="/dashboard/security/violations" className="inline-flex h-9 items-center rounded-pill bg-brand px-5 text-sm font-bold text-white shadow-glow hover:bg-brand-hover">
                    Review
                  </Link>
                )}
              </div>
            </div>
          ) : lens.violations === null ? (
            <div className="glass p-5 sm:p-6">
              <CardTitle sub="They need the manager role; if you have it, refresh to retry.">Violations could not be loaded</CardTitle>
            </div>
          ) : (
            <div className="glass p-5 sm:p-6">
              <CardTitle sub="Denied actions appear here after the next refresh.">No violations recorded</CardTitle>
            </div>
          )}

          <div className="glass p-5">
            <CardTitle sub="Coverage of the controls that decide what an agent may do.">Policies and attestations</CardTitle>
            {m ? (
              <div className="mt-3 grid grid-cols-1 gap-3 sm:grid-cols-3">
                {[
                  { label: "Trusted agents", value: `${m.agentsTrusted.toLocaleString()} of ${m.agentsMonitored.toLocaleString()}`, unit: "monitored", ok: m.agentsMonitored === 0 || m.agentsTrusted === m.agentsMonitored },
                  { label: "MCP attestations", value: `${m.mcpServersVerified.toLocaleString()} of ${m.mcpServersTotal.toLocaleString()}`, unit: "verified", ok: m.mcpServersTotal === 0 || m.mcpServersVerified === m.mcpServersTotal },
                  { label: "Open incidents", value: m.openIncidents.toLocaleString(), unit: m.openIncidents === 1 ? "incident" : "incidents", ok: m.openIncidents === 0 },
                ].map((t) => (
                  <div key={t.label} className="rounded-inset border border-glass-inset-border bg-glass-inset-gray p-3.5">
                    <p className="text-xs font-semibold text-ink-secondary">{t.label}</p>
                    <p className={cn("mt-1 text-xl font-bold tracking-[-0.02em]", t.ok ? "text-success-text" : "text-danger-text")}>
                      {t.value} <span className="text-xs font-semibold text-ink-secondary">{t.unit}</span>
                    </p>
                  </div>
                ))}
              </div>
            ) : (
              <EmptyNote>Security metrics need the manager role. Ask an organization admin to change your role.</EmptyNote>
            )}
            {m && m.riskByCategory?.length > 0 && (
              <div className="mt-4">
                <p className="text-overline">Blocked by capability</p>
                <ul className="mt-2 divide-y divide-divider">
                  {m.riskByCategory.slice(0, 5).map((r) => (
                    <li key={r.category} className="flex items-center justify-between py-2 text-xs">
                      <span className="font-mono font-semibold text-ink">{r.category}</span>
                      <span className="flex items-center gap-2">
                        <span className="text-ink-secondary">{r.blocked.toLocaleString()} blocked</span>
                        <StatusChip kind={r.riskLevel === "critical" || r.riskLevel === "high" ? "deny" : r.riskLevel === "medium" ? "pending" : "neutral"}>{r.riskLevel}</StatusChip>
                      </span>
                    </li>
                  ))}
                </ul>
              </div>
            )}
          </div>
        </div>

        <div className="glass flex min-w-0 flex-col p-5">
          <CardTitle
            action={
              <span className="inline-flex items-center gap-1.5 text-xs font-semibold text-ink-secondary">
                <span className="h-1.5 w-1.5 rounded-full bg-success shadow-[0_0_6px_rgba(52,199,89,0.7)]" aria-hidden="true" />
                last 60 minutes
              </span>
            }
          >
            Verification stream
          </CardTitle>
          {lens.events === null ? (
            <EmptyNote>The verification stream could not be loaded. Refresh to retry.</EmptyNote>
          ) : events.length === 0 ? (
            <EmptyNote>No verifications in the last hour. Actions your agents send through the SDK are checked against policy and land here.</EmptyNote>
          ) : (
            <ul className="mt-1 divide-y divide-divider">
              {events.slice(0, 8).map((e) => {
                const deny = e.status === "failed" || e.status === "denied" || e.status === "timeout";
                const warning = isAllowedWithWarning(e);
                const note = [warning ? ALLOWED_WITH_WARNING : null, enforcementModeLabel(e.enforcementMode)].filter(Boolean).join(" · ");
                return (
                  <li key={e.id} className={cn("flex items-center gap-3 py-2.5", deny && "-mx-2 rounded-avatar bg-danger-fill px-2")}>
                    <span className={cn("w-12 text-xs font-semibold", deny ? "text-danger-text" : "text-ink-tertiary")}>{shortTime(e.startedAt || e.createdAt)}</span>
                    <span className="min-w-0 flex-1">
                      <span className="block truncate text-sm font-bold text-ink">{e.agentName || e.agentId}</span>
                      {deny && <span className="block truncate text-xs font-semibold text-danger-text">{e.verificationType} failed</span>}
                      {note && <span className={cn("block truncate text-xs font-semibold", warning ? "text-warning-text" : "text-ink-secondary")}>{note}</span>}
                    </span>
                    <StatusChip kind={deny ? "deny" : warning || e.status === "pending" ? "pending" : "pass"}>{deny ? "Deny" : warning ? "Warning" : e.status === "pending" ? "Pending" : "Pass"}</StatusChip>
                  </li>
                );
              })}
            </ul>
          )}
          <p className="mt-auto pt-4 text-xs text-ink-tertiary">Actions sent through the SDK are checked against policy. In monitoring mode a failed check is recorded and the action still runs.</p>
          {canOpenSecurity && (
            <Link href="/dashboard/security" className="mt-2 inline-flex min-h-6 items-center gap-1 text-xs font-semibold text-brand-text hover:underline">
              Open Security <ArrowRight className="h-3.5 w-3.5" aria-hidden="true" />
            </Link>
          )}
        </div>
      </div>
    </div>
  );
}
