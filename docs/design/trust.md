# Trust: how it is computed, attributed and served: Design Note

**Status:** Draft for the maintainers' decision. Nothing in this note is built.
**Date:** 2026-12-26
**Audience:** the maintainers, and whoever builds a row of the table at the end.

---

## 1. The problem

Today an agent has one stored number called its trust score. The number hides what it is made of. It does not say which event moved it, who caused that event, or which part of the agent's set-up the event says something about. A tool server has a second number of its own.

This note replaces the number, on paper first, with an answer computed from attributed evidence. The question is always the same: may this agent do this act, here, now, for this principal? The answer shows its parts.

The note holds, in this order: where the code holds a trust value today (section 2), the rulings the design starts from (section 3), six requirements as testable statements (section 4), the model (section 5), how each rule could be abused (section 6), how trust reaches people and agents outside one installation (section 7), the data the model adds (section 8), what the note could not settle (section 9) and a build-order table with one row for each pull request.

Nothing here changes code, a stored record or a public statement. The shapes are proposals. The row that builds one may change a name, and says so.

## 2. Today

Every statement in this section was checked against commit `cf23315b688c9772d4ef5c16a50f2a495f4711bb`. A citation is a path and a line. A citation written as a colon and a number alone names the same file as the citation before it. A test holds the section to that commit (`sdk/typescript/tests/docs-design-trust-citations.test.ts`). Every cited file is there and has the cited line. The table of section 2.5 is the result of the search below, line for line, with nothing added and nothing left out.

A trust value is a number that stands for how far a subject is trusted, or a limit such a number is compared with. The code names one in four ways, and this search finds every line that does:

```bash
git grep -n -I -i -E 'trust_?score|trust_?level|min_?trust|peer_?trust' cf23315b688c9772d4ef5c16a50f2a495f4711bb -- apps/backend sdk apps/web
```

Left out of the result: test files and test data, mocks, and Markdown, JSON and text files. What is left is 2,399 lines in 208 files.

This section is a census. It says where a trust value is. It does not say what is wrong at any place, and no sentence stands beside a line. A citation stands only in a table row made of a label and lines, and the test refuses one anywhere else on this page.

Sections 2.1 to 2.4 pick out the places where a value is stored, written, compared with a limit and served. They were found by reading the code. A few of their lines open a statement that names the value some lines further on, so the search does not find those. Section 2.5 is the whole result of the search and holds every read. Section 2.6 marks the behaviours that were listed for this note.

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

| value | lines |
| --- | --- |
| The agent's score | `apps/backend/internal/infrastructure/repository/agent_repository.go:70`, `:554`, `:557`, `:884`, `apps/backend/internal/application/agent_service.go:1223`, `:1830`, `apps/backend/internal/application/authorization_transitions.go:99`, `:100`, `apps/backend/internal/application/capability_service.go:170`, `apps/backend/internal/application/detection_service.go:522`, `apps/backend/internal/application/drift_detection_service.go:218`, `apps/backend/internal/application/trust_calculator.go:880`, `apps/backend/cmd/server/trust_reevaluation.go:168`, `apps/backend/migrations/093_trust_score_mirror_trigger.sql:26`, `:56` |
| A calculation of an agent's score | `apps/backend/internal/application/trust_calculator.go:157`, `:860`, `apps/backend/internal/application/agent_service.go:540`, `:579`, `:674`, `:686`, `:1048`, `:1165`, `:1183`, `:2345`, `:2746`, `:2780`, `:2815`, `apps/backend/internal/application/atc_issuance_service.go:205`, `apps/backend/internal/application/capability_service.go:394`, `:471`, `apps/backend/internal/application/detection_service.go:478`, `apps/backend/cmd/server/trust_reevaluation.go:152`, `apps/backend/internal/interfaces/http/handlers/trust_score_handler.go:100`, `:174`, `:236` |
| A calculation record of an agent's score | `apps/backend/internal/infrastructure/repository/trust_score_repository.go:24`, `:173`, `apps/backend/internal/application/agent_service.go:550`, `:715`, `:1195`, `:1840`, `apps/backend/internal/application/authorization_transitions.go:102`, `apps/backend/internal/application/detection_service.go:511`, `apps/backend/internal/application/trust_calculator.go:874`, `apps/backend/cmd/server/trust_reevaluation.go:165` |
| The penalty shown on a violation row | `apps/backend/internal/infrastructure/repository/capability_repository.go:347`, `apps/backend/internal/application/agent_service.go:1494`, `:1624`, `:1689`, `:1797`, `:3188`, `apps/backend/internal/application/capability_service.go:146` |
| The impact shown on a capability report | `apps/backend/internal/application/detection_service.go:495` |
| A copy of the score on a verification event | `apps/backend/internal/infrastructure/repository/verification_event_repository.go:57` |
| The tool server's score | `apps/backend/internal/infrastructure/repository/mcp_repository.go:24`, `apps/backend/migrations/094_mcp_trust_score_mirror_trigger.sql:24`, `:51` |
| A calculation of a tool server's score | `apps/backend/internal/application/mcp_trust_calculator.go:80`, `apps/backend/internal/application/mcp_service.go:101`, `apps/backend/internal/application/mcp_trust_rescore.go:87` |
| A calculation record of a tool server's score | `apps/backend/internal/infrastructure/repository/mcp_trust_score_repository.go:26`, `apps/backend/internal/application/mcp_trust_calculator.go:504` |
| A history row for each change of a tool server's score | `apps/backend/migrations/051_add_mcp_trust_scores.sql:49`, `apps/backend/migrations/104_normalize_mcp_trust_score_scale.sql:72` |
| A copy of both parties' scores on an agent-to-agent task | `apps/backend/internal/infrastructure/repository/a2a_repository.go:740` |
| The score one agent holds about a peer | `apps/backend/internal/infrastructure/repository/a2a_repository.go:1112`, `apps/backend/migrations/095_a2a_peer_trust_aggregates_trigger.sql:23`, `:97` |
| The composite score of an agent in agent-to-agent tasks | `apps/backend/internal/infrastructure/repository/a2a_repository.go:1882`, `:2118`, `:2128`, `:2140`, `:2150`, `:2170` |
| The attester's score copied on an attestation | `apps/backend/internal/infrastructure/repository/a2a_repository.go:2446` |
| A minimum for agent-to-agent calls, set by an organisation | `apps/backend/internal/infrastructure/repository/a2a_repository.go:2788`, `:2844` |
| A minimum on a capability definition | `apps/backend/internal/infrastructure/repository/capability_repository.go:632`, `:664` |
| A minimum and an attenuation on a delegation | `apps/backend/internal/infrastructure/repository/a2a_delegation_repository.go:62` |
| Stored values rewritten once by a migration | `apps/backend/migrations/029_set_default_values_for_trust_score_factors.sql:17`, `apps/backend/migrations/030_fix_agents_trust_score_scale.sql:12`, `apps/backend/migrations/031_normalize_trust_scores.sql:25`, `:30`, `apps/backend/migrations/032_sync_trust_scores.sql:15`, `apps/backend/migrations/061_fix_trust_score_history_scale.sql:22`, `:23`, `apps/backend/migrations/075_add_min_trust_score_to_capability_definitions.sql:8`, `apps/backend/migrations/104_normalize_mcp_trust_score_scale.sql:60`, `:93`, `:97`, `apps/backend/migrations/112_trust_score_low_threshold_key_and_scale.sql:25`, `:42`, `apps/backend/migrations/114_rescale_mcp_policy_min_trust_score.sql:97` |

### 2.3 Where a trust value is compared with a limit

Each line is a comparison of a value with a limit, or the limit itself where the code fixes one. What follows from a comparison is not written here. The lines were found by searching the backend's Go files for a comparison on a line that names a trust value. A comparison that reaches the value only through another name may be missing. Row 19 of the build order turns this list into a test.

| value | lines |
| --- | --- |
| The agent's score | `apps/backend/internal/application/security_policy_service.go:195`, `:373`, `:450`, `:479`, `apps/backend/internal/application/agent_service.go:1896`, `:3053`, `:3059`, `:3066`, `apps/backend/internal/application/capability_service.go:177`, `:224`, `apps/backend/internal/application/agent_registration_verification.go:269`, `apps/backend/internal/interfaces/http/handlers/verification_handler.go:1086`, `:1087`, `:1119`, `apps/backend/internal/application/a2a_service.go:1242`, `:1381`, `apps/backend/internal/application/mcp_attestation_service.go:348`, `:385`, `apps/backend/internal/application/alert_service.go:248`, `apps/backend/internal/application/tag_service.go:444`, `:447`, `apps/backend/internal/application/security_service.go:160`, `:163`, `:198`, `:201`, `apps/backend/internal/application/compliance_service.go:210`, `:599`, `:601`, `:603`, `:708`, `:771`, `:1016`, `:1040`, `:1136`, `:1390`, `:1421`, `:1471`, `:1514`, `:1616`, `:2470`, `:2493`, `apps/backend/internal/infrastructure/repository/security_repository.go:507`, `apps/backend/internal/interfaces/http/handlers/analytics_handler.go:298`, `:299`, `:300`, `:301`, `:461`, `:462`, `:463`, `:464`, `apps/backend/internal/interfaces/http/handlers/security_handler.go:257` |
| The composite score of an agent in agent-to-agent tasks | `apps/backend/internal/application/a2a_service.go:1547` |
| A minimum and an attenuation on a delegation | `apps/backend/internal/domain/a2a_delegation_chain.go:70`, `:100`, `apps/backend/internal/application/a2a_delegation_service.go:121`, `:123` |
| The tool server's score | `apps/backend/internal/application/mcp_policy_evaluator.go:207` |
| The trust level of a credential | `apps/backend/internal/application/fga_engine.go:1079` |
| A limit fixed in the code | `apps/backend/internal/application/security_policy_service.go:327`, `:405`, `:406`, `apps/backend/internal/application/agent_registration_verification.go:41`, `apps/backend/internal/interfaces/http/handlers/verification_handler.go:1042`, `:1043`, `apps/backend/internal/application/a2a_service.go:1227`, `apps/backend/internal/application/alert_service.go:245` |

### 2.4 Where a trust value is served

The routes carry the agent's score, its history, a write by an administrator, a recalculation, the trust group, the trends and the agent-to-agent values. The credential is signed over a score and a trust level. The backend calculates the score and asks the registry to issue the credential.

| served as | lines |
| --- | --- |
| A route of the server | `apps/backend/cmd/server/main.go:2140`, `:2141`, `:2142`, `:2143`, `:2173`, `:2174`, `:2175`, `:2176`, `:2177`, `:2382`, `:2533`, `:2534`, `:2535`, `:2567`, `:2587`, `:2588`, `:2589`, `:2597` |
| A webhook | `apps/backend/internal/application/webhook_events.go:70` |
| A metric | `apps/backend/internal/infrastructure/metrics/prometheus.go:300` |
| A signed credential | `apps/backend/internal/infrastructure/atx/signed_bytes.go:117`, `:118`, `apps/backend/internal/infrastructure/registry/atc_client.go:64` |

### 2.5 Every line that names a trust value

This is the whole result of the search, one row for each file. A line here stores, writes, reads, compares, carries or shows a trust value, or mentions one in a comment. Every read the code makes of a value by one of its four names is in this table. A read that reaches a value only through another name is not in it, and the search cannot find it.

| area | lines |
| --- | --- |
| Backend, migrations | `apps/backend/migrations/001_initial_schema.sql:55`, `:66`, `:91`, `:108`, `:109`, `:110` |
| Backend, migrations | `apps/backend/migrations/004_create_mcp_servers_table.sql:19`, `:31` |
| Backend, migrations | `apps/backend/migrations/005_create_verification_events_table.sql:30`, `:101` |
| Backend, migrations | `apps/backend/migrations/009_create_security_policies_table.sql:34` |
| Backend, migrations | `apps/backend/migrations/010_create_analytics_tables.sql:96`, `:121`, `:127`, `:140`, `:141`, `:183`, `:186`, `:187`, `:190`, `:197`, `:198`, `:207`, `:210`, `:211`, `:219` |
| Backend, migrations | `apps/backend/migrations/015_add_default_security_policies.sql:40`, `:127` |
| Backend, migrations | `apps/backend/migrations/017_create_capability_violations_table.sql:10` |
| Backend, migrations | `apps/backend/migrations/019_update_trust_scores_schema_for_8_factors.sql:1`, `:5`, `:6`, `:7`, `:8`, `:9`, `:10`, `:11`, `:12`, `:15`, `:16`, `:17`, `:18`, `:19`, `:20`, `:21` |
| Backend, migrations | `apps/backend/migrations/020_create_webhooks_tables.sql:29`, `:52` |
| Backend, migrations | `apps/backend/migrations/026_create_agent_capability_reports_table.sql:16`, `:33` |
| Backend, migrations | `apps/backend/migrations/028_add_factors_column_to_trust_scores.sql:1`, `:5`, `:8` |
| Backend, migrations | `apps/backend/migrations/029_set_default_values_for_trust_score_factors.sql:6`, `:17` |
| Backend, migrations | `apps/backend/migrations/030_fix_agents_trust_score_scale.sql:1`, `:4`, `:5`, `:7`, `:9`, `:13`, `:14`, `:15`, `:19`, `:22`, `:23` |
| Backend, migrations | `apps/backend/migrations/031_normalize_trust_scores.sql:14`, `:16`, `:17`, `:23`, `:25`, `:26`, `:27`, `:29`, `:31`, `:32`, `:36`, `:37`, `:39`, `:40`, `:41`, `:44`, `:47`, `:48`, `:59`, `:61`, `:63`, `:66` |
| Backend, migrations | `apps/backend/migrations/032_add_changed_by_to_trust_score_history.sql:1`, `:7`, `:11`, `:12`, `:16`, `:21`, `:30`, `:33`, `:41`, `:42`, `:52` |
| Backend, migrations | `apps/backend/migrations/032_sync_trust_scores.sql:3`, `:4`, `:7`, `:9`, `:11`, `:16`, `:22`, `:26`, `:38`, `:42`, `:57`, `:62`, `:73`, `:76` |
| Backend, migrations | `apps/backend/migrations/051_add_mcp_trust_scores.sql:5`, `:16`, `:17`, `:18`, `:21`, `:25`, `:34`, `:35`, `:36`, `:39`, `:40`, `:41`, `:42`, `:44`, `:45`, `:46`, `:49`, `:53`, `:54`, `:57`, `:64`, `:65`, `:75`, `:76`, `:77`, `:79` |
| Backend, migrations | `apps/backend/migrations/052_add_default_mcp_policies.sql:48`, `:186`, `:222` |
| Backend, migrations | `apps/backend/migrations/061_fix_trust_score_history_scale.sql:1`, `:3`, `:4`, `:7`, `:8`, `:11`, `:12`, `:15`, `:16`, `:18`, `:22`, `:23` |
| Backend, migrations | `apps/backend/migrations/066_create_a2a_tables.sql:107`, `:108`, `:162`, `:183`, `:194`, `:198`, `:199`, `:248`, `:264`, `:265`, `:351`, `:352`, `:353`, `:361`, `:362`, `:363`, `:379`, `:381` |
| Backend, migrations | `apps/backend/migrations/068_add_a2a_attestations.sql:29` |
| Backend, migrations | `apps/backend/migrations/069_add_a2a_security_settings.sql:25` |
| Backend, migrations | `apps/backend/migrations/075_add_min_trust_score_to_capability_definitions.sql:5`, `:8`, `:9`, `:10`, `:11`, `:13` |
| Backend, migrations | `apps/backend/migrations/077_add_trust_attenuation_to_a2a_delegation.sql:6`, `:9` |
| Backend, migrations | `apps/backend/migrations/090_add_execution_isolation.sql:2`, `:20`, `:21` |
| Backend, migrations | `apps/backend/migrations/093_trust_score_mirror_trigger.sql:1`, `:2`, `:3`, `:8`, `:9`, `:15`, `:16`, `:26`, `:33`, `:40`, `:45`, `:48`, `:54`, `:56`, `:57`, `:59`, `:61`, `:62`, `:64`, `:68`, `:72` |
| Backend, migrations | `apps/backend/migrations/094_mcp_trust_score_mirror_trigger.sql:1`, `:2`, `:3`, `:8`, `:9`, `:11`, `:12`, `:22`, `:24`, `:35`, `:40`, `:43`, `:49`, `:51`, `:52`, `:54`, `:56`, `:57`, `:59`, `:63`, `:67` |
| Backend, migrations | `apps/backend/migrations/095_a2a_peer_trust_aggregates_trigger.sql:1`, `:2`, `:6`, `:7`, `:8`, `:40`, `:43`, `:46`, `:50`, `:51`, `:56`, `:59`, `:60`, `:66`, `:69`, `:72`, `:73`, `:78`, `:81`, `:82`, `:95`, `:98`, `:102`, `:104`, `:105`, `:110`, `:114`, `:117`, `:120`, `:121` |
| Backend, migrations | `apps/backend/migrations/096_mcp_capabilities_cache_trigger.sql:36`, `:37` |
| Backend, migrations | `apps/backend/migrations/103_persist_excluded_factors.sql:1`, `:7`, `:14`, `:17` |
| Backend, migrations | `apps/backend/migrations/104_normalize_mcp_trust_score_scale.sql:4`, `:8`, `:12`, `:14`, `:15`, `:20`, `:21`, `:32`, `:33`, `:36`, `:40`, `:46`, `:47`, `:55`, `:61`, `:62`, `:66`, `:69`, `:72`, `:73`, `:75`, `:79`, `:82`, `:83`, `:85`, `:88`, `:89`, `:92`, `:93`, `:94`, `:95`, `:97`, `:101`, `:102`, `:104`, `:105`, `:107`, `:108`, `:110`, `:113`, `:114`, `:115`, `:117`, `:118`, `:123`, `:124`, `:125` |
| Backend, migrations | `apps/backend/migrations/105_disable_unenforced_mcp_policies.sql:23`, `:24`, `:46` |
| Backend, migrations | `apps/backend/migrations/106_convert_naked_timestamps_to_timestamptz.sql:167` |
| Backend, migrations | `apps/backend/migrations/110_fga_context_rules_on_unavailable.sql:9` |
| Backend, migrations | `apps/backend/migrations/112_trust_score_low_threshold_key_and_scale.sql:1`, `:6`, `:34`, `:48` |
| Backend, migrations | `apps/backend/migrations/114_rescale_mcp_policy_min_trust_score.sql:1`, `:4`, `:35`, `:60`, `:61`, `:67`, `:71`, `:74`, `:75`, `:76`, `:81`, `:86`, `:89`, `:92`, `:100`, `:101`, `:105`, `:106` |
| Backend, migrations | `apps/backend/migrations/126_remove_row_of_renumbered_drop_password_reset_expires.sql:5`, `:11` |
| Backend, migrations | `apps/backend/migrations/148_agent_security_contexts.sql:14`, `:15`, `:25`, `:26` |
| Backend, repositories | `apps/backend/internal/infrastructure/repository/a2a_delegation_repository.go:39`, `:64`, `:71`, `:172` |
| Backend, repositories | `apps/backend/internal/infrastructure/repository/a2a_repository.go:566`, `:570`, `:572`, `:575`, `:583`, `:585`, `:589`, `:592`, `:617`, `:626`, `:630`, `:744`, `:771`, `:772`, `:791`, `:805`, `:904`, `:922`, `:938`, `:1017`, `:1020`, `:1085`, `:1088`, `:1100`, `:1101`, `:1105`, `:1106`, `:1107`, `:1110`, `:1112`, `:1117`, `:1130`, `:1156`, `:1172`, `:1179`, `:1181`, `:1184`, `:1187`, `:1194`, `:1196`, `:1198`, `:1200`, `:1203`, `:1210`, `:1212`, `:1213`, `:1214`, `:1217`, `:1220`, `:1222`, `:1223`, `:1224`, `:1234`, `:1235`, `:1236`, `:1253`, `:1272`, `:1273`, `:1296`, `:1303`, `:1305`, `:1306`, `:1323`, `:1338`, `:1339`, `:1866`, `:1867`, `:1873`, `:1875`, `:1876`, `:1877`, `:1880`, `:1882`, `:1886`, `:1899`, `:1900`, `:1922`, `:1923`, `:1940`, `:1946`, `:1949`, `:1953`, `:1999`, `:2002`, `:2013`, `:2021`, `:2024`, `:2038`, `:2041`, `:2044`, `:2054`, `:2056`, `:2098`, `:2101`, `:2113`, `:2118`, `:2121`, `:2122`, `:2123`, `:2128`, `:2131`, `:2132`, `:2133`, `:2140`, `:2143`, `:2144`, `:2145`, `:2150`, `:2153`, `:2154`, `:2155`, `:2168`, `:2170`, `:2449`, `:2466`, `:2467`, `:2497`, `:2507`, `:2521`, `:2552`, `:2553`, `:2569`, `:2621`, `:2790`, `:2798`, `:2807`, `:2819`, `:2845`, `:2854` |
| Backend, repositories | `apps/backend/internal/infrastructure/repository/agent_repository.go:52`, `:53`, `:72`, `:126`, `:184`, `:243`, `:438`, `:478`, `:557`, `:620`, `:768`, `:818`, `:881`, `:882`, `:885`, `:915`, `:964`, `:1035`, `:1084`, `:1149`, `:1193`, `:1343`, `:1362`, `:1409`, `:1425` |
| Backend, repositories | `apps/backend/internal/infrastructure/repository/capability_repository.go:349`, `:362`, `:376`, `:395`, `:432`, `:455`, `:488`, `:524`, `:553`, `:582`, `:603`, `:633`, `:649`, `:665`, `:674`, `:697` |
| Backend, repositories | `apps/backend/internal/infrastructure/repository/mcp_attestation_repository.go:105`, `:123`, `:137`, `:147`, `:148`, `:168`, `:188`, `:202`, `:212`, `:213` |
| Backend, repositories | `apps/backend/internal/infrastructure/repository/mcp_repository.go:27`, `:53`, `:76`, `:107`, `:173`, `:181`, `:214`, `:266`, `:292`, `:341`, `:367`, `:411`, `:412`, `:414`, `:417`, `:420`, `:421`, `:426`, `:524`, `:558`, `:601`, `:614` |
| Backend, repositories | `apps/backend/internal/infrastructure/repository/mcp_trust_score_repository.go:13`, `:14`, `:18`, `:19`, `:20`, `:24`, `:26`, `:57`, `:62`, `:65`, `:71`, `:100`, `:103`, `:115`, `:117`, `:145`, `:148`, `:150`, `:162`, `:164`, `:172` |
| Backend, repositories | `apps/backend/internal/infrastructure/repository/security_repository.go:502`, `:507`, `:508`, `:511`, `:515`, `:612`, `:774` |
| Backend, repositories | `apps/backend/internal/infrastructure/repository/trust_score_repository.go:12`, `:16`, `:17`, `:20`, `:24`, `:74`, `:78`, `:87`, `:93`, `:119`, `:128`, `:140`, `:142`, `:169`, `:171`, `:173`, `:178`, `:186`, `:188`, `:191`, `:193`, `:205`, `:207`, `:212` |
| Backend, repositories | `apps/backend/internal/infrastructure/repository/verification_event_repository.go:60`, `:78`, `:90`, `:110`, `:206`, `:237`, `:331`, `:362`, `:456`, `:487`, `:576`, `:607`, `:699`, `:706`, `:710`, `:725`, `:726`, `:727`, `:820`, `:927`, `:958`, `:1135`, `:1167` |
| Backend, application services | `apps/backend/internal/application/a2a_delegation_service.go:54`, `:97`, `:110`, `:111`, `:123`, `:124` |
| Backend, application services | `apps/backend/internal/application/a2a_service.go:70`, `:71`, `:88`, `:89`, `:94`, `:120`, `:122`, `:147`, `:149`, `:165`, `:167`, `:356`, `:370`, `:376`, `:378`, `:379`, `:380`, `:381`, `:691`, `:722`, `:723`, `:724`, `:728`, `:732`, `:733`, `:734`, `:737`, `:738`, `:739`, `:742`, `:743`, `:744`, `:751`, `:756`, `:760`, `:764`, `:767`, `:773`, `:774`, `:779`, `:808`, `:809`, `:811`, `:812`, `:822`, `:823`, `:877`, `:878`, `:881`, `:1015`, `:1017`, `:1020`, `:1026`, `:1054`, `:1055`, `:1104`, `:1105`, `:1109`, `:1110`, `:1125`, `:1126`, `:1130`, `:1192`, `:1194`, `:1214`, `:1215`, `:1227`, `:1242`, `:1260`, `:1381`, `:1382`, `:1409`, `:1471`, `:1545`, `:1546`, `:1547`, `:1853`, `:1855`, `:1857`, `:1880`, `:1884`, `:1887`, `:1889`, `:1905`, `:1929` |
| Backend, application services | `apps/backend/internal/application/agent_registration_verification.go:39`, `:41`, `:54`, `:269`, `:270`, `:271` |
| Backend, application services | `apps/backend/internal/application/agent_service.go:74`, `:75`, `:88`, `:98`, `:111`, `:112`, `:113`, `:114`, `:117`, `:118`, `:121`, `:123`, `:127`, `:128`, `:131`, `:132`, `:133`, `:134`, `:136`, `:137`, `:138`, `:139`, `:143`, `:149`, `:153`, `:154`, `:157`, `:159`, `:163`, `:164`, `:165`, `:166`, `:167`, `:176`, `:178`, `:216`, `:217`, `:231`, `:519`, `:533`, `:534`, `:540`, `:545`, `:550`, `:555`, `:573`, `:579`, `:581`, `:582`, `:584`, `:620`, `:673`, `:677`, `:687`, `:714`, `:715`, `:720`, `:723`, `:1048`, `:1050`, `:1165`, `:1167`, `:1174`, `:1175`, `:1181`, `:1183`, `:1189`, `:1195`, `:1199`, `:1202`, `:1204`, `:1207`, `:1208`, `:1220`, `:1223`, `:1228`, `:1229`, `:1232`, `:1235`, `:1240`, `:1241`, `:1271`, `:1283`, `:1300`, `:1494`, `:1624`, `:1689`, `:1797`, `:1816`, `:1818`, `:1819`, `:1830`, `:1835`, `:1838`, `:1840`, `:1841`, `:1853`, `:1854`, `:1856`, `:1858`, `:1891`, `:1896`, `:1898`, `:1900`, `:1904`, `:1910`, `:1911`, `:1912`, `:1915`, `:1917`, `:1918`, `:1920`, `:1923`, `:2031`, `:2035`, `:2047`, `:2201`, `:2343`, `:2345`, `:2347`, `:2746`, `:2748`, `:2780`, `:2782`, `:2815`, `:2817`, `:3053`, `:3059`, `:3066`, `:3072`, `:3073`, `:3115`, `:3188`, `:3199` |
| Backend, application services | `apps/backend/internal/application/alert_service.go:238`, `:239`, `:248`, `:251`, `:254`, `:263`, `:284`, `:686`, `:687`, `:693`, `:694`, `:695`, `:702`, `:705`, `:706`, `:723`, `:735`, `:752` |
| Backend, application services | `apps/backend/internal/application/atc_issuance_service.go:33`, `:35`, `:37`, `:40`, `:75`, `:78`, `:79`, `:116`, `:139`, `:175`, `:205`, `:273`, `:274`, `:277`, `:307`, `:308`, `:310`, `:313`, `:314`, `:338`, `:347`, `:348`, `:365`, `:366`, `:375`, `:376`, `:380`, `:398`, `:401`, `:416`, `:417`, `:419`, `:420`, `:421`, `:422`, `:423`, `:454` |
| Backend, application services | `apps/backend/internal/application/authorization_transitions.go:32`, `:81`, `:82`, `:94`, `:95`, `:99`, `:100`, `:102` |
| Backend, application services | `apps/backend/internal/application/capability_service.go:38`, `:50`, `:51`, `:53`, `:62`, `:63`, `:71`, `:75`, `:111`, `:146`, `:157`, `:159`, `:160`, `:161`, `:162`, `:170`, `:173`, `:176`, `:177`, `:215`, `:224`, `:229`, `:231`, `:268`, `:287`, `:296`, `:297`, `:300`, `:301`, `:302`, `:304`, `:394`, `:396`, `:471`, `:473`, `:479`, `:481`, `:482`, `:483`, `:485`, `:486`, `:487`, `:488`, `:489`, `:710` |
| Backend, application services | `apps/backend/internal/application/compliance_service.go:28`, `:39`, `:123`, `:130`, `:138`, `:148`, `:210`, `:298`, `:304`, `:307`, `:309`, `:326`, `:333`, `:359`, `:375`, `:394`, `:410`, `:598`, `:599`, `:601`, `:603`, `:613`, `:705`, `:707`, `:708`, `:712`, `:713`, `:714`, `:770`, `:771`, `:776`, `:777`, `:1015`, `:1016`, `:1021`, `:1022`, `:1038`, `:1039`, `:1040`, `:1044`, `:1045`, `:1135`, `:1136`, `:1140`, `:1141`, `:1385`, `:1387`, `:1390`, `:1418`, `:1421`, `:1468`, `:1471`, `:1480`, `:1483`, `:1511`, `:1514`, `:1615`, `:1616`, `:1623`, `:1967`, `:1975`, `:2379`, `:2453`, `:2455`, `:2470`, `:2479`, `:2480`, `:2482`, `:2484`, `:2493`, `:2494`, `:2509`, `:2526`, `:2792`, `:3140`, `:3202`, `:3217`, `:3443` |
| Backend, application services | `apps/backend/internal/application/detection_service.go:20`, `:31`, `:478`, `:485`, `:498`, `:502`, `:508`, `:509`, `:511`, `:514`, `:523`, `:525`, `:549`, `:550`, `:552` |
| Backend, application services | `apps/backend/internal/application/drift_detection_service.go:25`, `:26`, `:33`, `:60`, `:116`, `:194`, `:195`, `:201`, `:210`, `:213`, `:214`, `:218`, `:221`, `:224` |
| Backend, application services | `apps/backend/internal/application/fga_engine.go:277`, `:278`, `:279`, `:280`, `:281`, `:286`, `:287`, `:545`, `:573`, `:574`, `:575`, `:808`, `:835`, `:836`, `:837`, `:1011`, `:1079`, `:1081`, `:1397`, `:1399`, `:1400`, `:1401`, `:1404`, `:1407`, `:1410`, `:1412`, `:1413` |
| Backend, application services | `apps/backend/internal/application/mcp_attestation_service.go:64`, `:69`, `:342`, `:346`, `:348`, `:351`, `:361`, `:366`, `:367`, `:381`, `:385`, `:387`, `:395`, `:400`, `:615`, `:1201`, `:1227` |
| Backend, application services | `apps/backend/internal/application/mcp_policy_evaluator.go:26`, `:27`, `:207`, `:214`, `:456` |
| Backend, application services | `apps/backend/internal/application/mcp_service.go:41`, `:79`, `:80`, `:101`, `:106`, `:283`, `:285`, `:608`, `:643`, `:648`, `:668`, `:850`, `:883`, `:926` |
| Backend, application services | `apps/backend/internal/application/mcp_trust_calculator.go:14`, `:31`, `:55`, `:62`, `:80`, `:102`, `:114`, `:115`, `:429`, `:471`, `:472`, `:487`, `:488`, `:489`, `:492`, `:494`, `:498`, `:503`, `:504`, `:512`, `:513`, `:514`, `:517`, `:520`, `:521`, `:522`, `:525` |
| Backend, application services | `apps/backend/internal/application/mcp_trust_rescore.go:14`, `:57`, `:87` |
| Backend, application services | `apps/backend/internal/application/registry_bridge_service.go:169` |
| Backend, application services | `apps/backend/internal/application/security_policy_service.go:74`, `:94`, `:192`, `:194`, `:195`, `:231`, `:237`, `:320`, `:322`, `:325`, `:327`, `:329`, `:330`, `:332`, `:336`, `:339`, `:341`, `:348`, `:349`, `:370`, `:373`, `:374`, `:378`, `:396`, `:397`, `:399`, `:401`, `:405`, `:406`, `:409`, `:410`, `:419`, `:427`, `:432`, `:433`, `:446`, `:450`, `:457`, `:461`, `:467`, `:479`, `:486`, `:490`, `:503`, `:504`, `:507`, `:515`, `:525`, `:533`, `:543`, `:547` |
| Backend, application services | `apps/backend/internal/application/security_service.go:91`, `:160`, `:163`, `:172`, `:174`, `:176`, `:177`, `:198`, `:201`, `:210`, `:212`, `:214`, `:215` |
| Backend, application services | `apps/backend/internal/application/tag_service.go:304`, `:431`, `:433`, `:434`, `:441`, `:444`, `:447`, `:555` |
| Backend, application services | `apps/backend/internal/application/trust_calculator.go:25`, `:28`, `:40`, `:52`, `:60`, `:71`, `:80`, `:130`, `:131`, `:157`, `:250`, `:263`, `:274`, `:275`, `:777`, `:859`, `:860`, `:873`, `:874`, `:878`, `:879`, `:880`, `:885`, `:890`, `:891`, `:892`, `:895`, `:896`, `:897`, `:900`, `:902`, `:903` |
| Backend, application services | `apps/backend/internal/application/verification_event_service.go:94`, `:111`, `:184` |
| Backend, application services | `apps/backend/internal/application/webhook_events.go:51`, `:55`, `:56`, `:61`, `:65`, `:67`, `:70`, `:71`, `:75`, `:76` |
| Backend, domain types | `apps/backend/internal/domain/a2a.go:114`, `:207`, `:208`, `:256`, `:257`, `:278`, `:330`, `:345`, `:360`, `:363`, `:365`, `:439`, `:474`, `:476`, `:483`, `:519`, `:579`, `:580`, `:601`, `:602`, `:603`, `:604`, `:605`, `:606`, `:607`, `:624`, `:625`, `:626`, `:627`, `:629`, `:630`, `:696`, `:870` |
| Backend, domain types | `apps/backend/internal/domain/a2a_delegation_chain.go:17`, `:46`, `:57`, `:73`, `:91`, `:92`, `:93`, `:105`, `:106`, `:166`, `:167`, `:177`, `:178` |
| Backend, domain types | `apps/backend/internal/domain/agent.go:77`, `:198` |
| Backend, domain types | `apps/backend/internal/domain/alert.go:15`, `:16` |
| Backend, domain types | `apps/backend/internal/domain/capability.go:43`, `:84`, `:93`, `:94` |
| Backend, domain types | `apps/backend/internal/domain/compliance.go:157`, `:170`, `:182` |
| Backend, domain types | `apps/backend/internal/domain/detection.go:193`, `:203`, `:211`, `:212` |
| Backend, domain types | `apps/backend/internal/domain/email.go:64` |
| Backend, domain types | `apps/backend/internal/domain/mcp_attestation.go:196`, `:204` |
| Backend, domain types | `apps/backend/internal/domain/mcp_server.go:33`, `:81` |
| Backend, domain types | `apps/backend/internal/domain/mcp_trust_score.go:9`, `:11`, `:53`, `:54`, `:58`, `:64`, `:65`, `:66`, `:67`, `:68`, `:69`, `:70`, `:73`, `:74`, `:78`, `:86`, `:87`, `:88`, `:89` |
| Backend, domain types | `apps/backend/internal/domain/security.go:144` |
| Backend, domain types | `apps/backend/internal/domain/security_policy.go:19`, `:118`, `:121`, `:122`, `:221`, `:233`, `:276`, `:277`, `:286`, `:288`, `:289`, `:290` |
| Backend, domain types | `apps/backend/internal/domain/trust_score.go:9`, `:11`, `:40`, `:41`, `:45`, `:55`, `:65`, `:66`, `:67`, `:68`, `:69`, `:70`, `:71`, `:75`, `:76`, `:77`, `:81`, `:89`, `:90`, `:91`, `:92` |
| Backend, domain types | `apps/backend/internal/domain/verification_event.go:117`, `:208` |
| Backend, domain types | `apps/backend/internal/domain/webhook.go:25`, `:26`, `:50`, `:51` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/a2a_delegation_handler.go:71` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/a2a_failures.go:81`, `:88`, `:168`, `:170`, `:181` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/a2a_handler.go:311`, `:321`, `:325`, `:343`, `:344`, `:346`, `:356`, `:358`, `:379`, `:390`, `:395`, `:396`, `:406`, `:408`, `:434`, `:754`, `:755`, `:756`, `:757`, `:761`, `:782`, `:783`, `:784`, `:785`, `:797`, `:1073`, `:1076`, `:1087`, `:1585`, `:1589`, `:1596`, `:1606`, `:1607`, `:1609`, `:1624`, `:1635`, `:1698`, `:1700`, `:1702`, `:1710`, `:1711`, `:1741`, `:1744`, `:1757`, `:1760`, `:1768`, `:1769`, `:1778`, `:1781`, `:1783`, `:1794`, `:1806`, `:2022`, `:2024`, `:2030`, `:2035` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/admin_handler.go:1255`, `:1264`, `:1268`, `:1270`, `:1324` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/agent_handler.go:27`, `:45`, `:59`, `:77`, `:90`, `:172`, `:707`, `:716`, `:1802`, `:1822`, `:1823`, `:1833`, `:1835`, `:1838`, `:1839`, `:1850`, `:1852`, `:1910`, `:1917`, `:1922`, `:1946`, `:1965`, `:1979`, `:1990`, `:1996`, `:1997`, `:2009`, `:2015`, `:2016`, `:2026`, `:2028`, `:2093`, `:2104`, `:2168`, `:2179`, `:2241`, `:2254`, `:2453` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/aip_handler.go:59`, `:188` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/analytics_handler.go:246`, `:255`, `:296`, `:298`, `:299`, `:300`, `:301`, `:302`, `:328`, `:371`, `:414`, `:459`, `:461`, `:462`, `:463`, `:464`, `:465`, `:489`, `:531`, `:573`, `:1042`, `:1067`, `:1083`, `:1099`, `:1115`, `:1121`, `:1165`, `:1167`, `:1179`, `:1286`, `:1295`, `:1298`, `:1300`, `:1370`, `:1407`, `:1413` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/atc_issuance_handler.go:107`, `:108`, `:128` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/audit_log_member_view.go:82` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/detection_handler.go:239` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/interfaces.go:32`, `:33`, `:331`, `:336`, `:337`, `:338` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/lifecycle_handler.go:66`, `:234`, `:243` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/mcp_graph_handler.go:42`, `:108`, `:123`, `:125`, `:249`, `:265`, `:267`, `:305`, `:307` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/mcp_handler.go:183`, `:704`, `:713`, `:1342` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/public_agent_handler.go:65`, `:186`, `:200`, `:207`, `:208` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/public_mcp_handler.go:417`, `:432` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/sdk_handler.go:597` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/security_handler.go:257` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/tenant_scope.go:199` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/trust_score_handler.go:12`, `:24`, `:28`, `:29`, `:36`, `:37`, `:41`, `:42`, `:50`, `:57`, `:64`, `:71`, `:72`, `:100`, `:113`, `:119`, `:143`, `:144`, `:171`, `:174`, `:205`, `:206`, `:233`, `:235`, `:236`, `:244`, `:319`, `:411`, `:468`, `:568`, `:570`, `:604`, `:605` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/http/handlers/verification_handler.go:166`, `:434`, `:569`, `:612`, `:663`, `:717`, `:804`, `:938`, `:939`, `:941`, `:1036`, `:1040`, `:1041`, `:1042`, `:1043`, `:1086`, `:1087`, `:1089`, `:1092`, `:1105`, `:1109`, `:1112`, `:1115`, `:1119`, `:1120`, `:1332`, `:1553`, `:1554`, `:1586`, `:1748`, `:1749`, `:1750`, `:1751`, `:1776` |
| Backend, handlers and middleware | `apps/backend/internal/interfaces/middleware/cache.go:101`, `:102` |
| Backend, other infrastructure | `apps/backend/internal/infrastructure/atx/parse.go:44`, `:45` |
| Backend, other infrastructure | `apps/backend/internal/infrastructure/atx/signed_bytes.go:26`, `:31`, `:32`, `:42`, `:46`, `:117`, `:118`, `:119`, `:120`, `:132`, `:133`, `:163`, `:164`, `:264`, `:266`, `:267`, `:269`, `:274` |
| Backend, other infrastructure | `apps/backend/internal/infrastructure/cache/redis.go:159`, `:160`, `:207`, `:208`, `:209`, `:212`, `:213`, `:214` |
| Backend, other infrastructure | `apps/backend/internal/infrastructure/database/tenant_scope.go:40`, `:120` |
| Backend, other infrastructure | `apps/backend/internal/infrastructure/email/templates/verification_reminder.html:122` |
| Backend, other infrastructure | `apps/backend/internal/infrastructure/metrics/prometheus.go:64`, `:66`, `:298`, `:300`, `:301` |
| Backend, other infrastructure | `apps/backend/internal/infrastructure/registry/atc_client.go:64`, `:65`, `:73`, `:74`, `:88`, `:89`, `:114`, `:115` |
| Backend, other infrastructure | `apps/backend/internal/infrastructure/seed/default_policies.go:32`, `:48`, `:78`, `:111`, `:151`, `:161` |
| Backend, commands | `apps/backend/cmd/backfill_policies/main.go:129` |
| Backend, commands | `apps/backend/cmd/server/main.go:400`, `:715`, `:722`, `:740`, `:742`, `:783`, `:790`, `:808`, `:810`, `:948`, `:997`, `:1066`, `:1068`, `:1074`, `:1126`, `:1130`, `:1179`, `:1194`, `:1196`, `:1485`, `:1549`, `:1564`, `:1925`, `:2140`, `:2141`, `:2142`, `:2143`, `:2144`, `:2173`, `:2174`, `:2175`, `:2176`, `:2177`, `:2382`, `:2533`, `:2534`, `:2535`, `:2567`, `:2587`, `:2588`, `:2597` |
| Backend, commands | `apps/backend/cmd/server/trust_reevaluation.go:19`, `:22`, `:23`, `:26`, `:37`, `:41`, `:45`, `:48`, `:50`, `:51`, `:56`, `:59`, `:61`, `:63`, `:72`, `:73`, `:142`, `:161`, `:168`, `:171` |
| Backend, commands | `apps/backend/cmd/tenantscope-lint/main.go:693` |
| Backend, other | `apps/backend/deployments/otel-demo/smoke-backend.sh:333`, `:409` |
| Backend, other | `apps/backend/internal/telemetry/genai_attrs.go:24`, `:59`, `:71`, `:94`, `:96` |
| Backend, other | `apps/backend/schema/complete_schema.sql:100`, `:117`, `:201`, `:207`, `:224`, `:225`, `:226` |
| Backend, other | `apps/backend/scripts/seed_complete.sql:40`, `:50` |
| Backend, other | `apps/backend/scripts/seed_data.sql:60` |
| Backend, other | `apps/backend/scripts/seed_data_fixed.sql:53` |
| Backend, other | `apps/backend/scripts/verify_migrations.sh:77` |
| Backend, other | `apps/backend/seed/default_security_policies.sql:56` |
| Python SDK | `sdk/python/aim_sdk/__init__.py:182`, `:183`, `:310`, `:311`, `:450`, `:451` |
| Python SDK | `sdk/python/aim_sdk/a2a.py:47`, `:90`, `:93`, `:95`, `:103`, `:107`, `:298`, `:535`, `:554`, `:562`, `:565`, `:566`, `:571`, `:573`, `:574`, `:575`, `:582`, `:587`, `:590`, `:591`, `:598`, `:600`, `:601`, `:602`, `:609`, `:617`, `:620`, `:621`, `:628`, `:631`, `:948`, `:957`, `:969`, `:975`, `:983`, `:992`, `:996`, `:1314`, `:1320`, `:1325`, `:1337`, `:1339`, `:1346`, `:1358`, `:1377`, `:1379`, `:1380`, `:1381`, `:1393`, `:1405`, `:1424`, `:1426`, `:1427`, `:1428`, `:1435`, `:1440`, `:1443`, `:1445`, `:1450`, `:1453`, `:1574`, `:1593`, `:1607`, `:1614`, `:1664`, `:1666`, `:1672`, `:1723`, `:1732`, `:1745` |
| Python SDK | `sdk/python/aim_sdk/client.py:3395`, `:3569`, `:3615`, `:3625`, `:3648`, `:3675`, `:3695`, `:3714`, `:3720`, `:3722`, `:4854`, `:5335`, `:5969`, `:6134`, `:7043`, `:7044`, `:7045`, `:7053` |
| Python SDK | `sdk/python/aim_sdk/console.py:98`, `:128`, `:137`, `:142`, `:147`, `:156`, `:172`, `:189`, `:205`, `:207`, `:210`, `:225`, `:229`, `:243`, `:247` |
| Python SDK | `sdk/python/aim_sdk/demo.py:492`, `:719` |
| Python SDK | `sdk/python/aim_sdk/integrations/mcp/registration.py:46`, `:128` |
| Python SDK | `sdk/python/aim_sdk/security_logging.py:126` |
| TypeScript SDK | `sdk/typescript/src/a2a/A2AClient.ts:38`, `:39`, `:235`, `:237`, `:240`, `:248`, `:251`, `:346`, `:347`, `:357`, `:362`, `:363`, `:377`, `:378`, `:392`, `:393`, `:403`, `:404`, `:411`, `:412`, `:420`, `:421`, `:787`, `:790` |
| TypeScript SDK | `sdk/typescript/src/a2a/index.ts:25`, `:26` |
| TypeScript SDK | `sdk/typescript/src/a2a/types.ts:153`, `:161`, `:179`, `:182`, `:226`, `:242`, `:270`, `:310` |
| TypeScript SDK | `sdk/typescript/src/cli/init.ts:577` |
| TypeScript SDK | `sdk/typescript/src/client/AIMClient.ts:458`, `:584`, `:607`, `:648`, `:719`, `:736`, `:966`, `:968` |
| TypeScript SDK | `sdk/typescript/src/client/sdk-verification.ts:48` |
| TypeScript SDK | `sdk/typescript/src/crypto/delegation.ts:395`, `:495`, `:496`, `:499`, `:501`, `:554`, `:563` |
| TypeScript SDK | `sdk/typescript/src/exceptions.ts:54`, `:59`, `:66` |
| TypeScript SDK | `sdk/typescript/src/index.ts:176`, `:177` |
| TypeScript SDK | `sdk/typescript/src/integrations/express.ts:22`, `:83`, `:139` |
| TypeScript SDK | `sdk/typescript/src/integrations/fastify.ts:26`, `:68`, `:157` |
| TypeScript SDK | `sdk/typescript/src/integrations/verification-outcome.ts:50` |
| TypeScript SDK | `sdk/typescript/src/local/LocalVerifier.ts:138`, `:139`, `:354`, `:355`, `:375`, `:376` |
| TypeScript SDK | `sdk/typescript/src/types/index.ts:169`, `:191`, `:325`, `:326`, `:362` |
| Java SDK | `sdk/java/examples/BasicExample.java:48` |
| Java SDK | `sdk/java/examples/MCPIntegrationExample.java:64`, `:103` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/a2a/A2AClient.java:50`, `:471`, `:501`, `:504`, `:526`, `:540`, `:555`, `:565`, `:580`, `:590`, `:602`, `:607`, `:620`, `:624`, `:636`, `:640`, `:1013`, `:1017`, `:1021`, `:1066`, `:1070`, `:1075` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/a2a/A2APeerTrust.java:15`, `:27`, `:28`, `:59`, `:60`, `:62`, `:63`, `:87`, `:112`, `:114`, `:115`, `:116`, `:118`, `:134`, `:135`, `:148`, `:159`, `:160`, `:182`, `:200`, `:203`, `:208`, `:209`, `:216`, `:221`, `:224` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/a2a/A2ASecurityCheckResult.java:38`, `:39`, `:51`, `:60` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/a2a/A2ASecuritySettings.java:45`, `:46`, `:97`, `:116`, `:158`, `:176` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/a2a/A2ASecurityViolation.java:19` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/a2a/A2ATrustScore.java:14`, `:33`, `:34`, `:35`, `:54`, `:55`, `:92`, `:113`, `:116`, `:117`, `:118`, `:129`, `:150`, `:157`, `:194`, `:197`, `:210`, `:215` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/a2a/package-info.java:10`, `:11`, `:31` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/atx/Atx.java:37`, `:38` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/atx/AtxCanonicalizer.java:39`, `:49`, `:50`, `:61`, `:91`, `:92`, `:93`, `:158`, `:163`, `:164`, `:165`, `:167` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/atx/AtxStrictParse.java:25` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/atx/LocalAtxVerifier.java:279`, `:280` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/atx/ResolutionContext.java:18`, `:19` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/demo/DemoAgent.java:639`, `:830` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/integrations/mcp/MCPIntegration.java:144`, `:397` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/integrations/mcp/MCPServerInfo.java:20`, `:34`, `:117`, `:118`, `:169`, `:265`, `:268`, `:269` |
| Java SDK | `sdk/java/src/main/java/org/opena2a/aim/security/EventTypes.java:80` |
| Web application | `apps/web/app/dashboard/a2a/page.tsx:43`, `:47`, `:63`, `:66`, `:184`, `:247`, `:250`, `:283`, `:291`, `:755`, `:756`, `:770`, `:774`, `:784`, `:785`, `:786`, `:788`, `:789`, `:823`, `:948`, `:954`, `:956`, `:957`, `:960`, `:985`, `:986`, `:1027`, `:1035` |
| Web application | `apps/web/app/dashboard/admin/alerts/page.tsx:91` |
| Web application | `apps/web/app/dashboard/admin/jit-requests/page.tsx:58`, `:621`, `:648`, `:649`, `:650`, `:651`, `:652`, `:702` |
| Web application | `apps/web/app/dashboard/admin/security-policies/page.tsx:40`, `:82`, `:175`, `:233`, `:479`, `:515`, `:553`, `:695`, `:696`, `:918` |
| Web application | `apps/web/app/dashboard/agents/[id]/page.tsx:59`, `:99`, `:152`, `:185`, `:192`, `:198`, `:237`, `:570`, `:572`, `:724`, `:726`, `:729`, `:731`, `:853`, `:855`, `:974`, `:977`, `:979`, `:1031`, `:1032`, `:1033`, `:1035`, `:1079`, `:1086`, `:1087`, `:1143` |
| Web application | `apps/web/app/dashboard/agents/page.tsx:73`, `:135`, `:303`, `:306`, `:331`, `:346`, `:351`, `:583` |
| Web application | `apps/web/app/dashboard/compliance/page.tsx:58`, `:69`, `:140`, `:243`, `:515`, `:845`, `:868`, `:1009`, `:1128`, `:1129`, `:1132`, `:1167`, `:1479`, `:1481` |
| Web application | `apps/web/app/dashboard/mcp/[id]/page.tsx:77`, `:120`, `:124`, `:457`, `:462`, `:607`, `:610`, `:613`, `:615`, `:1006`, `:1166`, `:1167`, `:1182`, `:1388`, `:1393`, `:1634` |
| Web application | `apps/web/app/dashboard/mcp/page.tsx:46`, `:365`, `:366`, `:406` |
| Web application | `apps/web/app/dashboard/mcp/supply-chain/page.tsx:239`, `:464`, `:717`, `:1700`, `:2053` |
| Web application | `apps/web/app/dashboard/page.tsx:34`, `:271`, `:537` |
| Web application | `apps/web/app/dashboard/security/page.tsx:50` |
| Web application | `apps/web/app/dashboard/security/violations/page.tsx:38`, `:146`, `:147`, `:148` |
| Web application | `apps/web/components/agent/audit-logs-tab.tsx:87` |
| Web application | `apps/web/components/agent/drift-score-card.tsx:94` |
| Web application | `apps/web/components/agent/trust-score-breakdown.tsx:24`, `:27`, `:30`, `:71`, `:73`, `:78`, `:80`, `:162`, `:163`, `:164`, `:175`, `:178`, `:179`, `:193`, `:406`, `:462`, `:463` |
| Web application | `apps/web/components/agent/violations-tab.tsx:17`, `:29`, `:30`, `:66`, `:100`, `:166`, `:167` |
| Web application | `apps/web/components/agents/agent-capabilities.tsx:109`, `:115`, `:325`, `:327`, `:333`, `:334`, `:381` |
| Web application | `apps/web/components/agents/agent-mcp-graph.tsx:13`, `:21`, `:168`, `:169`, `:216`, `:217` |
| Web application | `apps/web/components/alerts/alert-detail-panel.tsx:76`, `:102`, `:114`, `:141`, `:158`, `:160`, `:341`, `:345`, `:350`, `:351`, `:355`, `:360`, `:364`, `:654`, `:675` |
| Web application | `apps/web/components/analytics/trust-trends.tsx:54` |
| Web application | `apps/web/components/mcp/network-graph.tsx:28`, `:52`, `:72`, `:102`, `:161`, `:183`, `:354` |
| Web application | `apps/web/components/modals/agent-detail-modal.tsx:321`, `:376`, `:378`, `:379`, `:380` |
| Web application | `apps/web/components/modals/mcp-detail-modal.tsx:45`, `:96`, `:238`, `:374`, `:379` |
| Web application | `apps/web/components/modals/threat-detail-modal.tsx:680`, `:686`, `:687`, `:690` |
| Web application | `apps/web/components/overview/executive-lens.tsx:50`, `:57` |
| Web application | `apps/web/components/overview/live-checkin-panel.tsx:52` |
| Web application | `apps/web/components/overview/security-lens.tsx:41`, `:62`, `:64`, `:84` |
| Web application | `apps/web/components/overview/types.ts:8`, `:47`, `:66`, `:77`, `:87` |
| Web application | `apps/web/components/webhook/webhook-create-modal.tsx:45`, `:53`, `:59`, `:382` |
| Web application | `apps/web/lib/api-documentation.ts:548`, `:1008`, `:1055`, `:1068`, `:1106`, `:2399`, `:2415`, `:2419`, `:2433`, `:2886`, `:2908`, `:3333`, `:3459` |
| Web application | `apps/web/lib/api.ts:156`, `:359`, `:404`, `:405`, `:415`, `:430`, `:620`, `:640`, `:664`, `:1399`, `:1410`, `:1414`, `:1481`, `:1485`, `:1621`, `:1646`, `:1748`, `:1796`, `:1858`, `:2202`, `:2308`, `:2397`, `:2461`, `:2482`, `:2711`, `:2735`, `:3166`, `:3187`, `:3738`, `:3740`, `:3752`, `:3754`, `:3762`, `:3849`, `:3852`, `:3938`, `:3991`, `:4009` |
| Web application | `apps/web/lib/mcp-policy-trust-score.ts:1`, `:6`, `:7`, `:12`, `:13` |
| Web application | `apps/web/lib/permissions.ts:70`, `:99`, `:121`, `:143`, `:165` |
| Web application | `apps/web/lib/trust-score-policy-threshold.ts:1`, `:8`, `:12`, `:21`, `:30`, `:35` |
| Web application | `apps/web/lib/utils.ts:19`, `:23`, `:30` |
| Web application | `apps/web/lib/violations.ts:6`, `:17`, `:45` |
| Web application | `apps/web/scripts/smoke-a2a-progressive.mjs:57` |
| Web application | `apps/web/scripts/ux-sweep.mjs:181`, `:228`, `:230`, `:231`, `:240`, `:246`, `:249`, `:250`, `:316`, `:322`, `:352`, `:354`, `:382`, `:402`, `:409` |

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
limit      0.6 for an act of this risk at this place
valid      until T plus the validity policy sets
```

The values in the block are an illustration of the form. They are not proposed numbers, and they are not figures of the code today.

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
| A revocation refuses. | A false revocation is made to take a publisher's component out of use. | A revocation is signed by the registry or by the publisher itself, over an exact digest. A report from anyone else becomes a revocation only after a person's review. The publisher can contest it (section 9, question 10). |
| Evidence is about one exact thing. | A scan of one version is shown for another. | Evidence names the digest. A caller compares the digest of what it holds. |
| Evidence stops counting at the end of its life. | A subject waits for evidence against it to age out. | A revocation and a confirmed finding of the gravest class do not age out. They end by withdrawal after review. |
| An answer has a validity. | A relier keeps an old answer after a revocation. | The validity is short, and a relier that cannot refresh treats the component as unknown when it ends. |
| A facet of the environment is proven or not. | A network address is forged to raise reviews about a victim. | A network address raises a review at most (ruling 1). Reviews of one cause are joined into one. |
| An event with no cause is refused as evidence. | A recorder leaves the cause out so that nothing is attributed. | The act is still decided by policy. Missing links are counted against the recorder, which is part of the configuration. |
| A narrower level may lower an answer. | A member of an organisation records evidence there to block a component that others rely on. | Evidence at the organisation's level is seen in that organisation alone and names its recorder. It is withdrawn by a second record. It never reaches the registry. |
| Matching happens on the user's machine. | The party serving evidence learns what a user has installed from the user's queries. | Section 7.5: the user's tool fetches a signed list and compares it locally. |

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

The model adds no field about a visitor to a public page. It adds no network address beyond the one the violation row holds today, and it reads that one for reviews only.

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
