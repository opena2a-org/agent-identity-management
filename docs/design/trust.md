# Trust: how it is computed, attributed and served: Design Note

**Status:** Draft for the maintainers' decision. Nothing in this note is built.
**Date:** 2026-12-26
**Audience:** the maintainers, and whoever builds a row of the table at the end.

---

## 1. The problem

Today an agent has one stored number called its trust score. The number hides what it is made of. It does not say which event moved it, who caused that event, or which part of the agent's set-up the event says something about. A tool server has a second number of its own.

This note replaces the number, on paper first, with an answer computed from attributed evidence. The question is always the same: may this agent do this act, here, now, for this principal? The answer shows its parts.

The note holds, in this order: what the code does today (section 2), the rulings the design starts from (section 3), six requirements as testable statements (section 4), the model (section 5), how each rule could be abused (section 6), how trust reaches people and agents outside one installation (section 7), the data the model adds (section 8), what the note could not settle (section 9) and a build-order table with one row for each pull request.

Nothing here changes code, a stored record or a public statement. The shapes are proposals. The row that builds one may change a name, and says so.

## 2. Today

Every statement in this section was checked against commit `cf23315b688c9772d4ef5c16a50f2a495f4711bb`. A citation is a path and a line. A citation written as a colon and a number alone names the same file as the citation before it. A test holds every citation of this section to that commit: the file is there and has that line (`sdk/typescript/tests/docs-design-trust-citations.test.ts`).

A trust value is a number that stands for how far a subject is trusted, or a limit such a number is compared with. The search that found the places:

```bash
git grep -n -I -i -E 'trust_?score|trust_?level|min_?trust|peer_?trust' cf23315b688c9772d4ef5c16a50f2a495f4711bb -- apps/backend sdk apps/web
```

Left out of the lists below: test files and test data, mocks, and Markdown, JSON and text files. A file that only carries a value through (a struct field, a query column, a rendered figure) is cited once, at its first matching line, in section 2.4.

### 2.1 Where a trust value is stored

| stored value | made at | notes |
| --- | --- | --- |
| The agent's score, one column on the agent's row | `apps/backend/migrations/001_initial_schema.sql:55` | Retyped at `apps/backend/migrations/030_fix_agents_trust_score_scale.sql:8`. Held to the range 0 to 1 at `apps/backend/migrations/031_normalize_trust_scores.sql:48`. The field is `apps/backend/internal/domain/agent.go:77`. |
| One record for each calculation of an agent's score, with its factors | `apps/backend/migrations/001_initial_schema.sql:91` | The type is `apps/backend/internal/domain/trust_score.go:41`, its factors `:11`. A ninth factor column was added at `apps/backend/migrations/090_add_execution_isolation.sql:21`. |
| A history row for each change of the agent's column | `apps/backend/migrations/010_create_analytics_tables.sql:121` | Written by a trigger. The function was made at `:183` and last replaced at `apps/backend/migrations/032_add_changed_by_to_trust_score_history.sql:16`. The trigger was last made at `apps/backend/migrations/030_fix_agents_trust_score_scale.sql:19`. |
| The penalty shown on a violation row | `apps/backend/migrations/017_create_capability_violations_table.sql:10` | The field is `apps/backend/internal/domain/capability.go:43`. |
| The impact shown on a capability report | `apps/backend/migrations/026_create_agent_capability_reports_table.sql:16` | |
| A copy of the score on each verification event | `apps/backend/migrations/005_create_verification_events_table.sql:30` | |
| The tool server's score, one column on its row | `apps/backend/migrations/004_create_mcp_servers_table.sql:19` | The field is `apps/backend/internal/domain/mcp_server.go:33`. |
| One record for each calculation of a tool server's score | `apps/backend/migrations/051_add_mcp_trust_scores.sql:5` | The type is `apps/backend/internal/domain/mcp_trust_score.go:54`. |
| The score one agent holds about a peer | `apps/backend/migrations/066_create_a2a_tables.sql:183` | |
| The composite score of an agent as a party to agent-to-agent tasks | `apps/backend/migrations/066_create_a2a_tables.sql:248` | The column is `:264`. |
| The attester's score copied on an attestation | `apps/backend/migrations/068_add_a2a_attestations.sql:29` | |
| A minimum for agent-to-agent calls, set by an organisation | `apps/backend/migrations/069_add_a2a_security_settings.sql:25` | |
| A minimum on each capability definition | `apps/backend/migrations/075_add_min_trust_score_to_capability_definitions.sql:5` | |
| A minimum and an attenuation on each delegation | `apps/backend/migrations/077_add_trust_attenuation_to_a2a_delegation.sql:6` | The attenuation is `:5`. |
| The agent's reported isolation, read by one factor | `apps/backend/migrations/090_add_execution_isolation.sql:5` | |

### 2.2 Where a trust value is written

The writes were found by reading the SQL statements in the backend's Go files that insert or update and name a trust column, the triggers and updates in the migrations, and the callers of the functions that set an agent's or a tool server's score.

The agent's score:

| write | where | reached from |
| --- | --- | --- |
| The agent's row is made with a score | `apps/backend/internal/infrastructure/repository/agent_repository.go:70` | The function that creates an agent's row, `:35`. |
| The general update of an agent's row writes the score along with the row's other columns | `apps/backend/internal/infrastructure/repository/agent_repository.go:554` | The column is `:557`. |
| One statement sets the agent's score alone | `apps/backend/internal/infrastructure/repository/agent_repository.go:884` | The function is `:882`. The next six rows call it. |
| A violation of the agent's capabilities subtracts a step | `apps/backend/internal/application/agent_service.go:1830` | The step is read from the violation row at `:1818`. The latest calculation record is set to the same value at `:1840`. |
| A second violation path subtracts a step | `apps/backend/internal/application/capability_service.go:170` | The row's penalty is `:146`, the step `:159`. |
| A drift between what an agent registered and what it runs subtracts a penalty | `apps/backend/internal/application/drift_detection_service.go:218` | The penalty is chosen at `:202` and `:206`, subtracted at `:210`. |
| An administrator sets the score by hand | `apps/backend/internal/application/agent_service.go:1223` | The handler is `apps/backend/internal/interfaces/http/handlers/agent_handler.go:1965`, the route `apps/backend/cmd/server/main.go:2142`. |
| A calculation on request stores its result | `apps/backend/internal/application/trust_calculator.go:880` | The record is written at `:874`. The function is `:860`. |
| The re-evaluation job stores a recalculated score | `apps/backend/cmd/server/trust_reevaluation.go:168` | Calculated at `:152`, recorded at `:165`. |
| A recalculation after a change to the agent stores its result | `apps/backend/internal/application/authorization_transitions.go:99` | Sets the field at `:100`, records at `:102`. |
| The agent service calculates a score and records a calculation | `apps/backend/internal/application/agent_service.go:540` | Calculated also at `:579`, `:674`, `:686`, `:1048`, `:1165`, `:1183`, `:2345`, `:2746`, `:2780` and `:2815`. Recorded at `:550`, `:715` and `:1195`. The capability service calculates at `apps/backend/internal/application/capability_service.go:394` and `:471`. |
| A capability report stores a recalculated score in its own two statements | `apps/backend/internal/application/detection_service.go:511` | The agent's row at `:522`, the calculation at `:478`, the report's impact at `:495`. |
| A calculation record is inserted | `apps/backend/internal/infrastructure/repository/trust_score_repository.go:24` | |
| The latest calculation record is overwritten | `apps/backend/internal/infrastructure/repository/trust_score_repository.go:173` | |
| A trigger copies the latest calculation record onto the agent's row | `apps/backend/migrations/093_trust_score_mirror_trigger.sql:26` | The trigger is `:56`. |
| A violation row is written with a penalty | `apps/backend/internal/infrastructure/repository/capability_repository.go:347` | The penalty is set at `apps/backend/internal/application/agent_service.go:1494`, `:1624`, `:1689`, `:1797` and `:3188`. |
| A verification event is written with a copy of the score | `apps/backend/internal/infrastructure/repository/verification_event_repository.go:57` | |

The agent's score is calculated at `apps/backend/internal/application/trust_calculator.go:157` from nine weighted factors. The weights are at `:143`.

The tool server's score:

| write | where | reached from |
| --- | --- | --- |
| The server's row is made with a score | `apps/backend/internal/infrastructure/repository/mcp_repository.go:24` | The general update leaves the column alone, as `:411` says. |
| A calculation record is inserted | `apps/backend/internal/infrastructure/repository/mcp_trust_score_repository.go:26` | Calculated at `apps/backend/internal/application/mcp_trust_calculator.go:80`, stored at `:504`. Callers: `apps/backend/internal/application/mcp_service.go:101` and `apps/backend/internal/application/mcp_trust_rescore.go:87`. |
| A trigger copies the latest record onto the server's row | `apps/backend/migrations/094_mcp_trust_score_mirror_trigger.sql:24` | The trigger is `:51`. |
| A trigger writes a history row for each change | `apps/backend/migrations/051_add_mcp_trust_scores.sql:49` | The trigger was last made at `apps/backend/migrations/104_normalize_mcp_trust_score_scale.sql:72`. |

The agent-to-agent values and the limits:

| write | where |
| --- | --- |
| A task is stored with a copy of both parties' scores | `apps/backend/internal/infrastructure/repository/a2a_repository.go:740` |
| The score one agent holds about a peer | `apps/backend/internal/infrastructure/repository/a2a_repository.go:1112` |
| The composite score | `apps/backend/internal/infrastructure/repository/a2a_repository.go:1882` |
| The counts the composite is made from | `apps/backend/internal/infrastructure/repository/a2a_repository.go:2118`, `:2128`, `:2140`, `:2150`, `:2170` |
| A trigger derives the average of peer scores and the count of peers from the peer rows | `apps/backend/migrations/095_a2a_peer_trust_aggregates_trigger.sql:23`, `:97` |
| An attestation with the attester's score | `apps/backend/internal/infrastructure/repository/a2a_repository.go:2446` |
| An organisation's minimum for agent-to-agent calls | `apps/backend/internal/infrastructure/repository/a2a_repository.go:2788`, `:2844` |
| A delegation's minimum and attenuation | `apps/backend/internal/infrastructure/repository/a2a_delegation_repository.go:62` |
| A capability definition's minimum | `apps/backend/internal/infrastructure/repository/capability_repository.go:632`, `:664` |

Migrations that rewrote stored values once, for a change of scale, a default or a sync: `apps/backend/migrations/029_set_default_values_for_trust_score_factors.sql:17`, `apps/backend/migrations/030_fix_agents_trust_score_scale.sql:12`, `apps/backend/migrations/031_normalize_trust_scores.sql:25`, `:30`, `apps/backend/migrations/032_sync_trust_scores.sql:15`, `apps/backend/migrations/061_fix_trust_score_history_scale.sql:22`, `:23`, `apps/backend/migrations/075_add_min_trust_score_to_capability_definitions.sql:8`, `apps/backend/migrations/104_normalize_mcp_trust_score_scale.sql:60`, `:93`, `:97`, `apps/backend/migrations/112_trust_score_low_threshold_key_and_scale.sql:25`, `:42` and `apps/backend/migrations/114_rescale_mcp_policy_min_trust_score.sql:97`.

### 2.3 Where a trust value decides something

Each row is a comparison of a trust value with a limit. The limits themselves are in the code at the cited lines and are not repeated here. The rows were found by searching the backend's Go files for a comparison on a line that names a trust value. A comparison that reaches the value only through another name may be missing. Row 19 of the build order turns this list into a test.

| where | what the comparison decides |
| --- | --- |
| `apps/backend/internal/application/security_policy_service.go:450` | Below the lower of two fixed limits the agent is alerted on and suspended (`:467`). The limits are `:405` and `:406`. An agent with no allowed action and no violation is left out (`:446`). |
| `apps/backend/internal/application/security_policy_service.go:479` | Below the higher limit an alert is raised. |
| `apps/backend/internal/application/security_policy_service.go:373` | A low-score policy of the organisation matches the agent. The default limit is `:327`. |
| `apps/backend/internal/application/security_policy_service.go:195` | A policy written for agents below a limit applies to this agent. |
| `apps/backend/internal/application/agent_service.go:1896` | A granted call is refused when the capability's own minimum is above the agent's score. In monitoring mode it is allowed and noted. |
| `apps/backend/internal/application/capability_service.go:224` | The same minimum on the capability service's path. |
| `apps/backend/internal/application/capability_service.go:177` | After a violation on this path, a score below a limit marks the agent compromised. |
| `apps/backend/internal/application/agent_service.go:3053` | The severity written on a violation row, with `:3059` and `:3066`. |
| `apps/backend/internal/application/agent_registration_verification.go:269` | An agent below a minimum is not verified automatically at registration. The minimum is `:41`. |
| `apps/backend/internal/interfaces/http/handlers/verification_handler.go:1086` | A high-risk action is denied or held for a person, with `:1087`. Any action is denied below the minimum its kind requires (`:1119`). Two of the limits are `:1042` and `:1043`. |
| `apps/backend/internal/application/a2a_service.go:1242` | An agent below a minimum does not attest a peer, with `:1381`. The minimum is `:1227`. |
| `apps/backend/internal/application/a2a_service.go:1547` | A composite score below the organisation's minimum is listed as a violation of the agent-to-agent security check. |
| `apps/backend/internal/domain/a2a_delegation_chain.go:100` | Trust is attenuated along a chain of delegations, as `:70` describes. The limits of a delegation are checked at `apps/backend/internal/application/a2a_delegation_service.go:121` and `:123`. |
| `apps/backend/internal/application/mcp_attestation_service.go:348` | An agent below a minimum does not attest a tool server. A warning limit is at `:385`. |
| `apps/backend/internal/application/mcp_policy_evaluator.go:207` | A policy's minimum for a tool server's score. |
| `apps/backend/internal/application/fga_engine.go:1079` | A rule's minimum for the trust level of a credential. |
| `apps/backend/internal/application/alert_service.go:248` | An alert is made for a verified agent below a limit. The limit is `:245`. |
| `apps/backend/internal/application/tag_service.go:444` | Tags are suggested from the score, with `:447`. |
| `apps/backend/internal/application/security_service.go:160` | Counts of agents below a limit, with `:163`, `:198` and `:201`. |
| `apps/backend/internal/application/compliance_service.go:210` | Findings and grades of the compliance reports, with `:599`, `:601`, `:603`, `:708`, `:771`, `:1016`, `:1040`, `:1136`, `:1390`, `:1421`, `:1471`, `:1514`, `:1616`, `:2470` and `:2493`. |
| `apps/backend/internal/infrastructure/repository/security_repository.go:507` | A count of agents above a limit. |
| `apps/backend/internal/interfaces/http/handlers/analytics_handler.go:298` | The bands of the dashboard's distribution, with `:299`, `:300`, `:301`, `:461`, `:462`, `:463` and `:464`. |
| `apps/backend/internal/interfaces/http/handlers/security_handler.go:257` | A count of agents below a limit. |

### 2.4 Where a trust value is served or carried

Served:

- **Routes.** The agent's score, its history, the manual write and the recalculation: `apps/backend/cmd/server/main.go:2140`, `:2141`, `:2142`, `:2143`. The trust group: `:2173`, `:2174`, `:2175`, `:2176`, `:2177`. Trends: `:2382`. Agent-to-agent: `:2533`, `:2534`, `:2535`, `:2567`, `:2587`, `:2588`, `:2589`, `:2597`. The handlers calculate on request at `apps/backend/internal/interfaces/http/handlers/trust_score_handler.go:100`, `:174` and `:236`.
- **Webhook.** A change of the stored score is sent at `apps/backend/internal/application/webhook_events.go:70`.
- **Metric.** `apps/backend/internal/infrastructure/metrics/prometheus.go:300`.
- **Credential.** The score and a trust level are part of the bytes a trust credential is signed over (`apps/backend/internal/infrastructure/atx/signed_bytes.go:117`, `:118`). The backend calculates the score and asks the registry to issue the credential (`apps/backend/internal/application/atc_issuance_service.go:205`, `apps/backend/internal/infrastructure/registry/atc_client.go:64`).

Carried. Each file below names a trust value and is cited nowhere above. The citation is its first matching line.

- **Backend, application services.** `apps/backend/internal/application/registry_bridge_service.go:169`, `apps/backend/internal/application/verification_event_service.go:94`.
- **Backend, domain types.** `apps/backend/internal/domain/a2a.go:114`, `apps/backend/internal/domain/alert.go:15`, `apps/backend/internal/domain/compliance.go:157`, `apps/backend/internal/domain/detection.go:193`, `apps/backend/internal/domain/email.go:64`, `apps/backend/internal/domain/mcp_attestation.go:196`, `apps/backend/internal/domain/security.go:144`, `apps/backend/internal/domain/security_policy.go:19`, `apps/backend/internal/domain/verification_event.go:117`, `apps/backend/internal/domain/webhook.go:25`.
- **Backend, infrastructure.** `apps/backend/internal/infrastructure/atx/parse.go:44`, `apps/backend/internal/infrastructure/cache/redis.go:159`, `apps/backend/internal/infrastructure/database/tenant_scope.go:40`, `apps/backend/internal/infrastructure/email/templates/verification_reminder.html:122`, `apps/backend/internal/infrastructure/repository/mcp_attestation_repository.go:105`, `apps/backend/internal/infrastructure/seed/default_policies.go:32`.
- **Backend, handlers and middleware.** `apps/backend/internal/interfaces/http/handlers/a2a_delegation_handler.go:71`, `apps/backend/internal/interfaces/http/handlers/a2a_failures.go:81`, `apps/backend/internal/interfaces/http/handlers/a2a_handler.go:311`, `apps/backend/internal/interfaces/http/handlers/admin_handler.go:1255`, `apps/backend/internal/interfaces/http/handlers/aip_handler.go:59`, `apps/backend/internal/interfaces/http/handlers/atc_issuance_handler.go:107`, `apps/backend/internal/interfaces/http/handlers/audit_log_member_view.go:82`, `apps/backend/internal/interfaces/http/handlers/detection_handler.go:239`, `apps/backend/internal/interfaces/http/handlers/interfaces.go:32`, `apps/backend/internal/interfaces/http/handlers/lifecycle_handler.go:66`, `apps/backend/internal/interfaces/http/handlers/mcp_graph_handler.go:42`, `apps/backend/internal/interfaces/http/handlers/mcp_handler.go:183`, `apps/backend/internal/interfaces/http/handlers/public_agent_handler.go:65`, `apps/backend/internal/interfaces/http/handlers/public_mcp_handler.go:417`, `apps/backend/internal/interfaces/http/handlers/sdk_handler.go:597`, `apps/backend/internal/interfaces/http/handlers/tenant_scope.go:199`, `apps/backend/internal/interfaces/middleware/cache.go:101`.
- **Backend, other.** `apps/backend/cmd/backfill_policies/main.go:129`, `apps/backend/cmd/tenantscope-lint/main.go:693`, `apps/backend/deployments/otel-demo/smoke-backend.sh:333`, `apps/backend/internal/telemetry/genai_attrs.go:24`, `apps/backend/schema/complete_schema.sql:100`, `apps/backend/scripts/seed_complete.sql:40`, `apps/backend/scripts/seed_data.sql:60`, `apps/backend/scripts/seed_data_fixed.sql:53`, `apps/backend/scripts/verify_migrations.sh:77`, `apps/backend/seed/default_security_policies.sql:56`.
- **Backend, migrations.** `apps/backend/migrations/009_create_security_policies_table.sql:34`, `apps/backend/migrations/015_add_default_security_policies.sql:40`, `apps/backend/migrations/019_update_trust_scores_schema_for_8_factors.sql:1`, `apps/backend/migrations/020_create_webhooks_tables.sql:29`, `apps/backend/migrations/028_add_factors_column_to_trust_scores.sql:1`, `apps/backend/migrations/052_add_default_mcp_policies.sql:48`, `apps/backend/migrations/096_mcp_capabilities_cache_trigger.sql:36`, `apps/backend/migrations/103_persist_excluded_factors.sql:1`, `apps/backend/migrations/105_disable_unenforced_mcp_policies.sql:23`, `apps/backend/migrations/106_convert_naked_timestamps_to_timestamptz.sql:167`, `apps/backend/migrations/110_fga_context_rules_on_unavailable.sql:9`, `apps/backend/migrations/126_remove_row_of_renumbered_drop_password_reset_expires.sql:5`, `apps/backend/migrations/148_agent_security_contexts.sql:14`.
- **Python SDK.** `sdk/python/aim_sdk/__init__.py:182`, `sdk/python/aim_sdk/a2a.py:47`, `sdk/python/aim_sdk/client.py:3395`, `sdk/python/aim_sdk/console.py:98`, `sdk/python/aim_sdk/demo.py:492`, `sdk/python/aim_sdk/integrations/mcp/registration.py:46`, `sdk/python/aim_sdk/security_logging.py:126`.
- **TypeScript SDK.** `sdk/typescript/src/a2a/A2AClient.ts:38`, `sdk/typescript/src/a2a/index.ts:25`, `sdk/typescript/src/a2a/types.ts:153`, `sdk/typescript/src/cli/init.ts:577`, `sdk/typescript/src/client/AIMClient.ts:458`, `sdk/typescript/src/client/sdk-verification.ts:48`, `sdk/typescript/src/crypto/delegation.ts:395`, `sdk/typescript/src/exceptions.ts:54`, `sdk/typescript/src/index.ts:176`, `sdk/typescript/src/integrations/express.ts:22`, `sdk/typescript/src/integrations/fastify.ts:26`, `sdk/typescript/src/integrations/verification-outcome.ts:50`, `sdk/typescript/src/local/LocalVerifier.ts:138`, `sdk/typescript/src/types/index.ts:169`.
- **Java SDK.** `sdk/java/examples/BasicExample.java:48`, `sdk/java/examples/MCPIntegrationExample.java:64`, `sdk/java/src/main/java/org/opena2a/aim/a2a/A2AClient.java:50`, `sdk/java/src/main/java/org/opena2a/aim/a2a/A2APeerTrust.java:15`, `sdk/java/src/main/java/org/opena2a/aim/a2a/A2ASecurityCheckResult.java:38`, `sdk/java/src/main/java/org/opena2a/aim/a2a/A2ASecuritySettings.java:45`, `sdk/java/src/main/java/org/opena2a/aim/a2a/A2ASecurityViolation.java:19`, `sdk/java/src/main/java/org/opena2a/aim/a2a/A2ATrustScore.java:14`, `sdk/java/src/main/java/org/opena2a/aim/a2a/package-info.java:10`, `sdk/java/src/main/java/org/opena2a/aim/atx/Atx.java:37`, `sdk/java/src/main/java/org/opena2a/aim/atx/AtxCanonicalizer.java:39`, `sdk/java/src/main/java/org/opena2a/aim/atx/AtxStrictParse.java:25`, `sdk/java/src/main/java/org/opena2a/aim/atx/LocalAtxVerifier.java:279`, `sdk/java/src/main/java/org/opena2a/aim/atx/ResolutionContext.java:18`, `sdk/java/src/main/java/org/opena2a/aim/demo/DemoAgent.java:639`, `sdk/java/src/main/java/org/opena2a/aim/integrations/mcp/MCPIntegration.java:144`, `sdk/java/src/main/java/org/opena2a/aim/integrations/mcp/MCPServerInfo.java:20`, `sdk/java/src/main/java/org/opena2a/aim/security/EventTypes.java:80`.
- **Web application.** `apps/web/app/dashboard/a2a/page.tsx:43`, `apps/web/app/dashboard/admin/alerts/page.tsx:91`, `apps/web/app/dashboard/admin/jit-requests/page.tsx:58`, `apps/web/app/dashboard/admin/security-policies/page.tsx:40`, `apps/web/app/dashboard/agents/[id]/page.tsx:59`, `apps/web/app/dashboard/agents/page.tsx:73`, `apps/web/app/dashboard/compliance/page.tsx:58`, `apps/web/app/dashboard/mcp/[id]/page.tsx:77`, `apps/web/app/dashboard/mcp/page.tsx:46`, `apps/web/app/dashboard/mcp/supply-chain/page.tsx:239`, `apps/web/app/dashboard/page.tsx:34`, `apps/web/app/dashboard/security/page.tsx:50`, `apps/web/app/dashboard/security/violations/page.tsx:38`, `apps/web/components/agent/audit-logs-tab.tsx:87`, `apps/web/components/agent/drift-score-card.tsx:94`, `apps/web/components/agent/trust-score-breakdown.tsx:24`, `apps/web/components/agent/violations-tab.tsx:17`, `apps/web/components/agents/agent-capabilities.tsx:109`, `apps/web/components/agents/agent-mcp-graph.tsx:13`, `apps/web/components/alerts/alert-detail-panel.tsx:76`, `apps/web/components/analytics/trust-trends.tsx:54`, `apps/web/components/mcp/network-graph.tsx:28`, `apps/web/components/modals/agent-detail-modal.tsx:321`, `apps/web/components/modals/mcp-detail-modal.tsx:45`, `apps/web/components/modals/threat-detail-modal.tsx:680`, `apps/web/components/overview/executive-lens.tsx:50`, `apps/web/components/overview/live-checkin-panel.tsx:52`, `apps/web/components/overview/security-lens.tsx:41`, `apps/web/components/overview/types.ts:8`, `apps/web/components/webhook/webhook-create-modal.tsx:45`, `apps/web/lib/api-documentation.ts:548`, `apps/web/lib/api.ts:156`, `apps/web/lib/mcp-policy-trust-score.ts:1`, `apps/web/lib/permissions.ts:70`, `apps/web/lib/trust-score-policy-threshold.ts:1`, `apps/web/lib/utils.ts:19`, `apps/web/lib/violations.ts:6`, `apps/web/scripts/smoke-a2a-progressive.mjs:57`, `apps/web/scripts/ux-sweep.mjs:181`.

### 2.5 The behaviours that were listed

Eight behaviours were listed for this note from an earlier reading of the code. Each was looked for at the commit above.

| behaviour | found | where |
| --- | --- | --- |
| One stored number for each agent. | confirmed | `apps/backend/migrations/001_initial_schema.sql:55`, `apps/backend/internal/domain/agent.go:77`. A record of each calculation stands beside it, and a trigger copies the latest onto the row (`apps/backend/migrations/093_trust_score_mirror_trigger.sql:26`). |
| A refused action lowers the number by a fixed step and an alerted one by a smaller fixed step, in monitoring mode as well. | confirmed | The two steps: `apps/backend/internal/application/agent_service.go:3073`. Set on the row at `:1797`, applied at `:1818` and `:1830`. Monitoring mode turns a refusal into an alert at `:1740` and the same lines follow. |
| Below a fixed limit the agent is suspended. | confirmed | `apps/backend/internal/application/security_policy_service.go:406`, `:450`, `:467`. |
| A violation row can show a penalty that was not applied. | confirmed | Rows made with a penalty on paths where no write of the score follows: `apps/backend/internal/application/agent_service.go:1494`, `:1624`, `:1689`, `:3188`. Where a write does follow, its failure is logged and the row stays (`:1831`). |
| No field records who caused the attempt. | confirmed | The row's fields: `apps/backend/internal/domain/capability.go:36`. The table: `apps/backend/migrations/017_create_capability_violations_table.sql:4`. It holds the address the request came from (`:12`), not the cause of the attempt. |
| The drift penalty is written for one scale and subtracted from a value held on another. | confirmed | The penalty: `apps/backend/internal/application/drift_detection_service.go:17`, `:20`, `:23`. The subtraction: `:210`. The range of the value: `apps/backend/migrations/031_normalize_trust_scores.sql:48`. |
| One factor is the isolation the agent reports about itself. | confirmed | The weight: `apps/backend/internal/application/trust_calculator.go:152`. The factor: `:744`. A report that is not verified is capped, not left out (`:765`). The function that records a report is `:974`. |
| Tool servers have a separate score. | confirmed | `apps/backend/migrations/051_add_mcp_trust_scores.sql:5`, `apps/backend/internal/application/mcp_trust_calculator.go:80`. |

Some of these are weaknesses. Section 6.1 names them by class.

## 3. Rulings this design starts from

These were decided before this note. The design does not reopen them.

1. **A network address is not an identity.** A network address may raise a review for a person. It never has an automatic effect.
2. **No hardware address.** A hardware address is never collected.
3. **Proof before effect.** Only an identity proven by a credential may drive an automatic effect.
4. **One environment.** Environment is one standing with network, host and process as facets. The facets are not separate scores.
5. **The author, not the target.** An agent that an instruction was injected into is never reported. The instruction's author is.

## 4. Requirements

Six requirements were stated for the project on 2026-11-26. Each is written here as a statement a test can show to be true or false, with the test that would show it. The tests do not exist. The build-order row that adds each one is named.

| # | requirement | as a testable statement | the test that would show it |
| --- | --- | --- | --- |
| 1 | Trust follows behaviour in real time. | An answer given after a piece of evidence is recorded is computed with that evidence. No answer is served that was computed before the latest evidence about any of its subjects. | `TestAnswerSeesEvidenceRecordedBeforeTheQuestion` (row 6) |
| 2 | An event lowers trust in what it is evidence about. | An attempt the agent did not originate and did not follow changes no value held about the agent. The same event changes the value held about its proven cause, or raises a review when the cause is not proven. | `TestAttemptNotOriginatedAndNotFollowedLeavesTheAgentUnchanged` (row 2) |
| 3 | Trust is dynamic. | The answer is a function of the evidence in force and the question. The same evidence and question give the same answer in any order of arrival. Evidence past its life has no weight. Withdrawn evidence leaves the answer as if it had never been recorded. | `TestAnswerIsAFunctionOfEvidenceAndQuestion` (row 3) |
| 4 | Trust is joined to the trace. | Evidence without a trace reference and a cause link is refused when written. Every part of an answer names the evidence it rests on, and each named piece can be read back. | `TestEvidenceWithoutACauseIsRefused` (row 5), `TestEveryPartOfAnAnswerResolvesToEvidence` (row 4) |
| 5 | Trust is kept at several levels of the environment. | The same agent and act, asked at two places whose standings differ, may get different answers, and each answer names the level that decided. A facet proven by no credential changes no automatic effect. | `TestSameActInTwoEnvironmentsNamesTheDecidingLevel` (row 9) |
| 6 | Trust covers everything an agent loads or calls, and the elements add up to an overall trust. | The answer for an act is never above the standing of a component that shapes the act. A component with no evidence is shown as unknown, never as trusted. The answer lists every component it took into account. | `TestALoadedComponentBoundsTheActsItShapes` (row 4), `TestOverallTrustListsEveryComponent` (row 11) |

## 5. Model

### 5.1 What trust is held about

Trust is held about a subject. A subject has a kind and an exact identifier, so that evidence about one thing is never read as evidence about another.

| subject | exact identifier | who can prove it is that subject |
| --- | --- | --- |
| Agent | The agent's id in its organisation. | The agent, by a signature with its registered key. |
| Agent configuration | A digest over the identifiers of everything the agent has loaded: model name, skills, soul file, tool servers. | The agent, by signing the list. |
| Skill | A digest of the skill's content. | The publisher, by a signature over the digest. |
| Soul file | A digest of the file's content. | The agent's owner, or the publisher of a shared one. |
| Tool server | The server's registered identity, and for a published package its name, version and digest. | The server, by its key. The publisher, by a signature over the digest. |
| Source: session | The session's id, under the principal who opened it. | The principal's credential. |
| Source: document | A digest of the document's content. | An author's signature, where there is one. |
| Source: page | The origin it was fetched from and a digest of what was fetched. | Nobody proves who wrote a page. See section 9, question 3. |
| Source: tool result | The tool server, the call and a digest of the result. | The tool server, by signing the result. |

A principal (the person or organisation an act is done for) and a place (section 5.7) are part of the question. They are not subjects that events lower.

### 5.2 Evidence

Evidence is one recorded statement about one subject. It is never a number added to a total. It holds:

- the subject it is about, by kind and exact identifier;
- its kind: an observed event, a scan result, an attestation, a person's review, a revocation;
- its direction and weight class (the classes and their weights are question 1 of section 9);
- who recorded it, and the credential that proves who;
- the trace reference and the cause link (section 5.3);
- when it was observed and when it stops counting;
- the level it belongs to (section 5.7).

Evidence is written when the event it comes from is recorded, so that an answer asked afterwards is computed with it (requirement 1). Evidence is withdrawn by a second record that names the first. Nothing is edited in place.

### 5.3 The cause link (an input)

The trace is designed elsewhere. This note does not assume it exists. It states what the model needs from it, so that the two can be built against one description:

- a reference to the trace and to the step in it where the act was attempted;
- the kind of cause: the principal's instruction, a source, or the agent's own configuration;
- for a source, its exact identifier as in section 5.1, with a digest of the content that carried the instruction;
- where there is one, the proof that binds that content to its author (a signature);
- whether the agent originated the act, and whether it followed the instruction as far as attempting the act.

A cause link is a claim by whoever recorded the trace. Section 5.4 says when a claim is enough.

### 5.4 Attribution

An event is evidence about its cause. The rules, in order:

1. **Not originated, not followed.** An instruction arrives from a source and the agent does not act on it. The event is evidence about the source. Nothing held about the agent or its configuration changes.
2. **Originated.** The agent attempts an act with no source in its cause. The event is evidence about the agent, and about the configuration it ran with, since that is what produced the act.
3. **Followed.** The agent attempts an act a source asked for. The event is evidence about the source, as the author. The act itself is bounded by the source's standing (section 5.6), so a low source refuses the act without lowering the agent. The agent is not reported. Whether the event is also evidence about the configuration that followed it, seen by its owner alone, is question 2 of section 9.
4. **Proven or reviewed.** Evidence has an automatic effect on a subject only when the event proves the subject by a credential: a signed tool result, a signed document, a session under an authenticated principal, an act signed by the agent's key. Where the cause is named but not proven, the event raises a review for a person and changes no value.
5. **No cause.** An event with no cause link is refused as evidence (requirement 4). The act is still decided by policy. The missing link is recorded as a fault of the recorder.

### 5.5 The standing of one subject

The standing of a subject at a time is computed from the evidence about it that is in force at that time and visible at the level of the question. It is one of:

- **unknown**, when there is no evidence;
- **revoked**, when a revocation in force names the subject;
- a value from 0 to 1, with the list of evidence it rests on.

The function has these properties, and row 3 tests each one: the same evidence gives the same standing in any order; more evidence against a subject never raises its standing; evidence for a subject raises it no further than the strength of the subject's proof allows; repeats of one cause by one recorder count once; evidence stops counting at the end of its life. The weights and lives are not set by this note (section 9, question 1).

What a subject says about itself is shown and never raises its standing.

### 5.6 The answer

The question names an agent, an act, a place, a time and a principal. The answer is computed when it is asked. Its inputs are:

- the agent and its configuration;
- the components that shape the act: every skill active at that step of the trace, the soul file, the tool server the act calls or whose result the act uses;
- the sources in the act's cause chain, from the cause link;
- the standing of the place (section 5.7);
- the limit that the organisation's policy sets for an act of this risk, at this place, for this principal.

The value of the answer is the lowest standing among those subjects. It is a bound, not a sum and not an average: a loaded component bounds the trust of the acts it shapes, and a source bounds the acts it caused. An average would let a strong element hide a weak one. A component that shapes an act and is unknown bounds the act at the value policy gives to unknown. A revoked component refuses the act.

The decision is one of three. It is refuse when a part is revoked or the value is below the limit. It is allow when the value is at or above the limit. It is ask a person where policy says that an act of this risk, below the limit, may be approved by hand. The answer shows its parts:

```text
question   agent A, act X, place P, time T, principal U
decision   refuse
bound by   tool server S (standing 0.2)
parts      agent A              0.9   evidence e1, e2
           configuration C      0.9   evidence e3
           skill K              unknown
           tool server S        0.2   evidence e7 (scan result), e9
           source: tool result  0.2   evidence e9
           place P              network proven, host proven, process not proven
limit      0.5 for an act of this risk at this place
valid      until T plus the validity policy sets
```

The values in the block are an illustration of the form, not proposed numbers.

The overall trust of an agent is the same computation asked without an act: the bound over the agent, its configuration and every component it has loaded, with every part listed. It is a view. It is not stored as a number that other code subtracts from.

An automatic effect on a subject, such as suspending an agent, follows only from evidence about that subject that is proven as rule 4 of section 5.4 requires. Evidence about a source never suspends an agent.

### 5.7 Levels

Evidence belongs to a level, and a question is asked at a place:

- **Public.** Evidence about an exact public thing: a skill, a shared soul file or a tool server package at a digest. Held by the registry (section 7).
- **Organisation.** Evidence observed in one organisation's installation. It does not leave the organisation.
- **Environment.** One standing for where the agent runs, with three facets: network, host and process. Each facet is proven by a credential or shown as not proven. A facet that is not proven raises nothing and has no automatic effect.
- **Session.** Evidence that holds for one run: the sources this session has taken in. It ends with the session.

A narrower level may lower an answer. It may not lift a revocation made at a wider one. The answer names the level of the part that bounded it.

## 6. Abuse

### 6.1 Weaknesses of the code today

Section 2.5 confirms behaviours of these classes:

- an event is charged to the party it was aimed at, not to its cause;
- a value a party reports about itself counts toward its own standing;
- a recorded penalty and the value in force can differ;
- a penalty and the value it is subtracted from are on different scales;
- an automatic effect follows from a number, with no proven cause.

A way to use one of them against another party, or to raise one's own standing, is a security matter. The detail is handled in private, as the [security policy](../../SECURITY.md) describes, and is not written in this note, in an issue or in a pull request. The model removes the classes. Mending the weaknesses themselves is separate work that does not wait for the model.

### 6.2 How each rule of the model could be abused, and what stops it

| rule | turned against a victim, or gamed | what stops it |
| --- | --- | --- |
| An event is evidence about its source. | Someone plants an instruction and names a victim as its author. | Rule 4 of section 5.4: the victim's standing changes only when the content is bound to the victim by the victim's own credential. A named but unproven author gets a review. |
| An event is evidence about its source. | An agent blames a source for an act it originated. | The cause link must carry the digest of the content that held the instruction, and the trace must show that content arriving. A claim with no such content is rule 2: originated. |
| Evidence lowers a standing. | Many events are raised to sink one subject. | Repeats of one cause by one recorder count once. A recorder's evidence about one subject has a cap. A public effect needs the registry's own evidence, not a count of reports. |
| Evidence raises a standing. | A contributor makes many identities that vouch for its own component. | Evidence from a recorder that shares an owner with the subject does not raise. A raise is capped by the strength of the subject's proof. Public evidence comes from the registry's own runs. |
| What a subject says about itself is shown. | A subject reports a fact about itself to gain standing. | A self-report never raises (section 5.5). |
| Unknown is not trusted. | A publisher with a poor record publishes again under a new name or a new digest. | A new thing starts unknown and bounds the acts it shapes. The publisher's own standing bounds what it publishes. |
| A source bounds the acts it caused. | Someone feeds a poor source into a victim's session so that the victim's acts are refused. | Only the acts that source caused are bounded, and the answer names the source. Nothing held about the agent changes. The bound ends with the session. |
| A loaded component bounds the acts it shapes. | Someone gets a poor component loaded into a victim's agent to lower it. | The bound applies to the acts that component shapes and names the component. Nothing held about the agent changes. Removing the component removes the bound. |
| A revocation refuses. | A false revocation is made to take a publisher's component out of use. | A revocation is signed by the registry or by the publisher itself, over an exact digest. A report from anyone else becomes a revocation only after a person's review. The publisher can contest it (section 9, question 10). |
| Evidence is about one exact thing. | A scan of one version is shown for another. | Evidence names the digest. A caller compares the digest of what it holds. |
| Evidence stops counting at the end of its life. | A subject waits for evidence against it to age out. | A revocation and a confirmed finding of the gravest class do not age out. They end by withdrawal after review. |
| An answer has a validity. | A relier keeps an old answer after a revocation. | The validity is short, and a relier that cannot refresh treats the component as unknown when it ends. |
| A facet of the environment is proven or not. | A network address is forged to raise reviews about a victim. | A network address raises a review at most (ruling 1). Reviews of one cause are joined into one. |
| An event with no cause is refused as evidence. | A recorder leaves the cause out so that nothing is attributed. | The act is still decided by policy. Missing links are counted against the recorder, which is part of the configuration. |
| A narrower level may lower an answer. | A member of an organisation records evidence there to block a component that others rely on. | Evidence at the organisation's level is seen in that organisation alone and names its recorder. It is withdrawn by a second record. It never reaches the registry. |
| Matching happens on the user's machine. | The party serving evidence learns what a user has installed from the user's queries. | Section 7.5: the user's tool fetches a signed list and compares it locally. |

## 7. Serving

This section says what each part should do. It states nothing about what the registry or `ai-trust` do today beyond what this repository's code shows: the backend calculates an agent's score and asks the registry to issue a credential that carries it (`apps/backend/internal/application/atc_issuance_service.go:205`). The work in `ai-trust` and in the registry is specified here and is done in their own repositories. Nothing there is changed by this note.

### 7.1 What the registry holds and vouches for

The registry holds public evidence about exact public things: a skill, a shared soul file or a tool server package, each at a digest, and the publishers that sign them.

It vouches for three statements and no others:

1. A named tool of this project, at a named version with a named rule set, examined exactly this digest at this time and found this.
2. This publisher's key signed this digest.
3. This digest is revoked, since this time, for a reason of this class.

It does not vouch that a thing is safe, that an unexamined version behaves like an examined one, or for anything about a private agent. It holds no organisation's evidence and no user's inventory.

### 7.2 What a caller of `ai-trust` receives

A caller is a person, or an agent before its first use of a skill or a tool server. Both ask about one exact thing and receive:

- the thing's name, version and digest, so the caller can compare the digest with what it holds;
- the signed statements of section 7.1 that name that digest;
- the standing computed from them, with its parts, or unknown when there are none;
- what was not examined;
- the time until which the answer may be relied on.

A person reads it as text. An agent receives the same content in a form it can check: the signatures verify without a call to the registry, and the standing enters the agent's own answer as the standing of a component (section 5.6).

### 7.3 How a scan becomes signed evidence about one exact thing

1. The tool computes the digest of the exact bytes it examines and writes a result that names the tool, its version, its rule set, the digest, the findings by class and the time.
2. The registry runs the same tool on the same digest itself. It does not sign a result it was handed.
3. The registry signs the statement and adds it to a public log of statements.

A scan run by a contributor on the contributor's machine is a report. It becomes evidence when the registry's own run on the same digest gives the same findings.

### 7.4 How a revocation reaches those who rely on it

The registry does not know who relies on a thing, because matching is done on the user's machine (section 7.5). So a revocation is pulled, not pushed:

- a revocation is a signed statement about one digest, added to a signed list with a version number;
- `ai-trust` fetches the list at each use and at least once in the validity of any answer it has kept;
- an installation of this backend fetches the same list, matches it against the components its agents have loaded, and treats a match as a revoked component: the acts it shapes are refused and the owner is alerted;
- an answer kept past its validity counts as unknown, so a relier that cannot reach the registry does not keep relying on a revoked thing for longer than the validity.

### 7.5 What a contributor gets back, and where matching happens

A contributor who sends a report receives a receipt that names the report, then its outcome: reproduced and now evidence (with the statement it became), not reproduced, or already known. Public credit is given only when the contributor asks for it. A report raises nothing about the contributor's own components.

Matching against a user's inventory happens on the user's machine. The user's tool fetches signed statements and the revocation list and compares them with what is installed. The inventory is not sent. Whether a single lookup may name the thing it asks about is question 6 of section 9.

## 8. Data

Every field the model adds, whether it is personal data, where it is kept and for how long. No field is added by this note. A row of the build order that adds a field marked personal waits for a person's decision. The lengths of time are proposals (section 9, question 7). Where a cell says audit retention, it means however long the organisation's audit records are held. This note does not say that anything removes them by age today.

| field | personal data | kept | for how long |
| --- | --- | --- | --- |
| Evidence: subject kind and identifier | No for an agent, configuration, skill, soul file, tool server or document digest. A session's id is personal when the session belongs to a person. | The organisation's database. Public evidence: the registry. | The evidence's life, then the organisation's audit retention. |
| Evidence: kind, direction, weight class | No | With the evidence. | With the evidence. |
| Evidence: recorder and its credential | No for an agent or a service. Yes when the recorder is a person who reviewed. | With the evidence. | With the evidence. |
| Evidence: trace reference and cause link | The link is an identifier. What it points to may hold personal data, and is kept under the trace's own rules. | With the evidence. | With the evidence. A link may outlive the trace it points to, and then resolves to nothing. |
| Evidence: digest of the content that carried an instruction | No. The content itself is not copied into the evidence. | With the evidence. | With the evidence. |
| Evidence: observed time, end of life, level | No | With the evidence. | With the evidence. |
| Withdrawal: the evidence it names, who withdrew it, why | Yes when a person withdrew it. | With the evidence. | With the evidence. |
| Source: page origin and digest | An origin can identify a person's site. The full address is not kept. | The organisation's database, at session level. | Until the session ends. |
| Environment standing: three facets, each proven or not, with the credential that proved it | No. No network address and no hardware address is added. | The organisation's database. | While the environment is registered. |
| Agent configuration: the list of loaded components and its digest | No | The organisation's database. | While the agent exists, then audit retention. |
| Answer record: the question, the decision, the parts and the evidence they name | The principal is personal when the principal is a person. | The organisation's database. Never the registry. | Audit retention. |
| Review: the event, the named cause, the reviewer, the outcome | Yes: the reviewer. A named cause can be a person. | The organisation's database. | Audit retention. |
| Registry statement: tool, version, rule set, digest, findings, time, signature | No | The registry, public. | Until withdrawn. |
| Revocation: digest, reason class, signer, time | No | The registry, public. | Kept. A revocation is not removed by age. |
| Contributor report: the contributor's identity, the report, the outcome | Yes: the identity. | The registry, not public. | Until the outcome is given, then as the contributor chooses for credit. |

The model adds no field about a visitor to a public page. It adds no network address beyond the one the violation row holds today (section 2.5), and it reads that one for reviews only.

## 9. What this note could not settle

The first nine are the `waits` cells of the table. A row with a question is not started before the question is answered.

1. **Rows 7 and 8: weights, lives and limits.** Which weight has each kind of evidence, how long does each count, and which standing does policy give to unknown? This note sets none of them. Rows 3 and 4 take them as a table that their tests fill with samples.
2. **Row 7: a followed instruction.** When an agent follows an injected instruction, is that evidence about the configuration that followed it, seen by its owner alone? Ruling 5 says the agent is not reported. It does not say whether its owner is told that the configuration is easily led.
3. **Row 10: who wrote a page.** Nothing proves the author of a page. Is a page ever more than a source at session level?
4. **Row 10: the digest of a skill and of a soul file.** Over which bytes, in which order, with which normalisation? The registry and the SDKs must agree before any evidence names a digest.
5. **Row 5: the shape of the cause link.** Is section 5.3 what the trace will give? The row that adds the record waits for the trace's own design.
6. **Rows 14 and 17: the registry's side.** Which key signs a statement, and how is it rotated? May a single lookup name the thing it asks about, or must every lookup be a fetch of a list? These rows are built in other repositories and are listed so that the order is whole.
7. **Rows 5 and 12: retention and personal fields.** How long is evidence kept after its life, and is the principal stored in an answer record?
8. **Row 9: what proves a facet.** Which credential proves the network, the host and the process facet of an environment?
9. **Row 20: the existing readers.** Section 2.3 lists the comparisons with the stored number. Section 2.4 lists a webhook, a metric and a signed credential that carry it. Which of them move to the answer, and which keep a number derived from the answer, for how long?

The rest were found while writing this note.

10. **Contesting a revocation.** Who reviews a publisher's objection, and what does a relier see while it is open?
11. **The agent-to-agent values.** Do the composite score, the peer score and the attenuation along a delegation become evidence and bounds of this model, or stay beside it?
12. **A first use.** What may an agent do with a component that is unknown everywhere? The model says unknown bounds the act. The value of that bound is a policy default nobody has chosen.
13. **Cost.** The answer is computed when asked. The time this adds to a verification call was not measured. Row 6 measures it before any decision reads the answer.
14. **Evidence across organisations.** The model keeps an organisation's evidence inside it. Whether an organisation may choose to send a finding about a public thing to the registry as a report is left open.

## Build order

| step | what | files | its test | needs | waits |
| --- | --- | --- | --- | --- | --- |
| 1 | The types of the model: subject, evidence, cause link, standing, answer. No table, no caller. | apps/backend/internal/domain/trust_evidence.go (NEW), apps/backend/internal/domain/trust_evidence_test.go (NEW) | A subject of each kind of section 5.1 is made, compared by kind and identifier. Evidence with no subject is refused. No existing file changes. | | |
| 2 | Attribution: a pure function from an event and its cause link to the evidence it is, by the five rules of section 5.4. | apps/backend/internal/application/trust_attribution.go (NEW), apps/backend/internal/application/trust_attribution_test.go (NEW) | TestAttemptNotOriginatedAndNotFollowedLeavesTheAgentUnchanged. A named, unproven cause yields a review, no evidence. No caller yet, so no behaviour changes. | 1 | |
| 3 | Standing: a pure function from evidence and a time to unknown, revoked or a value with its evidence. Weights and lives are a parameter. | apps/backend/internal/application/trust_standing.go (NEW), apps/backend/internal/application/trust_standing_test.go (NEW) | TestAnswerIsAFunctionOfEvidenceAndQuestion, standing part: any order, repeats count once, expiry, withdrawal, a self-report never raises. | 1 | |
| 4 | The answer: a pure function from a question to a decision with its parts, bounded by the lowest standing. | apps/backend/internal/application/trust_answer.go (NEW), apps/backend/internal/application/trust_answer_test.go (NEW) | TestALoadedComponentBoundsTheActsItShapes. TestEveryPartOfAnAnswerResolvesToEvidence. An unknown component is shown as unknown. | 2, 3 | |
| 5 | The evidence record: one table, written through one function that refuses evidence with no cause link. | apps/backend/internal/infrastructure/repository/trust_evidence_repository.go (NEW), apps/backend/migrations/149_trust_evidence.sql (NEW) | TestEvidenceWithoutACauseIsRefused. One organisation never reads another's evidence. With no writer the table stays empty. | 1 | Is section 5.3 the shape the trace gives? How long is evidence kept? |
| 6 | Beside today's number: the answer is computed on each verification, compared with the decision made. Only counts, timings are kept. Nothing reads the answer. | apps/backend/internal/application/trust_shadow.go (NEW), apps/backend/internal/interfaces/http/handlers/verification_handler.go | TestAnswerSeesEvidenceRecordedBeforeTheQuestion. Every verification decision is the one before. The added time is measured, reported. | 4, 5 | |
| 7 | A violation writes evidence through attribution. The step subtracted from the agent's number stops. | apps/backend/internal/application/agent_service.go, apps/backend/internal/application/capability_service.go, apps/backend/internal/application/drift_detection_service.go | A violation with a proven source leaves the agent's standing as it was, lowers the source's. A violation the agent originated lowers its own, its configuration's. | 2, 6 | Which weights, lives? Is a followed instruction evidence about the configuration? |
| 8 | Automatic effects read the answer: an agent is suspended only on proven evidence about itself. | apps/backend/internal/application/security_policy_service.go | Evidence about a source suspends nobody. Proven evidence about the agent below the limit suspends it, names the evidence. | 7 | Which limits, which standing for unknown? |
| 9 | The environment: one standing with three facets, each proven or not proven. A self-report is shown, raises nothing. | apps/backend/internal/domain/trust_environment.go (NEW), apps/backend/internal/application/trust_calculator.go | TestSameActInTwoEnvironmentsNamesTheDecidingLevel. A facet with no credential changes no decision. | 3 | Which credential proves each facet? |
| 10 | The configuration: an agent reports the skills, soul file, tool servers it has loaded, by exact identifier, signed with its key. | apps/backend/internal/application/trust_configuration.go (NEW), sdk/python/aim_sdk/client.py, sdk/typescript/src/client/AIMClient.ts | The same components in any order give one digest. An unsigned list is refused. An agent that reports none answers as before. | 1 | Over which bytes is a skill's digest, a soul file's? Is a page more than a session source? |
| 11 | A tool server's score becomes the standing of a component, bounding the acts that call it. | apps/backend/internal/application/mcp_trust_calculator.go, apps/backend/internal/application/trust_answer.go | TestOverallTrustListsEveryComponent. An act that calls a low server is bounded by it. An agent with no tool server answers as before. | 4, 10 | |
| 12 | The answer is served with its parts, beside the routes of today. | apps/backend/internal/interfaces/http/handlers/trust_score_handler.go, apps/backend/cmd/server/main.go | The body lists every part with its evidence. A caller of another organisation is refused. Today's routes answer as before. | 4, 5 | Is the principal stored in an answer record? |
| 13 | The dashboard shows subjects, evidence, the bounding part where it shows factors today. | apps/web/components/agent/trust-score-breakdown.tsx, apps/web/lib/api.ts | The breakdown renders each part, names the one that bounded. With no answer it renders the factors as before. | 12 | |
| 14 | Registry, in its own repository: the signed statement about one digest, with its public log. | (the registry's repository) | A statement verifies with the registry's key alone. A statement for one digest is refused for another. | | Which key signs, how is it rotated? |
| 15 | Registry, in its own repository: a scan becomes a statement only after the registry's own run on the same digest. | (the registry's repository) | A handed-in result is not signed. A reproduced one is, names tool, version, rule set, digest. | 14 | |
| 16 | The revocation list: signed, versioned, fetched by an installation, matched against loaded components. | apps/backend/internal/infrastructure/registry/revocation_client.go (NEW), apps/backend/internal/application/trust_answer.go | A listed digest refuses the acts it shapes, alerts the owner. A list with a bad signature changes nothing. With no list every answer is the one before. | 11, 14 | |
| 17 | `ai-trust`, in its own repository: a caller receives the statements, the standing with its parts, a validity. Inventory is matched on the user's machine. | (the tool's repository) | The output for one digest lists each statement, verifies offline. No request carries the inventory. | 14, 15 | May a single lookup name the thing it asks about? |
| 18 | Registry, in its own repository: a contributor's report gets a receipt, an outcome. | (the registry's repository) | A reproduced report names the statement it became. Credit is shown only when asked for. | 15 | |
| 19 | A test pins the list of places that compare a stored score with a limit, so that a new one is seen, the list only shrinks. | apps/backend/internal/application/trust_readers_census_test.go (NEW) | The list holds the comparisons of section 2.3, any that section missed. A planted comparison in a new file fails by name. No other file changes. | | |
| 20 | The stored number becomes a figure derived from the answer, then every reader of section 2.3 moves to the answer. | apps/backend/internal/application/security_policy_service.go, apps/backend/internal/infrastructure/repository/agent_repository.go | The list of row 19 is empty. The webhook, the metric, the credential carry the derived figure. | 8, 12, 13, 19 | Which readers keep a derived number, for how long? |

In the files column a name in brackets stands for a repository this note does not change. The migration of row 5 takes the next free number when the row is built.

The split is one row for one pull request. Rows 1 to 4 are types and pure functions with no caller, so each lands without changing what the server does. Row 5 adds the only new table. Row 6 computes the answer beside today's number and changes no decision: it is where the model is measured before anything relies on it. Rows 7 and 8 are the two places where behaviour changes, and each waits for numbers a person must choose. Rows 9 to 11 widen what the answer covers. Rows 12 and 13 show it. Rows 14 to 18 are the serving side, and four of them are built in other repositories. Row 19 is a guard that needs nothing and can land first. Row 20 retires the stored number last, when nothing decides on it. Rows 1 and 19 need no other row and wait on no question, so they are free to start. Every row with a `waits` cell needs a person's decision first. A row that turns out too large for one pull request is split by its row's task, which says so.
