import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { createHash } from 'crypto';
import { readFileSync } from 'fs';
import { join } from 'path';

/**
 * Every file and line the "Today" section of docs/design/trust.md cites exists
 * at the commit the section names.
 *
 * The section says what the code does today, and gives a path and a line for
 * each statement, read at one named commit. A citation that names a file the
 * commit does not hold, or a line past the end of its file, sends the reader
 * to nothing, and nothing else would notice: the working tree moves on, so the
 * page cannot be held to the files as they are now.
 *
 * Read: the section whose heading is "Today", up to the next heading of the
 * same level. Inside it, in inline code spans only:
 *
 *   - the commit: the one span that is 40 hexadecimal digits;
 *   - a citation: a span that is a repository path with at least one slash,
 *     a colon and a line number (`apps/backend/cmd/server/main.go:2142`);
 *   - a short citation: a span that is a colon and a line number (`:2143`),
 *     which names the file of the citation before it.
 *
 * A citation passes when the file exists at the commit and has at least that
 * many lines. Line 0 never passes.
 *
 * Where the commit comes from. A full clone holds the commit, and the line
 * counts are read from it with git. A shallow clone (the default checkout of a
 * hosted runner) does not hold it, and nothing there can read a file as it was.
 * So LINES_AT_COMMIT records the line count of every cited file at the commit.
 * In a clone that holds the commit the record itself is held to git: a wrong
 * count, a missing file or an entry no longer cited fails. In a clone that
 * does not, the citations are held to the record. Either way a cited line past
 * the end of its file fails.
 *
 * When the section is checked again at a newer commit, change the commit on
 * the page and mend the record from the failure this test prints: it gives the
 * count git reads for each entry that differs.
 *
 * The section is a census, and two more rules hold it to that.
 *
 * Where a citation may stand. The page names the weaknesses of the code by
 * class only, and their detail is handled in private. So no sentence stands
 * beside a file and line: a citation is allowed only in a table row of two
 * cells, a label from the closed list LABELS and lines. The table of the listed
 * behaviours says confirmed or not found and holds no file, no line and no
 * figure. Outside the section the page cites no file and line at all.
 *
 * What the census holds. The table whose header starts with `area` is the
 * result of the search the section prints, at the commit, without the files
 * LEFT_OUT names: every line the search finds is in it, and it holds no other.
 * A read of a trust value that the page left out fails by name. A clone that
 * holds the commit runs the search. A clone that does not holds the table to
 * RECORDED_SEARCH, the count and the digest of that result.
 *
 * What a picked place is. The tables before the census pick out, by reading,
 * the places where a value is stored, written, compared and served. A line
 * that exists is not yet a line that shows what its row says: a comment was
 * once cited as a comparison. So each picked line is read at the commit. It is
 * code and not a comment, the word of the search stands on it or just after
 * it, and a line of the table of comparisons holds a comparison sign or fixes
 * a number. A clone that does not hold the commit holds the picked places to
 * RECORDED_PICKED.
 *
 * What the build order owes the Data section. Every field the model adds
 * names the row that adds it. A row that adds a field which is or can be
 * personal data has a question in its `waits` cell, a row that adds a field
 * kept in the organisation's database holds a new migration, and a row that
 * changes an SDK's client names the handler and the routes that receive the
 * call. The two sentences that count rows are held to the table.
 *
 * What the order of the rows keeps in force. The order is the `needs` column,
 * and three things are held to it. The step a violation subtracts from the
 * agent's stored number stops only in the row where the number becomes a
 * figure derived from the answer, and that row needs every other row where a
 * decision reads the answer. A row that writes evidence needs the row where
 * the cause link arrives, which needs the row of the trace that gives it,
 * since evidence with no cause link is refused. The row that measures the
 * answer needs a row that writes evidence, and every row that serves the
 * answer or has a decision read it needs the row that measures. A row is found
 * by what its `what` cell says, and each of these kinds of row must be there.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');
const PAGE = 'docs/design/trust.md';

/** The line count of every file the section cites, at the commit it names. */
const LINES_AT_COMMIT: Readonly<Record<string, number>> = {
  'apps/backend/cmd/backfill_policies/main.go': 190,
  'apps/backend/cmd/issuer-check/main.go': 346,
  'apps/backend/cmd/server/agent_bound_routes.go': 152,
  'apps/backend/cmd/server/main.go': 3406,
  'apps/backend/cmd/server/metrics_wiring.go': 222,
  'apps/backend/cmd/server/sdk_api_routes.go': 324,
  'apps/backend/cmd/server/status_route.go': 62,
  'apps/backend/cmd/server/trust_reevaluation.go': 249,
  'apps/backend/cmd/tenantscope-lint/main.go': 920,
  'apps/backend/deployments/otel-demo/gen-signal.sh': 165,
  'apps/backend/deployments/otel-demo/smoke-backend.sh': 436,
  'apps/backend/internal/application/a2a_delegation_service.go': 229,
  'apps/backend/internal/application/a2a_service.go': 1971,
  'apps/backend/internal/application/agent_identity_challenge_service.go': 208,
  'apps/backend/internal/application/agent_registration_verification.go': 289,
  'apps/backend/internal/application/agent_registry_revocation.go': 142,
  'apps/backend/internal/application/agent_service.go': 3334,
  'apps/backend/internal/application/alert_service.go': 764,
  'apps/backend/internal/application/atc_issuance_service.go': 471,
  'apps/backend/internal/application/authorization_transitions.go': 252,
  'apps/backend/internal/application/capability_service.go': 803,
  'apps/backend/internal/application/compliance_service.go': 3466,
  'apps/backend/internal/application/detection_service.go': 668,
  'apps/backend/internal/application/drift_detection_service.go': 265,
  'apps/backend/internal/application/fga_engine.go': 1511,
  'apps/backend/internal/application/mcp_attestation_service.go': 1634,
  'apps/backend/internal/application/mcp_capability_service.go': 394,
  'apps/backend/internal/application/mcp_manifest_service.go': 291,
  'apps/backend/internal/application/mcp_policy_evaluator.go': 502,
  'apps/backend/internal/application/mcp_service.go': 1049,
  'apps/backend/internal/application/mcp_trust_calculator.go': 533,
  'apps/backend/internal/application/mcp_trust_rescore.go': 102,
  'apps/backend/internal/application/registry_bridge_service.go': 272,
  'apps/backend/internal/application/security_policy_service.go': 1367,
  'apps/backend/internal/application/security_service.go': 273,
  'apps/backend/internal/application/tag_service.go': 781,
  'apps/backend/internal/application/trust_calculator.go': 1003,
  'apps/backend/internal/application/verification_event_service.go': 361,
  'apps/backend/internal/application/webhook_events.go': 92,
  'apps/backend/internal/config/config.go': 818,
  'apps/backend/internal/crypto/signing_keys.go': 352,
  'apps/backend/internal/domain/a2a.go': 968,
  'apps/backend/internal/domain/a2a_delegation_chain.go': 198,
  'apps/backend/internal/domain/agent.go': 248,
  'apps/backend/internal/domain/alert.go': 106,
  'apps/backend/internal/domain/atc/verifier.go': 185,
  'apps/backend/internal/domain/audit_log.go': 193,
  'apps/backend/internal/domain/capability.go': 280,
  'apps/backend/internal/domain/community_intelligence.go': 66,
  'apps/backend/internal/domain/compliance.go': 335,
  'apps/backend/internal/domain/declared_purpose.go': 363,
  'apps/backend/internal/domain/detection.go': 215,
  'apps/backend/internal/domain/email.go': 146,
  'apps/backend/internal/domain/isolation.go': 266,
  'apps/backend/internal/domain/mcp_attestation.go': 255,
  'apps/backend/internal/domain/mcp_server.go': 84,
  'apps/backend/internal/domain/mcp_trust_score.go': 90,
  'apps/backend/internal/domain/registry_atc_revocation.go': 24,
  'apps/backend/internal/domain/risk_detector.go': 341,
  'apps/backend/internal/domain/security.go': 209,
  'apps/backend/internal/domain/security_policy.go': 303,
  'apps/backend/internal/domain/trust_score.go': 93,
  'apps/backend/internal/domain/user_feedback.go': 54,
  'apps/backend/internal/domain/verification_event.go': 226,
  'apps/backend/internal/domain/webhook.go': 185,
  'apps/backend/internal/infrastructure/atc/atc_verifier.go': 338,
  'apps/backend/internal/infrastructure/atc/crl_client.go': 1114,
  'apps/backend/internal/infrastructure/atc/server_verifier.go': 37,
  'apps/backend/internal/infrastructure/atx/canonical.go': 115,
  'apps/backend/internal/infrastructure/atx/parse.go': 153,
  'apps/backend/internal/infrastructure/atx/signed_bytes.go': 370,
  'apps/backend/internal/infrastructure/atx/verify.go': 355,
  'apps/backend/internal/infrastructure/auth/client_mark.go': 129,
  'apps/backend/internal/infrastructure/cache/redis.go': 231,
  'apps/backend/internal/infrastructure/database/tenant_scope.go': 228,
  'apps/backend/internal/infrastructure/email/smtptest/server.go': 641,
  'apps/backend/internal/infrastructure/email/templates/user_approved.html': 181,
  'apps/backend/internal/infrastructure/email/templates/verification_reminder.html': 142,
  'apps/backend/internal/infrastructure/email/templates/welcome.html': 153,
  'apps/backend/internal/infrastructure/metrics/prometheus.go': 396,
  'apps/backend/internal/infrastructure/oauth/oidctest/provider.go': 307,
  'apps/backend/internal/infrastructure/oauth/workload_token.go': 211,
  'apps/backend/internal/infrastructure/registry/atc_client.go': 287,
  'apps/backend/internal/infrastructure/repository/a2a_delegation_repository.go': 192,
  'apps/backend/internal/infrastructure/repository/a2a_repository.go': 3001,
  'apps/backend/internal/infrastructure/repository/agent_repository.go': 1437,
  'apps/backend/internal/infrastructure/repository/agent_transition_statements.go': 328,
  'apps/backend/internal/infrastructure/repository/capability_repository.go': 721,
  'apps/backend/internal/infrastructure/repository/isolation_attestation_repository.go': 145,
  'apps/backend/internal/infrastructure/repository/mcp_attestation_repository.go': 888,
  'apps/backend/internal/infrastructure/repository/mcp_repository.go': 682,
  'apps/backend/internal/infrastructure/repository/mcp_trust_score_repository.go': 196,
  'apps/backend/internal/infrastructure/repository/nanomind_tme_repository.go': 44,
  'apps/backend/internal/infrastructure/repository/security_repository.go': 956,
  'apps/backend/internal/infrastructure/repository/trust_score_repository.go': 225,
  'apps/backend/internal/infrastructure/repository/user_feedback_repository.go': 96,
  'apps/backend/internal/infrastructure/repository/verification_event_repository.go': 1302,
  'apps/backend/internal/infrastructure/secrets/azkvtest/azkvtest.go': 342,
  'apps/backend/internal/infrastructure/seed/default_policies.go': 196,
  'apps/backend/internal/integrations/cyberark/ccptest/ccptest.go': 489,
  'apps/backend/internal/integrations/siem/audit.go': 84,
  'apps/backend/internal/integrations/siem/decisions.go': 90,
  'apps/backend/internal/interfaces/http/handlers/a2a_delegation_handler.go': 201,
  'apps/backend/internal/interfaces/http/handlers/a2a_failures.go': 265,
  'apps/backend/internal/interfaces/http/handlers/a2a_handler.go': 2076,
  'apps/backend/internal/interfaces/http/handlers/admin_handler.go': 1915,
  'apps/backend/internal/interfaces/http/handlers/agent_handler.go': 2537,
  'apps/backend/internal/interfaces/http/handlers/agent_identity_challenge_handler.go': 113,
  'apps/backend/internal/interfaces/http/handlers/aip_handler.go': 292,
  'apps/backend/internal/interfaces/http/handlers/analytics_handler.go': 1592,
  'apps/backend/internal/interfaces/http/handlers/atc_issuance_handler.go': 131,
  'apps/backend/internal/interfaces/http/handlers/audit_log_member_view.go': 104,
  'apps/backend/internal/interfaces/http/handlers/auth_refresh_handler.go': 595,
  'apps/backend/internal/interfaces/http/handlers/authorize_handler.go': 152,
  'apps/backend/internal/interfaces/http/handlers/capability_request_handler.go': 442,
  'apps/backend/internal/interfaces/http/handlers/detection_handler.go': 316,
  'apps/backend/internal/interfaces/http/handlers/interfaces.go': 357,
  'apps/backend/internal/interfaces/http/handlers/issuer_handler.go': 134,
  'apps/backend/internal/interfaces/http/handlers/lifecycle_handler.go': 256,
  'apps/backend/internal/interfaces/http/handlers/mcp_attestation_handler.go': 1122,
  'apps/backend/internal/interfaces/http/handlers/mcp_graph_handler.go': 383,
  'apps/backend/internal/interfaces/http/handlers/mcp_handler.go': 1497,
  'apps/backend/internal/interfaces/http/handlers/public_agent_handler.go': 248,
  'apps/backend/internal/interfaces/http/handlers/public_mcp_handler.go': 445,
  'apps/backend/internal/interfaces/http/handlers/recorded_client_ip.go': 27,
  'apps/backend/internal/interfaces/http/handlers/sdk_handler.go': 725,
  'apps/backend/internal/interfaces/http/handlers/security_handler.go': 372,
  'apps/backend/internal/interfaces/http/handlers/tenant_scope.go': 273,
  'apps/backend/internal/interfaces/http/handlers/trust_score_handler.go': 636,
  'apps/backend/internal/interfaces/http/handlers/verification_event_handler.go': 557,
  'apps/backend/internal/interfaces/http/handlers/verification_handler.go': 2159,
  'apps/backend/internal/interfaces/http/middleware/auth.go': 274,
  'apps/backend/internal/interfaces/http/middleware/ed25519_agent_auth.go': 196,
  'apps/backend/internal/interfaces/http/middleware/input_validation.go': 129,
  'apps/backend/internal/interfaces/http/middleware/pqc_agent_auth.go': 292,
  'apps/backend/internal/interfaces/http/middleware/rate_limit.go': 164,
  'apps/backend/internal/interfaces/middleware/cache.go': 116,
  'apps/backend/internal/record/verify.go': 420,
  'apps/backend/internal/sdkgen/python_generator.go': 814,
  'apps/backend/internal/telemetry/genai_attrs.go': 115,
  'apps/backend/migrations/001_initial_schema.sql': 168,
  'apps/backend/migrations/004_create_mcp_servers_table.sql': 43,
  'apps/backend/migrations/005_create_verification_events_table.sql': 108,
  'apps/backend/migrations/009_create_security_policies_table.sql': 39,
  'apps/backend/migrations/010_create_analytics_tables.sql': 223,
  'apps/backend/migrations/015_add_default_security_policies.sql': 199,
  'apps/backend/migrations/017_create_capability_violations_table.sql': 22,
  'apps/backend/migrations/018_create_operational_metrics_tables.sql': 97,
  'apps/backend/migrations/019_update_trust_scores_schema_for_8_factors.sql': 24,
  'apps/backend/migrations/020_create_webhooks_tables.sql': 55,
  'apps/backend/migrations/026_create_agent_capability_reports_table.sql': 33,
  'apps/backend/migrations/028_add_factors_column_to_trust_scores.sql': 8,
  'apps/backend/migrations/029_set_default_values_for_trust_score_factors.sql': 26,
  'apps/backend/migrations/030_fix_agents_trust_score_scale.sql': 23,
  'apps/backend/migrations/031_normalize_trust_scores.sql': 71,
  'apps/backend/migrations/032_add_changed_by_to_trust_score_history.sql': 52,
  'apps/backend/migrations/032_sync_trust_scores.sql': 83,
  'apps/backend/migrations/045_add_audit_id_to_alerts.sql': 21,
  'apps/backend/migrations/051_add_mcp_trust_scores.sql': 79,
  'apps/backend/migrations/052_add_default_mcp_policies.sql': 235,
  'apps/backend/migrations/061_fix_trust_score_history_scale.sql': 23,
  'apps/backend/migrations/066_create_a2a_tables.sql': 383,
  'apps/backend/migrations/068_add_a2a_attestations.sql': 74,
  'apps/backend/migrations/069_add_a2a_security_settings.sql': 103,
  'apps/backend/migrations/075_add_min_trust_score_to_capability_definitions.sql': 13,
  'apps/backend/migrations/077_add_trust_attenuation_to_a2a_delegation.sql': 9,
  'apps/backend/migrations/085_community_intelligence.sql': 22,
  'apps/backend/migrations/090_add_execution_isolation.sql': 35,
  'apps/backend/migrations/093_trust_score_mirror_trigger.sql': 72,
  'apps/backend/migrations/094_mcp_trust_score_mirror_trigger.sql': 67,
  'apps/backend/migrations/095_a2a_peer_trust_aggregates_trigger.sql': 121,
  'apps/backend/migrations/096_mcp_capabilities_cache_trigger.sql': 125,
  'apps/backend/migrations/098_mcp_manifest_baselines.sql': 30,
  'apps/backend/migrations/101_create_user_feedback.sql': 17,
  'apps/backend/migrations/103_persist_excluded_factors.sql': 18,
  'apps/backend/migrations/104_normalize_mcp_trust_score_scale.sql': 129,
  'apps/backend/migrations/105_disable_unenforced_mcp_policies.sql': 46,
  'apps/backend/migrations/106_convert_naked_timestamps_to_timestamptz.sql': 261,
  'apps/backend/migrations/108_add_isolation_attestation_verification.sql': 51,
  'apps/backend/migrations/110_fga_context_rules_on_unavailable.sql': 31,
  'apps/backend/migrations/112_trust_score_low_threshold_key_and_scale.sql': 54,
  'apps/backend/migrations/114_rescale_mcp_policy_min_trust_score.sql': 108,
  'apps/backend/migrations/124_verification_events_source.sql': 41,
  'apps/backend/migrations/126_remove_row_of_renumbered_drop_password_reset_expires.sql': 14,
  'apps/backend/migrations/130_seeded_mcp_allowlist_admits_logging_and_completions.sql': 26,
  'apps/backend/migrations/133_registry_atc_revocations.sql': 51,
  'apps/backend/migrations/148_agent_security_contexts.sql': 30,
  'apps/backend/schema/complete_schema.sql': 340,
  'apps/backend/scripts/seed_complete.sql': 67,
  'apps/backend/scripts/seed_data.sql': 77,
  'apps/backend/scripts/seed_data_fixed.sql': 60,
  'apps/backend/scripts/verify_migrations.sh': 144,
  'apps/backend/seed/default_security_policies.sql': 92,
  'apps/web/app/dashboard/a2a/page.tsx': 1122,
  'apps/web/app/dashboard/admin/alerts/page.tsx': 810,
  'apps/web/app/dashboard/admin/jit-requests/page.tsx': 942,
  'apps/web/app/dashboard/admin/security-policies/page.tsx': 1855,
  'apps/web/app/dashboard/agents/[id]/page.tsx': 1418,
  'apps/web/app/dashboard/agents/page.tsx': 728,
  'apps/web/app/dashboard/compliance/page.tsx': 1557,
  'apps/web/app/dashboard/mcp/[id]/page.tsx': 1673,
  'apps/web/app/dashboard/mcp/discovery/page.tsx': 482,
  'apps/web/app/dashboard/mcp/page.tsx': 854,
  'apps/web/app/dashboard/mcp/supply-chain/page.tsx': 2200,
  'apps/web/app/dashboard/page.tsx': 609,
  'apps/web/app/dashboard/sdk/page.tsx': 415,
  'apps/web/app/dashboard/security/page.tsx': 823,
  'apps/web/app/dashboard/security/violations/page.tsx': 356,
  'apps/web/components/agent/audit-logs-tab.tsx': 262,
  'apps/web/components/agent/drift-score-card.tsx': 219,
  'apps/web/components/agent/trust-score-breakdown.tsx': 485,
  'apps/web/components/agent/violations-tab.tsx': 209,
  'apps/web/components/agents/agent-capabilities.tsx': 587,
  'apps/web/components/agents/agent-mcp-graph.tsx': 256,
  'apps/web/components/agents/sdk-setup-guide.tsx': 174,
  'apps/web/components/alerts/alert-detail-panel.tsx': 739,
  'apps/web/components/analytics/trust-trends.tsx': 305,
  'apps/web/components/mcp/mcp-setup-guide.tsx': 237,
  'apps/web/components/mcp/network-graph.tsx': 377,
  'apps/web/components/modals/agent-detail-modal.tsx': 601,
  'apps/web/components/modals/mcp-detail-modal.tsx': 929,
  'apps/web/components/modals/threat-detail-modal.tsx': 808,
  'apps/web/components/overview/executive-lens.tsx': 237,
  'apps/web/components/overview/live-checkin-panel.tsx': 120,
  'apps/web/components/overview/security-lens.tsx': 184,
  'apps/web/components/overview/shared.tsx': 152,
  'apps/web/components/overview/types.ts': 97,
  'apps/web/components/webhook/webhook-create-modal.tsx': 412,
  'apps/web/lib/agent-delete.ts': 70,
  'apps/web/lib/agent-detail-tabs.ts': 59,
  'apps/web/lib/alert-resource.ts': 50,
  'apps/web/lib/api-documentation.ts': 3610,
  'apps/web/lib/api.ts': 4077,
  'apps/web/lib/mcp-policy-trust-score.ts': 17,
  'apps/web/lib/permissions.ts': 323,
  'apps/web/lib/trust-score-policy-threshold.ts': 51,
  'apps/web/lib/utils.ts': 35,
  'apps/web/lib/violations.ts': 51,
  'apps/web/scripts/smoke-a2a-progressive.mjs': 130,
  'apps/web/scripts/ux-sweep.mjs': 965,
  'sdk/java/examples/BasicExample.java': 117,
  'sdk/java/examples/MCPIntegrationExample.java': 124,
  'sdk/java/src/main/java/org/opena2a/aim/a2a/A2AClient.java': 1304,
  'sdk/java/src/main/java/org/opena2a/aim/a2a/A2APeerTrust.java': 229,
  'sdk/java/src/main/java/org/opena2a/aim/a2a/A2ASecurityCheckResult.java': 121,
  'sdk/java/src/main/java/org/opena2a/aim/a2a/A2ASecuritySettings.java': 180,
  'sdk/java/src/main/java/org/opena2a/aim/a2a/A2ASecurityViolation.java': 120,
  'sdk/java/src/main/java/org/opena2a/aim/a2a/A2ATrustScore.java': 223,
  'sdk/java/src/main/java/org/opena2a/aim/a2a/package-info.java': 41,
  'sdk/java/src/main/java/org/opena2a/aim/atx/Atx.java': 46,
  'sdk/java/src/main/java/org/opena2a/aim/atx/AtxCanonicalizer.java': 193,
  'sdk/java/src/main/java/org/opena2a/aim/atx/AtxPublicKey.java': 24,
  'sdk/java/src/main/java/org/opena2a/aim/atx/AtxStrictParse.java': 129,
  'sdk/java/src/main/java/org/opena2a/aim/atx/AtxTrustAnchors.java': 35,
  'sdk/java/src/main/java/org/opena2a/aim/atx/CrlCache.java': 212,
  'sdk/java/src/main/java/org/opena2a/aim/atx/LocalAtxVerifier.java': 391,
  'sdk/java/src/main/java/org/opena2a/aim/atx/RefreshingAtxVerifier.java': 61,
  'sdk/java/src/main/java/org/opena2a/aim/atx/RejectCategory.java': 15,
  'sdk/java/src/main/java/org/opena2a/aim/atx/ResolutionContext.java': 23,
  'sdk/java/src/main/java/org/opena2a/aim/client/AIMClient.java': 3347,
  'sdk/java/src/main/java/org/opena2a/aim/client/AgentType.java': 91,
  'sdk/java/src/main/java/org/opena2a/aim/demo/DemoAgent.java': 1450,
  'sdk/java/src/main/java/org/opena2a/aim/integrations/mcp/MCPIntegration.java': 442,
  'sdk/java/src/main/java/org/opena2a/aim/integrations/mcp/MCPServerInfo.java': 315,
  'sdk/java/src/main/java/org/opena2a/aim/security/EventTypes.java': 127,
  'sdk/python/aim_sdk/__init__.py': 478,
  'sdk/python/aim_sdk/a2a.py': 1775,
  'sdk/python/aim_sdk/cli.py': 1774,
  'sdk/python/aim_sdk/client.py': 7057,
  'sdk/python/aim_sdk/console.py': 557,
  'sdk/python/aim_sdk/demo.py': 1130,
  'sdk/python/aim_sdk/detection.py': 993,
  'sdk/python/aim_sdk/exceptions.py': 185,
  'sdk/python/aim_sdk/integrations/mcp/registration.py': 663,
  'sdk/python/aim_sdk/risk_detector.py': 356,
  'sdk/python/aim_sdk/security_logging.py': 835,
  'sdk/python/aim_sdk/telemetry/relay.py': 551,
  'sdk/python/examples/example.py': 106,
  'sdk/python/examples/example_one_line_setup.py': 247,
  'sdk/typescript/scripts/check-vitest-report.mjs': 212,
  'sdk/typescript/src/a2a/A2AClient.ts': 792,
  'sdk/typescript/src/a2a/index.ts': 38,
  'sdk/typescript/src/a2a/types.ts': 365,
  'sdk/typescript/src/arp/cli/index.ts': 385,
  'sdk/typescript/src/arp/config/validate.ts': 233,
  'sdk/typescript/src/arp/index.ts': 677,
  'sdk/typescript/src/arp/intelligence/guard-anomaly.ts': 570,
  'sdk/typescript/src/arp/intelligence/security-ast-types.ts': 168,
  'sdk/typescript/src/arp/intelligence/verify-classification.ts': 425,
  'sdk/typescript/src/arp/interceptors/a2a-protocol.ts': 157,
  'sdk/typescript/src/arp/patterns/ai-threats.ts': 552,
  'sdk/typescript/src/arp/proxy/server.ts': 839,
  'sdk/typescript/src/arp/telemetry/signature/audit-log.ts': 177,
  'sdk/typescript/src/arp/telemetry/signature/redaction.ts': 278,
  'sdk/typescript/src/arp/types.ts': 727,
  'sdk/typescript/src/cli/init.ts': 607,
  'sdk/typescript/src/client/AIMClient.ts': 1086,
  'sdk/typescript/src/client/sdk-verification.ts': 160,
  'sdk/typescript/src/crypto/delegation.ts': 609,
  'sdk/typescript/src/exceptions.ts': 236,
  'sdk/typescript/src/index.ts': 322,
  'sdk/typescript/src/integrations/express.ts': 245,
  'sdk/typescript/src/integrations/fastify.ts': 206,
  'sdk/typescript/src/integrations/verification-outcome.ts': 81,
  'sdk/typescript/src/local/CrlCache.ts': 154,
  'sdk/typescript/src/local/LocalVerifier.ts': 472,
  'sdk/typescript/src/local/index.ts': 20,
  'sdk/typescript/src/telemetry/relay.ts': 492,
  'sdk/typescript/src/types/index.ts': 364,
};

/** One citation of the section. */
export interface Citation {
  /** The line of the page (1-based) that holds it. */
  pageLine: number;
  /** The span as written. */
  written: string;
  /** The file it names, relative to the repository's root; null when a short citation has none before it. */
  path: string | null;
  /** The line it cites. */
  line: number;
}

/** The "Today" section of `markdown`: its first line on the page (1-based) and its lines, heading included. */
export function todaySection(markdown: string): { start: number; lines: string[] } | null {
  const lines = markdown.split(/\r?\n/);
  const at = lines.findIndex((l) => /^(#{1,6})\s+(?:\d+(?:\.\d+)*\.?\s+)?Today\s*$/.test(l));
  if (at < 0) return null;
  const level = /^(#+)/.exec(lines[at])![1].length;
  let end = lines.length;
  for (let i = at + 1; i < lines.length; i += 1) {
    const heading = /^(#{1,6})\s/.exec(lines[i]);
    if (heading && heading[1].length <= level && !insideFence(lines, at, i)) {
      end = i;
      break;
    }
  }
  return { start: at + 1, lines: lines.slice(at, end) };
}

/** Whether line `index` lies inside a fenced code block that opened after line `from`. */
function insideFence(lines: readonly string[], from: number, index: number): boolean {
  let open = false;
  for (let i = from; i < index; i += 1) if (/^ {0,3}(`{3,}|~{3,})/.test(lines[i])) open = !open;
  return open;
}

/** The inline code spans of the section, outside fenced code blocks, each with its line on the page. */
function inlineSpans(section: { start: number; lines: string[] }): Array<{ pageLine: number; span: string }> {
  const spans: Array<{ pageLine: number; span: string }> = [];
  let fenced = false;
  section.lines.forEach((line, offset) => {
    if (/^ {0,3}(`{3,}|~{3,})/.test(line)) {
      fenced = !fenced;
      return;
    }
    if (fenced) return;
    for (const m of line.matchAll(/`([^`]+)`/g)) spans.push({ pageLine: section.start + offset, span: m[1] });
  });
  return spans;
}

/** The commits the section names: every distinct span of 40 hexadecimal digits. */
export function citedCommits(section: { start: number; lines: string[] }): string[] {
  return [...new Set(inlineSpans(section).map((s) => s.span).filter((s) => /^[0-9a-f]{40}$/.test(s)))];
}

const FULL = /^([A-Za-z0-9_@()[\]+.-]+(?:\/[A-Za-z0-9_@()[\]+.-]+)+):(\d+)$/;
const SHORT = /^:(\d+)$/;

/** The citations of the section, in the order they are written. */
export function citations(section: { start: number; lines: string[] }): Citation[] {
  const found: Citation[] = [];
  let current: string | null = null;
  for (const { pageLine, span } of inlineSpans(section)) {
    const full = FULL.exec(span);
    if (full) {
      current = full[1];
      found.push({ pageLine, written: span, path: current, line: Number(full[2]) });
      continue;
    }
    const short = SHORT.exec(span);
    if (short) found.push({ pageLine, written: span, path: current, line: Number(short[1]) });
  }
  return found;
}

/**
 * What is wrong with `cited`, one line of text for each fault. `lineCountOf`
 * gives the line count of a file at the commit, or null when the commit does
 * not hold the file.
 */
export function citationFaults(cited: readonly Citation[], lineCountOf: (path: string) => number | null): string[] {
  const faults: string[] = [];
  for (const c of cited) {
    const where = `${PAGE}:${c.pageLine}: \`${c.written}\``;
    if (c.path === null) {
      faults.push(`${where} names no file: no citation with a path stands before it`);
      continue;
    }
    const count = lineCountOf(c.path);
    if (count === null) {
      faults.push(`${where}: ${c.path} does not exist at the commit`);
    } else if (c.line < 1 || c.line > count) {
      faults.push(`${where}: line ${c.line} is past the end of ${c.path}, which has ${count} line(s) at the commit`);
    }
  }
  return faults;
}

/** Whether this clone holds `commit`. */
function holdsCommit(commit: string): boolean {
  try {
    execFileSync('git', ['cat-file', '-e', `${commit}^{commit}`], { cwd: REPO_ROOT, stdio: 'ignore' });
    return true;
  } catch {
    return false;
  }
}

/** The line count git reads for each of `paths` at `commit`; a file the commit does not hold has no entry. */
function lineCountsAt(commit: string, paths: readonly string[]): Map<string, number> {
  const counts = new Map<string, number>();
  if (paths.length === 0) return counts;
  let out = '';
  try {
    // An empty pattern matches every line, so -c counts the lines of each file.
    out = execFileSync('git', ['--literal-pathspecs', 'grep', '-c', '-e', '', commit, '--', ...paths], {
      cwd: REPO_ROOT,
      maxBuffer: 64 * 1024 * 1024,
    }).toString('utf8');
  } catch (err) {
    // git grep exits 1 when no file matched: none of the paths is at the commit.
    if ((err as { status?: number }).status !== 1) throw err;
  }
  for (const line of out.split('\n')) {
    const m = /^[0-9a-f]{40}:(.+):(\d+)$/.exec(line);
    if (m) counts.set(m[1], Number(m[2]));
  }
  return counts;
}

/** The lines of each of `paths` at `commit`; a file the commit does not hold has no entry. */
function linesAt(commit: string, paths: readonly string[]): Map<string, string[]> {
  const held = new Map<string, string[]>();
  for (const path of paths) {
    try {
      const out = execFileSync('git', ['show', `${commit}:${path}`], {
        cwd: REPO_ROOT,
        maxBuffer: 64 * 1024 * 1024,
        stdio: ['ignore', 'pipe', 'ignore'],
      }).toString('utf8');
      held.set(path, out.split('\n'));
    } catch {
      // not at the commit: citationFaults names it
    }
  }
  return held;
}

/** A span that is a citation, long or short. */
function isCitation(span: string): boolean {
  return FULL.test(span) || SHORT.test(span);
}

/** One row of a table of the section: its line on the page, the cells of its table's header, and its own cells. */
export interface Row {
  pageLine: number;
  header: string[];
  cells: string[];
  text: string;
}

function cellsOf(line: string): string[] {
  return line
    .trim()
    .replace(/^\|/, '')
    .replace(/\|$/, '')
    .split('|')
    .map((c) => c.trim());
}

/** The rows of every table of the section, outside fenced code blocks. The header and the rule under it are not rows. */
export function tableRows(section: { start: number; lines: string[] }): Row[] {
  const rows: Row[] = [];
  let header: string[] | null = null;
  let fenced = false;
  section.lines.forEach((line, offset) => {
    if (/^ {0,3}(`{3,}|~{3,})/.test(line)) {
      fenced = !fenced;
      header = null;
      return;
    }
    if (fenced) return;
    if (!/^\s*\|/.test(line)) {
      header = null;
      return;
    }
    const cells = cellsOf(line);
    if (header === null) {
      header = cells;
      return;
    }
    if (cells.every((c) => /^:?-{3,}:?$/.test(c))) return;
    rows.push({ pageLine: section.start + offset, header, cells, text: line });
  });
  return rows;
}

/**
 * The labels a row that cites lines may carry in its first cell: the name of a
 * trust value, or of an area of the repository. The list is closed on purpose.
 * The page names the weaknesses of the code by class only, and their detail is
 * handled in private. A file and line beside a sentence that says what is wrong
 * there would tie the class to the place. So a citation stands only in a row of
 * two cells: one of these labels, and lines. Nothing else can be written beside
 * a line, and a new label is a change to this file, where it is read.
 */
export const LABELS: ReadonlySet<string> = new Set([
  // a stored value, or a value that is written, calculated or compared
  "The agent's score",
  "A calculation of an agent's score",
  "A calculation record of an agent's score",
  "A history row for each change of the agent's score",
  'The penalty shown on a violation row',
  'The impact shown on a capability report',
  'A copy of the score on a verification event',
  "The tool server's score",
  "A calculation of a tool server's score",
  "A calculation record of a tool server's score",
  "A history row for each change of a tool server's score",
  "A copy of both parties' scores on an agent-to-agent task",
  'The score one agent holds about a peer',
  'The composite score of an agent in agent-to-agent tasks',
  "The attester's score copied on an attestation",
  'A minimum for agent-to-agent calls, set by an organisation',
  'A minimum on a capability definition',
  'A minimum and an attenuation on a delegation',
  'The effective trust of a delegation',
  'A minimum for tool servers, set in a policy',
  'The trust level of a credential',
  'A limit fixed in the code',
  'Stored values rewritten once by a migration',
  // a way a value is served
  'A route of the server',
  'A webhook',
  'A metric',
  'A signed credential',
  // an area of the repository, in the table of every line the search finds
  'Backend, migrations',
  'Backend, repositories',
  'Backend, application services',
  'Backend, domain types',
  'Backend, handlers and middleware',
  'Backend, other infrastructure',
  'Backend, commands',
  'Backend, other',
  'Python SDK',
  'TypeScript SDK',
  'Java SDK',
  'Web application',
]);

/**
 * Where a citation of the section stands beside something other than a label
 * and lines, one line of text for each fault.
 */
export function placementFaults(section: { start: number; lines: string[] }): string[] {
  const faults: string[] = [];
  const rows = new Map(tableRows(section).map((r) => [r.pageLine, r]));
  let fenced = false;
  section.lines.forEach((line, offset) => {
    if (/^ {0,3}(`{3,}|~{3,})/.test(line)) {
      fenced = !fenced;
      return;
    }
    if (fenced) return;
    const spans = [...line.matchAll(/`([^`]+)`/g)].map((m) => m[1]);
    if (!spans.some(isCitation)) return;
    const where = `${PAGE}:${section.start + offset}`;
    const row = rows.get(section.start + offset);
    if (!row) {
      faults.push(`${where}: a citation stands outside a table of places, beside a sentence`);
    } else if (row.cells.length !== 2) {
      faults.push(`${where}: a row that cites lines has ${row.cells.length} cells, not a label and lines`);
    } else if (!LABELS.has(row.cells[0])) {
      faults.push(`${where}: a row that cites lines starts with "${row.cells[0]}", which is not a label of the census`);
    } else if (!/^[\s,]*$/.test(row.cells[1].replace(/`([^`]+)`/g, (all, span: string) => (isCitation(span) ? '' : all)))) {
      faults.push(`${where}: a row that cites lines holds text beside them`);
    }
  });
  return faults;
}

/**
 * What is wrong with the table of the listed behaviours (header `behaviour`,
 * `found`): each row says confirmed or not found and nothing else. No file, no
 * line and no figure stands in it.
 */
export function behaviourFaults(section: { start: number; lines: string[] }): string[] {
  const rows = tableRows(section).filter((r) => r.header[0]?.toLowerCase() === 'behaviour');
  if (rows.length === 0) return [`${PAGE}: the section has no table of the listed behaviours`];
  const faults: string[] = [];
  for (const r of rows) {
    const where = `${PAGE}:${r.pageLine}`;
    if (r.header.length !== 2 || r.cells.length !== 2) {
      faults.push(`${where}: a behaviour has ${r.cells.length} cells, not the behaviour and whether it was found`);
      continue;
    }
    if (r.cells[1] !== 'confirmed' && r.cells[1] !== 'not found') {
      faults.push(`${where}: a behaviour is marked "${r.cells[1]}", not confirmed or not found`);
    }
    if (r.text.includes('`')) faults.push(`${where}: a behaviour names a file, a line or a name of the code`);
    if (/\d/.test(r.text)) faults.push(`${where}: a behaviour holds a figure`);
  }
  return faults;
}

/** The lines of `markdown` outside its "Today" section that hold a citation. */
export function citationsOutsideTheSection(markdown: string): string[] {
  const lines = markdown.split(/\r?\n/);
  const section = todaySection(markdown);
  const faults: string[] = [];
  let fenced = false;
  lines.forEach((line, index) => {
    if (/^ {0,3}(`{3,}|~{3,})/.test(line)) {
      fenced = !fenced;
      return;
    }
    if (fenced) return;
    if (section && index + 1 >= section.start && index + 1 < section.start + section.lines.length) return;
    for (const m of line.matchAll(/`([^`]+)`/g)) {
      if (isCitation(m[1])) faults.push(`${PAGE}:${index + 1}: \`${m[1]}\` is a file and line outside the "Today" section`);
    }
  });
  return faults;
}

/**
 * The pattern of the section's search: the word itself, in any case and inside
 * any name. The code has no one name for a trust value, and a list of names
 * leaves out the ones nobody thought of.
 */
export const SEARCH_PATTERN = 'trust';
/** Where the search looks. */
export const SEARCH_ROOTS: readonly string[] = ['apps/backend', 'sdk', 'apps/web'];
/** Left out of the search's result: test files and test data, mocks, and Markdown, JSON and text files. */
export const LEFT_OUT =
  /(_test\.go(\.disabled)?$|\.(test|spec)\.[cm]?[jt]sx?$|(^|\/)(tests?|__tests__|testdata|__mocks__|mocks?)\/|(^|\/)test_[^/]*$|(^|\/)conftest\.py$|mock|\.(md|json|txt)$)/i;

/** The search as the page prints it. */
export function searchCommand(commit: string): string {
  return `git grep -n -I -i -E '${SEARCH_PATTERN}' ${commit} -- ${SEARCH_ROOTS.join(' ')}`;
}

/** The order of the census: by path, then by line. */
function byPlace(a: string, b: string): number {
  const [pa, la] = [a.slice(0, a.lastIndexOf(':')), Number(a.slice(a.lastIndexOf(':') + 1))];
  const [pb, lb] = [b.slice(0, b.lastIndexOf(':')), Number(b.slice(b.lastIndexOf(':') + 1))];
  if (pa !== pb) return pa < pb ? -1 : 1;
  return la - lb;
}

/** `places` without repeats, in the order of the census. */
export function inOrder(places: Iterable<string>): string[] {
  return [...new Set(places)].sort(byPlace);
}

/** The digest of a list of places in the order of the census. */
export function digestOf(places: readonly string[]): string {
  return createHash('sha256').update(places.join('\n') + '\n').digest('hex');
}

/** Every line the search finds at `commit`, as `path:line`, without the files that are left out. */
function searchAt(commit: string): string[] {
  const out = execFileSync('git', ['grep', '-n', '-I', '-i', '-E', SEARCH_PATTERN, commit, '--', ...SEARCH_ROOTS], {
    cwd: REPO_ROOT,
    maxBuffer: 256 * 1024 * 1024,
  }).toString('utf8');
  const found: string[] = [];
  for (const line of out.split('\n')) {
    const m = /^[0-9a-f]{40}:([^:]+):(\d+):/.exec(line);
    if (m && !LEFT_OUT.test(m[1])) found.push(`${m[1]}:${m[2]}`);
  }
  return inOrder(found);
}

/** The files outside the search's roots that hold the word at `commit`: how many, and how many of them are Markdown, JSON or text. */
function outsideTheRoots(commit: string): { files: number; text: number } {
  const out = execFileSync(
    'git',
    ['grep', '-l', '-I', '-i', '-E', SEARCH_PATTERN, commit, '--', '.', ...SEARCH_ROOTS.map((r) => `:!${r}`)],
    { cwd: REPO_ROOT, maxBuffer: 64 * 1024 * 1024 },
  ).toString('utf8');
  const paths = out.split('\n').filter((l) => l !== '');
  return { files: paths.length, text: paths.filter((p) => /\.(md|json|txt)$/i.test(p)).length };
}

/** The places cited in the table of every line the search finds: the table whose header starts with `area`. */
export function censusPlaces(section: { start: number; lines: string[] }): string[] {
  const places: string[] = [];
  for (const row of tableRows(section)) {
    if (row.header[0]?.toLowerCase() !== 'area') continue;
    let current: string | null = null;
    for (const m of row.text.matchAll(/`([^`]+)`/g)) {
      const full = FULL.exec(m[1]);
      if (full) {
        current = full[1];
        places.push(`${current}:${Number(full[2])}`);
        continue;
      }
      const short = SHORT.exec(m[1]);
      if (short && current) places.push(`${current}:${Number(short[1])}`);
    }
  }
  return inOrder(places);
}

/**
 * How the census differs from what the search finds, one line of text for each
 * place, the first `limit` of each kind and a count of the rest.
 */
export function censusFaults(census: readonly string[], found: readonly string[], limit = 20): string[] {
  const cited = new Set(census);
  const real = new Set(found);
  const missing = found.filter((p) => !cited.has(p));
  const extra = census.filter((p) => !real.has(p));
  const faults: string[] = [];
  for (const p of missing.slice(0, limit)) faults.push(`${p} names a trust value at the commit and is not in the census`);
  if (missing.length > limit) faults.push(`and ${missing.length - limit} more that the census leaves out`);
  for (const p of extra.slice(0, limit)) faults.push(`${p} is in the census and the search does not find it at the commit`);
  if (extra.length > limit) faults.push(`and ${extra.length - limit} more that the search does not find`);
  return faults;
}

/** What the search finds at the commit: how many places, and their digest. */
const RECORDED_SEARCH = {
  places: 4220,
  sha256: '6f36e7389895184c8401f58d5e7e547a5871ee57f8f18bc8c1b98e945e9db43d',
};

/** A place picked out by reading the code: the table it stands in (the first cell of its header), its row's label and the place. */
export interface Picked {
  pageLine: number;
  table: string;
  label: string;
  place: string;
}

/** The table of section 2.3: its lines are comparisons, or limits the code fixes. */
export const COMPARED = 'compared value';
/** The label of the rows of that table whose lines fix a number. */
export const LIMIT_LABEL = 'A limit fixed in the code';
/** How many lines after a picked line may hold the word, when the picked line opens a statement or is a helper. */
export const AHEAD = 10;

/** The places of every table of the section but the census and the listed behaviours, in the order they are written. */
export function pickedPlaces(section: { start: number; lines: string[] }): Picked[] {
  const picked: Picked[] = [];
  for (const row of tableRows(section)) {
    const table = row.header[0]?.toLowerCase() ?? '';
    if (table === 'area' || table === 'behaviour') continue;
    let current: string | null = null;
    for (const m of row.text.matchAll(/`([^`]+)`/g)) {
      const full = FULL.exec(m[1]);
      const short = full ? null : SHORT.exec(m[1]);
      if (full) current = full[1];
      const line = full ? Number(full[2]) : short ? Number(short[1]) : null;
      if (line !== null && current) picked.push({ pageLine: row.pageLine, table, label: row.cells[0], place: `${current}:${line}` });
    }
  }
  return picked;
}

/** Whether a line of a source file is a comment or holds nothing. */
export function isCommentOrEmpty(text: string): boolean {
  const t = text.trim();
  return t === '' || /^(\/\/|--|#|\/\*|\*\/|\*(\s|$)|<!--)/.test(t);
}

/** A line without the comment at its end. */
function withoutTrailingComment(text: string): string {
  return text.replace(/\s(\/\/|--)\s.*$/, '');
}

/** Whether a line holds a comparison sign that is not part of an assignment, an arrow or a channel. */
export function holdsComparison(text: string): boolean {
  return /<=|>=|==|!=|<|>/.test(withoutTrailingComment(text).replace(/:=|->|<-|=>/g, ''));
}

/** Whether a line sets a name to a number written in the code. */
export function fixesANumber(text: string): boolean {
  return /=\s*-?\d/.test(withoutTrailingComment(text));
}

/**
 * What is wrong with the picked places, one line of text for each fault.
 * `textOf` gives a line of a file at the commit and the lines after it, or null
 * when the commit holds no such line (citationFaults names that case).
 *
 * A picked line is code, never a comment: a comment says what the code does and
 * is not the place where it does it. The word the section searches for stands on
 * the line or within AHEAD lines after it, since a line may open a statement
 * that names the value further on. A line of the table of comparisons holds a
 * comparison sign, or fixes a number when its row is the row of fixed limits.
 */
export function pickedFaults(picked: readonly Picked[], textOf: (place: string, ahead: number) => string[] | null): string[] {
  const faults: string[] = [];
  const word = new RegExp(SEARCH_PATTERN, 'i');
  for (const p of picked) {
    const text = textOf(p.place, AHEAD);
    if (text === null) continue;
    const where = `${PAGE}:${p.pageLine}: ${p.place}`;
    if (isCommentOrEmpty(text[0])) {
      faults.push(`${where} is a comment or an empty line at the commit, not code`);
      continue;
    }
    if (!text.some((l) => word.test(l))) {
      faults.push(`${where}: the word of the search is not on the line or within ${AHEAD} lines after it`);
    }
    if (p.table !== COMPARED) continue;
    if (p.label === LIMIT_LABEL ? !fixesANumber(text[0]) && !holdsComparison(text[0]) : !holdsComparison(text[0])) {
      faults.push(`${where} is cited as a comparison and holds none`);
    }
  }
  return faults;
}

/** One row of the build order. */
export interface BuildRow {
  pageLine: number;
  step: number;
  what: string;
  files: string;
  needs: number[];
  waits: string;
}

/** The rows of the build order: the table whose header is step, what, files, its test, needs, waits. */
export function buildRows(markdown: string): BuildRow[] {
  const all = tableRows({ start: 1, lines: markdown.split(/\r?\n/) });
  return all
    .filter((r) => r.header.join('|').toLowerCase() === 'step|what|files|its test|needs|waits' && r.cells.length === 6)
    .map((r) => ({
      pageLine: r.pageLine,
      step: Number(r.cells[0]),
      what: r.cells[1],
      files: r.cells[2],
      needs: [...r.cells[4].matchAll(/\d+/g)].map((m) => Number(m[0])),
      waits: r.cells[5],
    }));
}

/** One row of the table of the fields the model adds. */
export interface DataRow {
  pageLine: number;
  field: string;
  personal: string;
  kept: string;
  addedBy: number[] | null;
}

/** The rows of the Data table: the table whose header starts with `field`. A row with no `added by` cell has addedBy null. */
export function dataRows(markdown: string): DataRow[] {
  const all = tableRows({ start: 1, lines: markdown.split(/\r?\n/) });
  return all
    .filter((r) => r.header[0]?.toLowerCase() === 'field')
    .map((r) => {
      const at = r.header.findIndex((h) => h.toLowerCase() === 'added by');
      const cell = at >= 0 ? (r.cells[at] ?? '') : null;
      return {
        pageLine: r.pageLine,
        field: r.cells[0],
        personal: r.cells[1] ?? '',
        kept: r.cells[2] ?? '',
        addedBy: cell === null ? null : [...cell.matchAll(/\d+/g)].map((m) => Number(m[0])),
      };
    });
}

/** Whether a build-order row adds a table: its files hold a new migration. */
export function addsATable(row: BuildRow): boolean {
  return /apps\/backend\/migrations\/\S+\.sql \(NEW\)/.test(row.files);
}

/** The numbers a sentence of the form "Rows 5, 9 and 12 <tail>" lists, or null when the page has no such sentence. */
export function rowsSaid(markdown: string, tail: string): number[] | null {
  const m = new RegExp(`Rows? ([0-9][0-9, and]*) ${tail}`).exec(markdown);
  return m ? [...m[1].matchAll(/\d+/g)].map((n) => Number(n[0])) : null;
}

/**
 * Where the build order does not deliver what the Data table says the model
 * stores, one line of text for each fault.
 *
 * Every field names the row that adds it. A field that is or can be personal
 * data is added only by a row that waits for a person's decision. A field kept
 * in the organisation's database is added by a row that holds a new migration.
 * A row that changes an SDK's client names the handler and the routes that
 * receive the call. The sentences that count rows say what the table holds.
 */
export function deliveryFaults(markdown: string): string[] {
  const faults: string[] = [];
  const build = buildRows(markdown);
  const data = dataRows(markdown);
  if (build.length === 0) return [`${PAGE}: the page has no build-order table`];
  if (data.length === 0) return [`${PAGE}: the page has no table of the fields the model adds`];
  const byStep = new Map(build.map((b) => [b.step, b]));
  for (const d of data) {
    const where = `${PAGE}:${d.pageLine}: "${d.field}"`;
    if (d.addedBy === null || d.addedBy.length === 0) {
      faults.push(`${where} names no row of the build order that adds it`);
      continue;
    }
    const kind = /^(No|Yes|Can be)\b/.exec(d.personal)?.[1];
    if (!kind) faults.push(`${where}: whether it is personal data starts with "${d.personal.slice(0, 20)}", not No, Yes or Can be`);
    const inDatabase = /organisation's database|with the evidence/i.test(d.kept);
    for (const step of d.addedBy) {
      const row = byStep.get(step);
      if (!row) {
        faults.push(`${where} is added by row ${step}, which the build order does not hold`);
        continue;
      }
      if (kind !== 'No' && row.waits === '') {
        faults.push(`${where} is or can be personal data, and row ${step}, which adds it, waits for no decision`);
      }
      if (inDatabase && !addsATable(row)) {
        faults.push(`${where} is kept in the organisation's database, and row ${step}, which adds it, holds no new migration`);
      }
    }
  }
  for (const b of build) {
    const where = `${PAGE}:${b.pageLine}: row ${b.step}`;
    for (const n of b.needs) if (!byStep.has(n)) faults.push(`${where} needs row ${n}, which the build order does not hold`);
    const sdkClient = /sdk\/(python\/aim_sdk\/client\.py|typescript\/src\/client\/|java\/src\/main\/)/.test(b.files);
    const received = /apps\/backend\/internal\/interfaces\/http\/handlers\//.test(b.files) && b.files.includes('apps/backend/cmd/server/main.go');
    if (sdkClient && !received) faults.push(`${where} changes an SDK's client and names no handler and no route that receive the call`);
  }
  if (/only new table/.test(markdown)) faults.push(`${PAGE}: a sentence says one row adds the only new table`);
  const tables = build.filter(addsATable).map((b) => b.step);
  const saidTables = rowsSaid(markdown, 'each add a table');
  if (JSON.stringify(saidTables) !== JSON.stringify(tables)) {
    faults.push(`${PAGE}: rows ${tables.join(', ')} hold a new migration, and the page says ${saidTables ? saidTables.join(', ') : 'nothing'} each add a table`);
  }
  const free = build.filter((b) => b.needs.length === 0 && b.waits === '').map((b) => b.step);
  const saidFree = rowsSaid(markdown, 'need no other row and wait on no question');
  if (JSON.stringify(saidFree) !== JSON.stringify(free)) {
    faults.push(`${PAGE}: rows ${free.join(', ')} need no row and wait on nothing, and the page says ${saidFree ? saidFree.join(', ') : 'nothing'} are free to start`);
  }
  return faults;
}

/** Every row that `row` needs, directly or through other rows. */
export function neededBy(row: BuildRow, byStep: ReadonlyMap<number, BuildRow>): Set<number> {
  const seen = new Set<number>();
  const walk = (step: number): void => {
    for (const n of byStep.get(step)?.needs ?? []) {
      if (seen.has(n)) continue;
      seen.add(n);
      walk(n);
    }
  };
  walk(row.step);
  return seen;
}

/**
 * The kinds of row the order is held to. A row is of a kind by what its `what`
 * cell says, and the row of the trace by its files cell, which names work this
 * page does not change.
 */
export const KINDS: ReadonlyArray<{ kind: string; says: string; is: (r: BuildRow) => boolean }> = [
  { kind: 'writes', says: 'writes evidence', is: (r) => /\bwrites evidence\b/i.test(r.what) },
  { kind: 'arrives', says: 'says the cause link arrives', is: (r) => /\bcause link arrives\b/i.test(r.what) },
  { kind: 'trace', says: 'stands for the trace that gives the cause link', is: (r) => /^\(the trace\b/i.test(r.files) },
  { kind: 'measures', says: "computes the answer beside today's number", is: (r) => /\bbeside today's number\b/i.test(r.what) },
  { kind: 'stops', says: "stops the step subtracted from the agent's number", is: (r) => /\bsubtracted\b[^.]*\bstops\b/i.test(r.what) },
  { kind: 'derives', says: 'makes the stored number a figure derived from the answer', is: (r) => /\bfigure derived from the answer\b/i.test(r.what) },
  { kind: 'reads', says: 'has a decision read the answer', is: (r) => /\b(read|moves? to) the answer\b/i.test(r.what) },
  { kind: 'serves', says: 'serves the answer', is: (r) => /\banswer is served\b/i.test(r.what) },
];

/** The sentence of the page that names the rows where a decision reads the answer. */
export const READS_SENTENCE = 'are where a decision moves from the stored number to the answer';

/**
 * Where the order of the build rows would switch off what the server does
 * today before its replacement is in force, one line of text for each fault.
 *
 * The order is the `needs` column: a row is started when every row it needs is
 * done, so no row needs itself. A violation lowers the agent's stored number
 * by a step today, and limits read that number. So the step stops only in the
 * row where the number becomes a figure derived from the answer, and that row
 * needs every other row where a decision reads the answer. Evidence with no
 * cause link is refused, so a row that writes evidence needs the row where the
 * cause link arrives, and that row needs the row of the trace that gives it.
 * The model is measured over evidence before anything relies on it, so the row
 * that measures needs a row that writes evidence, and every row that serves the
 * answer or has a decision read it needs the row that measures.
 */
export function orderFaults(markdown: string): string[] {
  const build = buildRows(markdown);
  if (build.length === 0) return [`${PAGE}: the page has no build-order table`];
  const faults: string[] = [];
  const byStep = new Map(build.map((b) => [b.step, b]));
  const needed = new Map(build.map((b) => [b.step, neededBy(b, byStep)]));
  const at = (b: BuildRow): string => `${PAGE}:${b.pageLine}: row ${b.step}`;
  const needsOne = (b: BuildRow, rows: readonly BuildRow[]): boolean => rows.some((r) => needed.get(b.step)!.has(r.step));
  for (const b of build) {
    if (needed.get(b.step)!.has(b.step)) faults.push(`${at(b)} needs itself, directly or through other rows`);
  }
  const rowsOf = new Map(KINDS.map((k) => [k.kind, build.filter(k.is)]));
  for (const k of KINDS) {
    if (rowsOf.get(k.kind)!.length === 0) faults.push(`${PAGE}: no row of the build order ${k.says}`);
  }
  const [writes, arrives, trace, measures, stops, derives, reads, serves] = KINDS.map((k) => rowsOf.get(k.kind)!);
  for (const s of stops) {
    if (!derives.includes(s)) {
      faults.push(`${at(s)} stops the step subtracted from the agent's number, and the number is not derived from the answer in that row`);
    }
    for (const r of reads) {
      if (r !== s && !needed.get(s.step)!.has(r.step)) {
        faults.push(`${at(s)} stops the step subtracted from the agent's number, and does not need row ${r.step}, where a decision reads the answer`);
      }
    }
  }
  for (const w of writes) {
    if (!needsOne(w, arrives)) faults.push(`${at(w)} writes evidence, and needs no row where the cause link arrives`);
  }
  for (const a of arrives) {
    if (!needsOne(a, trace)) faults.push(`${at(a)} takes the cause link, and needs no row of the trace that gives it`);
  }
  for (const m of measures) {
    if (!needsOne(m, writes)) faults.push(`${at(m)} measures the answer, and needs no row that writes evidence`);
  }
  for (const r of reads) {
    if (!needsOne(r, measures)) faults.push(`${at(r)} has a decision read the answer, and needs no row that measures the answer first`);
  }
  for (const v of serves) {
    if (!needsOne(v, measures)) faults.push(`${at(v)} serves the answer, and needs no row that measures the answer first`);
  }
  const said = rowsSaid(markdown, READS_SENTENCE);
  const moving = reads.map((r) => r.step);
  if (JSON.stringify(said) !== JSON.stringify(moving)) {
    faults.push(`${PAGE}: a decision reads the answer in rows ${moving.join(', ')}, and the page says ${said ? said.join(', ') : 'nothing'} ${READS_SENTENCE}`);
  }
  return faults;
}

/**
 * The places picked out in sections 2.1 to 2.4, as the page held them when they
 * were last read against the commit: how many, and their digest. A clone that
 * does not hold the commit cannot read a line as it was, and holds the page to
 * this record.
 */
const RECORDED_PICKED = {
  places: 276,
  sha256: 'afbc8a88f61c37b4b3b1841f9c7d855e11b029e2a40037749e519023dfed3cad',
};

describe('the citations of the "Today" section of docs/design/trust.md', () => {
  const sample = [
    '# Sample',
    '',
    '## 2. Today',
    '',
    'Checked at `0123456789abcdef0123456789abcdef01234567`. The test is `docs/tests/sample.test.ts`.',
    '',
    '| what | where |',
    '| --- | --- |',
    '| a column | `docs/a.sql:3`, and its check `:5` |',
    '| a file that was never there | `docs/gone.go:1` |',
    '',
    '```bash',
    'git grep -n x -- `docs/in-a-fence.go:99`',
    '```',
    '',
    '### 2.1 A part of it',
    '',
    'The last line of the file is `docs/a.sql:5`. One past it is `:6`.',
    '',
    '## 3. After',
    '',
    'Outside the section: `docs/a.sql:400`.',
  ].join('\n');
  const sampleLines = (path: string): number | null => (path === 'docs/a.sql' ? 5 : null);

  it('reads the section, its commit and its citations, short ones included', () => {
    const section = todaySection(sample)!;
    expect(section.start).toBe(3);
    expect(citedCommits(section)).toEqual(['0123456789abcdef0123456789abcdef01234567']);
    expect(citations(section).map((c) => `${c.pageLine} ${c.path}:${c.line}`)).toEqual([
      '9 docs/a.sql:3',
      '9 docs/a.sql:5',
      '10 docs/gone.go:1',
      '18 docs/a.sql:5',
      '18 docs/a.sql:6',
    ]);
  });

  it('planted fault: a cited line past the end of its file fails, and so does a file the commit does not hold', () => {
    const faults = citationFaults(citations(todaySection(sample)!), sampleLines);
    expect(faults).toEqual([
      `${PAGE}:10: \`docs/gone.go:1\`: docs/gone.go does not exist at the commit`,
      `${PAGE}:18: \`:6\`: line 6 is past the end of docs/a.sql, which has 5 line(s) at the commit`,
    ]);
    const orphan = citations(todaySection('## Today\n\nSee `:7`.')!);
    expect(citationFaults(orphan, sampleLines)).toEqual([
      `${PAGE}:3: \`:7\` names no file: no citation with a path stands before it`,
    ]);
    const zero = citations(todaySection('## Today\n\nSee `docs/a.sql:0`.')!);
    expect(citationFaults(zero, sampleLines)).toHaveLength(1);
  });

  const section = todaySection(readFileSync(join(REPO_ROOT, PAGE), 'utf8'));
  const commits = section ? citedCommits(section) : [];
  const cited = section ? citations(section) : [];
  const citedPaths = [...new Set(cited.map((c) => c.path).filter((p): p is string => p !== null))].sort();
  const commit = commits[0] ?? '';
  const fromGit = commits.length === 1 && holdsCommit(commit) ? lineCountsAt(commit, citedPaths) : null;
  const lineCountOf = (path: string): number | null =>
    fromGit ? (fromGit.get(path) ?? null) : (LINES_AT_COMMIT[path] ?? null);

  it('the page has the section, and the section names one commit', () => {
    expect(section, `${PAGE} has no "Today" section`).not.toBeNull();
    expect(commits, 'the section names one commit, as 40 hexadecimal digits in a code span').toHaveLength(1);
    expect(cited.length).toBeGreaterThan(0);
  });

  it('every file and line the section cites exists at the commit it names', () => {
    if (!fromGit) {
      console.warn(`this clone does not hold ${commit}: the citations are held to the recorded line counts`);
    }
    const faults = citationFaults(cited, lineCountOf);
    expect(faults, faults.join('\n')).toEqual([]);
  });

  it('planted fault on the page itself: one citation moved past the end of its file is the one reported', () => {
    const victim = cited.find((c) => c.path !== null && lineCountOf(c.path) !== null)!;
    expect(victim).toBeDefined();
    const count = lineCountOf(victim.path!)!;
    const planted = cited.map((c) => (c === victim ? { ...c, line: count + 1 } : c));
    expect(citationFaults(planted, lineCountOf)).toEqual([
      `${PAGE}:${victim.pageLine}: \`${victim.written}\`: line ${count + 1} is past the end of ${victim.path}, which has ${count} line(s) at the commit`,
    ]);
  });

  it('the recorded line counts are the ones the commit holds, for the cited files and no others', () => {
    const recorded = Object.keys(LINES_AT_COMMIT).sort();
    const notCited = recorded.filter((p) => !citedPaths.includes(p));
    expect(notCited, `no longer cited; remove from LINES_AT_COMMIT:\n${notCited.join('\n')}`).toEqual([]);
    const notRecorded = citedPaths.filter((p) => !(p in LINES_AT_COMMIT));
    expect(notRecorded, `cited but not in LINES_AT_COMMIT:\n${notRecorded.join('\n')}`).toEqual([]);
    if (!fromGit) return; // a clone without the commit has nothing to hold the record to
    const wrong = recorded
      .filter((p) => fromGit.get(p) !== LINES_AT_COMMIT[p])
      .map((p) => `${p}: recorded ${LINES_AT_COMMIT[p]}, the commit has ${fromGit.get(p) ?? 'no such file'}`);
    expect(wrong, wrong.join('\n')).toEqual([]);
  });

  // The page names the weaknesses of the code by class only. The tests below
  // hold the form that keeps a class apart from the place that would show it.

  const placed = [
    '## 2. Today',
    '',
    'Checked at `0123456789abcdef0123456789abcdef01234567`. A sentence may name a file: `docs/a.sql`.',
    '',
    '| value written | lines |',
    '| --- | --- |',
    "| The agent's score | `docs/a.sql:3`, `:5` |",
    "| The agent's score | `docs/a.sql:4`, with a sentence beside it |",
    '| A label that is not in the list | `docs/a.sql:2` |',
    "| The agent's score | `docs/a.sql:1` | a note |",
    '',
    'A sentence with a line: `docs/a.sql:5`.',
    '',
    '| area | lines |',
    '| --- | --- |',
    '| Backend, migrations | `docs/a.sql:1`, `:3`, `:9` |',
    '',
    '| behaviour | found |',
    '| --- | --- |',
    '| One number is stored for each agent. | confirmed |',
    '| A second number is kept. | not found |',
    '| A sample that holds the figure 42. | confirmed |',
    '| A sample that names `docs/a.sql:3`. | confirmed |',
    '| A sample with another mark. | probably |',
    '',
    '## 3. After',
    '',
    'The class is named here, and `docs/a.sql:3` beside it.',
  ].join('\n');

  it('planted fault: a citation beside a sentence, an unknown label or a note fails; a label and lines pass', () => {
    expect(placementFaults(todaySection(placed)!)).toEqual([
      `${PAGE}:8: a row that cites lines holds text beside them`,
      `${PAGE}:9: a row that cites lines starts with "A label that is not in the list", which is not a label of the census`,
      `${PAGE}:10: a row that cites lines has 3 cells, not a label and lines`,
      `${PAGE}:12: a citation stands outside a table of places, beside a sentence`,
      `${PAGE}:23: a row that cites lines starts with "A sample that names \`docs/a.sql:3\`.", which is not a label of the census`,
    ]);
  });

  it('planted fault: a listed behaviour with a figure, a file and line, or another mark fails', () => {
    expect(behaviourFaults(todaySection(placed)!)).toEqual([
      `${PAGE}:22: a behaviour holds a figure`,
      `${PAGE}:23: a behaviour names a file, a line or a name of the code`,
      `${PAGE}:23: a behaviour holds a figure`,
      `${PAGE}:24: a behaviour is marked "probably", not confirmed or not found`,
    ]);
    expect(behaviourFaults(todaySection('## Today\n\nNo table.')!)).toHaveLength(1);
  });

  it('planted fault: a file and line outside the section fails', () => {
    expect(citationsOutsideTheSection(placed)).toEqual([
      `${PAGE}:28: \`docs/a.sql:3\` is a file and line outside the "Today" section`,
    ]);
  });

  it('planted fault: a line the search finds and the census leaves out fails by name, and so does one it does not find', () => {
    const census = censusPlaces(todaySection(placed)!);
    expect(census).toEqual(['docs/a.sql:1', 'docs/a.sql:3', 'docs/a.sql:9']);
    expect(censusFaults(census, ['docs/a.sql:1', 'docs/a.sql:3', 'docs/b.py:575'])).toEqual([
      'docs/b.py:575 names a trust value at the commit and is not in the census',
      'docs/a.sql:9 is in the census and the search does not find it at the commit',
    ]);
    expect(censusFaults(census, census)).toEqual([]);
    expect(digestOf(census)).not.toBe(digestOf(census.slice(1)));
    expect(LEFT_OUT.test('apps/backend/internal/application/agent_service_test.go')).toBe(true);
    expect(LEFT_OUT.test('apps/backend/internal/application/agent_service.go')).toBe(false);
  });

  const markdown = readFileSync(join(REPO_ROOT, PAGE), 'utf8');
  const census = section ? censusPlaces(section) : [];
  const found = commits.length === 1 && holdsCommit(commit) ? searchAt(commit) : null;

  it('a file and line of the section stands only in a row of a label and lines, never beside a sentence', () => {
    const faults = placementFaults(section!);
    expect(faults, faults.join('\n')).toEqual([]);
  });

  it('each listed behaviour is marked confirmed or not found, with no file, no line and no figure', () => {
    const faults = behaviourFaults(section!);
    expect(faults, faults.join('\n')).toEqual([]);
  });

  it('outside the section the page cites no file and line', () => {
    const faults = citationsOutsideTheSection(markdown);
    expect(faults, faults.join('\n')).toEqual([]);
  });

  it('the section prints the search this test runs, and the count of what it finds', () => {
    expect(section!.lines).toContain(searchCommand(commit));
    const files = new Set(census.map((p) => p.slice(0, p.lastIndexOf(':')))).size;
    expect(section!.lines).toContain(
      `Left out of the result: test files and test data, mocks, and Markdown, JSON and text files. What is left is ${census.length.toLocaleString('en-US')} lines in ${files} files.`,
    );
  });

  it('the census holds every line the search finds at the commit, and no other', () => {
    expect(census.length).toBeGreaterThan(0);
    if (!found) {
      // A clone without the commit cannot run the search there: the census is held to the record.
      expect(census.length).toBe(RECORDED_SEARCH.places);
      expect(digestOf(census)).toBe(RECORDED_SEARCH.sha256);
      return;
    }
    const faults = censusFaults(census, found);
    expect(faults, faults.join('\n')).toEqual([]);
    expect({ places: found.length, sha256: digestOf(found) }, 'mend RECORDED_SEARCH to what the commit holds').toEqual(
      RECORDED_SEARCH,
    );
  });

  it('the section says how many files outside the search hold the word, and the count is the one the commit gives', () => {
    const said = /Outside them the word stands in (\d+) more files at the commit, (\d+) of them Markdown, JSON or text\. The other (\d+) are/.exec(
      section!.lines.join('\n'),
    );
    expect(said, 'the section does not say what the search leaves outside its roots').not.toBeNull();
    const [files, text, other] = [Number(said![1]), Number(said![2]), Number(said![3])];
    expect(files - text).toBe(other);
    if (!found) return; // a clone without the commit cannot count there
    expect({ files, text }).toEqual(outsideTheRoots(commit));
  });

  it('two reads the first census left out are in it', () => {
    expect(census).toContain('sdk/python/aim_sdk/a2a.py:575');
    expect(census).toContain('sdk/python/aim_sdk/a2a.py:631');
  });

  // The cases a second reading of the page found. Each is held here so that it cannot come back.

  const sourceSample: Record<string, string[]> = {
    'docs/chain.go': [
      '// The trust starts at the root. Every delegation multiplies it by its factor.', // 1
      'func verify(trust, floor float64) string {', // 2
      '\tif trust < floor {', // 3
      '\t\treturn "below the floor"', // 4
      '\t}', // 5
      '\treturn ""', // 6
      '}', // 7
      '', // 8
      'const lowestTrust = 0.3', // 9
      'func inRange(v float64) bool {', // 10
      '\treturn v >= 0 && v <= 1', // 11
      '}', // 12
      ...Array.from({ length: 12 }, () => '\tother()'), // 13 to 24
      '\tif n > 3 {', // 25
    ],
  };
  const sampleTextOf = (place: string, ahead: number): string[] | null => {
    const path = place.slice(0, place.lastIndexOf(':'));
    const line = Number(place.slice(place.lastIndexOf(':') + 1));
    const lines = sourceSample[path];
    return lines && line >= 1 && line <= lines.length ? lines.slice(line - 1, line + ahead) : null;
  };

  it('planted fault: a picked line that is a comment, that holds no comparison, or that stands far from the word fails', () => {
    const pickedSample = [
      '## 2. Today',
      '',
      '| compared value | lines |',
      '| --- | --- |',
      "| The agent's score | `docs/chain.go:1`, `:3`, `:2`, `:25` |",
      '| A limit fixed in the code | `docs/chain.go:9`, `:8` |',
      '',
      '| written value | lines |',
      '| --- | --- |',
      "| The agent's score | `docs/chain.go:2`, `:10` |",
      '',
      '| area | lines |',
      '| --- | --- |',
      '| Backend, migrations | `docs/chain.go:1` |',
    ].join('\n');
    const picked = pickedPlaces(todaySection(pickedSample)!);
    expect(picked.map((p) => `${p.table}|${p.place}`)).toEqual([
      'compared value|docs/chain.go:1',
      'compared value|docs/chain.go:3',
      'compared value|docs/chain.go:2',
      'compared value|docs/chain.go:25',
      'compared value|docs/chain.go:9',
      'compared value|docs/chain.go:8',
      'written value|docs/chain.go:2',
      'written value|docs/chain.go:10',
    ]);
    expect(pickedFaults(picked, sampleTextOf)).toEqual([
      `${PAGE}:5: docs/chain.go:1 is a comment or an empty line at the commit, not code`,
      `${PAGE}:5: docs/chain.go:2 is cited as a comparison and holds none`,
      `${PAGE}:5: docs/chain.go:25: the word of the search is not on the line or within ${AHEAD} lines after it`,
      `${PAGE}:6: docs/chain.go:8 is a comment or an empty line at the commit, not code`,
      `${PAGE}:10: docs/chain.go:10: the word of the search is not on the line or within ${AHEAD} lines after it`,
    ]);
    expect(isCommentOrEmpty('  -- a note in SQL')).toBe(true);
    expect(isCommentOrEmpty('   * a line of a block comment')).toBe(true);
    expect(isCommentOrEmpty('  *score = 1')).toBe(false);
    expect(holdsComparison('score := limit // 0.5 < 1')).toBe(false);
    expect(holdsComparison('ch <- score')).toBe(false);
    expect(fixesANumber('lowest := 0.4')).toBe(true);
  });

  const picked = section ? pickedPlaces(section) : [];
  const pickedPaths = [...new Set(picked.map((p) => p.place.slice(0, p.place.lastIndexOf(':'))))];
  const held = fromGit ? linesAt(commit, pickedPaths) : null;
  const textOf = (place: string, ahead: number): string[] | null => {
    const lines = held?.get(place.slice(0, place.lastIndexOf(':')));
    const line = Number(place.slice(place.lastIndexOf(':') + 1));
    return lines && line >= 1 && line <= lines.length ? lines.slice(line - 1, line + ahead) : null;
  };

  it('every place picked out in sections 2.1 to 2.4 is code, near the word, and a comparison where it is cited as one', () => {
    expect(picked.length).toBeGreaterThan(0);
    expect(picked.some((p) => p.table === COMPARED), `the section has no table of comparisons (header "${COMPARED}")`).toBe(true);
    const record = { places: picked.length, sha256: digestOf(picked.map((p) => `${p.table}\t${p.label}\t${p.place}`)) };
    if (held) {
      const faults = pickedFaults(picked, textOf);
      expect(faults, faults.join('\n')).toEqual([]);
    }
    // A clone without the commit holds the page to the places that were read against it.
    expect(record, 'mend RECORDED_PICKED in a clone that holds the commit').toEqual(RECORDED_PICKED);
  });

  it('the delegation chain is on the page: its names in the census, its computation and its floor check picked out, its comment not', () => {
    const chain = 'apps/backend/internal/domain/a2a_delegation_chain.go';
    for (const line of [44, 48, 49, 58, 101, 114, 115, 123, 180]) expect(census).toContain(`${chain}:${line}`);
    const places = picked.map((p) => `${p.table}|${p.place}`);
    expect(places).toContain(`written value|${chain}:101`);
    expect(places).toContain(`${COMPARED}|${chain}:180`);
    expect(picked.map((p) => p.place)).not.toContain(`${chain}:70`);
  });

  it('the search is for the word itself, so that no name of a trust value is left to a list', () => {
    const pattern = new RegExp(SEARCH_PATTERN, 'i');
    for (const name of [
      'EffectiveTrust',
      'TrustFloor',
      'TrustAttenuationFactor',
      'trust_attenuation_factor',
      'minDelegatedTrust',
      'clientTrust < minTrust',
      'requiredTrust',
      'avgTrust',
      'trustPercent',
      'trustImpact',
      'if trust < floor {',
    ]) {
      expect(pattern.test(name), `the search does not find "${name}"`).toBe(true);
    }
    expect(section!.lines.join('\n')).not.toMatch(/names one in \w+ ways/);
    expect(section!.lines.join('\n')).not.toMatch(/holds every read/);
  });

  const delivery = [
    '## 8. Data',
    '',
    '| field | personal data | kept | for how long | added by |',
    '| --- | --- | --- | --- | --- |',
    "| Evidence: its subject | No | The organisation's database. | Its life. | row 5 |",
    "| A review: the reviewer | Yes: the reviewer. | The organisation's database. | Audit retention. | row 9 |",
    '| A report: the contributor | Yes: the identity. | The registry, not public. | Until the outcome. | row 18 |',
    '| A field nobody adds | No | The registry. | Kept. | |',
    '',
    '## Build order',
    '',
    '| step | what | files | its test | needs | waits |',
    '| --- | --- | --- | --- | --- | --- |',
    '| 5 | The evidence record. | apps/backend/migrations/NNN_trust_evidence.sql (NEW) | A test. | | |',
    '| 9 | The review record. | apps/backend/internal/domain/trust_review.go (NEW) | A test. | 5 | Who may review? |',
    '| 10 | An agent reports its list. | sdk/python/aim_sdk/client.py | A test. | 5, 30 | A question? |',
    '| 18 | A report gets a receipt. | (the registry\'s repository) | A test. | 5 | |',
    '',
    'Row 5 adds the only new table. Rows 5 and 9 each add a table. Rows 5 and 18 need no other row and wait on no question.',
  ].join('\n');

  it('planted fault: a personal field added by a row that waits for nothing, a stored field with no migration, a client with no route fail', () => {
    expect(deliveryFaults(delivery)).toEqual([
      `${PAGE}:6: "A review: the reviewer" is kept in the organisation's database, and row 9, which adds it, holds no new migration`,
      `${PAGE}:7: "A report: the contributor" is or can be personal data, and row 18, which adds it, waits for no decision`,
      `${PAGE}:8: "A field nobody adds" names no row of the build order that adds it`,
      `${PAGE}:16: row 10 needs row 30, which the build order does not hold`,
      `${PAGE}:16: row 10 changes an SDK's client and names no handler and no route that receive the call`,
      `${PAGE}: a sentence says one row adds the only new table`,
      `${PAGE}: rows 5 hold a new migration, and the page says 5, 9 each add a table`,
      `${PAGE}: rows 5 need no row and wait on nothing, and the page says 5, 18 are free to start`,
    ]);
    expect(deliveryFaults('## Build order\n\nNo table.')).toHaveLength(1);
  });

  it('the build order delivers what the Data section says the model stores, and marks the rows that wait for a person', () => {
    const faults = deliveryFaults(markdown);
    expect(faults, faults.join('\n')).toEqual([]);
  });

  // The order of the rows. Each sample is a build order of a few rows, and the files are any files.

  const orderHead = ['## Build order', '', '| step | what | files | its test | needs | waits |', '| --- | --- | --- | --- | --- | --- |'];
  const stepStopsEarly = [
    ...orderHead,
    '| 5 | The evidence record: one table. | docs/a.sql | A test. | | |',
    "| 6 | Beside today's number: the answer is computed on each verification. Nothing reads the answer. | docs/a.go | A test. | 5 | |",
    "| 7 | A violation writes evidence through attribution. The step subtracted from the agent's number stops. | docs/b.go | A test. | 6 | |",
    '| 8 | Automatic effects read the answer. | docs/c.go | A test. | 7 | |',
    '| 12 | The answer is served with its parts. | docs/f.go | A test. | 5 | |',
    '| 20 | The stored number becomes a figure derived from the answer, then every reader moves to the answer. | docs/d.go | A test. | 8 | |',
    '',
    'Rows 7 and 8 are where a decision moves from the stored number to the answer.',
  ].join('\n');
  const stepStopsLast = [
    ...orderHead,
    '| 5 | The evidence record: one table. | docs/a.sql | A test. | | |',
    "| 6 | Beside today's number: the answer is computed on each verification. Nothing reads the answer. | docs/a.go | A test. | 5, 7 | |",
    "| 7 | A violation writes evidence through attribution, beside the step subtracted from the agent's number. The step stays. | docs/b.go | A test. | 5, 23 | |",
    '| 8 | Automatic effects read the answer. | docs/c.go | A test. | 6 | |',
    '| 12 | The answer is served with its parts. | docs/f.go | A test. | 5, 6 | |',
    '| 20 | The stored number becomes a figure derived from the answer, so the step subtracted from it stops in this row. Then every reader moves to the answer. | docs/d.go | A test. | 8 | |',
    "| 22 | The trace, in its own design: a step carries the cause link. | (the trace's own design) | A test. | | A question? |",
    '| 23 | The cause link arrives with the event. | docs/e.go | A test. | 22 | |',
    '',
    'Rows 8 and 20 are where a decision moves from the stored number to the answer.',
  ].join('\n');

  it('planted fault: a step that stops before a decision reads the answer, evidence with no cause link, a measure over no evidence, an answer served unmeasured fail', () => {
    expect(orderFaults(stepStopsEarly)).toEqual([
      `${PAGE}: no row of the build order says the cause link arrives`,
      `${PAGE}: no row of the build order stands for the trace that gives the cause link`,
      `${PAGE}:7: row 7 stops the step subtracted from the agent's number, and the number is not derived from the answer in that row`,
      `${PAGE}:7: row 7 stops the step subtracted from the agent's number, and does not need row 8, where a decision reads the answer`,
      `${PAGE}:7: row 7 stops the step subtracted from the agent's number, and does not need row 20, where a decision reads the answer`,
      `${PAGE}:7: row 7 writes evidence, and needs no row where the cause link arrives`,
      `${PAGE}:6: row 6 measures the answer, and needs no row that writes evidence`,
      `${PAGE}:9: row 12 serves the answer, and needs no row that measures the answer first`,
      `${PAGE}: a decision reads the answer in rows 8, 20, and the page says 7, 8 ${READS_SENTENCE}`,
    ]);
    expect(orderFaults(stepStopsLast)).toEqual([]);
    expect(orderFaults('## Build order\n\nNo table.')).toHaveLength(1);
  });

  it('planted fault: a row that needs itself, a cause link with no trace, a decision that reads an answer nobody measured fail', () => {
    expect(orderFaults(stepStopsLast.replace('| 5, 23 | |', '| 5, 6, 23 | |'))).toEqual([
      `${PAGE}:6: row 6 needs itself, directly or through other rows`,
      `${PAGE}:7: row 7 needs itself, directly or through other rows`,
    ]);
    expect(orderFaults(stepStopsLast.replace('| 22 | |', '| | |'))).toEqual([
      `${PAGE}:12: row 23 takes the cause link, and needs no row of the trace that gives it`,
    ]);
    expect(orderFaults(stepStopsLast.replace('| 6 | |', '| 7 | |'))).toEqual([
      `${PAGE}:8: row 8 has a decision read the answer, and needs no row that measures the answer first`,
      `${PAGE}:10: row 20 has a decision read the answer, and needs no row that measures the answer first`,
    ]);
    const kinds = (what: string): string[] => KINDS.filter((k) => k.is({ pageLine: 1, step: 1, what, files: 'docs/a.go', needs: [], waits: '' })).map((k) => k.kind);
    expect(kinds('Nothing reads the answer.')).toEqual([]);
    expect(kinds("A violation writes evidence, beside the step subtracted from the agent's number. The step stays.")).toEqual(['writes']);
    expect(kinds('The step subtracted from it stops in this row.')).toEqual(['stops']);
  });

  it('the build order stops nothing a violation does today before its replacement is in force, and measures the answer over evidence', () => {
    const faults = orderFaults(markdown);
    expect(faults, faults.join('\n')).toEqual([]);
  });
});
