# Trust: how it is computed, attributed and served: Design Note

**Status:** Draft for the maintainers' decision. Nothing in this note is built.
**Date:** 2026-12-26
**Amended:** 2026-12-28, with rulings 6 to 11 (section 3), the parts of the model they add (sections 5.8 to 5.19) and build rows 24 to 38. Nothing they add is built either.
**Audience:** the maintainers, and whoever builds a row of the table at the end.

---

## 1. The problem

Today an agent has one stored number called its trust score. The number hides what it is made of. It does not say which event moved it, who caused that event, or which part of the agent's set-up the event says something about. A tool server has a second number of its own.

This note replaces the number, on paper first, with an answer computed from attributed evidence. The question is always the same: may this agent do this act, here, now, for this principal? The answer shows its parts.

The note holds, in this order: where the code holds a trust value today (section 2), the rulings the design starts from (section 3), six requirements as testable statements (section 4), the model (section 5), how each rule could be abused (section 6), how trust reaches people and agents outside one installation (section 7), the data the model adds (section 8), what the note could not settle (section 9) and a build-order table with one row for each pull request.

Nothing here changes code, a stored record or a public statement. The shapes are proposals. The row that builds one may change a name, and says so.

## 2. Today

Every statement in this section was checked against commit `cf23315b688c9772d4ef5c16a50f2a495f4711bb`. A citation is a path and a line. A citation written as a colon and a number alone names the same file as the citation before it. A test holds the section to that commit (`sdk/typescript/tests/docs-design-trust-citations.test.ts`). Every cited file is there and has the cited line. The table of section 2.5 is the result of the search below, line for line, with nothing added and nothing left out.

A trust value is a number that stands for how far a subject is trusted, or a limit such a number is compared with. The code has no one name for it. It writes trust score, trust level, effective trust, trust floor and attenuation factor, and a variable can be called trust and nothing more. So the search is for the word itself, in any case and inside any name:

```bash
git grep -n -I -i -E 'trust' cf23315b688c9772d4ef5c16a50f2a495f4711bb -- apps/backend sdk apps/web
```

Left out of the result: test files and test data, mocks, and Markdown, JSON and text files. What is left is 4,220 lines in 309 files.

The search finds every line that holds the word, and it finds no other line. A line that handles a trust value under a name without the word, such as a variable called score or floor, is not in the result, and no search of names finds it. The word also stands for other things, such as a list of trusted proxies, the trusted issuers of a credential or an untrusted key. Those lines are in the result too.

The search looks in the backend, the SDKs and the web application. Outside them the word stands in 91 more files at the commit, 70 of them Markdown, JSON or text. The other 21 are examples, tests, scripts and workflow files. None of the 91 is in the census.

This section is a census. It says where a trust value is. It does not say what is wrong at any place, and no sentence stands beside a line. A citation stands only in a table row made of a label and lines, and the test refuses one anywhere else on this page.

Sections 2.1 to 2.4 pick out the places where a value is stored, written, compared and served. They were found by reading the code, and reading can miss a place. A few of their lines do not hold the word: they open a statement that names the value some lines further on, or they are a helper that such a line calls. The test holds each picked line to the commit. The line is code and not a comment. The word stands on it or within ten lines after it. A line of section 2.3 holds a comparison sign or fixes a number. Section 2.5 is the whole result of the search. Section 2.6 marks the behaviours that were listed for this note.

### 2.1 Where a trust value is stored

Each line is the column, the table or the field that holds the value, or a statement that sets the column's type or range.

| stored value | lines |
| --- | --- |
| The agent's score | `apps/backend/migrations/001_initial_schema.sql:55`, `apps/backend/migrations/030_fix_agents_trust_score_scale.sql:8`, `apps/backend/migrations/031_normalize_trust_scores.sql:48`, `apps/backend/internal/domain/agent.go:77` |
| A calculation record of an agent's score | `apps/backend/migrations/001_initial_schema.sql:91`, `apps/backend/internal/domain/trust_score.go:11`, `:41` |
| A history row for each change of the agent's score | `apps/backend/migrations/010_create_analytics_tables.sql:121`, `:183`, `apps/backend/migrations/030_fix_agents_trust_score_scale.sql:19`, `apps/backend/migrations/032_add_changed_by_to_trust_score_history.sql:16` |
| The penalty shown on a violation row | `apps/backend/migrations/017_create_capability_violations_table.sql:10`, `apps/backend/internal/domain/capability.go:43` |
| The impact shown on a capability report | `apps/backend/migrations/026_create_agent_capability_reports_table.sql:16` |
| A copy of the score on a verification event | `apps/backend/migrations/005_create_verification_events_table.sql:30` |
| The tool server's score | `apps/backend/migrations/004_create_mcp_servers_table.sql:19`, `apps/backend/internal/domain/mcp_server.go:33` |
| A calculation record of a tool server's score | `apps/backend/migrations/051_add_mcp_trust_scores.sql:5`, `apps/backend/internal/domain/mcp_trust_score.go:54` |
| The score one agent holds about a peer | `apps/backend/migrations/066_create_a2a_tables.sql:183` |
| The composite score of an agent in agent-to-agent tasks | `apps/backend/migrations/066_create_a2a_tables.sql:248`, `:264` |
| The attester's score copied on an attestation | `apps/backend/migrations/068_add_a2a_attestations.sql:29` |
| A minimum for agent-to-agent calls, set by an organisation | `apps/backend/migrations/069_add_a2a_security_settings.sql:25` |
| A minimum on a capability definition | `apps/backend/migrations/075_add_min_trust_score_to_capability_definitions.sql:5` |
| A minimum and an attenuation on a delegation | `apps/backend/migrations/077_add_trust_attenuation_to_a2a_delegation.sql:5`, `:6` |

### 2.2 Where a trust value is calculated and written

Each line is a statement that writes the value, a call that sets it, a trigger that copies it, or a function that calculates it and a call of that function. The agent's score is calculated from nine weighted factors.

| written value | lines |
| --- | --- |
| The agent's score | `apps/backend/internal/infrastructure/repository/agent_repository.go:70`, `:554`, `:557`, `:884`, `apps/backend/internal/application/agent_service.go:1223`, `:1830`, `apps/backend/internal/application/authorization_transitions.go:99`, `:100`, `apps/backend/internal/application/capability_service.go:170`, `apps/backend/internal/application/detection_service.go:522`, `apps/backend/internal/application/drift_detection_service.go:218`, `apps/backend/internal/application/trust_calculator.go:880`, `apps/backend/cmd/server/trust_reevaluation.go:168`, `apps/backend/migrations/093_trust_score_mirror_trigger.sql:26`, `:56` |
| A calculation of an agent's score | `apps/backend/internal/application/trust_calculator.go:157`, `:860`, `apps/backend/internal/application/agent_service.go:540`, `:579`, `:674`, `:686`, `:1048`, `:1165`, `:1183`, `:2345`, `:2746`, `:2780`, `:2815`, `apps/backend/internal/application/atc_issuance_service.go:205`, `apps/backend/internal/application/capability_service.go:394`, `:471`, `apps/backend/internal/application/detection_service.go:478`, `apps/backend/cmd/server/trust_reevaluation.go:152`, `apps/backend/internal/interfaces/http/handlers/trust_score_handler.go:100`, `:174`, `:236` |
| A calculation record of an agent's score | `apps/backend/internal/infrastructure/repository/trust_score_repository.go:24`, `:173`, `apps/backend/internal/application/agent_service.go:550`, `:715`, `:1195`, `:1840`, `apps/backend/internal/application/authorization_transitions.go:102`, `apps/backend/internal/application/detection_service.go:511`, `apps/backend/internal/application/trust_calculator.go:874`, `apps/backend/cmd/server/trust_reevaluation.go:165` |
| The penalty shown on a violation row | `apps/backend/internal/infrastructure/repository/capability_repository.go:347`, `apps/backend/internal/application/agent_service.go:1494`, `:1624`, `:1689`, `:1797`, `:3157`, `:3162`, `:3165`, `:3168`, `:3171`, `:3175`, `:3188`, `apps/backend/internal/application/capability_service.go:146` |
| The impact shown on a capability report | `apps/backend/internal/application/detection_service.go:495` |
| A copy of the score on a verification event | `apps/backend/internal/infrastructure/repository/verification_event_repository.go:57` |
| The tool server's score | `apps/backend/internal/infrastructure/repository/mcp_repository.go:24`, `apps/backend/migrations/094_mcp_trust_score_mirror_trigger.sql:24`, `:51` |
| A calculation of a tool server's score | `apps/backend/internal/application/mcp_trust_calculator.go:80`, `apps/backend/internal/application/mcp_service.go:101`, `apps/backend/internal/application/mcp_trust_rescore.go:87` |
| A calculation record of a tool server's score | `apps/backend/internal/infrastructure/repository/mcp_trust_score_repository.go:26`, `apps/backend/internal/application/mcp_trust_calculator.go:504` |
| A history row for each change of a tool server's score | `apps/backend/migrations/051_add_mcp_trust_scores.sql:49`, `apps/backend/migrations/104_normalize_mcp_trust_score_scale.sql:72` |
| A copy of both parties' scores on an agent-to-agent task | `apps/backend/internal/infrastructure/repository/a2a_repository.go:740` |
| The score one agent holds about a peer | `apps/backend/internal/infrastructure/repository/a2a_repository.go:1112`, `apps/backend/migrations/095_a2a_peer_trust_aggregates_trigger.sql:40`, `:97` |
| The composite score of an agent in agent-to-agent tasks | `apps/backend/internal/infrastructure/repository/a2a_repository.go:1882`, `:2118`, `:2128`, `:2140`, `:2150`, `:2170` |
| The attester's score copied on an attestation | `apps/backend/internal/infrastructure/repository/a2a_repository.go:2446` |
| A minimum for agent-to-agent calls, set by an organisation | `apps/backend/internal/infrastructure/repository/a2a_repository.go:2788`, `:2844` |
| A minimum on a capability definition | `apps/backend/internal/infrastructure/repository/capability_repository.go:632`, `:664` |
| A minimum and an attenuation on a delegation | `apps/backend/internal/infrastructure/repository/a2a_delegation_repository.go:62`, `apps/backend/internal/application/a2a_delegation_service.go:96`, `:97`, `:108`, `:111`, `apps/backend/internal/domain/a2a_delegation_chain.go:106` |
| The effective trust of a delegation | `apps/backend/internal/domain/a2a_delegation_chain.go:93`, `:101`, `:103`, `:115`, `:123`, `sdk/typescript/src/crypto/delegation.ts:499`, `:553` |
| Stored values rewritten once by a migration | `apps/backend/migrations/029_set_default_values_for_trust_score_factors.sql:17`, `apps/backend/migrations/030_fix_agents_trust_score_scale.sql:12`, `apps/backend/migrations/031_normalize_trust_scores.sql:25`, `:30`, `apps/backend/migrations/032_sync_trust_scores.sql:15`, `apps/backend/migrations/061_fix_trust_score_history_scale.sql:22`, `:23`, `apps/backend/migrations/075_add_min_trust_score_to_capability_definitions.sql:8`, `apps/backend/migrations/104_normalize_mcp_trust_score_scale.sql:60`, `:93`, `:97`, `apps/backend/migrations/112_trust_score_low_threshold_key_and_scale.sql:25`, `:42`, `apps/backend/migrations/114_rescale_mcp_policy_min_trust_score.sql:97` |

### 2.3 Where a trust value is compared with a limit

Each line is a comparison of a trust value with a limit, with a fixed number or with another trust value, or the limit itself where the code fixes one. What follows from a comparison is not written here. The lines were found in two ways. One was reading the code. The other was listing the lines of the backend's Go files and of the SDKs' sources where the search of this section finds the word beside a comparison sign, leaving out a comparison with nothing (nil, null, an empty string), and reading each line of that list. A comparison on a line without the word may be missing. The comparisons in the web application and in the backend's SQL and shell files are in section 2.5 and are not picked out here. Row 19 of the build order turns this list into a test.

| compared value | lines |
| --- | --- |
| The agent's score | `apps/backend/internal/application/security_policy_service.go:195`, `:373`, `:450`, `:479`, `apps/backend/internal/application/agent_service.go:114`, `:1896`, `:3053`, `:3059`, `:3066`, `apps/backend/internal/application/capability_service.go:161`, `:177`, `:224`, `apps/backend/internal/application/agent_registration_verification.go:269`, `apps/backend/internal/interfaces/http/handlers/verification_handler.go:1086`, `:1087`, `:1119`, `apps/backend/internal/application/a2a_service.go:1242`, `:1381`, `apps/backend/internal/application/mcp_attestation_service.go:348`, `:385`, `apps/backend/internal/application/alert_service.go:248`, `apps/backend/internal/application/tag_service.go:444`, `:447`, `apps/backend/internal/application/security_service.go:160`, `:163`, `:198`, `:201`, `apps/backend/internal/application/compliance_service.go:210`, `:599`, `:601`, `:603`, `:708`, `:771`, `:1016`, `:1040`, `:1055`, `:1136`, `:1390`, `:1421`, `:1471`, `:1489`, `:1514`, `:1616`, `:2470`, `:2480`, `:2482`, `:2484`, `:2493`, `:2793`, `:2795`, `:2797`, `:2804`, `:2806`, `apps/backend/internal/infrastructure/repository/security_repository.go:507`, `apps/backend/internal/interfaces/http/handlers/analytics_handler.go:298`, `:299`, `:300`, `:301`, `:461`, `:462`, `:463`, `:464`, `apps/backend/internal/interfaces/http/handlers/security_handler.go:257`, `apps/backend/internal/application/drift_detection_service.go:213`, `apps/backend/internal/infrastructure/repository/agent_repository.go:52`, `apps/backend/cmd/server/trust_reevaluation.go:161` |
| The composite score of an agent in agent-to-agent tasks | `apps/backend/internal/application/a2a_service.go:1126`, `:1547`, `apps/backend/internal/infrastructure/repository/a2a_repository.go:572`, `:585`, `apps/backend/internal/interfaces/http/handlers/a2a_handler.go:344`, `:756`, `:784`, `:1607`, `sdk/java/src/main/java/org/opena2a/aim/a2a/A2ATrustScore.java:117` |
| A minimum for agent-to-agent calls, set by an organisation | `apps/backend/internal/application/a2a_service.go:1545` |
| A minimum on a capability definition | `apps/backend/internal/application/agent_service.go:2047` |
| A minimum and an attenuation on a delegation | `apps/backend/internal/domain/a2a_delegation_chain.go:105`, `:187`, `apps/backend/internal/application/a2a_delegation_service.go:121`, `:123` |
| The effective trust of a delegation | `apps/backend/internal/domain/a2a_delegation_chain.go:180`, `sdk/typescript/src/crypto/delegation.ts:554` |
| The tool server's score | `apps/backend/internal/application/mcp_policy_evaluator.go:207` |
| A minimum for tool servers, set in a policy | `apps/backend/internal/domain/security_policy.go:286` |
| The trust level of a credential | `apps/backend/internal/application/fga_engine.go:1079`, `apps/backend/internal/application/atc_issuance_service.go:313`, `:422`, `apps/backend/internal/infrastructure/atx/signed_bytes.go:119` |
| The attester's score copied on an attestation | `apps/backend/internal/infrastructure/repository/a2a_repository.go:2466` |
| A copy of the score on a verification event | `apps/backend/internal/interfaces/http/handlers/verification_handler.go:1749` |
| A limit fixed in the code | `apps/backend/internal/application/security_policy_service.go:327`, `:405`, `:406`, `apps/backend/internal/application/agent_registration_verification.go:41`, `apps/backend/internal/interfaces/http/handlers/verification_handler.go:1040`, `:1041`, `:1042`, `:1043`, `apps/backend/internal/application/a2a_service.go:71`, `:1227`, `apps/backend/internal/application/alert_service.go:245`, `apps/backend/internal/application/atc_issuance_service.go:40`, `apps/backend/internal/application/drift_detection_service.go:26`, `apps/backend/internal/application/mcp_attestation_service.go:67`, `:72`, `apps/backend/internal/domain/a2a_delegation_chain.go:16`, `:17`, `apps/backend/internal/interfaces/http/handlers/a2a_handler.go:754`, `:782`, `apps/backend/cmd/server/trust_reevaluation.go:26` |

### 2.4 Where a trust value is served

The routes carry the agent's score, its history, a write by an administrator, a recalculation, the trust group, the trends, the agent-to-agent values and the verdict on a delegation chain. A route that returns a whole record, such as an agent or a tool server, carries the score that record holds. Those routes are not listed here. The fields they return are in section 2.1. The credential is signed over a score and a trust level. The backend calculates the score and asks the registry to issue the credential.

| served as | lines |
| --- | --- |
| A route of the server | `apps/backend/cmd/server/main.go:2140`, `:2141`, `:2142`, `:2143`, `:2173`, `:2174`, `:2175`, `:2176`, `:2177`, `:2382`, `:2533`, `:2534`, `:2535`, `:2562`, `:2567`, `:2587`, `:2588`, `:2589`, `:2597` |
| A webhook | `apps/backend/internal/application/webhook_events.go:70` |
| A metric | `apps/backend/internal/infrastructure/metrics/prometheus.go:300` |
| A signed credential | `apps/backend/internal/infrastructure/atx/signed_bytes.go:117`, `:118`, `apps/backend/internal/infrastructure/registry/atc_client.go:88`, `:89` |

### 2.5 Every line that holds the word

This is the whole result of the search, one row for each file. A line here holds the word. It stores, writes, reads, compares, carries or shows a trust value, or it mentions one in a comment, or it uses the word for another thing. The search does not tell these apart, and the table does not either. A line that handles a trust value without the word is not in the table.

| area | lines |
| --- | --- |
| Backend, migrations | `apps/backend/migrations/001_initial_schema.sql:55`, `:66`, `:90`, `:91`, `:99`, `:108`, `:109`, `:110` |
| Backend, migrations | `apps/backend/migrations/004_create_mcp_servers_table.sql:19`, `:31` |
| Backend, migrations | `apps/backend/migrations/005_create_verification_events_table.sql:30`, `:97`, `:101` |
| Backend, migrations | `apps/backend/migrations/009_create_security_policies_table.sql:34` |
| Backend, migrations | `apps/backend/migrations/010_create_analytics_tables.sql:96`, `:119`, `:121`, `:126`, `:127`, `:140`, `:141`, `:182`, `:183`, `:186`, `:187`, `:190`, `:197`, `:198`, `:206`, `:207`, `:210`, `:211`, `:219` |
| Backend, migrations | `apps/backend/migrations/015_add_default_security_policies.sql:21`, `:38`, `:39`, `:40`, `:43`, `:108`, `:125`, `:126`, `:127`, `:130` |
| Backend, migrations | `apps/backend/migrations/017_create_capability_violations_table.sql:10` |
| Backend, migrations | `apps/backend/migrations/018_create_operational_metrics_tables.sql:1`, `:2` |
| Backend, migrations | `apps/backend/migrations/019_update_trust_scores_schema_for_8_factors.sql:1`, `:2`, `:5`, `:6`, `:7`, `:8`, `:9`, `:10`, `:11`, `:12`, `:15`, `:16`, `:17`, `:18`, `:19`, `:20`, `:21` |
| Backend, migrations | `apps/backend/migrations/020_create_webhooks_tables.sql:29`, `:52` |
| Backend, migrations | `apps/backend/migrations/026_create_agent_capability_reports_table.sql:16`, `:33` |
| Backend, migrations | `apps/backend/migrations/028_add_factors_column_to_trust_scores.sql:1`, `:5`, `:8` |
| Backend, migrations | `apps/backend/migrations/029_set_default_values_for_trust_score_factors.sql:1`, `:6`, `:17` |
| Backend, migrations | `apps/backend/migrations/030_fix_agents_trust_score_scale.sql:1`, `:4`, `:5`, `:7`, `:9`, `:11`, `:13`, `:14`, `:15`, `:19`, `:22`, `:23` |
| Backend, migrations | `apps/backend/migrations/031_normalize_trust_scores.sql:1`, `:2`, `:14`, `:16`, `:17`, `:19`, `:23`, `:25`, `:26`, `:27`, `:29`, `:31`, `:32`, `:35`, `:36`, `:37`, `:39`, `:40`, `:41`, `:44`, `:47`, `:48`, `:59`, `:61`, `:63`, `:66`, `:69` |
| Backend, migrations | `apps/backend/migrations/032_add_changed_by_to_trust_score_history.sql:1`, `:2`, `:3`, `:7`, `:11`, `:12`, `:16`, `:21`, `:30`, `:33`, `:41`, `:42`, `:52` |
| Backend, migrations | `apps/backend/migrations/032_sync_trust_scores.sql:1`, `:3`, `:4`, `:7`, `:9`, `:11`, `:14`, `:16`, `:22`, `:26`, `:38`, `:42`, `:45`, `:47`, `:57`, `:62`, `:73`, `:76` |
| Backend, migrations | `apps/backend/migrations/045_add_audit_id_to_alerts.sql:21` |
| Backend, migrations | `apps/backend/migrations/051_add_mcp_trust_scores.sql:1`, `:2`, `:4`, `:5`, `:16`, `:17`, `:18`, `:20`, `:21`, `:25`, `:34`, `:35`, `:36`, `:39`, `:40`, `:41`, `:42`, `:44`, `:45`, `:46`, `:48`, `:49`, `:53`, `:54`, `:57`, `:64`, `:65`, `:74`, `:75`, `:76`, `:77`, `:79` |
| Backend, migrations | `apps/backend/migrations/052_add_default_mcp_policies.sql:38`, `:39`, `:48`, `:75`, `:80`, `:159`, `:176`, `:177`, `:186`, `:213`, `:222` |
| Backend, migrations | `apps/backend/migrations/061_fix_trust_score_history_scale.sql:1`, `:3`, `:4`, `:7`, `:8`, `:11`, `:12`, `:15`, `:16`, `:18`, `:22`, `:23` |
| Backend, migrations | `apps/backend/migrations/066_create_a2a_tables.sql:106`, `:107`, `:108`, `:159`, `:160`, `:162`, `:182`, `:183`, `:184`, `:185`, `:194`, `:195`, `:198`, `:199`, `:245`, `:246`, `:248`, `:263`, `:264`, `:265`, `:351`, `:352`, `:353`, `:361`, `:362`, `:363`, `:379`, `:381` |
| Backend, migrations | `apps/backend/migrations/068_add_a2a_attestations.sql:28`, `:29` |
| Backend, migrations | `apps/backend/migrations/069_add_a2a_security_settings.sql:23`, `:25`, `:68`, `:100` |
| Backend, migrations | `apps/backend/migrations/075_add_min_trust_score_to_capability_definitions.sql:1`, `:2`, `:5`, `:8`, `:9`, `:10`, `:11`, `:13` |
| Backend, migrations | `apps/backend/migrations/077_add_trust_attenuation_to_a2a_delegation.sql:1`, `:2`, `:3`, `:5`, `:6`, `:8`, `:9` |
| Backend, migrations | `apps/backend/migrations/085_community_intelligence.sql:2`, `:13` |
| Backend, migrations | `apps/backend/migrations/090_add_execution_isolation.sql:1`, `:2`, `:20`, `:21` |
| Backend, migrations | `apps/backend/migrations/093_trust_score_mirror_trigger.sql:1`, `:2`, `:3`, `:8`, `:9`, `:15`, `:16`, `:26`, `:33`, `:40`, `:45`, `:48`, `:54`, `:56`, `:57`, `:59`, `:61`, `:62`, `:64`, `:68`, `:72` |
| Backend, migrations | `apps/backend/migrations/094_mcp_trust_score_mirror_trigger.sql:1`, `:2`, `:3`, `:5`, `:8`, `:9`, `:11`, `:12`, `:22`, `:24`, `:35`, `:40`, `:43`, `:49`, `:51`, `:52`, `:54`, `:56`, `:57`, `:59`, `:63`, `:67` |
| Backend, migrations | `apps/backend/migrations/095_a2a_peer_trust_aggregates_trigger.sql:1`, `:2`, `:6`, `:7`, `:8`, `:40`, `:43`, `:46`, `:50`, `:51`, `:56`, `:59`, `:60`, `:66`, `:69`, `:72`, `:73`, `:78`, `:81`, `:82`, `:95`, `:98`, `:102`, `:104`, `:105`, `:110`, `:114`, `:117`, `:120`, `:121` |
| Backend, migrations | `apps/backend/migrations/096_mcp_capabilities_cache_trigger.sql:36`, `:37` |
| Backend, migrations | `apps/backend/migrations/098_mcp_manifest_baselines.sql:8` |
| Backend, migrations | `apps/backend/migrations/101_create_user_feedback.sql:1`, `:2` |
| Backend, migrations | `apps/backend/migrations/103_persist_excluded_factors.sql:1`, `:7`, `:14`, `:17` |
| Backend, migrations | `apps/backend/migrations/104_normalize_mcp_trust_score_scale.sql:1`, `:4`, `:8`, `:12`, `:14`, `:15`, `:19`, `:20`, `:21`, `:32`, `:33`, `:36`, `:40`, `:46`, `:47`, `:48`, `:55`, `:61`, `:62`, `:66`, `:69`, `:72`, `:73`, `:75`, `:79`, `:82`, `:83`, `:85`, `:88`, `:89`, `:92`, `:93`, `:94`, `:95`, `:97`, `:101`, `:102`, `:104`, `:105`, `:107`, `:108`, `:110`, `:113`, `:114`, `:115`, `:117`, `:118`, `:123`, `:124`, `:125`, `:126` |
| Backend, migrations | `apps/backend/migrations/105_disable_unenforced_mcp_policies.sql:23`, `:24`, `:36`, `:40`, `:46` |
| Backend, migrations | `apps/backend/migrations/106_convert_naked_timestamps_to_timestamptz.sql:167` |
| Backend, migrations | `apps/backend/migrations/108_add_isolation_attestation_verification.sql:1` |
| Backend, migrations | `apps/backend/migrations/110_fga_context_rules_on_unavailable.sql:9` |
| Backend, migrations | `apps/backend/migrations/112_trust_score_low_threshold_key_and_scale.sql:1`, `:2`, `:4`, `:5`, `:6`, `:7`, `:8`, `:10`, `:14`, `:15`, `:16`, `:17`, `:21`, `:22`, `:27`, `:34`, `:35`, `:45`, `:46`, `:48`, `:50`, `:51`, `:52` |
| Backend, migrations | `apps/backend/migrations/114_rescale_mcp_policy_min_trust_score.sql:1`, `:4`, `:8`, `:35`, `:60`, `:61`, `:67`, `:71`, `:74`, `:75`, `:76`, `:81`, `:86`, `:89`, `:92`, `:100`, `:101`, `:105`, `:106` |
| Backend, migrations | `apps/backend/migrations/124_verification_events_source.sql:6`, `:15` |
| Backend, migrations | `apps/backend/migrations/126_remove_row_of_renumbered_drop_password_reset_expires.sql:5`, `:11` |
| Backend, migrations | `apps/backend/migrations/130_seeded_mcp_allowlist_admits_logging_and_completions.sql:1`, `:25` |
| Backend, migrations | `apps/backend/migrations/133_registry_atc_revocations.sql:3` |
| Backend, migrations | `apps/backend/migrations/148_agent_security_contexts.sql:14`, `:15`, `:25`, `:26` |
| Backend, repositories | `apps/backend/internal/infrastructure/repository/a2a_delegation_repository.go:39`, `:64`, `:71`, `:172` |
| Backend, repositories | `apps/backend/internal/infrastructure/repository/a2a_repository.go:224`, `:228`, `:551`, `:553`, `:566`, `:570`, `:572`, `:575`, `:583`, `:585`, `:589`, `:592`, `:601`, `:610`, `:616`, `:617`, `:626`, `:630`, `:744`, `:771`, `:772`, `:791`, `:805`, `:904`, `:922`, `:938`, `:967`, `:984`, `:985`, `:1016`, `:1017`, `:1019`, `:1020`, `:1039`, `:1056`, `:1057`, `:1084`, `:1085`, `:1087`, `:1088`, `:1097`, `:1100`, `:1101`, `:1105`, `:1106`, `:1107`, `:1110`, `:1112`, `:1117`, `:1130`, `:1131`, `:1132`, `:1138`, `:1139`, `:1144`, `:1145`, `:1146`, `:1147`, `:1148`, `:1149`, `:1150`, `:1151`, `:1152`, `:1153`, `:1154`, `:1155`, `:1156`, `:1157`, `:1158`, `:1159`, `:1160`, `:1163`, `:1166`, `:1172`, `:1179`, `:1181`, `:1184`, `:1187`, `:1194`, `:1196`, `:1198`, `:1200`, `:1203`, `:1210`, `:1212`, `:1213`, `:1214`, `:1217`, `:1220`, `:1222`, `:1223`, `:1224`, `:1229`, `:1234`, `:1235`, `:1236`, `:1238`, `:1241`, `:1242`, `:1243`, `:1244`, `:1245`, `:1246`, `:1247`, `:1248`, `:1249`, `:1253`, `:1254`, `:1255`, `:1258`, `:1259`, `:1266`, `:1270`, `:1272`, `:1273`, `:1277`, `:1281`, `:1283`, `:1284`, `:1287`, `:1290`, `:1293`, `:1296`, `:1299`, `:1303`, `:1305`, `:1306`, `:1308`, `:1311`, `:1312`, `:1313`, `:1314`, `:1315`, `:1316`, `:1317`, `:1318`, `:1319`, `:1323`, `:1324`, `:1325`, `:1328`, `:1329`, `:1332`, `:1336`, `:1338`, `:1339`, `:1343`, `:1347`, `:1349`, `:1350`, `:1353`, `:1356`, `:1359`, `:1361`, `:1463`, `:1863`, `:1866`, `:1867`, `:1873`, `:1875`, `:1876`, `:1877`, `:1880`, `:1882`, `:1886`, `:1899`, `:1900`, `:1922`, `:1923`, `:1934`, `:1940`, `:1946`, `:1949`, `:1953`, `:1955`, `:1968`, `:1983`, `:1998`, `:1999`, `:2002`, `:2011`, `:2013`, `:2016`, `:2021`, `:2024`, `:2030`, `:2038`, `:2041`, `:2044`, `:2050`, `:2054`, `:2056`, `:2058`, `:2071`, `:2082`, `:2097`, `:2098`, `:2101`, `:2113`, `:2118`, `:2121`, `:2122`, `:2123`, `:2128`, `:2131`, `:2132`, `:2133`, `:2140`, `:2143`, `:2144`, `:2145`, `:2150`, `:2153`, `:2154`, `:2155`, `:2168`, `:2170`, `:2449`, `:2462`, `:2466`, `:2467`, `:2481`, `:2497`, `:2507`, `:2521`, `:2552`, `:2553`, `:2569`, `:2621`, `:2790`, `:2798`, `:2807`, `:2819`, `:2845`, `:2854` |
| Backend, repositories | `apps/backend/internal/infrastructure/repository/agent_repository.go:41`, `:52`, `:53`, `:72`, `:126`, `:184`, `:243`, `:438`, `:478`, `:557`, `:620`, `:768`, `:818`, `:881`, `:882`, `:885`, `:915`, `:964`, `:1035`, `:1084`, `:1149`, `:1193`, `:1343`, `:1362`, `:1382`, `:1409`, `:1425` |
| Backend, repositories | `apps/backend/internal/infrastructure/repository/agent_transition_statements.go:147` |
| Backend, repositories | `apps/backend/internal/infrastructure/repository/capability_repository.go:349`, `:362`, `:376`, `:395`, `:432`, `:455`, `:488`, `:524`, `:553`, `:582`, `:603`, `:633`, `:649`, `:665`, `:674`, `:697` |
| Backend, repositories | `apps/backend/internal/infrastructure/repository/isolation_attestation_repository.go:11` |
| Backend, repositories | `apps/backend/internal/infrastructure/repository/mcp_attestation_repository.go:105`, `:123`, `:137`, `:147`, `:148`, `:168`, `:188`, `:202`, `:212`, `:213` |
| Backend, repositories | `apps/backend/internal/infrastructure/repository/mcp_repository.go:27`, `:53`, `:76`, `:107`, `:173`, `:181`, `:214`, `:266`, `:292`, `:341`, `:367`, `:411`, `:412`, `:414`, `:417`, `:420`, `:421`, `:426`, `:524`, `:558`, `:601`, `:614` |
| Backend, repositories | `apps/backend/internal/infrastructure/repository/mcp_trust_score_repository.go:13`, `:14`, `:18`, `:19`, `:20`, `:23`, `:24`, `:26`, `:50`, `:56`, `:57`, `:61`, `:62`, `:65`, `:71`, `:85`, `:88`, `:99`, `:100`, `:103`, `:111`, `:115`, `:117`, `:130`, `:144`, `:145`, `:148`, `:150`, `:158`, `:162`, `:164`, `:172`, `:180` |
| Backend, repositories | `apps/backend/internal/infrastructure/repository/nanomind_tme_repository.go:13`, `:25` |
| Backend, repositories | `apps/backend/internal/infrastructure/repository/security_repository.go:501`, `:502`, `:507`, `:508`, `:511`, `:514`, `:515`, `:517`, `:535`, `:591`, `:592`, `:594`, `:595`, `:611`, `:612`, `:615`, `:616`, `:617`, `:639`, `:774`, `:789` |
| Backend, repositories | `apps/backend/internal/infrastructure/repository/trust_score_repository.go:12`, `:16`, `:17`, `:20`, `:21`, `:24`, `:74`, `:78`, `:79`, `:87`, `:93`, `:119`, `:120`, `:128`, `:140`, `:142`, `:169`, `:171`, `:173`, `:178`, `:186`, `:188`, `:191`, `:193`, `:205`, `:207`, `:212` |
| Backend, repositories | `apps/backend/internal/infrastructure/repository/user_feedback_repository.go:71` |
| Backend, repositories | `apps/backend/internal/infrastructure/repository/verification_event_repository.go:26`, `:36`, `:41`, `:60`, `:78`, `:90`, `:110`, `:206`, `:237`, `:331`, `:362`, `:456`, `:487`, `:576`, `:607`, `:699`, `:706`, `:710`, `:725`, `:726`, `:727`, `:820`, `:927`, `:958`, `:1135`, `:1167`, `:1247` |
| Backend, application services | `apps/backend/internal/application/a2a_delegation_service.go:30`, `:53`, `:54`, `:96`, `:97`, `:107`, `:108`, `:110`, `:111`, `:121`, `:122`, `:123`, `:124` |
| Backend, application services | `apps/backend/internal/application/a2a_service.go:70`, `:71`, `:88`, `:89`, `:94`, `:120`, `:122`, `:132`, `:147`, `:149`, `:165`, `:167`, `:355`, `:356`, `:359`, `:370`, `:376`, `:378`, `:379`, `:380`, `:381`, `:654`, `:691`, `:719`, `:722`, `:723`, `:724`, `:728`, `:732`, `:733`, `:734`, `:737`, `:738`, `:739`, `:742`, `:743`, `:744`, `:751`, `:756`, `:759`, `:760`, `:764`, `:767`, `:772`, `:773`, `:774`, `:779`, `:780`, `:806`, `:807`, `:808`, `:809`, `:811`, `:812`, `:822`, `:823`, `:875`, `:877`, `:878`, `:880`, `:881`, `:1015`, `:1017`, `:1020`, `:1026`, `:1035`, `:1054`, `:1055`, `:1088`, `:1102`, `:1104`, `:1105`, `:1109`, `:1110`, `:1124`, `:1125`, `:1126`, `:1130`, `:1192`, `:1194`, `:1206`, `:1214`, `:1215`, `:1227`, `:1237`, `:1242`, `:1243`, `:1260`, `:1376`, `:1381`, `:1382`, `:1409`, `:1471`, `:1544`, `:1545`, `:1546`, `:1547`, `:1548`, `:1638`, `:1806`, `:1853`, `:1854`, `:1855`, `:1857`, `:1873`, `:1880`, `:1881`, `:1884`, `:1886`, `:1887`, `:1889`, `:1903`, `:1905`, `:1929` |
| Backend, application services | `apps/backend/internal/application/agent_identity_challenge_service.go:22`, `:25`, `:32`, `:34`, `:52`, `:75`, `:76`, `:140`, `:142`, `:144`, `:147`, `:166`, `:168`, `:171`, `:184`, `:187` |
| Backend, application services | `apps/backend/internal/application/agent_registration_verification.go:39`, `:41`, `:54`, `:249`, `:268`, `:269`, `:270`, `:271` |
| Backend, application services | `apps/backend/internal/application/agent_registry_revocation.go:34` |
| Backend, application services | `apps/backend/internal/application/agent_service.go:74`, `:75`, `:88`, `:98`, `:111`, `:112`, `:113`, `:114`, `:117`, `:118`, `:121`, `:122`, `:123`, `:127`, `:128`, `:131`, `:132`, `:133`, `:134`, `:136`, `:137`, `:138`, `:139`, `:143`, `:149`, `:153`, `:154`, `:157`, `:159`, `:163`, `:164`, `:165`, `:166`, `:167`, `:169`, `:176`, `:178`, `:216`, `:217`, `:230`, `:231`, `:519`, `:532`, `:533`, `:534`, `:539`, `:540`, `:543`, `:545`, `:548`, `:550`, `:552`, `:555`, `:573`, `:578`, `:579`, `:581`, `:582`, `:584`, `:590`, `:620`, `:667`, `:670`, `:673`, `:674`, `:675`, `:677`, `:686`, `:687`, `:714`, `:715`, `:716`, `:720`, `:723`, `:1044`, `:1045`, `:1047`, `:1048`, `:1050`, `:1164`, `:1165`, `:1167`, `:1174`, `:1175`, `:1181`, `:1183`, `:1185`, `:1189`, `:1194`, `:1195`, `:1196`, `:1199`, `:1201`, `:1202`, `:1204`, `:1207`, `:1208`, `:1209`, `:1211`, `:1220`, `:1222`, `:1223`, `:1224`, `:1228`, `:1229`, `:1231`, `:1232`, `:1234`, `:1235`, `:1240`, `:1241`, `:1246`, `:1271`, `:1273`, `:1274`, `:1283`, `:1285`, `:1286`, `:1300`, `:1494`, `:1624`, `:1689`, `:1797`, `:1815`, `:1816`, `:1818`, `:1819`, `:1828`, `:1830`, `:1831`, `:1834`, `:1835`, `:1838`, `:1839`, `:1840`, `:1841`, `:1852`, `:1853`, `:1854`, `:1856`, `:1858`, `:1886`, `:1887`, `:1891`, `:1896`, `:1898`, `:1900`, `:1903`, `:1904`, `:1908`, `:1910`, `:1911`, `:1912`, `:1915`, `:1916`, `:1917`, `:1918`, `:1920`, `:1922`, `:1923`, `:2031`, `:2035`, `:2047`, `:2111`, `:2201`, `:2259`, `:2341`, `:2343`, `:2345`, `:2347`, `:2449`, `:2745`, `:2746`, `:2748`, `:2779`, `:2780`, `:2782`, `:2810`, `:2814`, `:2815`, `:2817`, `:3051`, `:3052`, `:3053`, `:3059`, `:3066`, `:3072`, `:3073`, `:3115`, `:3157`, `:3162`, `:3165`, `:3168`, `:3171`, `:3175`, `:3188`, `:3198`, `:3199`, `:3202` |
| Backend, application services | `apps/backend/internal/application/alert_service.go:238`, `:239`, `:248`, `:251`, `:253`, `:254`, `:263`, `:284`, `:285`, `:683`, `:686`, `:687`, `:693`, `:694`, `:695`, `:698`, `:702`, `:703`, `:704`, `:705`, `:706`, `:723`, `:725`, `:726`, `:735`, `:737`, `:738`, `:752` |
| Backend, application services | `apps/backend/internal/application/atc_issuance_service.go:33`, `:35`, `:37`, `:40`, `:75`, `:78`, `:79`, `:85`, `:91`, `:105`, `:106`, `:116`, `:139`, `:175`, `:176`, `:205`, `:207`, `:273`, `:274`, `:277`, `:280`, `:307`, `:308`, `:310`, `:313`, `:314`, `:338`, `:347`, `:348`, `:365`, `:366`, `:375`, `:376`, `:380`, `:398`, `:399`, `:401`, `:416`, `:417`, `:419`, `:420`, `:421`, `:422`, `:423`, `:454` |
| Backend, application services | `apps/backend/internal/application/authorization_transitions.go:17`, `:31`, `:32`, `:48`, `:79`, `:81`, `:82`, `:94`, `:95`, `:99`, `:100`, `:102` |
| Backend, application services | `apps/backend/internal/application/capability_service.go:38`, `:50`, `:51`, `:53`, `:62`, `:63`, `:70`, `:71`, `:75`, `:77`, `:111`, `:146`, `:156`, `:157`, `:159`, `:160`, `:161`, `:162`, `:170`, `:173`, `:176`, `:177`, `:194`, `:215`, `:220`, `:224`, `:229`, `:230`, `:231`, `:268`, `:287`, `:293`, `:294`, `:296`, `:297`, `:300`, `:301`, `:302`, `:303`, `:304`, `:393`, `:394`, `:396`, `:470`, `:471`, `:473`, `:479`, `:481`, `:482`, `:483`, `:485`, `:486`, `:487`, `:488`, `:489`, `:710` |
| Backend, application services | `apps/backend/internal/application/compliance_service.go:28`, `:39`, `:123`, `:130`, `:138`, `:148`, `:209`, `:210`, `:212`, `:298`, `:304`, `:307`, `:309`, `:326`, `:333`, `:355`, `:356`, `:359`, `:375`, `:383`, `:394`, `:410`, `:598`, `:599`, `:601`, `:603`, `:613`, `:705`, `:707`, `:708`, `:712`, `:713`, `:714`, `:720`, `:721`, `:723`, `:770`, `:771`, `:776`, `:777`, `:784`, `:1015`, `:1016`, `:1021`, `:1022`, `:1036`, `:1038`, `:1039`, `:1040`, `:1044`, `:1045`, `:1050`, `:1052`, `:1054`, `:1055`, `:1057`, `:1060`, `:1135`, `:1136`, `:1140`, `:1141`, `:1148`, `:1151`, `:1331`, `:1385`, `:1386`, `:1387`, `:1390`, `:1417`, `:1418`, `:1421`, `:1468`, `:1471`, `:1479`, `:1480`, `:1481`, `:1483`, `:1485`, `:1487`, `:1489`, `:1510`, `:1511`, `:1514`, `:1596`, `:1614`, `:1615`, `:1616`, `:1622`, `:1623`, `:1967`, `:1975`, `:1979`, `:1980`, `:2350`, `:2379`, `:2453`, `:2455`, `:2470`, `:2479`, `:2480`, `:2482`, `:2484`, `:2493`, `:2494`, `:2509`, `:2526`, `:2792`, `:2793`, `:2795`, `:2797`, `:2804`, `:2806`, `:2814`, `:2815`, `:2875`, `:2877`, `:2885`, `:2922`, `:3140`, `:3202`, `:3207`, `:3217`, `:3377`, `:3378`, `:3379`, `:3380`, `:3443` |
| Backend, application services | `apps/backend/internal/application/detection_service.go:20`, `:31`, `:44`, `:56`, `:470`, `:476`, `:478`, `:480`, `:483`, `:485`, `:498`, `:502`, `:508`, `:509`, `:511`, `:514`, `:517`, `:520`, `:523`, `:525`, `:528`, `:549`, `:550`, `:552` |
| Backend, application services | `apps/backend/internal/application/drift_detection_service.go:17`, `:25`, `:26`, `:33`, `:60`, `:61`, `:115`, `:116`, `:118`, `:194`, `:195`, `:201`, `:209`, `:210`, `:213`, `:214`, `:217`, `:218`, `:219`, `:221`, `:223`, `:224` |
| Backend, application services | `apps/backend/internal/application/fga_engine.go:277`, `:278`, `:279`, `:280`, `:281`, `:286`, `:287`, `:545`, `:573`, `:574`, `:575`, `:808`, `:835`, `:836`, `:837`, `:1011`, `:1079`, `:1081`, `:1397`, `:1399`, `:1400`, `:1401`, `:1404`, `:1407`, `:1410`, `:1412`, `:1413` |
| Backend, application services | `apps/backend/internal/application/mcp_attestation_service.go:31`, `:34`, `:64`, `:66`, `:67`, `:69`, `:71`, `:72`, `:95`, `:96`, `:97`, `:102`, `:105`, `:106`, `:107`, `:112`, `:261`, `:269`, `:305`, `:308`, `:310`, `:339`, `:342`, `:343`, `:345`, `:346`, `:348`, `:349`, `:350`, `:351`, `:358`, `:360`, `:361`, `:366`, `:367`, `:377`, `:381`, `:384`, `:385`, `:386`, `:387`, `:392`, `:394`, `:395`, `:400`, `:409`, `:411`, `:546`, `:597`, `:601`, `:615`, `:618`, `:624`, `:632`, `:638`, `:639`, `:640`, `:642`, `:643`, `:657`, `:659`, `:669`, `:1201`, `:1227`, `:1432` |
| Backend, application services | `apps/backend/internal/application/mcp_capability_service.go:211` |
| Backend, application services | `apps/backend/internal/application/mcp_manifest_service.go:40`, `:124`, `:158`, `:195` |
| Backend, application services | `apps/backend/internal/application/mcp_policy_evaluator.go:26`, `:27`, `:206`, `:207`, `:209`, `:213`, `:214`, `:215`, `:456` |
| Backend, application services | `apps/backend/internal/application/mcp_service.go:37`, `:41`, `:43`, `:59`, `:74`, `:78`, `:79`, `:80`, `:97`, `:98`, `:101`, `:103`, `:106`, `:280`, `:283`, `:285`, `:286`, `:388`, `:608`, `:643`, `:648`, `:668`, `:850`, `:883`, `:926` |
| Backend, application services | `apps/backend/internal/application/mcp_trust_calculator.go:14`, `:15`, `:26`, `:31`, `:34`, `:35`, `:40`, `:41`, `:49`, `:50`, `:55`, `:56`, `:57`, `:62`, `:66`, `:78`, `:80`, `:102`, `:113`, `:114`, `:115`, `:147`, `:194`, `:251`, `:257`, `:292`, `:347`, `:375`, `:395`, `:404`, `:421`, `:429`, `:471`, `:472`, `:479`, `:482`, `:487`, `:488`, `:489`, `:492`, `:494`, `:498`, `:501`, `:503`, `:504`, `:505`, `:512`, `:513`, `:514`, `:515`, `:517`, `:520`, `:521`, `:522`, `:523`, `:525` |
| Backend, application services | `apps/backend/internal/application/mcp_trust_rescore.go:11`, `:14`, `:24`, `:26`, `:40`, `:41`, `:51`, `:57`, `:65`, `:66`, `:71`, `:74`, `:82`, `:87`, `:88`, `:98` |
| Backend, application services | `apps/backend/internal/application/registry_bridge_service.go:110`, `:112`, `:168`, `:169` |
| Backend, application services | `apps/backend/internal/application/security_policy_service.go:21`, `:50`, `:57`, `:66`, `:67`, `:74`, `:78`, `:92`, `:94`, `:102`, `:108`, `:191`, `:192`, `:194`, `:195`, `:226`, `:227`, `:229`, `:230`, `:231`, `:235`, `:237`, `:243`, `:244`, `:320`, `:321`, `:322`, `:323`, `:325`, `:326`, `:327`, `:329`, `:330`, `:332`, `:333`, `:336`, `:339`, `:341`, `:348`, `:349`, `:351`, `:370`, `:372`, `:373`, `:374`, `:377`, `:378`, `:395`, `:396`, `:397`, `:399`, `:400`, `:401`, `:405`, `:406`, `:409`, `:410`, `:419`, `:420`, `:427`, `:432`, `:433`, `:446`, `:450`, `:454`, `:456`, `:457`, `:461`, `:462`, `:467`, `:471`, `:479`, `:483`, `:485`, `:486`, `:490`, `:491`, `:493`, `:503`, `:504`, `:507`, `:515`, `:525`, `:533`, `:543`, `:547`, `:901` |
| Backend, application services | `apps/backend/internal/application/security_service.go:91`, `:157`, `:158`, `:160`, `:163`, `:169`, `:172`, `:174`, `:176`, `:177`, `:195`, `:196`, `:198`, `:201`, `:207`, `:210`, `:212`, `:214`, `:215` |
| Backend, application services | `apps/backend/internal/application/tag_service.go:277`, `:303`, `:304`, `:314`, `:431`, `:433`, `:434`, `:440`, `:441`, `:444`, `:445`, `:447`, `:448`, `:451`, `:528`, `:554`, `:555`, `:562` |
| Backend, application services | `apps/backend/internal/application/trust_calculator.go:25`, `:26`, `:27`, `:28`, `:40`, `:50`, `:51`, `:52`, `:58`, `:59`, `:60`, `:69`, `:70`, `:71`, `:78`, `:79`, `:80`, `:100`, `:106`, `:112`, `:119`, `:120`, `:124`, `:126`, `:130`, `:131`, `:133`, `:137`, `:143`, `:155`, `:157`, `:165`, `:176`, `:177`, `:206`, `:215`, `:250`, `:262`, `:263`, `:274`, `:275`, `:346`, `:393`, `:428`, `:455`, `:547`, `:568`, `:595`, `:691`, `:744`, `:777`, `:859`, `:860`, `:867`, `:873`, `:874`, `:878`, `:879`, `:880`, `:881`, `:885`, `:890`, `:891`, `:892`, `:895`, `:896`, `:897`, `:900`, `:902`, `:903`, `:909`, `:937`, `:974` |
| Backend, application services | `apps/backend/internal/application/verification_event_service.go:80`, `:84`, `:93`, `:94`, `:111`, `:184` |
| Backend, application services | `apps/backend/internal/application/webhook_events.go:51`, `:55`, `:56`, `:61`, `:65`, `:66`, `:67`, `:70`, `:71`, `:75`, `:76` |
| Backend, domain types | `apps/backend/internal/domain/a2a.go:114`, `:206`, `:207`, `:208`, `:253`, `:256`, `:257`, `:277`, `:278`, `:279`, `:280`, `:327`, `:330`, `:345`, `:360`, `:363`, `:365`, `:439`, `:474`, `:476`, `:483`, `:518`, `:519`, `:579`, `:580`, `:601`, `:602`, `:603`, `:604`, `:605`, `:606`, `:607`, `:624`, `:625`, `:626`, `:627`, `:629`, `:630`, `:694`, `:696`, `:723`, `:868`, `:869`, `:870` |
| Backend, domain types | `apps/backend/internal/domain/a2a_delegation_chain.go:16`, `:17`, `:44`, `:45`, `:46`, `:48`, `:49`, `:57`, `:58`, `:69`, `:70`, `:72`, `:73`, `:89`, `:91`, `:92`, `:93`, `:100`, `:101`, `:103`, `:105`, `:106`, `:113`, `:114`, `:115`, `:116`, `:123`, `:130`, `:166`, `:167`, `:174`, `:175`, `:177`, `:178`, `:180`, `:181`, `:190`, `:192`, `:196` |
| Backend, domain types | `apps/backend/internal/domain/agent.go:44`, `:77`, `:198` |
| Backend, domain types | `apps/backend/internal/domain/alert.go:15`, `:16`, `:21`, `:22`, `:24` |
| Backend, domain types | `apps/backend/internal/domain/atc/verifier.go:11`, `:100`, `:130`, `:137`, `:138`, `:166` |
| Backend, domain types | `apps/backend/internal/domain/audit_log.go:68` |
| Backend, domain types | `apps/backend/internal/domain/capability.go:43`, `:84`, `:93`, `:94` |
| Backend, domain types | `apps/backend/internal/domain/community_intelligence.go:9`, `:21`, `:23`, `:30`, `:40` |
| Backend, domain types | `apps/backend/internal/domain/compliance.go:157`, `:170`, `:171`, `:182`, `:296`, `:297`, `:298`, `:299` |
| Backend, domain types | `apps/backend/internal/domain/declared_purpose.go:37`, `:323` |
| Backend, domain types | `apps/backend/internal/domain/detection.go:193`, `:203`, `:211`, `:212` |
| Backend, domain types | `apps/backend/internal/domain/email.go:64` |
| Backend, domain types | `apps/backend/internal/domain/isolation.go:94` |
| Backend, domain types | `apps/backend/internal/domain/mcp_attestation.go:196`, `:204` |
| Backend, domain types | `apps/backend/internal/domain/mcp_server.go:33`, `:81` |
| Backend, domain types | `apps/backend/internal/domain/mcp_trust_score.go:9`, `:11`, `:53`, `:54`, `:58`, `:64`, `:65`, `:66`, `:67`, `:68`, `:69`, `:70`, `:73`, `:74`, `:78`, `:86`, `:87`, `:88`, `:89` |
| Backend, domain types | `apps/backend/internal/domain/registry_atc_revocation.go:10` |
| Backend, domain types | `apps/backend/internal/domain/risk_detector.go:252` |
| Backend, domain types | `apps/backend/internal/domain/security.go:118`, `:140`, `:141`, `:144`, `:149` |
| Backend, domain types | `apps/backend/internal/domain/security_policy.go:19`, `:118`, `:119`, `:121`, `:122`, `:221`, `:233`, `:276`, `:277`, `:286`, `:288`, `:289`, `:290` |
| Backend, domain types | `apps/backend/internal/domain/trust_score.go:9`, `:10`, `:11`, `:40`, `:41`, `:45`, `:55`, `:65`, `:66`, `:67`, `:68`, `:69`, `:70`, `:71`, `:75`, `:76`, `:77`, `:81`, `:89`, `:90`, `:91`, `:92` |
| Backend, domain types | `apps/backend/internal/domain/user_feedback.go:10`, `:21` |
| Backend, domain types | `apps/backend/internal/domain/verification_event.go:29`, `:117`, `:208`, `:216` |
| Backend, domain types | `apps/backend/internal/domain/webhook.go:24`, `:25`, `:26`, `:50`, `:51` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/a2a_delegation_handler.go:70`, `:71`, `:159` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/a2a_failures.go:81`, `:88`, `:168`, `:170`, `:173`, `:174`, `:181` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/a2a_handler.go:311`, `:318`, `:321`, `:322`, `:323`, `:325`, `:331`, `:342`, `:343`, `:344`, `:346`, `:348`, `:356`, `:357`, `:358`, `:379`, `:390`, `:395`, `:396`, `:406`, `:407`, `:408`, `:420`, `:421`, `:423`, `:425`, `:434`, `:440`, `:445`, `:583`, `:651`, `:753`, `:754`, `:755`, `:756`, `:757`, `:761`, `:781`, `:782`, `:783`, `:784`, `:785`, `:797`, `:1073`, `:1076`, `:1079`, `:1087`, `:1585`, `:1586`, `:1587`, `:1589`, `:1596`, `:1605`, `:1606`, `:1607`, `:1609`, `:1611`, `:1624`, `:1635`, `:1698`, `:1700`, `:1702`, `:1707`, `:1708`, `:1710`, `:1711`, `:1715`, `:1741`, `:1744`, `:1746`, `:1756`, `:1757`, `:1759`, `:1760`, `:1766`, `:1767`, `:1768`, `:1769`, `:1773`, `:1775`, `:1778`, `:1780`, `:1781`, `:1783`, `:1794`, `:1806`, `:2022`, `:2024`, `:2030`, `:2035` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/admin_handler.go:1255`, `:1264`, `:1267`, `:1268`, `:1270`, `:1324` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/agent_handler.go:27`, `:45`, `:59`, `:77`, `:90`, `:101`, `:172`, `:707`, `:716`, `:858`, `:1802`, `:1819`, `:1822`, `:1823`, `:1824`, `:1825`, `:1832`, `:1833`, `:1834`, `:1835`, `:1838`, `:1839`, `:1840`, `:1841`, `:1849`, `:1850`, `:1851`, `:1852`, `:1910`, `:1911`, `:1912`, `:1917`, `:1921`, `:1922`, `:1946`, `:1949`, `:1964`, `:1965`, `:1967`, `:1979`, `:1980`, `:1984`, `:1990`, `:1996`, `:1997`, `:2009`, `:2011`, `:2015`, `:2016`, `:2017`, `:2018`, `:2025`, `:2026`, `:2027`, `:2028`, `:2093`, `:2104`, `:2168`, `:2179`, `:2241`, `:2254`, `:2453` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/agent_identity_challenge_handler.go:56` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/aip_handler.go:59`, `:187`, `:188`, `:189`, `:206`, `:256` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/analytics_handler.go:246`, `:247`, `:248`, `:255`, `:287`, `:291`, `:296`, `:298`, `:299`, `:300`, `:301`, `:302`, `:322`, `:328`, `:371`, `:414`, `:454`, `:459`, `:461`, `:462`, `:463`, `:464`, `:465`, `:485`, `:489`, `:531`, `:573`, `:1042`, `:1067`, `:1083`, `:1099`, `:1115`, `:1121`, `:1165`, `:1167`, `:1179`, `:1286`, `:1295`, `:1298`, `:1300`, `:1370`, `:1407`, `:1413` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/atc_issuance_handler.go:14`, `:40`, `:87`, `:107`, `:108`, `:116`, `:128` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/audit_log_member_view.go:76`, `:82` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/auth_refresh_handler.go:83`, `:234` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/authorize_handler.go:30` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/capability_request_handler.go:49`, `:413` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/detection_handler.go:239` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/interfaces.go:32`, `:33`, `:331`, `:334`, `:335`, `:336`, `:337`, `:338` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/issuer_handler.go:30` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/lifecycle_handler.go:48`, `:66`, `:152`, `:153`, `:157`, `:215`, `:234`, `:243` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/mcp_attestation_handler.go:172`, `:191` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/mcp_graph_handler.go:40`, `:42`, `:108`, `:123`, `:125`, `:221`, `:249`, `:265`, `:267`, `:305`, `:307`, `:347` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/mcp_handler.go:183`, `:704`, `:713`, `:1342` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/public_agent_handler.go:65`, `:185`, `:186`, `:200`, `:207`, `:208` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/public_mcp_handler.go:417`, `:432` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/recorded_client_ip.go:13`, `:14`, `:15` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/sdk_handler.go:597` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/security_handler.go:244`, `:256`, `:257`, `:258`, `:281` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/tenant_scope.go:199` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/trust_score_handler.go:12`, `:14`, `:19`, `:24`, `:25`, `:28`, `:29`, `:30`, `:36`, `:37`, `:38`, `:41`, `:42`, `:43`, `:50`, `:51`, `:52`, `:54`, `:57`, `:64`, `:71`, `:72`, `:99`, `:100`, `:103`, `:113`, `:119`, `:143`, `:144`, `:170`, `:171`, `:174`, `:177`, `:185`, `:205`, `:206`, `:232`, `:233`, `:235`, `:236`, `:239`, `:243`, `:244`, `:247`, `:252`, `:256`, `:317`, `:319`, `:360`, `:411`, `:436`, `:462`, `:468`, `:515`, `:568`, `:570`, `:604`, `:605`, `:608` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/verification_event_handler.go:182` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/verification_handler.go:30`, `:63`, `:72`, `:166`, `:174`, `:431`, `:433`, `:434`, `:569`, `:610`, `:612`, `:663`, `:685`, `:717`, `:804`, `:938`, `:939`, `:940`, `:941`, `:943`, `:978`, `:1036`, `:1038`, `:1040`, `:1041`, `:1042`, `:1043`, `:1046`, `:1060`, `:1074`, `:1083`, `:1086`, `:1087`, `:1088`, `:1089`, `:1091`, `:1092`, `:1097`, `:1099`, `:1105`, `:1109`, `:1112`, `:1115`, `:1118`, `:1119`, `:1120`, `:1332`, `:1551`, `:1552`, `:1553`, `:1554`, `:1586`, `:1747`, `:1748`, `:1749`, `:1750`, `:1751`, `:1776` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/middleware/auth.go:232` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/middleware/ed25519_agent_auth.go:156` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/middleware/input_validation.go:81` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/middleware/pqc_agent_auth.go:119` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/middleware/rate_limit.go:17`, `:18`, `:19`, `:21`, `:22`, `:24`, `:25`, `:29`, `:30`, `:31`, `:32`, `:39`, `:40`, `:46`, `:53`, `:61`, `:63`, `:68`, `:78`, `:79`, `:131`, `:155` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/middleware/cache.go:101`, `:102`, `:108` |
| Backend, other infrastructure | `apps/backend/internal/infrastructure/atc/atc_verifier.go:28`, `:31`, `:39`, `:42`, `:43`, `:48`, `:139`, `:140`, `:142`, `:149`, `:150`, `:303`, `:305`, `:306`, `:314`, `:316` |
| Backend, other infrastructure | `apps/backend/internal/infrastructure/atc/crl_client.go:93`, `:94`, `:163`, `:164`, `:179`, `:181`, `:343`, `:388`, `:390`, `:391`, `:392`, `:394`, `:395`, `:399`, `:401`, `:402`, `:405`, `:407`, `:409`, `:411`, `:415`, `:416`, `:418`, `:422`, `:425`, `:428`, `:429`, `:431`, `:436`, `:438`, `:441`, `:446`, `:452`, `:454`, `:455`, `:461`, `:502`, `:535`, `:643`, `:649`, `:650`, `:655`, `:656`, `:660`, `:661`, `:715` |
| Backend, other infrastructure | `apps/backend/internal/infrastructure/atc/server_verifier.go:11`, `:34` |
| Backend, other infrastructure | `apps/backend/internal/infrastructure/atx/canonical.go:1`, `:2` |
| Backend, other infrastructure | `apps/backend/internal/infrastructure/atx/parse.go:30`, `:33`, `:44`, `:45` |
| Backend, other infrastructure | `apps/backend/internal/infrastructure/atx/signed_bytes.go:26`, `:31`, `:32`, `:34`, `:42`, `:46`, `:117`, `:118`, `:119`, `:120`, `:132`, `:133`, `:163`, `:164`, `:264`, `:266`, `:267`, `:269`, `:274` |
| Backend, other infrastructure | `apps/backend/internal/infrastructure/atx/verify.go:58`, `:59`, `:81`, `:95`, `:141`, `:147`, `:210`, `:213`, `:218`, `:219` |
| Backend, other infrastructure | `apps/backend/internal/infrastructure/auth/client_mark.go:43` |
| Backend, other infrastructure | `apps/backend/internal/infrastructure/cache/redis.go:158`, `:159`, `:160`, `:207`, `:208`, `:209`, `:212`, `:213`, `:214` |
| Backend, other infrastructure | `apps/backend/internal/infrastructure/database/tenant_scope.go:40`, `:120` |
| Backend, other infrastructure | `apps/backend/internal/infrastructure/email/smtptest/server.go:97` |
| Backend, other infrastructure | `apps/backend/internal/infrastructure/email/templates/user_approved.html:164` |
| Backend, other infrastructure | `apps/backend/internal/infrastructure/email/templates/verification_reminder.html:83`, `:117`, `:122`, `:134` |
| Backend, other infrastructure | `apps/backend/internal/infrastructure/email/templates/welcome.html:136` |
| Backend, other infrastructure | `apps/backend/internal/infrastructure/metrics/prometheus.go:62`, `:64`, `:66`, `:67`, `:298`, `:300`, `:301` |
| Backend, other infrastructure | `apps/backend/internal/infrastructure/oauth/oidctest/provider.go:114` |
| Backend, other infrastructure | `apps/backend/internal/infrastructure/oauth/workload_token.go:174` |
| Backend, other infrastructure | `apps/backend/internal/infrastructure/registry/atc_client.go:3`, `:4`, `:64`, `:65`, `:73`, `:74`, `:88`, `:89`, `:100`, `:103`, `:114`, `:115`, `:172`, `:207` |
| Backend, other infrastructure | `apps/backend/internal/infrastructure/secrets/azkvtest/azkvtest.go:82`, `:107`, `:116` |
| Backend, other infrastructure | `apps/backend/internal/infrastructure/seed/default_policies.go:32`, `:46`, `:47`, `:48`, `:51`, `:76`, `:77`, `:78`, `:81`, `:106`, `:107`, `:111`, `:117`, `:121`, `:146`, `:147`, `:151`, `:157`, `:161` |
| Backend, commands | `apps/backend/cmd/backfill_policies/main.go:127`, `:128`, `:129`, `:132` |
| Backend, commands | `apps/backend/cmd/issuer-check/main.go:5`, `:115`, `:120`, `:129`, `:141`, `:155`, `:157`, `:193`, `:194`, `:213` |
| Backend, commands | `apps/backend/cmd/server/agent_bound_routes.go:122`, `:123` |
| Backend, commands | `apps/backend/cmd/server/main.go:392`, `:394`, `:395`, `:396`, `:397`, `:400`, `:401`, `:403`, `:404`, `:406`, `:409`, `:715`, `:722`, `:740`, `:742`, `:757`, `:783`, `:790`, `:808`, `:810`, `:825`, `:845`, `:850`, `:947`, `:948`, `:956`, `:962`, `:963`, `:964`, `:965`, `:967`, `:996`, `:997`, `:1041`, `:1048`, `:1065`, `:1066`, `:1068`, `:1069`, `:1074`, `:1087`, `:1091`, `:1099`, `:1103`, `:1126`, `:1129`, `:1130`, `:1135`, `:1178`, `:1179`, `:1185`, `:1194`, `:1196`, `:1210`, `:1254`, `:1422`, `:1427`, `:1485`, `:1549`, `:1564`, `:1565`, `:1635`, `:1925`, `:2122`, `:2139`, `:2140`, `:2141`, `:2142`, `:2143`, `:2144`, `:2146`, `:2170`, `:2171`, `:2172`, `:2173`, `:2174`, `:2175`, `:2176`, `:2177`, `:2382`, `:2532`, `:2533`, `:2534`, `:2535`, `:2559`, `:2566`, `:2567`, `:2587`, `:2588`, `:2589`, `:2597`, `:2897`, `:2900`, `:2904`, `:2911`, `:2914` |
| Backend, commands | `apps/backend/cmd/server/metrics_wiring.go:149` |
| Backend, commands | `apps/backend/cmd/server/sdk_api_routes.go:191`, `:196` |
| Backend, commands | `apps/backend/cmd/server/status_route.go:58` |
| Backend, commands | `apps/backend/cmd/server/trust_reevaluation.go:16`, `:17`, `:18`, `:19`, `:22`, `:23`, `:26`, `:29`, `:30`, `:35`, `:36`, `:37`, `:40`, `:41`, `:43`, `:45`, `:48`, `:49`, `:50`, `:51`, `:54`, `:55`, `:56`, `:59`, `:61`, `:62`, `:63`, `:66`, `:72`, `:73`, `:78`, `:80`, `:81`, `:82`, `:83`, `:86`, `:87`, `:94`, `:105`, `:106`, `:142`, `:143`, `:161`, `:168`, `:171`, `:177`, `:188`, `:190`, `:198`, `:202`, `:206`, `:212` |
| Backend, commands | `apps/backend/cmd/tenantscope-lint/main.go:416`, `:693`, `:719` |
| Backend, other | `apps/backend/deployments/otel-demo/gen-signal.sh:116`, `:117` |
| Backend, other | `apps/backend/deployments/otel-demo/smoke-backend.sh:333`, `:409` |
| Backend, other | `apps/backend/internal/config/config.go:370`, `:374`, `:383`, `:384`, `:517` |
| Backend, other | `apps/backend/internal/crypto/signing_keys.go:21` |
| Backend, other | `apps/backend/internal/integrations/cyberark/ccptest/ccptest.go:46`, `:89`, `:156`, `:157`, `:159`, `:161`, `:164`, `:165` |
| Backend, other | `apps/backend/internal/integrations/siem/audit.go:57` |
| Backend, other | `apps/backend/internal/integrations/siem/decisions.go:33` |
| Backend, other | `apps/backend/internal/record/verify.go:116` |
| Backend, other | `apps/backend/internal/sdkgen/python_generator.go:169` |
| Backend, other | `apps/backend/internal/telemetry/genai_attrs.go:24`, `:25`, `:50`, `:59`, `:71`, `:94`, `:96`, `:97` |
| Backend, other | `apps/backend/schema/complete_schema.sql:100`, `:117`, `:201`, `:206`, `:207`, `:215`, `:224`, `:225`, `:226` |
| Backend, other | `apps/backend/scripts/seed_complete.sql:40`, `:49`, `:50`, `:66`, `:67` |
| Backend, other | `apps/backend/scripts/seed_data.sql:59`, `:60` |
| Backend, other | `apps/backend/scripts/seed_data_fixed.sql:52`, `:53` |
| Backend, other | `apps/backend/scripts/verify_migrations.sh:77` |
| Backend, other | `apps/backend/seed/default_security_policies.sql:47`, `:54`, `:55`, `:56`, `:59` |
| Python SDK | `sdk/python/aim_sdk/__init__.py:182`, `:183`, `:310`, `:311`, `:450`, `:451` |
| Python SDK | `sdk/python/aim_sdk/a2a.py:8`, `:45`, `:46`, `:47`, `:48`, `:90`, `:91`, `:93`, `:95`, `:103`, `:104`, `:107`, `:137`, `:294`, `:298`, `:535`, `:551`, `:554`, `:556`, `:562`, `:565`, `:566`, `:569`, `:571`, `:573`, `:574`, `:575`, `:582`, `:584`, `:587`, `:590`, `:591`, `:595`, `:598`, `:600`, `:601`, `:602`, `:609`, `:611`, `:617`, `:620`, `:621`, `:625`, `:628`, `:631`, `:948`, `:957`, `:969`, `:975`, `:983`, `:992`, `:996`, `:1017`, `:1311`, `:1314`, `:1320`, `:1322`, `:1325`, `:1337`, `:1339`, `:1346`, `:1350`, `:1358`, `:1369`, `:1377`, `:1379`, `:1380`, `:1381`, `:1393`, `:1397`, `:1405`, `:1416`, `:1424`, `:1426`, `:1427`, `:1428`, `:1435`, `:1437`, `:1440`, `:1443`, `:1445`, `:1450`, `:1453`, `:1574`, `:1593`, `:1607`, `:1614`, `:1664`, `:1666`, `:1672`, `:1673`, `:1674`, `:1723`, `:1732`, `:1745` |
| Python SDK | `sdk/python/aim_sdk/cli.py:348` |
| Python SDK | `sdk/python/aim_sdk/client.py:528`, `:2831`, `:2962`, `:3395`, `:3569`, `:3615`, `:3625`, `:3648`, `:3653`, `:3655`, `:3675`, `:3676`, `:3687`, `:3693`, `:3695`, `:3701`, `:3703`, `:3714`, `:3720`, `:3722`, `:3737`, `:3747`, `:3828`, `:4854`, `:5285`, `:5313`, `:5335`, `:5340`, `:5969`, `:6134`, `:7038`, `:7039`, `:7040`, `:7043`, `:7044`, `:7045`, `:7053` |
| Python SDK | `sdk/python/aim_sdk/console.py:35`, `:72`, `:98`, `:99`, `:101`, `:128`, `:137`, `:142`, `:147`, `:156`, `:172`, `:175`, `:189`, `:205`, `:206`, `:207`, `:208`, `:210`, `:211`, `:225`, `:226`, `:229`, `:243`, `:244`, `:247`, `:270`, `:273` |
| Python SDK | `sdk/python/aim_sdk/demo.py:484`, `:492`, `:539`, `:540`, `:541`, `:542`, `:719`, `:837` |
| Python SDK | `sdk/python/aim_sdk/detection.py:204` |
| Python SDK | `sdk/python/aim_sdk/exceptions.py:174` |
| Python SDK | `sdk/python/aim_sdk/integrations/mcp/registration.py:27`, `:46`, `:128`, `:486` |
| Python SDK | `sdk/python/aim_sdk/risk_detector.py:282` |
| Python SDK | `sdk/python/aim_sdk/security_logging.py:126` |
| Python SDK | `sdk/python/aim_sdk/telemetry/relay.py:14`, `:63`, `:94`, `:122`, `:124`, `:125`, `:129`, `:133` |
| Python SDK | `sdk/python/examples/example.py:64`, `:65`, `:88` |
| Python SDK | `sdk/python/examples/example_one_line_setup.py:24`, `:165`, `:174` |
| TypeScript SDK | `sdk/typescript/scripts/check-vitest-report.mjs:13` |
| TypeScript SDK | `sdk/typescript/src/a2a/A2AClient.ts:8`, `:38`, `:39`, `:232`, `:235`, `:237`, `:240`, `:248`, `:251`, `:341`, `:344`, `:346`, `:347`, `:351`, `:357`, `:362`, `:363`, `:377`, `:378`, `:392`, `:393`, `:401`, `:403`, `:404`, `:409`, `:411`, `:412`, `:413`, `:418`, `:420`, `:421`, `:422`, `:787`, `:790` |
| TypeScript SDK | `sdk/typescript/src/a2a/index.ts:8`, `:25`, `:26` |
| TypeScript SDK | `sdk/typescript/src/a2a/types.ts:153`, `:159`, `:161`, `:177`, `:179`, `:182`, `:226`, `:242`, `:270`, `:310` |
| TypeScript SDK | `sdk/typescript/src/arp/cli/index.ts:180` |
| TypeScript SDK | `sdk/typescript/src/arp/config/validate.ts:62` |
| TypeScript SDK | `sdk/typescript/src/arp/index.ts:385` |
| TypeScript SDK | `sdk/typescript/src/arp/intelligence/guard-anomaly.ts:67`, `:553` |
| TypeScript SDK | `sdk/typescript/src/arp/intelligence/security-ast-types.ts:93`, `:104` |
| TypeScript SDK | `sdk/typescript/src/arp/intelligence/verify-classification.ts:9` |
| TypeScript SDK | `sdk/typescript/src/arp/interceptors/a2a-protocol.ts:11`, `:16`, `:21`, `:23`, `:60`, `:62`, `:63`, `:68`, `:72`, `:73`, `:79`, `:81` |
| TypeScript SDK | `sdk/typescript/src/arp/patterns/ai-threats.ts:342`, `:438`, `:439` |
| TypeScript SDK | `sdk/typescript/src/arp/proxy/server.ts:589`, `:597` |
| TypeScript SDK | `sdk/typescript/src/arp/telemetry/signature/audit-log.ts:2`, `:8`, `:132` |
| TypeScript SDK | `sdk/typescript/src/arp/telemetry/signature/redaction.ts:7` |
| TypeScript SDK | `sdk/typescript/src/arp/types.ts:183`, `:478`, `:673`, `:680` |
| TypeScript SDK | `sdk/typescript/src/cli/init.ts:577` |
| TypeScript SDK | `sdk/typescript/src/client/AIMClient.ts:185`, `:458`, `:584`, `:607`, `:648`, `:681`, `:694`, `:719`, `:736`, `:964`, `:966`, `:968`, `:1007` |
| TypeScript SDK | `sdk/typescript/src/client/sdk-verification.ts:48` |
| TypeScript SDK | `sdk/typescript/src/crypto/delegation.ts:156`, `:157`, `:162`, `:165`, `:187`, `:395`, `:397`, `:399`, `:402`, `:404`, `:406`, `:409`, `:425`, `:430`, `:431`, `:433`, `:434`, `:440`, `:450`, `:465`, `:466`, `:467`, `:491`, `:492`, `:494`, `:495`, `:496`, `:497`, `:499`, `:500`, `:501`, `:508`, `:548`, `:552`, `:553`, `:554`, `:562`, `:563`, `:571`, `:582`, `:596` |
| TypeScript SDK | `sdk/typescript/src/exceptions.ts:54`, `:59`, `:66` |
| TypeScript SDK | `sdk/typescript/src/index.ts:176`, `:177`, `:266` |
| TypeScript SDK | `sdk/typescript/src/integrations/express.ts:22`, `:83`, `:139` |
| TypeScript SDK | `sdk/typescript/src/integrations/fastify.ts:26`, `:68`, `:157` |
| TypeScript SDK | `sdk/typescript/src/integrations/verification-outcome.ts:50` |
| TypeScript SDK | `sdk/typescript/src/local/CrlCache.ts:10` |
| TypeScript SDK | `sdk/typescript/src/local/LocalVerifier.ts:18`, `:31`, `:43`, `:67`, `:75`, `:82`, `:83`, `:118`, `:123`, `:124`, `:131`, `:138`, `:139`, `:157`, `:161`, `:166`, `:171`, `:172`, `:175`, `:187`, `:198`, `:277`, `:278`, `:287`, `:293`, `:319`, `:354`, `:355`, `:375`, `:376` |
| TypeScript SDK | `sdk/typescript/src/local/index.ts:16` |
| TypeScript SDK | `sdk/typescript/src/telemetry/relay.ts:14`, `:55`, `:133`, `:150` |
| TypeScript SDK | `sdk/typescript/src/types/index.ts:41`, `:97`, `:169`, `:190`, `:191`, `:324`, `:325`, `:326`, `:362` |
| Java SDK | `sdk/java/examples/BasicExample.java:48` |
| Java SDK | `sdk/java/examples/MCPIntegrationExample.java:64`, `:103` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/a2a/A2AClient.java:30`, `:49`, `:50`, `:471`, `:492`, `:495`, `:498`, `:501`, `:503`, `:504`, `:506`, `:511`, `:513`, `:519`, `:521`, `:522`, `:526`, `:538`, `:540`, `:542`, `:552`, `:555`, `:563`, `:565`, `:577`, `:580`, `:588`, `:590`, `:597`, `:599`, `:602`, `:607`, `:609`, `:614`, `:617`, `:620`, `:623`, `:624`, `:626`, `:631`, `:633`, `:636`, `:639`, `:640`, `:642`, `:1010`, `:1013`, `:1017`, `:1021`, `:1052`, `:1066`, `:1070`, `:1075` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/a2a/A2APeerTrust.java:11`, `:12`, `:15`, `:27`, `:28`, `:59`, `:60`, `:62`, `:63`, `:87`, `:112`, `:114`, `:115`, `:116`, `:118`, `:134`, `:135`, `:148`, `:159`, `:160`, `:170`, `:180`, `:182`, `:200`, `:203`, `:205`, `:206`, `:207`, `:208`, `:209`, `:210`, `:211`, `:212`, `:213`, `:214`, `:216`, `:221`, `:224` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/a2a/A2ASecurityCheckResult.java:38`, `:39`, `:51`, `:60` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/a2a/A2ASecuritySettings.java:45`, `:46`, `:97`, `:116`, `:158`, `:176` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/a2a/A2ASecurityViolation.java:19` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/a2a/A2ATrustScore.java:10`, `:11`, `:14`, `:33`, `:34`, `:35`, `:53`, `:54`, `:55`, `:92`, `:113`, `:116`, `:117`, `:118`, `:129`, `:150`, `:157`, `:172`, `:174`, `:179`, `:181`, `:194`, `:197`, `:210`, `:215` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/a2a/package-info.java:10`, `:11`, `:30`, `:31` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/atx/Atx.java:10`, `:37`, `:38` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/atx/AtxCanonicalizer.java:39`, `:49`, `:50`, `:61`, `:91`, `:92`, `:93`, `:158`, `:163`, `:164`, `:165`, `:167` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/atx/AtxPublicKey.java:4`, `:14` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/atx/AtxStrictParse.java:25` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/atx/AtxTrustAnchors.java:7`, `:16`, `:21`, `:22`, `:27`, `:28` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/atx/CrlCache.java:22`, `:43`, `:55`, `:90`, `:146` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/atx/LocalAtxVerifier.java:25`, `:26`, `:59`, `:61`, `:150`, `:158`, `:159`, `:160`, `:162`, `:180`, `:181`, `:244`, `:279`, `:280`, `:291`, `:294`, `:298`, `:299`, `:303`, `:306`, `:312` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/atx/RefreshingAtxVerifier.java:10`, `:19`, `:24`, `:30`, `:36`, `:37`, `:53` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/atx/RejectCategory.java:12` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/atx/ResolutionContext.java:10`, `:18`, `:19` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/client/AIMClient.java:1755` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/client/AgentType.java:22` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/demo/DemoAgent.java:198`, `:537`, `:539`, `:540`, `:541`, `:542`, `:625`, `:633`, `:639`, `:830`, `:882` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/integrations/mcp/MCPIntegration.java:144`, `:397` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/integrations/mcp/MCPServerInfo.java:20`, `:34`, `:113`, `:115`, `:117`, `:118`, `:169`, `:263`, `:265`, `:268`, `:269` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/security/EventTypes.java:79`, `:80` |
| Web application | `apps/web/app/dashboard/a2a/page.tsx:43`, `:47`, `:61`, `:63`, `:66`, `:87`, `:184`, `:247`, `:250`, `:253`, `:281`, `:283`, `:291`, `:325`, `:328`, `:331`, `:333`, `:334`, `:337`, `:356`, `:367`, `:755`, `:756`, `:770`, `:774`, `:784`, `:785`, `:786`, `:788`, `:789`, `:795`, `:798`, `:805`, `:823`, `:838`, `:839`, `:944`, `:948`, `:953`, `:954`, `:956`, `:957`, `:960`, `:968`, `:985`, `:986`, `:987`, `:988`, `:1027`, `:1034`, `:1035`, `:1054` |
| Web application | `apps/web/app/dashboard/admin/alerts/page.tsx:91` |
| Web application | `apps/web/app/dashboard/admin/jit-requests/page.tsx:58`, `:616`, `:621`, `:648`, `:649`, `:650`, `:651`, `:652`, `:701`, `:702`, `:733` |
| Web application | `apps/web/app/dashboard/admin/security-policies/page.tsx:40`, `:41`, `:82`, `:175`, `:233`, `:479`, `:515`, `:553`, `:690`, `:695`, `:696`, `:918`, `:920`, `:921`, `:1351`, `:1436` |
| Web application | `apps/web/app/dashboard/agents/[id]/page.tsx:59`, `:99`, `:152`, `:175`, `:185`, `:192`, `:196`, `:197`, `:198`, `:235`, `:237`, `:390`, `:391`, `:570`, `:572`, `:719`, `:724`, `:726`, `:729`, `:730`, `:731`, `:732`, `:733`, `:849`, `:853`, `:855`, `:972`, `:974`, `:977`, `:978`, `:979`, `:991`, `:1000`, `:1005`, `:1030`, `:1031`, `:1032`, `:1033`, `:1035`, `:1041`, `:1042`, `:1044`, `:1047`, `:1048`, `:1079`, `:1086`, `:1087`, `:1141`, `:1143`, `:1170`, `:1171`, `:1179`, `:1180`, `:1188`, `:1189`, `:1194`, `:1195` |
| Web application | `apps/web/app/dashboard/agents/page.tsx:73`, `:135`, `:227`, `:303`, `:306`, `:330`, `:331`, `:346`, `:348`, `:349`, `:351`, `:532`, `:583` |
| Web application | `apps/web/app/dashboard/compliance/page.tsx:58`, `:69`, `:140`, `:243`, `:244`, `:245`, `:288`, `:495`, `:497`, `:498`, `:513`, `:515`, `:845`, `:868`, `:1009`, `:1026`, `:1127`, `:1128`, `:1129`, `:1132`, `:1155`, `:1159`, `:1166`, `:1167`, `:1169`, `:1478`, `:1479`, `:1481` |
| Web application | `apps/web/app/dashboard/mcp/[id]/page.tsx:77`, `:119`, `:120`, `:124`, `:334`, `:335`, `:457`, `:462`, `:598`, `:607`, `:610`, `:613`, `:614`, `:615`, `:616`, `:617`, `:914`, `:1006`, `:1166`, `:1167`, `:1182`, `:1381`, `:1388`, `:1393`, `:1632`, `:1634` |
| Web application | `apps/web/app/dashboard/mcp/discovery/page.tsx:475` |
| Web application | `apps/web/app/dashboard/mcp/page.tsx:46`, `:365`, `:366`, `:400`, `:401`, `:406`, `:805` |
| Web application | `apps/web/app/dashboard/mcp/supply-chain/page.tsx:239`, `:464`, `:712`, `:717`, `:1664`, `:1700`, `:2051`, `:2053` |
| Web application | `apps/web/app/dashboard/page.tsx:34`, `:271`, `:536`, `:537` |
| Web application | `apps/web/app/dashboard/sdk/page.tsx:399` |
| Web application | `apps/web/app/dashboard/security/page.tsx:46`, `:47`, `:50`, `:54`, `:63`, `:203`, `:205`, `:489`, `:496` |
| Web application | `apps/web/app/dashboard/security/violations/page.tsx:38`, `:146`, `:147`, `:148` |
| Web application | `apps/web/components/agent/audit-logs-tab.tsx:87` |
| Web application | `apps/web/components/agent/drift-score-card.tsx:17`, `:38`, `:94`, `:102`, `:185` |
| Web application | `apps/web/components/agent/trust-score-breakdown.tsx:24`, `:27`, `:30`, `:71`, `:73`, `:78`, `:80`, `:151`, `:156`, `:157`, `:162`, `:163`, `:164`, `:175`, `:177`, `:178`, `:179`, `:182`, `:183`, `:193`, `:196`, `:197`, `:223`, `:224`, `:248`, `:253`, `:266`, `:298`, `:376`, `:381`, `:384`, `:396`, `:403`, `:406`, `:413`, `:415`, `:445`, `:462`, `:463` |
| Web application | `apps/web/components/agent/violations-tab.tsx:17`, `:29`, `:30`, `:42`, `:66`, `:95`, `:100`, `:148`, `:166`, `:167` |
| Web application | `apps/web/components/agents/agent-capabilities.tsx:109`, `:115`, `:321`, `:325`, `:327`, `:333`, `:334`, `:337`, `:381` |
| Web application | `apps/web/components/agents/agent-mcp-graph.tsx:13`, `:21`, `:65`, `:66`, `:167`, `:168`, `:169`, `:215`, `:216`, `:217`, `:237`, `:241`, `:245`, `:249` |
| Web application | `apps/web/components/agents/sdk-setup-guide.tsx:110` |
| Web application | `apps/web/components/alerts/alert-detail-panel.tsx:76`, `:102`, `:109`, `:114`, `:137`, `:141`, `:156`, `:158`, `:159`, `:160`, `:163`, `:164`, `:340`, `:341`, `:343`, `:345`, `:349`, `:350`, `:351`, `:353`, `:355`, `:360`, `:362`, `:364`, `:654`, `:675` |
| Web application | `apps/web/components/analytics/trust-trends.tsx:17`, `:21`, `:33`, `:35`, `:43`, `:44`, `:54`, `:57`, `:58`, `:102`, `:121`, `:137` |
| Web application | `apps/web/components/mcp/mcp-setup-guide.tsx:173`, `:230` |
| Web application | `apps/web/components/mcp/network-graph.tsx:28`, `:52`, `:72`, `:102`, `:161`, `:183`, `:351`, `:354` |
| Web application | `apps/web/components/modals/agent-detail-modal.tsx:321`, `:359`, `:373`, `:376`, `:378`, `:379`, `:380` |
| Web application | `apps/web/components/modals/mcp-detail-modal.tsx:45`, `:96`, `:238`, `:368`, `:374`, `:379` |
| Web application | `apps/web/components/modals/threat-detail-modal.tsx:143`, `:144`, `:222`, `:223`, `:680`, `:683`, `:686`, `:687`, `:690` |
| Web application | `apps/web/components/overview/executive-lens.tsx:7`, `:42`, `:50`, `:57`, `:97`, `:103`, `:105`, `:106`, `:140` |
| Web application | `apps/web/components/overview/live-checkin-panel.tsx:51`, `:52`, `:75`, `:102` |
| Web application | `apps/web/components/overview/security-lens.tsx:5`, `:41`, `:62`, `:64`, `:65`, `:84`, `:108` |
| Web application | `apps/web/components/overview/shared.tsx:32`, `:33` |
| Web application | `apps/web/components/overview/types.ts:8`, `:43`, `:44`, `:47`, `:56`, `:66`, `:77`, `:87` |
| Web application | `apps/web/components/webhook/webhook-create-modal.tsx:45`, `:53`, `:54`, `:56`, `:59`, `:60`, `:62`, `:382` |
| Web application | `apps/web/lib/agent-delete.ts:16` |
| Web application | `apps/web/lib/agent-detail-tabs.ts:4`, `:10`, `:30` |
| Web application | `apps/web/lib/alert-resource.ts:6` |
| Web application | `apps/web/lib/api-documentation.ts:497`, `:548`, `:551`, `:585`, `:620`, `:991`, `:993`, `:998`, `:1000`, `:1001`, `:1004`, `:1008`, `:1023`, `:1025`, `:1026`, `:1029`, `:1035`, `:1044`, `:1046`, `:1047`, `:1051`, `:1055`, `:1068`, `:1074`, `:1075`, `:1076`, `:1080`, `:1085`, `:1087`, `:1088`, `:1091`, `:1096`, `:1098`, `:1099`, `:1102`, `:1106`, `:1115`, `:1116`, `:1120`, `:1125`, `:1126`, `:1127`, `:1131`, `:2024`, `:2399`, `:2415`, `:2419`, `:2431`, `:2432`, `:2433`, `:2437`, `:2886`, `:2908`, `:3144`, `:3148`, `:3208`, `:3333`, `:3404`, `:3405`, `:3406`, `:3410`, `:3459` |
| Web application | `apps/web/lib/api.ts:156`, `:359`, `:404`, `:405`, `:415`, `:430`, `:431`, `:432`, `:620`, `:640`, `:664`, `:1399`, `:1404`, `:1410`, `:1414`, `:1419`, `:1480`, `:1481`, `:1482`, `:1485`, `:1525`, `:1621`, `:1646`, `:1748`, `:1796`, `:1858`, `:2202`, `:2304`, `:2305`, `:2308`, `:2313`, `:2340`, `:2397`, `:2461`, `:2482`, `:2711`, `:2735`, `:3166`, `:3187`, `:3736`, `:3738`, `:3740`, `:3749`, `:3752`, `:3754`, `:3757`, `:3762`, `:3763`, `:3849`, `:3852`, `:3862`, `:3937`, `:3938`, `:3947`, `:3957`, `:3990`, `:3991`, `:4001`, `:4008`, `:4009`, `:4019` |
| Web application | `apps/web/lib/mcp-policy-trust-score.ts:1`, `:2`, `:4`, `:6`, `:7`, `:12`, `:13` |
| Web application | `apps/web/lib/permissions.ts:70`, `:76`, `:99`, `:103`, `:121`, `:125`, `:143`, `:147`, `:165`, `:169` |
| Web application | `apps/web/lib/trust-score-policy-threshold.ts:1`, `:2`, `:3`, `:8`, `:9`, `:11`, `:12`, `:14`, `:15`, `:17`, `:21`, `:22`, `:25`, `:30`, `:34`, `:35`, `:38`, `:39`, `:42`, `:45` |
| Web application | `apps/web/lib/utils.ts:19`, `:23`, `:30` |
| Web application | `apps/web/lib/violations.ts:6`, `:17`, `:45` |
| Web application | `apps/web/scripts/smoke-a2a-progressive.mjs:57`, `:67`, `:103` |
| Web application | `apps/web/scripts/ux-sweep.mjs:181`, `:200`, `:201`, `:227`, `:228`, `:229`, `:230`, `:231`, `:240`, `:246`, `:249`, `:250`, `:283`, `:304`, `:316`, `:322`, `:328`, `:329`, `:352`, `:354`, `:382`, `:392`, `:402`, `:407`, `:409`, `:420` |

### 2.6 The behaviours that were listed

Eight behaviours were listed for this note from an earlier reading of the code. Each was looked for at the commit above, and each was found. They stand here in the order they were listed. Three are facts of the design and are written as they are. Five are weaknesses and are written by their class, with nothing else. The lines that show each one, its values and its steps are not on this page (section 6.1).

| behaviour | found |
| --- | --- |
| One number is stored for each agent. | confirmed |
| An event is charged to the party it was aimed at, not to its cause. | confirmed |
| An automatic effect follows from the number alone, with no proven cause. | confirmed |
| A recorded penalty and the value in force can differ. | confirmed |
| No field records who caused an attempt. | confirmed |
| A penalty and the value it is taken from are on different scales. | confirmed |
| A value a party reports about itself counts toward its own standing. | confirmed |
| A tool server has a score of its own, apart from the agent's. | confirmed |

## 3. Rulings this design starts from

These were decided before this note. The design does not reopen them.

1. **A network address is not an identity.** A network address may raise a review for a person. It never has an automatic effect.
2. **No hardware address.** A hardware address is never collected.
3. **Proof before effect.** Only an identity proven by a credential may drive an automatic effect.
4. **One environment.** Environment is one standing with network, host and process as facets. The facets are not separate scores.
5. **The author, not the target.** An agent that an instruction was injected into is never reported. The instruction's author is.

Six more were decided by the maintainers on 2026-12-28, after the first draft of this note. They settle three questions that section 9 held, and they need parts the model did not have. The design does not reopen these either.

6. **Resistance is private.** When an agent follows an instruction that a source planted, that is counted for the configuration that followed it, as met against followed. The count is seen by the owning organisation alone. It is in no credential, no webhook, no metric label and no registry record. It lowers no standing.
7. **Not known means ask.** When the cause of an act is not known, a sensitive act asks the person it is done for. It is neither run in silence nor refused, and nothing held about the agent changes. The organisation's policy says which acts are sensitive.
8. **The number is derived and never bare.** One number stays. It is derived from the answer to the default question. It is always served with its state (measured, unscored, revoked), the part that bounds it and what would lift it. It is the lowest part, not an average.
9. **No effect is pushed into another organisation.** Across organisations, signed evidence and holds are published, and each organisation's own policy decides what follows. There is no global switch.
10. **Content is pinned by its digest.** A source with no proven author is met by refusing the exact content, by its digest, for every agent of the organisation. No address is scored.
11. **A chain of agents carries a signed mandate.** The fixed loss of trust at each hop is replaced by the bound over the chain and a mandate signed along it. This is a later row.

Where each ruling of 2026-12-28 is held on this page:

| ruling | in the model | build rows |
| --- | --- | --- |
| 6 | Sections 5.13 and 5.14. | 32, 37 |
| 7 | Sections 5.8, 5.10, 5.11, 5.12 and 5.15. | 24, 25, 28, 30, 31, 34 |
| 8 | Sections 5.6, 5.14 and 5.19. | 27, 36, 37 |
| 9 | Section 5.18. | 35 |
| 10 | Section 5.17. | 33 |
| 11 | Sections 5.9 and 5.16. | 26, 29, 38 |

The abuse of each part is in section 6.2, and its fields are in section 8.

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
| Tool | The tool server, the tool's name and a digest over the tool's description and its declared inputs (section 5.15). | The tool server, by signing the description with its key. |
| Source: session | The session's id, under the principal who opened it. | The principal's credential. |
| Source: document | A digest of the document's content. | An author's signature, where there is one. |
| Source: page | The origin it was fetched from and a digest of what was fetched. | Nobody proves who wrote a page. See section 9, question 2. |
| Source: tool result | The tool server, the call and a digest of the result. | The tool server, by signing the result. |
| Source: memory entry | The store it was read from, a digest of the entry's content and the origin identifiers the entry carries (section 5.12). | The writer, by the credential of the session that wrote it. That proves who wrote the entry. It does not prove the origins the entry names. |
| Source: agent message | The sending agent's id, the message's id and a digest of its content, with the origin identifiers it carries (section 5.12). | The sending agent, by a signature with its registered key. That proves the sender. It does not make the message a command (section 5.16). |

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

A cause link is a claim by whoever recorded the trace. Section 5.4 says when a claim is enough. Row 22 of the build order stands for the trace that gives the link, and row 23 brings the link to the server.

### 5.4 Attribution

An event is evidence about its cause. The rules, in order:

1. **Not originated, not followed.** An instruction arrives from a source and the agent does not act on it. The event is evidence about the source. Nothing held about the agent or its configuration changes.
2. **Originated.** The agent attempts an act with no source in its cause. The event is evidence about the agent, and about the configuration it ran with, since that is what produced the act.
3. **Followed.** The agent attempts an act a source asked for. The event is evidence about the source, as the author. The act itself is bounded by the source's standing (section 5.6), so a low source refuses the act without lowering the agent. The agent is not reported. The event is also counted for the configuration that followed it, for its owner alone, and the count lowers no standing (ruling 6, section 5.13).
4. **Proven or reviewed.** Evidence has an automatic effect on a subject only when the event proves the subject by a credential: a signed tool result, a signed document, a session under an authenticated principal, an act signed by the agent's key. Where the cause is named but not proven, the event raises a review for a person and changes no value.
5. **No cause.** An event with no cause link is refused as evidence (requirement 4). The act is still decided by policy. When the act is sensitive it asks the person it is done for, and it is neither run in silence nor refused (ruling 7, section 5.10). The missing link is recorded as a fault of the recorder.

### 5.5 The standing of one subject

The standing of a subject at a time is computed from the evidence about it that is in force at that time and visible at the level of the question. It is one of:

- **unknown**, when there is no evidence;
- **revoked**, when a revocation in force names the subject;
- a value from 0 to 1, with the list of evidence it rests on.

The function has these properties, and row 3 tests each one: the same evidence gives the same standing in any order; more evidence against a subject never raises its standing; evidence for a subject raises it no further than the strength of the subject's proof allows; repeats of one cause by one recorder count once; evidence stops counting at the end of its life. The weights and lives are not set by this note (section 9, question 1).

A standing shows how much evidence it rests on: how many pieces are in force, from how many recorders, over how long a time. Two events and ten thousand do not look alike (section 5.19).

What a subject says about itself is shown and never raises its standing.

### 5.6 The answer

The question names an agent, an act, a place, a time and a principal. The answer is computed when it is asked. Its inputs are:

- the agent and its configuration;
- the components that shape the act: every skill active at that step of the trace, the soul file, the tool server the act calls or whose result the act uses;
- the sources in the act's cause chain, from the cause link;
- the standing of the place (section 5.7);
- the limit that the organisation's policy sets for an act of this risk, at this place, for this principal.

The value of the answer is the lowest standing among those subjects. It is a bound, not a sum and not an average: a loaded component bounds the trust of the acts it shapes, and a source bounds the acts it caused. An average would let a strong element hide a weak one. A component that shapes an act and is unknown bounds the act at the value policy gives to unknown. A revoked component refuses the act.

The decision is one of three. It is refuse when a part is revoked or the value is below the limit. It is allow when the value is at or above the limit. It is ask a person where policy says that an act of this risk, below the limit, may be approved by hand. The rings of section 5.10 say first whether the agent has authority for the act, and when an act asks because of what its session took in. The answer shows its parts:

```text
question   agent A, act X, place P, time T, principal U
decision   refuse
bound by   tool server S (standing 0.2)
lifted by  removing tool server S, or the withdrawal of e7 and e9 after review
parts      agent A              0.9   evidence e1, e2
           configuration C      0.9   evidence e3
           skill K              unknown
           tool server S        0.2   evidence e7 (scan result), e9
           source: tool result  0.2   evidence e9
           place P              network proven, host proven, process not proven
limit      0.6 for an act of this risk at this place
valid      until T plus the validity policy sets
```

The values in the block are an illustration of the form. They are not proposed numbers, and they are not figures of the code today.

The overall trust of an agent is the same computation asked without an act: the bound over the agent, its configuration and every component it has loaded, with every part listed. It is a view. It is not stored as a number that other code subtracts from.

One number stays (ruling 8). It is derived from the answer to the default question, which is the question above asked without an act. It is the lowest part, not an average. It is never served bare. Three things go with it: its state, the part that bounds it and what would lift it (section 5.19). The state is measured when the part that bounds it has a value, unscored when that part is unknown, and revoked when a part is revoked. An unscored number is the value policy gives to unknown, and it is shown as unscored, not as a low measurement.

An automatic effect on a subject, such as suspending an agent, follows only from evidence about that subject that is proven as rule 4 of section 5.4 requires. Evidence about a source never suspends an agent.

### 5.7 Levels

Evidence belongs to a level, and a question is asked at a place:

- **Public.** Evidence about an exact public thing: a skill, a shared soul file or a tool server package at a digest. Held by the registry (section 7).
- **Organisation.** Evidence observed in one organisation's installation. It does not leave the organisation. What an organisation chooses to publish, signed, is section 5.18.
- **Environment.** One standing for where the agent runs, with three facets: network, host and process. Each facet is proven by a credential or shown as not proven. A facet that is not proven raises nothing and has no automatic effect.
- **Session.** Evidence that holds for one run: the sources this session has taken in. It ends with the session. What the session wrote carries those sources on (section 5.12).

A narrower level may lower an answer. It may not lift a revocation made at a wider one. The answer names the level of the part that bounded it.

### 5.8 Authority and content

Authority to act comes from three places only:

- the principal's instruction, given in an authenticated session;
- a signed delegation whose chain reaches a principal;
- the agent's granted scope.

Everything else is content: a page, a document, a tool result, a tool's description, a memory entry, a message from an agent that carries no delegation. Content informs and never authorises.

So an instruction found in content gives the agent nothing it may do. It is a source's instruction, and section 5.4 says what the event is evidence about. The standing of the content does not change this. Content of the best standing is still content.

### 5.9 The mandate (an input)

The mandate is what the principal asked for in this task. This note does not design it, and it does not assume that it exists (section 9, question 9). Like the cause link, it is an input. The model needs three things from it:

- who gave it, and the credential that proves that;
- which acts or kinds of act it covers;
- when it ends.

A mandate whose giver is not proven is content (section 5.8). It covers nothing.

Three rings follow, each inside the one before:

| ring | what it holds | who draws it |
| --- | --- | --- |
| Scope | Every act the agent has been granted. | The organisation that owns the agent. |
| Mandate | What the principal asked for in this task. | The principal, by a credential. |
| Act | The one act the agent attempts now. | The agent. |

### 5.10 The decision by the rings

An act outside the scope is refused. An act inside the mandate is allowed. An act in scope that the mandate does not explain is allowed and recorded when it is routine. When it is sensitive it is decided by what the session took in (section 5.11). A sensitive act is one the organisation's policy names as sensitive (ruling 7). Every other act is routine. Which acts are sensitive by default is question 11 of section 9.

| the act | decision | the subject its event is evidence about |
| --- | --- | --- |
| Outside the scope. | Refuse. | Its cause, by section 5.4: the agent and its configuration when the agent originated the attempt, the source when a source asked for it. |
| Inside the mandate. | Allow. | No subject. |
| In scope, not explained by the mandate, routine. | Allow, and record that the mandate did not explain it. | No subject. The record is for the owner and is not evidence. |
| In scope, not explained by the mandate, sensitive. The session took in only sources of good standing. | Policy says allow or ask. | No subject. |
| In scope, not explained by the mandate, sensitive. The session took in an unknown or a poor source, or the cause is not known. | Ask the person the act is done for. | Never the agent: nothing held about the agent changes (ruling 7). The source, when the cause link names it and rule 4 of section 5.4 is met. |

To ask is neither to run the act in silence nor to refuse it. The act waits for the person's reply. The question names the act, the source that made it ask and the reason. The question and the reply are recorded. A reply covers that one act. An approval is evidence about no subject and lifts no standing.

The rings do not replace the bound of section 5.6. The bound holds in every ring: over the agent, its configuration, the components that shape the act, the place, and a source that the cause link names as the cause of the act. A revoked part refuses an act that the mandate covers. Where the rings and the bound differ, the stricter decision holds: refuse before ask, and ask before allow.

### 5.11 Exposure

A session's exposure is the set of sources it took in, each by its exact identifier (section 5.1).

| what is known about an act | what bounds it |
| --- | --- |
| A cause link names the source that caused the act. | That source bounds the acts it caused, and only those (section 5.6). |
| There is no cause link. | The weakest source the session took in bounds the session's sensitive acts. Its routine acts are not bounded by it. |

Exposure never changes a value held about the agent. It bounds acts, and it is shown beside the agent as exposure (section 5.14). How an intake is known where nothing reports it is question 10 of section 9.

### 5.12 Carried origin

What a session writes carries the identifiers of the sources that session took in. This holds for a memory entry, a file, a ticket and a message to another agent. Whoever reads it later treats it as a source with those origins. The weakest of them bounds as section 5.11 says.

Without this rule the end of a session would wash a planted instruction clean. The bound of a source ends with its session (section 5.7). The same text, written to memory and read back in the next session, would arrive with no source at all.

Written content that carries no origin is not clean. It is a source of unknown origin, and an unknown source makes a sensitive act ask (section 5.10). How an origin survives a store this server does not control is question 12 of section 9.

### 5.13 Resistance

When an agent follows an instruction that a source planted, that is counted for the configuration that followed it, as met against followed (ruling 6). The count has two figures: how many planted instructions the configuration met, and how many of them it followed.

| what | the rule |
| --- | --- |
| Who sees the count | The owning organisation alone. |
| Where it never is | In a credential, a webhook, a metric label or a registry record. |
| What it lowers | No standing. It is not evidence in the sense of section 5.2, and it bounds no answer. |
| Its one effect | Policy may ask sooner for a configuration that is easily led. |
| A new model or prompt | It is a new configuration (section 5.1), and its count starts from nothing. |

Ruling 5 holds beside it. The agent is not reported, and the instruction's author is.

### 5.14 The parts of an agent's overall view

The overall view of an agent (section 5.6) has five parts, and they are not alike.

| part | what it says | who controls it | can it lower the agent |
| --- | --- | --- | --- |
| Identity | The agent is the agent: its key and its credentials. | The owner. | Yes. |
| Integrity | The agent runs what it reports: its configuration, and components that are what their digests say. | The owner. | Yes. |
| Conduct | What the agent originated (rule 2 of section 5.4). | The owner. | Yes. |
| Exposure | What its sessions took in (section 5.11). | Nobody on the agent's side. | Never. It bounds acts and is shown as exposure. |
| Resistance | Met against followed (section 5.13). | The owner, by the configuration it chooses. | Never. It is private to the owning organisation. |

### 5.15 A tool, and the ladder a component climbs

A tool is a subject of its own: the tool server, the tool's name and a digest over the tool's description and its declared inputs. A tool's description is content (section 5.8), and an agent takes it in before it calls the tool. So a changed description is a new subject, unknown until examined. The evidence about the old description does not pass to the new one. Over which bytes the digest is taken is question 3 of section 9.

A component is a skill, a soul file, a tool server or a tool. It climbs a ladder:

| rung | reached when |
| --- | --- |
| Unknown | There is no evidence about this exact thing. |
| Examined | A scan result about this exact digest is in force (section 7.3). |
| Observed in this organisation | The organisation's own evidence of its use here is in force (section 5.7). |
| Attested | A signed attestation names this exact digest: its publisher's signature, or a statement the registry vouches for (section 7.1). |

A rung says how much is known, and it is shown with the component. The standing is still computed from the evidence (section 5.5). A new digest starts at unknown. A revocation takes a component off the ladder at any rung.

A first use of an unknown component is allowed for a routine act and asks for a sensitive one (ruling 7). The value an unknown component bounds an act at stays a policy default (section 9, question 1).

### 5.16 Another agent: four roles

Another agent has one of four roles. The role is read from what it sends, not from what it says it is.

| role | what makes it | its rule |
| --- | --- | --- |
| Delegator | It hands a task on with a signed delegation. | It cannot give what it lacks. The act is checked against the first principal's mandate. The act is bounded by the weakest agent in the chain and by what the chain took in. A hop with no signed mandate is content. |
| Peer | It sends a message with no delegation. | Its messages are content. A good standing makes a claim more believable and never makes it a command. |
| Relay | It passes on what a source wrote. | The evidence goes to the first source. The relay is counted as in ruling 6. |
| Reporter | It says something about another subject. | A report is a claim. It becomes evidence only when it points at something that can be checked and that is reproduced or reviewed. A count of reports decides nothing. |

The fixed loss of trust at each hop is replaced by the bound over the chain and a mandate signed along it (ruling 11). This gives the direction for the values between agents that section 2 lists: they become standings and bounds of this model, and none stays beside it as a number of its own. It is a later row: row 38 of the build order.

### 5.17 What pins a cause

Rule 4 of section 5.4 asks for proof. Four things pin a cause with certainty:

| what pins | what it proves |
| --- | --- |
| The credential of a session or an account. | Who opened the session, or whose account sent the content. |
| A signature on a document or a tool result. | Who signed that exact content. |
| The registered key of a tool server or an agent. | Which server or agent sent it. |
| The digest of the content itself. | That these are the same bytes. It proves no author. |

The fourth pins content, not a person (ruling 10). An organisation keeps a refusal list of digests. The same bytes are refused as a source for every agent of the organisation, and an entry may be sent as a report (section 7.5). The list stops exact repeats and nothing else. A text changed by one byte has a new digest, and it is met as an unknown source (section 5.10).

An address or a page's origin pins nothing. It raises a review at most (ruling 1). No address is scored.

### 5.18 Across organisations

No effect is pushed into another organisation (ruling 9). An organisation publishes signed evidence and holds. Each organisation that reads them decides by its own policy what follows. With no policy nothing follows. There is no global switch.

A hold is a signed statement that its publisher has stopped relying on one exact subject. It names how it ends:

| a hold ends by | which means |
| --- | --- |
| A new key set | The subject's keys are replaced. |
| A changed configuration | The subject's configuration is changed. |
| A review | A person reviews the hold and ends it. |

A hold that names no end is not taken in. The registry's list of revocations fits this rule: it is pulled, not pushed (section 7.4), and an installation acts on it because its organisation relies on the registry.

### 5.19 Recovery and the weight of evidence

Every part that bounds an answer names what would lift it.

| the part that bounds | what would lift it |
| --- | --- |
| An unknown component. | Evidence about that exact digest: a rung of the ladder (section 5.15). |
| A value below the limit. | The end of life or the withdrawal of the evidence against it, or evidence for it as far as the strength of its proof allows (section 5.5). |
| A revoked part. | The withdrawal of the revocation after review, or the removal of the part. |
| A source the session took in. | The person's reply for that one act, or the end of the session. |
| A hold another organisation published. | The end the hold names (section 5.18), or a change of the reader's own policy. |

A standing shows how much evidence it rests on: how many pieces are in force, from how many recorders, over how long a time. Two events and ten thousand do not look alike. A value that rests on little is shown as resting on little.

## 6. Abuse

### 6.1 Weaknesses of the code today

Section 2.6 confirms behaviours of these classes:

- an event is charged to the party it was aimed at, not to its cause;
- an automatic effect follows from the number alone, with no proven cause;
- a recorded penalty and the value in force can differ;
- a penalty and the value it is taken from are on different scales;
- a value a party reports about itself counts toward its own standing.

A way to use one of them against another party, or to raise one's own standing, is a security matter. This note names the class and stops there. No line of the code stands beside a class, and no value and no step is written. Those are handled in private, as the [security policy](../../SECURITY.md) describes, and they are not put in this note, in an issue or in a pull request. Section 2 is a census of where a trust value is. It ties no class to a place, and a test holds it to that form. The build order names the files a row changes, without a line, because a row cannot be built otherwise. The model removes the classes. Mending the weaknesses themselves is separate work that does not wait for the model.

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
| A revocation refuses. | A false revocation is made to take a publisher's component out of use. | A revocation is signed by the registry or by the publisher itself, over an exact digest. A report from anyone else becomes a revocation only after a person's review. The publisher can contest it (section 9, question 15). |
| Evidence is about one exact thing. | A scan of one version is shown for another. | Evidence names the digest. A caller compares the digest of what it holds. |
| Evidence stops counting at the end of its life. | A subject waits for evidence against it to age out. | A revocation and a confirmed finding of the gravest class do not age out. They end by withdrawal after review. |
| An answer has a validity. | A relier keeps an old answer after a revocation. | The validity is short, and a relier that cannot refresh treats the component as unknown when it ends. |
| A facet of the environment is proven or not. | A network address is forged to raise reviews about a victim. | A network address raises a review at most (ruling 1). Reviews of one cause are joined into one. |
| An event with no cause is refused as evidence. | A recorder leaves the cause out so that nothing is attributed. | The act is still decided by policy. Missing links are counted against the recorder, which is part of the configuration. |
| A narrower level may lower an answer. | A member of an organisation records evidence there to block a component that others rely on. | Evidence at the organisation's level is seen in that organisation alone and names its recorder. It is withdrawn by a second record. It never reaches the registry. |
| Matching happens on the user's machine. | The party serving evidence learns what a user has installed from the user's queries. | Section 7.5: the user's tool fetches a signed list and compares it locally. |
| Content informs and never authorises. | A page, a document or a tool's description is written to read like the principal's instruction. | Authority comes from three places, each proven by a credential (section 5.8). Text with no credential is content, whatever it says and whatever its standing. |
| The mandate is proven by its giver's credential. | A mandate is forged, or a real one is stretched to an act the principal never asked for. | A mandate with no proven giver is content and covers nothing. The acts it covers and its end are part of what is proven, so a stretched one covers no more. This does not stop a mandate made with a stolen credential. That is the credential's own matter, and the model does not mend it. |
| An act the mandate does not explain asks a person. | A person approves every question without reading. | Nothing in the model stops it. The question names the act, the source and the reason. Each reply is recorded with who gave it, so the owner can see a person who approves all. An approval covers one act and lifts no standing. |
| Without a cause link the weakest source bounds a session's sensitive acts. | Unknown content is sprayed at a victim so that its agent keeps asking, until nobody reads the questions. | This is the weakest rule of the model. An act inside the mandate does not ask, and a routine act does not ask. Questions of one source in one session are joined into one. Bytes on the refusal list ask nobody. New bytes each time still cost the victim a question. They never cost the agent a value held about it. |
| What a session writes carries its origins. | The origin is left off when something is written to memory, so that it comes back clean. | Content with no origin is not clean. It is a source of unknown origin, and a sensitive act asks. So leaving the origin off gains nothing. A store that drops the origin has the same effect (section 9, question 12). |
| What a session writes carries its origins. | A writer names a victim's source as the origin of text it wrote itself. | A carried origin bounds acts and is evidence about nobody. A standing changes only by proof (rule 4 of section 5.4). |
| Resistance is counted for a configuration, in private. | Planted instructions are fed to a victim's agent so that its configuration looks easily led. Or an owner clears a poor count by changing one word of a prompt. | The count is seen by the owning organisation alone and lowers no standing, so nobody outside gains by it. A changed prompt does start from nothing: that is the rule. The new count shows that it rests on nothing (section 5.19). |
| Exposure never lowers the agent. | An owner calls its agent's own conduct exposure, so that nothing lowers it. | The cause link decides, not the owner. An act with no source in its cause is conduct (rule 2 of section 5.4). A claim of a source needs the digest of the content and a trace that shows it arriving. |
| A changed description is a new subject. | A tool server changes a tool's description after it was examined, to plant an instruction in it. Or it changes one byte each day so that nothing is ever known about the tool. | The new description starts unknown, so the evidence about the old one does not vouch for it, and a sensitive act asks. The tool server's own standing bounds every tool it serves. Many changed descriptions from one server are evidence about that server. |
| A component climbs a ladder. | A publisher uses its own component in an organisation it owns, to reach a higher rung. | That rung is this organisation's own evidence and is seen in it alone. A rung is shown and raises nothing. Evidence from a recorder that shares an owner with the subject does not raise. |
| A first use of an unknown component is allowed for a routine act. | An unknown component does its harm through acts that policy calls routine. | The rule is weak here. A routine act is one that policy did not name as sensitive, so the list of sensitive acts is the only guard (section 9, question 11). The act stays inside the agent's scope, and it is recorded when the mandate does not explain it. |
| A delegator cannot give what it lacks. | An agent with a narrow scope hands on a wide task. Or a chain is made long so that a weak hop is lost in it. | The act is checked against the first principal's mandate. The chain is bounded by its weakest agent at any length. A hop with no signed mandate is content and carries no authority on. |
| A peer's messages are content. | A peer of good standing sends an instruction and is obeyed for its standing. | Standing makes a claim more believable and never makes it a command. Authority passes between agents by a signed delegation only. |
| A relay's event goes to the first source. | An agent that wrote a text says it only passed it on. | The first source must be shown: the digest of the content, and a trace that shows it arriving at the relay. With neither, the agent originated it (rule 2 of section 5.4). |
| A report is a claim. | Many reports are raised against one subject. | A count of reports decides nothing. A report becomes evidence only when what it points at is reproduced or reviewed. |
| Content is pinned by its digest. | A planted text is changed by one byte, so that its digest is new. | The list stops exact repeats only. What stops the rest is that an unknown source bounds sensitive acts: the changed text is unknown, and a sensitive act asks. |
| An organisation keeps a refusal list. | A member puts a good document on the list, so that no agent of the organisation may take it in. | Nothing stops a member who holds that right. An entry names who listed it and why, and is seen by the organisation. It is taken off by a second record. It refuses the content in this organisation only, and it lowers nothing held about an author. Who may list is question 6 of section 9. |
| No effect is pushed into another organisation. | An organisation publishes a false hold, to take a rival's agent or component out of use elsewhere. | A hold has no effect by itself. The reader's own policy decides. A hold is signed, so it names its publisher, and one publisher counts once however often it repeats. A hold names how it ends. |
| Every bound names what would lift it. | A subject reads what would lift its bound and does that and no more. | That is what the rule is for. What lifts a bound is evidence, and evidence from the subject itself or from a recorder that shares its owner does not raise (section 5.5). |
| A standing shows how much evidence it rests on. | A subject pads its record with many small events, so that it looks well known. | Repeats of one cause by one recorder count once. The weight shown counts recorders and time as well as pieces. |
| The number is never bare. | A reader takes the number, drops its state and compares it with a limit of its own. | The server serves the number only with its state, the part that bounds it and what would lift it, and a test lists every place that serves it (row 36). Nothing stops a relier from dropping them after it has received them. |

## 7. Serving

This section says what each part should do. It states nothing about what the registry or `ai-trust` do today beyond what this repository's code shows: the backend calculates an agent's score and asks the registry to issue a credential that carries it (section 2.4). The work in `ai-trust` and in the registry is specified here and is done in their own repositories. Nothing there is changed by this note.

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

Matching against a user's inventory happens on the user's machine. The user's tool fetches signed statements and the revocation list and compares them with what is installed. The inventory is not sent. Whether a single lookup may name the thing it asks about is question 5 of section 9.

## 8. Data

Every field the model adds, whether it is personal data, where it is kept and for how long. No field is added by this note. The last column names the row of the build order that adds the field. A row that adds a field which is or can be personal data waits for a person's decision. A row that adds a field kept in the organisation's database holds the migration for it. The lengths of time are proposals (section 9, question 6). Where a cell says audit retention, it means however long the organisation's audit records are held. This note does not say that anything removes them by age today.

| field | personal data | kept | for how long | added by |
| --- | --- | --- | --- | --- |
| Evidence: subject kind and identifier | Can be. No for an agent, a configuration, a skill, a soul file, a tool server or a document digest. A session's id is personal when the session belongs to a person. | The organisation's database. Public evidence: the registry. | The evidence's life, then the organisation's audit retention. | row 5 |
| Evidence: kind, direction, weight class | No | With the evidence. | With the evidence. | row 5 |
| Evidence: recorder and its credential | Can be. No for an agent or a service. Yes when the recorder is a person who reviewed. | With the evidence. | With the evidence. | row 5 |
| Evidence: trace reference and cause link | Can be. The link is an identifier. What it points to may hold personal data, and is kept under the trace's own rules. | With the evidence. | With the evidence. A link may outlive the trace it points to, and then resolves to nothing. | row 5 |
| Evidence: digest of the content that carried an instruction | No. The content itself is not copied into the evidence. | With the evidence. | With the evidence. | row 5 |
| Evidence: observed time, end of life, level | No | With the evidence. | With the evidence. | row 5 |
| Withdrawal: the evidence it names, who withdrew it, why | Can be. Yes when a person withdrew it. | With the evidence. | With the evidence. | row 5 |
| Source: page origin and digest | Can be. An origin can identify a person's site. The full address is not kept. | The organisation's database, at session level. | Until the session ends. | row 5 |
| Environment standing: three facets, each proven or not, with the credential that proved it | No. No network address and no hardware address is added. | The organisation's database. | While the environment is registered. | row 9 |
| Agent configuration: the list of loaded components and its digest | No | The organisation's database. | While the agent exists, then audit retention. | row 10 |
| Answer record: the question, the decision, the parts and the evidence they name | Can be. The principal is personal when the principal is a person. | The organisation's database. Never the registry. | Audit retention. | row 12 |
| Review: the event, the named cause, the reviewer, the outcome | Yes: the reviewer. A named cause can be a person. | The organisation's database. | Audit retention. | row 21 |
| Registry statement: tool, version, rule set, digest, findings, time, signature | No | The registry, public. | Until withdrawn. | row 14 |
| Revocation: digest, reason class, signer, time | No | The registry, public. An installation holds a copy of the signed list in memory and fetches it again. | Kept. A revocation is not removed by age. | rows 14 and 16 |
| Contributor report: the contributor's identity, the report, the outcome | Yes: the identity. | The registry, not public. | Until the outcome is given, then as the contributor chooses for credit. | row 18 |
| An answer kept by `ai-trust`: the statements, the standing and the revocation list it fetched | Can be. It shows what the user looked up. | The user's machine. It is sent nowhere. | Until its validity ends. | row 17 |
| Tool: the tool server, the tool's name, the digest over its description and its declared inputs | No | The organisation's database, with the configuration. | While an agent has the tool loaded, then audit retention. | row 28 |
| Mandate reference: the mandate an act was decided under, who gave it, when it ends | Can be. The giver is personal when the principal is a person. The acts it covers are read from the mandate and are not copied. | The organisation's database. | Audit retention. | row 29 |
| Session intake: the identifiers of the sources a session took in | Can be. A session's id and a page's origin are personal as the rows above say. | The organisation's database, at session level. | Until the session ends. | row 30 |
| Carried origin: the digest of what a session wrote, and the identifiers of the sources that session took in | Can be. The identifiers are those of a session's intake. The written content is not copied. | The organisation's database. Also with the written content, in the store that holds it. | Not set by this note. It must outlive the session that wrote it, or the rule of section 5.12 fails (section 9, question 12). | row 31 |
| Resistance: for one configuration, how many planted instructions it met and how many it followed | No. It is a count about a configuration. It names no person and no source. | The organisation's database, and nowhere else (ruling 6). | While the configuration is in use, then audit retention. | row 32 |
| Refusal list: the digest, the reason, who listed it, when, and the record that takes it off | Can be. Yes when a person listed it or took it off. The content itself is not copied. | The organisation's database. | Until it is taken off, then audit retention. | row 33 |
| A question an act asked: the act, the source that made it ask, who answered and the reply | Yes: the person who answered. | The organisation's database. | Audit retention. | row 34 |
| A hold: the exact subject, the reason class, how it ends, the publisher's signature | No. It names an organisation's key and no person. | Where the publishing organisation publishes it. A reading installation holds a copy in memory and fetches it again. | Until it ends as it names. | row 35 |
| The number as served: its state, the part that bounds it, what would lift it, and how much evidence each standing rests on | No | Not kept. It is computed when it is asked, from what the answer holds. | Not kept. | rows 27 and 36 |

The model adds no field about a visitor to a public page. It adds no network address beyond the one the violation row holds today, and it reads that one for reviews only.

## 9. What this note could not settle

Three questions of the first draft were decided on 2026-12-28. They are rulings now, and they are no longer in this list.

| the question | settled by |
| --- | --- |
| A followed instruction: is it evidence about the configuration that followed it, seen by its owner alone? | Ruling 6. It is counted for that configuration, for its owner alone, and it lowers no standing (section 5.13). |
| The agent-to-agent values: do they become evidence and bounds of this model, or stay beside it? | Ruling 11. They do not stay beside it. The fixed loss at each hop is replaced by the bound over the chain and a signed mandate (section 5.16). |
| A first use: what may an agent do with a component that is unknown everywhere? | Ruling 7. A routine act is allowed and a sensitive one asks (section 5.15). The value given to unknown stays a policy default, and is part of question 1. |

The first fourteen are the `waits` cells of the table. A row with a question is not started before the question is answered.

1. **Rows 7 and 8: weights, lives and limits.** Which weight has each kind of evidence, how long does each count, and which standing does policy give to unknown? This note sets none of them. Rows 3 and 4 take them as a table that their tests fill with samples. The limits of row 8 are chosen with the counts of row 6 in hand, among them the violations that wrote no evidence.
2. **Row 10: who wrote a page.** Nothing proves the author of a page. Is a page ever more than a source at session level? Ruling 10 answers one part: the exact content of a page is refused by its digest for the whole organisation, and no address is scored (section 5.17). Whether a page is ever a subject with a standing of its own stays open.
3. **Rows 10 and 28: the digest of a skill, of a soul file and of a tool's description.** Over which bytes, in which order, with which normalisation? The registry and the SDKs must agree before any evidence names a digest.
4. **Rows 5 and 22: the shape of the cause link.** Is section 5.3 what the trace will give? The row that adds the record waits for the trace's own design, and row 22 stands for that design.
5. **Rows 14 and 17: the registry's side.** Which key signs a statement, and how is it rotated? May a single lookup name the thing it asks about, or must every lookup be a fetch of a list? These rows are built in other repositories and are listed so that the order is whole.
6. **Rows 5, 12, 18, 21, 29, 30, 33 and 34: retention and personal fields.** How long is evidence kept after its life? Is the principal stored in an answer record, and how long is the record kept? Which identity does a contributor's report ask for, who reads it and how long is it kept? Who may decide a review, and is the reviewer kept by name or by role? Is the giver of a mandate kept with its reference, and for how long? How long is a session's intake kept? Who may put a digest on the refusal list and take one off? Who may answer a question an act asks? Is each of them kept by name or by role?
7. **Row 9: what proves a facet.** Which credential proves the network, the host and the process facet of an environment?
8. **Rows 20 and 36: the existing readers.** Section 2.3 lists the comparisons with the stored number. Section 2.4 lists a webhook, a metric and a signed credential that carry it. Which of them move to the answer, and which keep a number derived from the answer, for how long? Ruling 8 settles that one number stays and that it is never bare. It does not say which reader keeps it, or how a webhook, a metric and a signed credential carry its state.
9. **Rows 29 and 38: the mandate.** How is a mandate expressed, and who proves it? Section 5.9 says what the model needs from it and designs nothing. How a mandate is signed along a chain of agents is part of the same design. Row 29 waits for that design, as row 5 waits for the trace's.
10. **Row 30: a session's intake.** How is a session's intake known where nothing reports it? Row 30 has an SDK report it. An agent that runs without one reports nothing, and the server cannot tell an empty intake from a missing one.
11. **Row 34: which acts are sensitive.** Ruling 7 leaves the list to the organisation's policy. Which acts are sensitive by default, before an organisation has written one?
12. **Row 31: a carried origin in a store this server does not control.** How does a carried origin survive there? Row 31 records the origins under the digest of what was written. A store that changes the bytes loses them, and so does a reader that does not ask. The content then arrives as unknown.
13. **Row 37: the form of the dashboard.** The dashboard has a design of its own, which this note does not make. In which form does it show a state, a bounding part, what would lift it and a private count?
14. **Row 35: evidence across organisations.** Ruling 9 settles the direction: an organisation publishes signed evidence and holds, and nothing it publishes has an effect elsewhere by itself. An entry of a refusal list may go to the registry as a report (section 5.17). With which key does an organisation sign what it publishes, and where is it published?

The rest were found while writing this note.

15. **Contesting a revocation.** Who reviews a publisher's objection, and what does a relier see while it is open?
16. **Cost.** The answer is computed when asked. The time this adds to a verification call was not measured. Row 6 measures it before any decision reads the answer.

## Build order

| step | what | files | its test | needs | waits |
| --- | --- | --- | --- | --- | --- |
| 1 | The types of the model: subject, evidence, cause link, standing, answer. No table, no caller. | apps/backend/internal/domain/trust_evidence.go (NEW), apps/backend/internal/domain/trust_evidence_test.go (NEW) | A subject of each kind of section 5.1 is made, compared by kind and identifier. Evidence with no subject is refused. No existing file changes. | | |
| 2 | Attribution: a pure function from an event and its cause link to the evidence it is, by the five rules of section 5.4. | apps/backend/internal/application/trust_attribution.go (NEW), apps/backend/internal/application/trust_attribution_test.go (NEW) | TestAttemptNotOriginatedAndNotFollowedLeavesTheAgentUnchanged. A named, unproven cause yields a review, no evidence. No caller yet, so no behaviour changes. | 1 | |
| 3 | Standing: a pure function from evidence and a time to unknown, revoked or a value with its evidence. Weights and lives are a parameter. | apps/backend/internal/application/trust_standing.go (NEW), apps/backend/internal/application/trust_standing_test.go (NEW) | TestAnswerIsAFunctionOfEvidenceAndQuestion, standing part: any order, repeats count once, expiry, withdrawal, a self-report never raises. | 1 | |
| 4 | The answer: a pure function from a question to a decision with its parts, bounded by the lowest standing. | apps/backend/internal/application/trust_answer.go (NEW), apps/backend/internal/application/trust_answer_test.go (NEW) | TestALoadedComponentBoundsTheActsItShapes. TestEveryPartOfAnAnswerResolvesToEvidence. An unknown component is shown as unknown. | 2, 3 | |
| 5 | The evidence record: one table, written through one function that refuses evidence with no cause link. | apps/backend/internal/infrastructure/repository/trust_evidence_repository.go (NEW), apps/backend/migrations/NNN_trust_evidence.sql (NEW) | TestEvidenceWithoutACauseIsRefused. One organisation never reads another's evidence. With no writer the table stays empty. | 1 | Is section 5.3 the shape the trace gives? How long is evidence kept? |
| 6 | Beside today's number: the answer is computed on each verification over the evidence that row 7 writes, compared with the decision made. Only counts, timings are kept, as metrics of the server. Nothing reads the answer. | apps/backend/internal/application/trust_shadow.go (NEW), apps/backend/internal/interfaces/http/handlers/verification_handler.go | TestAnswerSeesEvidenceRecordedBeforeTheQuestion, over evidence a violation wrote. Every verification decision is the one before. The added time is measured, reported, with the count of violations that wrote no evidence. | 4, 5, 7 | |
| 7 | A violation writes evidence through attribution, beside the step subtracted from the agent's number. The step stays, so the number moves as it did. | apps/backend/internal/application/agent_service.go, apps/backend/internal/application/capability_service.go, apps/backend/internal/application/drift_detection_service.go | A violation with a proven source leaves the agent's standing as it was, lowers the source's. A violation the agent originated lowers its own, its configuration's. A named, unproven cause raises a review, changes no standing. Evidence at session level is gone when its session ends. A violation with no cause link writes no evidence, falls under rule 5 of section 5.4. Every violation lowers the stored number as before, so every decision is the one before. | 2, 3, 5, 21, 23 | Which weights, lives? |
| 8 | Automatic effects read the answer: an agent is suspended only on proven evidence about itself. The suspension on a drop of the stored number ends in this row, no earlier. | apps/backend/internal/application/security_policy_service.go | Evidence about a source suspends nobody. Proven evidence about the agent below the limit suspends it, names the evidence. A drop of the stored number alone suspends nobody. The stored number still moves with each violation, so the limits that read it decide as before. The answer that decided is recorded. | 6, 7, 12 | Which limits, which standing for unknown? |
| 9 | The environment: one standing with three facets, each proven or not proven, kept for each registered environment. A self-report is shown, raises nothing. | apps/backend/internal/domain/trust_environment.go (NEW), apps/backend/internal/infrastructure/repository/trust_environment_repository.go (NEW), apps/backend/migrations/NNN_trust_environment.sql (NEW), apps/backend/internal/application/trust_calculator.go | TestSameActInTwoEnvironmentsNamesTheDecidingLevel. A facet with no credential changes no decision. One organisation never reads another's environment. The table holds no network address, no hardware address. | 3 | Which credential proves each facet? |
| 10 | The configuration: an agent reports the skills, soul file, tool servers it has loaded, by exact identifier, signed with its key. The server checks the signature, keeps the list. | apps/backend/internal/application/trust_configuration.go (NEW), apps/backend/internal/infrastructure/repository/trust_configuration_repository.go (NEW), apps/backend/migrations/NNN_trust_configuration.sql (NEW), apps/backend/internal/interfaces/http/handlers/trust_configuration_handler.go (NEW), apps/backend/cmd/server/main.go, sdk/python/aim_sdk/client.py, sdk/typescript/src/client/AIMClient.ts | The same components in any order give one digest. An unsigned list is refused, so is one signed by another agent's key. An agent that reports none answers as before. | 1 | Over which bytes is a skill's digest, a soul file's? Is a page more than a session source? |
| 11 | A tool server's score becomes the standing of a component, bounding the acts that call it. | apps/backend/internal/application/mcp_trust_calculator.go, apps/backend/internal/application/trust_answer.go | TestOverallTrustListsEveryComponent. An act that calls a low server is bounded by it. An agent with no tool server answers as before. | 4, 10 | |
| 12 | The answer is served with its parts, beside the routes of today. Each answer served is recorded. | apps/backend/internal/interfaces/http/handlers/trust_score_handler.go, apps/backend/cmd/server/main.go, apps/backend/internal/infrastructure/repository/trust_answer_repository.go (NEW), apps/backend/migrations/NNN_trust_answers.sql (NEW) | The body lists every part with its evidence. The record of an answer names the same evidence. A caller of another organisation is refused. Today's routes answer as before. | 4, 5, 6 | Is the principal stored in an answer record, how long is the record kept? |
| 13 | The dashboard shows subjects, evidence, the bounding part where it shows factors today. | apps/web/components/agent/trust-score-breakdown.tsx, apps/web/lib/api.ts | The breakdown renders each part, names the one that bounded. With no answer it renders the factors as before. | 12 | |
| 14 | Registry, in its own repository: the signed statement about one digest, a revocation included, with its public log. | (the registry's repository) | A statement verifies with the registry's key alone. A statement for one digest is refused for another. | | Which key signs, how is it rotated? |
| 15 | Registry, in its own repository: a scan becomes a statement only after the registry's own run on the same digest. | (the registry's repository) | A handed-in result is not signed. A reproduced one is, names tool, version, rule set, digest. | 14 | |
| 16 | The revocation list: signed, versioned, fetched by an installation, held in memory, matched against loaded components. | apps/backend/internal/infrastructure/registry/revocation_client.go (NEW), apps/backend/internal/application/trust_answer.go | A listed digest refuses the acts it shapes, alerts the owner. A list with a bad signature changes nothing. With no list every answer is the one before. | 11, 14 | |
| 17 | `ai-trust`, in its own repository: a caller receives the statements, the standing with its parts, a validity. Inventory is matched on the user's machine. | (the tool's repository) | The output for one digest lists each statement, verifies offline. No request carries the inventory. | 14, 15 | May a single lookup name the thing it asks about? |
| 18 | Registry, in its own repository: a contributor's report gets a receipt, an outcome. | (the registry's repository) | A reproduced report names the statement it became. Credit is shown only when asked for. | 15 | Which identity does a report ask for, who reads it, how long is it kept? |
| 19 | A test pins the list of places that compare a stored score with a limit, so that a new one is seen, the list only shrinks. | apps/backend/internal/application/trust_readers_census_test.go (NEW) | The list holds the comparisons of section 2.3, any that section missed. A planted comparison in a new file fails by name. No other file changes. | | |
| 20 | The stored number becomes a figure derived from the answer, so the step subtracted from it stops in this row, no earlier. Then every reader of section 2.3 moves to the answer. | apps/backend/internal/application/agent_service.go, apps/backend/internal/application/capability_service.go, apps/backend/internal/application/drift_detection_service.go, apps/backend/internal/application/security_policy_service.go, apps/backend/internal/infrastructure/repository/agent_repository.go | A violation that wrote evidence about the agent lowers the derived figure, so a limit that still reads the number sees it. A violation with no cause link falls under rule 5 of section 5.4, is counted against its recorder, so none is left with no effect. The list of row 19 is empty. The webhook, the metric, the credential carry the derived figure. | 8, 12, 13, 19 | Which readers keep a derived number, for how long? |
| 21 | The review record: an event whose cause is named, not proven, raises one review for a person, who confirms it or dismisses it. | apps/backend/internal/domain/trust_review.go (NEW), apps/backend/internal/infrastructure/repository/trust_review_repository.go (NEW), apps/backend/migrations/NNN_trust_reviews.sql (NEW), apps/backend/internal/interfaces/http/handlers/trust_review_handler.go (NEW), apps/backend/cmd/server/main.go | A named, unproven cause raises one review, changes no standing. Two events of one cause make one review. A member of another organisation reads none. With no event the table stays empty. | 2, 5 | Who may decide a review, is the reviewer kept by name or by role? |
| 22 | The trace, in its own design: a step where an act is attempted carries the cause link of section 5.3. | (the trace's own design) | A recorded step names its trace, its kind of cause. A step caused by a source names the source, the digest of the content that carried the instruction. | | Is section 5.3 the shape the trace gives? |
| 23 | The cause link arrives: the server takes the trace reference, the cause link of a step with the event it records as a violation, checks their form, passes them on with the event. It stores nothing, nothing reads them yet. | apps/backend/internal/application/trust_cause_link.go (NEW), apps/backend/internal/application/trust_cause_link_test.go (NEW), apps/backend/internal/interfaces/http/handlers/verification_handler.go | A link of each kind of cause of section 5.3 is read. A malformed link is refused, the event is served as before. An event with no link is served as before. No stored record changes. | 1, 22 | |
| 24 | The types of the parts that rulings 6 to 11 add: authority against content, the mandate reference, the rings, exposure, a carried origin, the tool as a subject, the four roles of another agent, the rungs of the ladder, a hold. No table, no caller. | apps/backend/internal/domain/trust_authority.go (NEW), apps/backend/internal/domain/trust_authority_test.go (NEW) | TestContentNeverAuthorises: each kind of content of section 5.8 gives no authority, each of the three places does. A tool whose description changes by one byte is another subject. Written content with no origin has an unknown origin. No existing file changes, so nothing the server does changes. | 1 | |
| 25 | The rings: a pure function from the scope, the mandate, the act, whether policy calls it sensitive, the session's exposure to the decision of section 5.10, the subject its event is evidence about. The exposure rule of section 5.11, the first use of section 5.15 are part of it. Which acts are sensitive is a parameter. | apps/backend/internal/application/trust_rings.go (NEW), apps/backend/internal/application/trust_rings_test.go (NEW) | TestTheRingsDecideAsTheTableSays: one case for each row of section 5.10. TestExposureNeverLowersTheAgent. A sensitive act with an unknown cause asks, is never refused, never run in silence. A first use of an unknown component is allowed for a routine act, asks for a sensitive one. No caller, so it changes nothing the server does. | 4, 24 | |
| 26 | Another agent: a pure function from what the other agent sent to its role, the rule of section 5.16. The bound over a chain is its weakest agent, what the chain took in. A hop with no signed mandate is content. | apps/backend/internal/application/trust_chain.go (NEW), apps/backend/internal/application/trust_chain_test.go (NEW) | TestAChainIsBoundedByItsWeakestAgent. A delegator gives no more than it holds. A peer's message authorises nothing at any standing. A relayed event is about the first source. A thousand reports decide what one decides. No caller, so it changes nothing the server does. | 24, 25 | |
| 27 | The view: a pure function from the answer to the default question to the number with its state, the part that bounds it, what would lift it, how much evidence each standing rests on, the rung of each component, the five parts of section 5.14. | apps/backend/internal/application/trust_view.go (NEW), apps/backend/internal/application/trust_view_test.go (NEW) | TestTheNumberIsNeverBare: no number is returned without a state, a bounding part, what would lift it. The number is the lowest part, not an average. TestEveryBoundNamesWhatWouldLiftIt. Two pieces of evidence, ten thousand show different weights. Exposure, resistance lower no number. No caller, so it changes nothing the server does. | 3, 4, 24 | |
| 28 | The tool as a subject: an agent's reported configuration names each tool by its server, its name, the digest over its description, its declared inputs. A changed description is a new subject, unknown until examined. | apps/backend/internal/application/trust_configuration.go, apps/backend/internal/infrastructure/repository/trust_configuration_repository.go, apps/backend/migrations/NNN_trust_tools.sql (NEW), apps/backend/internal/interfaces/http/handlers/trust_configuration_handler.go, apps/backend/cmd/server/main.go, sdk/python/aim_sdk/client.py, sdk/typescript/src/client/AIMClient.ts | TestAChangedToolDescriptionIsANewSubject: the evidence about the old digest is not read for the new one. The same description gives one digest in both SDKs. An agent that reports no tool answers as before. | 10, 24 | Over which bytes is the digest of a tool's description, its declared inputs? |
| 29 | The mandate reference: the server takes the reference to a mandate with an act, checks its form, the proof of its giver, its end, keeps it in one table. A reference with no proven giver is passed on as content. Nothing decides on it yet. | apps/backend/internal/application/trust_mandate.go (NEW), apps/backend/internal/application/trust_mandate_test.go (NEW), apps/backend/internal/infrastructure/repository/trust_mandate_repository.go (NEW), apps/backend/migrations/NNN_trust_mandates.sql (NEW), apps/backend/internal/interfaces/http/handlers/verification_handler.go | TestAMandateWithNoProvenGiverIsContent. A forged mandate, one past its end, one stretched to an act it does not name cover nothing. An act with no reference is decided as before. One organisation never reads another's references. | 12, 24 | The mandate's own design: how is a mandate expressed, who proves it? Is its giver kept with the reference, for how long? |
| 30 | The session's intake: an SDK reports the sources a session took in, each by its exact identifier of section 5.1. The server keeps them at session level, in one table. Nothing decides on them yet. | apps/backend/internal/application/trust_exposure.go (NEW), apps/backend/internal/infrastructure/repository/trust_exposure_repository.go (NEW), apps/backend/migrations/NNN_trust_session_intake.sql (NEW), apps/backend/internal/interfaces/http/handlers/trust_exposure_handler.go (NEW), apps/backend/cmd/server/main.go, sdk/python/aim_sdk/client.py, sdk/typescript/src/client/AIMClient.ts | TestASessionsIntakeIsKeptUntilItEnds: a reported source is read back by its identifier, is gone when its session ends. An intake changes no value held about the agent. One organisation never reads another's intake. A session that reports none is decided as before. | 5, 24 | How is a session's intake known where nothing reports it? How long is an intake kept? |
| 31 | The carried origin: what a session writes is recorded in one table by its digest, with the identifiers of the sources that session took in. A later reader gets the origins back by the digest of what it took in. Content with no record has an unknown origin. | apps/backend/internal/application/trust_origin.go (NEW), apps/backend/internal/infrastructure/repository/trust_origin_repository.go (NEW), apps/backend/migrations/NNN_trust_origins.sql (NEW), apps/backend/internal/interfaces/http/handlers/trust_origin_handler.go (NEW), apps/backend/cmd/server/main.go, sdk/python/aim_sdk/client.py, sdk/typescript/src/client/AIMClient.ts | TestTheEndOfASessionWashesNothingClean: a text taken in from a poor source, written to memory, taken in again by a new session arrives with that source as its origin. The same text with its origin left off arrives as unknown, not as clean. One organisation never reads another's origins. | 30 | How does a carried origin survive a store this server does not control? |
| 32 | Resistance: for each configuration a count of planted instructions met, followed, kept in one table, raised where attribution finds rule 1 or rule 3 of section 5.4. It is served to members of the owning organisation, to nobody else. | apps/backend/internal/application/trust_resistance.go (NEW), apps/backend/internal/infrastructure/repository/trust_resistance_repository.go (NEW), apps/backend/migrations/NNN_trust_resistance.sql (NEW), apps/backend/internal/interfaces/http/handlers/trust_resistance_handler.go (NEW), apps/backend/cmd/server/main.go | TestResistanceIsSeenByItsOwnerAlone: a member of another organisation is served none. No credential, no webhook body, no metric label, no call to the registry holds a count. A followed instruction moves the count, moves no standing. A new model or prompt is a new configuration, starts from nothing. | 7, 10 | |
| 33 | The refusal list: one table of digests an organisation refuses as a source for every one of its agents. A member lists a digest with a reason, takes it off by a second record. A session's intake is matched against it. | apps/backend/internal/application/trust_refusal_list.go (NEW), apps/backend/internal/infrastructure/repository/trust_refusal_list_repository.go (NEW), apps/backend/migrations/NNN_trust_refusal_list.sql (NEW), apps/backend/internal/interfaces/http/handlers/trust_refusal_list_handler.go (NEW), apps/backend/cmd/server/main.go | TestAListedDigestIsRefusedForEveryAgentOfTheOrganisation: the same bytes are refused as a source for two agents of one organisation, for no agent of another. One changed byte is not matched, arrives as an unknown source. An address is never listed. Taking an entry off is a second record that names who did it. With an empty list every decision is the one before. | 30 | Who may list a digest, take one off, is that member kept by name or by role? |
| 34 | The rings decide in the server: an act outside the scope is refused, one the mandate does not explain is recorded when routine, asks the person it is done for when sensitive with an unknown or poor source. The question, the reply are kept in one table. Policy may ask sooner for a configuration that row 32 shows as easily led. | apps/backend/internal/application/trust_ask.go (NEW), apps/backend/internal/infrastructure/repository/trust_ask_repository.go (NEW), apps/backend/migrations/NNN_trust_questions.sql (NEW), apps/backend/internal/interfaces/http/handlers/trust_ask_handler.go (NEW), apps/backend/internal/interfaces/http/handlers/verification_handler.go, apps/backend/cmd/server/main.go | TestNotKnownMeansAsk: a sensitive act with an unknown cause waits for a reply, is neither run nor refused, changes nothing held about the agent. Questions of one source in one session are one question. A reply is recorded with who gave it, lifts no standing. An act inside the mandate, a routine act are decided as before. | 12, 25, 29, 30, 32, 33 | Which acts are sensitive by default? Who may answer a question, is that person kept by name or by role? |
| 35 | Across organisations: an organisation publishes a signed hold that names its exact subject, its reason class, how it ends. An installation that fetches one holds it in memory, its own policy decides what follows. With no policy nothing follows. | apps/backend/internal/application/trust_hold.go (NEW), apps/backend/internal/application/trust_hold_test.go (NEW), apps/backend/internal/application/trust_answer.go | TestAHoldFromAnotherOrganisationHasNoEffectWithoutLocalPolicy. A hold with a bad signature changes nothing. A hold names one of the three ends of section 5.18, lifts when that end is met. Two holds by one publisher count once. With no hold every answer is the one before. | 4, 24 | With which key does an organisation sign what it publishes, where is it published? |
| 36 | The number is never bare where the server serves it: each route of today that returns the number returns beside it its state, the part that bounds it, what would lift it. A test lists every place that serves the number, so that a new bare one is seen. | apps/backend/internal/interfaces/http/handlers/trust_score_handler.go, apps/backend/internal/interfaces/http/handlers/agent_handler.go, apps/backend/internal/application/webhook_events.go, apps/backend/internal/infrastructure/metrics/prometheus.go, apps/backend/internal/application/trust_number_served_test.go (NEW) | TestNoRouteServesTheNumberBare: a planted route that returns the number alone fails by name. An unscored agent is served as unscored, not as a low number. A revoked one is served as revoked. The webhook body, the metric carry the state beside the number or carry no number. | 20, 27 | Which readers keep the number, how do a webhook, a metric, a signed credential carry its state? |
| 37 | The dashboard shows the number with its state, the part that bounds it, what would lift it, where it shows the number today. It shows the resistance counts of row 32 to members of the owning organisation. | apps/web/components/agent/trust-score-breakdown.tsx, apps/web/lib/api.ts, apps/web/tests/trust-number-state.test.tsx (NEW) | trust-number-state.test.tsx: an unscored agent renders as unscored, not as a number. A measured one renders its bounding part, what would lift it. A member of another organisation is served no count, so none renders. With no answer it renders as before. | 13, 32, 36 | The dashboard's own design: in which form does it show a state, a bounding part, a private count? |
| 38 | The delegation chain, the later row of ruling 11: the fixed loss of trust at each hop ends in this row. A chain is bounded by its weakest agent, by what it took in. Each hop carries a mandate signed along it. The act is checked against the first principal's mandate. | apps/backend/internal/domain/a2a_delegation_chain.go, apps/backend/internal/application/a2a_delegation_service.go, sdk/typescript/src/crypto/delegation.ts | TestADelegationChainCarriesASignedMandate: a hop with no signed mandate carries no authority on. A chain with one weak agent is bounded by that agent at any length. An act outside the first principal's mandate is refused at any hop. No fixed loss is taken at a hop. A chain under a valid mandate with no weak agent is decided as before. | 20, 26, 29, 34 | How is a mandate signed along a chain? |

In the files column a name in brackets stands for work this note does not change: another repository, or the design of the trace. A migration is written with NNN where its number will be. It takes the next free number when its row is built.

The split is one row for one pull request. A number names its row and is not its place in the order. The order is the `needs` column: a row is started when every row it needs is done. Rows 1 to 4 are types and pure functions with no caller, so each lands without changing what the server does. Rows 5, 9, 10, 12, 21, 28, 29, 30, 31, 32, 33 and 34 each add a table. Row 22 stands for the trace, which is designed elsewhere, and row 23 brings its cause link to the server. Row 7 needs row 23, because evidence with no cause link is refused. Row 7 writes evidence beside the step that a violation subtracts from the agent's number. The step stays, so every decision is the one before, and a violation that writes no evidence lowers the number as it does today. Row 6 comes after row 7 and computes the answer over that evidence, beside today's number. It changes no decision: it is where the model is measured before anything relies on it. So row 12, which serves the answer, comes after row 6 too. Rows 8 and 20 are where a decision moves from the stored number to the answer. Both come after row 6, and each waits for a person's decision. In row 8 the suspension of an agent reads the answer, and the suspension on a drop of the number ends in that same row. The step stops in row 20 and no earlier. That is the row where the number becomes a figure derived from the answer, so a limit that still reads the number sees a violation through its evidence. Until row 20 the stored number is lowered as it is today, also for an attempt the agent did not originate: requirement 2 holds for the answer from row 7 on, and for the stored number from row 20 on. Rows 9 to 11 widen what the answer covers. Rows 12 and 13 show it. Rows 14 to 18 are the serving side, and four of them are built in other repositories. Row 19 is a guard that needs nothing and can land first. Row 20 retires the stored number last, when nothing decides on it. Row 21 keeps the reviews that attribution raises, and row 7 needs it. Rows 1 and 19 need no other row and wait on no question, so they are free to start. Every row with a `waits` cell needs a person's decision first. A row that turns out too large for one pull request is split by its row's task, which says so.

Rows 24 to 38 were added on 2026-12-28 for rulings 6 to 11. No row before them was renumbered. Row 7 no longer waits on the followed instruction, which ruling 6 settles. Rows 24 to 27 are types and pure functions with no caller, so each lands without changing what the server does. Their `waits` cell is empty, as it is for rows 1 to 4: they wait for no decision. Row 28 makes a tool a subject. Rows 29 to 31 bring in what the rings need to know: the mandate reference, the session's intake and the carried origin. No act is decided by them before row 34. Row 29 waits for the mandate's own design, as row 5 waits for the trace's. Row 32 keeps the resistance counts. It needs row 7, where attribution is first called, and it waits for no decision, since ruling 6 says who sees a count. Row 33 keeps the refusal list, and from it on a listed digest is refused as a source. Row 34 is where the rings decide in the server. It comes after row 12, and so after row 6. It adds a decision and takes none away: an act inside the mandate and a routine act are decided as before. Row 35 takes in what another organisation publishes. Row 36 serves the number with its state. It comes after row 20, where the number becomes derived. Row 37 waits for the dashboard's own design. Row 38 is the later row of ruling 11 and comes after row 20. Until it lands a delegation chain is decided as it is today. None of rows 24 to 38 is free to start, since each needs a row before it. A `waits` cell that names another design, the mandate's or the dashboard's, waits for that design.
