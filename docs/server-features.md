# AIM server features

What the AIM server adds over the SDKs' local checks: the authorization engine, the trust score, attestation of MCP servers, privileged access management, security event forwarding to Splunk and Microsoft Sentinel, agent credentials read from a CyberArk vault, and the web dashboard. Available in the self-hosted and AIM Cloud deployment modes, except SIEM forwarding and the CyberArk secrets backend, which run in self-hosted deployments only.

## 5-step Fine-Grained Authorization

`POST /api/v1/agents/:id/authorize` and the SDK verification route `POST /api/v1/sdk-api/verifications` run an agent's request for a capability through the checks below, in order, and stop at the first one that denies. When the agent has no FGA policy for that capability, the request is decided under a default policy: no attribute, action or object restriction, no context rules, no chain rules, and the higher of the risk level detected from the capability and the risk level an SDK verification names (`riskLevel` in the body, `risk_level` in a signed statement), so steps 2, 3 and 4 run and allow, and step 5 runs for HIGH and MEDIUM risk. A named level can raise the detected one and cannot lower it; one that is empty or not `low`, `medium`, `high` or `critical` is ignored. The `fga.authorize` span says which applied in `fga.policy`: `stored` or `default`.

| Step | Check | Latency budget |
|---|---|---|
| 1 | Capability | <10ms<!--claim:AIM-SERVER-001--> |
| 2 | Attribute | <10ms<!--claim:AIM-SERVER-002--> |
| 3 | Context | <10ms<!--claim:AIM-SERVER-003--> |
| 4 | Chain | <10ms<!--claim:AIM-SERVER-004--> |
| 5 | Intent (NanoMind) | not on the decision path<!--claim:AIM-SERVER-005--> |

Step 5 runs only when the policy's risk level is HIGH or MEDIUM; it is skipped for LOW. It hands the request to a NanoMind daemon (`FGA_DAEMON_URL`, default `http://127.0.0.1:47200`) without holding the decision, records the daemon's classification, and never denies. Neither compose file in this repository starts that daemon.

Both routes accept the agent's declared purpose for the call: `declaredPurpose` (free text, at most 280 characters), an optional `purposeRef`, and an optional `atx` credential to read the purpose from. It is the agent's own statement: the server does not verify it, no step reads it, and the answer is the same with and without it. It is dropped unless the deployment sets `AIM_STORE_DECLARED_PURPOSE=true`, which keeps it in the decision's `access_attestations` row and, for a verification, in its audit entry and verification event. See [Declared purpose of an access request](declared-purpose.md).

On `POST /api/v1/agents/:id/authorize`, step 1 is the agent's status and then its grants. A verified agent is answered from the capabilities granted to it. A `pending` agent is answered from them only when its organization is in monitoring mode; in strict mode it is denied with `Agent not verified - all actions denied`. A suspended or revoked agent, or one whose stored status is not a known value, is denied in both modes. Each of these is a denial by step 1 (`deniedBy: capability_check`) with HTTP 200, and writes no violation record and raises no alert. When the agent's status or its organization's enforcement mode cannot be read, the route answers HTTP 500.

The SDKs do not call `POST /api/v1/agents/:id/authorize`. `@perform_action` (Python) and `performAction()` (Java) post each call to `/api/v1/sdk-api/verifications`, where step 1 is the server's capability check: the capabilities granted to the agent, the minimum trust score of each capability's definition, the organization's enforcement mode and its security policies. Steps 2 to 5 then run on the agent's FGA policy for the capability, or on the default policy. A call's `context` may name what it touches under the members the authorize route takes in its body: `attributes` (a list of field names), `action` and `dataClass`; the attribute check reads them, and the tool call and attestation records keep them. A denial by the attribute, context or chain check is enforced as the organization's mode enforces every other denial on that route: in strict mode the call is denied with the check's reason, and in monitoring mode it runs, with the denial recorded in the audit entry and the verification event under `fgaDeniedBy` and `fgaDeniedReason`. Both records carry the decision's `fgaOutcome` and `fgaStepsTriggered`. A call these checks allow is then handled by the [execution mode](use-cases/enforce-capabilities.md#execution-modes) of the grant that matched it: in strict mode a grant in `review` mode holds the call for an admin. The route records an `fga.authorize` span for each decision with one child span per step that ran.

## Trust-gated capabilities

The 9-factor trust score is calculated when an agent registers. It is recalculated when a manager verifies, suspends or reactivates the agent, grants or revokes one of its capabilities, or calls `POST /api/v1/agents/:id/trust-score/recalculate`. The trust re-evaluation job also recalculates the score of every agent that is not revoked, every hour by default (`TRUST_REEVALUATION_INTERVAL`, at least five minutes), and records a score only when it moved since the last one on record.

A verification request (`POST /api/v1/verifications`) does not recalculate the score. From an SDK the same request goes to `POST /api/v1/sdk-api/verifications`; the two routes share a handler. A request for a capability the agent was granted leaves the score unchanged. When a verified agent that holds at least one granted capability, and is not marked compromised, requests a capability outside its grants, the score drops by a fixed 0.10 if the request is blocked and 0.05 if it is let through, never below 0.

Each capability definition carries a minimum trust score: 0%, 30%, 50% and 70% for low-, medium-, high- and critical-risk capabilities. In strict enforcement mode a verification request for a granted capability is denied when the agent's trust score is below that minimum; in monitoring mode it is allowed. No route changes a minimum.

On a strict-mode organization, a score below the threshold of an enabled `trust_score_low` security policy can block a verification request for a granted capability; the policy's enforcement action decides whether it blocks or only raises an alert.

## MCP attestation

Multi-agent consensus. 3+ attesters across 2+ owners, each connecting and reporting the same tool set, equals verified. A server verified this way returns to pending when its attesters stop agreeing. Changing a server's URL, public key or verification URL returns it to pending and ends the validity of its attestations, however it was verified. Only attesters in good standing count: the attestations of a suspended agent are not counted while it is suspended, and revoking an agent ends the validity of its attestations.

## Privileged Access Management

Three tiers: STANDARD, PRIVILEGED, SUPER_PRIVILEGED. The routes under `/api/v1/pam` keep the approvals, break-glass declarations and certification campaigns of the caller's organization; a record of another organization is answered `404`.

- `GET /api/v1/pam/tiers` lists the tier registry.<!--claim:AIM-SERVER-006--> A capability the registry does not hold is STANDARD.<!--claim:AIM-SERVER-007-->
- A member, manager or admin requests approval for a SUPER_PRIVILEGED capability of one of the organization's agents with `POST /api/v1/pam/approvals`.<!--claim:AIM-SERVER-008--> The request waits five minutes for an admin other than the requester to answer `APPROVED` or `DENIED` with `POST /api/v1/pam/approvals/:id/decision`.<!--claim:AIM-SERVER-009--> `GET /api/v1/pam/approvals/:id` reads its status.<!--claim:AIM-SERVER-010-->
- An admin declares a break-glass emergency for agents of the organization with `POST /api/v1/pam/emergencies`, for at most 60 minutes.<!--claim:AIM-SERVER-011--> An admin other than the declarer extends it once, by 15 minutes, with `POST /api/v1/pam/emergencies/:id/extend`.<!--claim:AIM-SERVER-012--> An admin ends it with `POST /api/v1/pam/emergencies/:id/revoke`.<!--claim:AIM-SERVER-013-->
- An admin creates a certification campaign with `POST /api/v1/pam/campaigns`.<!--claim:AIM-SERVER-014--> While it is open, a manager or admin records a decision on an agent's capability with `POST /api/v1/pam/campaigns/:id/decisions`.<!--claim:AIM-SERVER-015-->

Requesting and deciding an approval, and declaring, extending and revoking an emergency, write an audit log entry. The capability verification and authorization routes do not read approvals, emergency declarations or certification decisions.

## CyberArk integration

A self-hosted server reads agent credentials from a CyberArk vault through the Central Credential Provider (CCP). With `CYBERARK_CCP_URL`, `CYBERARK_CCP_APP_ID` and `CYBERARK_CCP_SAFE` set, a secrets namespace created with `"backendType": "cyberark_ccp"` is held by the account named `aim-secrets-<namespace id>` in that safe: `POST /api/v1/secrets/resolve` reads the account through CCP for the agent that owns the namespace and answers with its content encrypted to the agent's key. The credential is stored and rotated in CyberArk; a store or a rotation through AIM is answered `409`. See [CyberArk Central Credential Provider](DEPLOYMENT.md#cyberark-central-credential-provider).

Sending session events to Privileged Session Manager (PSM) is under evaluation: no CyberArk interface that accepts them has been identified.

## SIEM adapters

Splunk HEC. Set `SIEM_SPLUNK_HEC_URL` and `SIEM_SPLUNK_HEC_TOKEN` and every audit log entry the server writes is forwarded: buffered batch delivery, retry, severity filtering. Microsoft Sentinel: set the six required `SIEM_SENTINEL_*` variables and the same events reach a Log Analytics table through the Azure Monitor Logs Ingestion API, with the client credentials of a Microsoft Entra application. The server does not use the HTTP Data Collector API, for which Microsoft ended support on 14 September 2026. See [SIEM Forwarding](DEPLOYMENT.md#siem-forwarding).

## Issuer discovery document and revocation list

The server publishes where its Agent Trust Credential (ATC) issuer key and revocation list are, and a signed revocation list of the agents it has revoked or deleted. Both are served at the root, not under `/api/v1`, and need no authentication. Both carry the general rate limit by address. Nothing turns them on: every server serves them.

`GET /.well-known/atp` serves the discovery document. It is not signed and carries no private key material (`Cache-Control: public, max-age=300`).

- `endpoints.revocations` is `/.well-known/atp/revocations` and `endpoints.jwks` is `/.well-known/jwks.json`, both written without a host: a reader resolves them against the address it read the document at.<!--claim:AIM-SERVER-016-->
- `publicKeys` lists one key, the issuer's active `atc-issuer` key, which signs the list: its `keyId` (the hex SHA-256 of the public key, the `kid` of the key set), `algorithm` (`Ed25519`), `publicKeyHex` and `status` (`active`).<!--claim:AIM-SERVER-017--> It lists no retired key and no key of another purpose, because a reader accepts a list signed by any key the document lists.<!--claim:AIM-SERVER-018--> Retired keys stay in `/.well-known/jwks.json`.<!--claim:AIM-SERVER-019-->
- `revocationScope` says what the list covers: `credential` (`atc`), `maxCredentialLifeSeconds` (`3600`, the longest life of an ATC), `entryLifeSeconds` (`3630`, how long an entry stays on the list) and `statement`: "This list covers only the Agent Trust Credentials (ATCs) of this issuer, which live at most one hour. It must not be used to judge an agent or any other credential."<!--claim:AIM-SERVER-020-->

`GET /.well-known/atp/revocations` serves the revocation list. The server builds and signs one at startup, when the revoked and deleted agents in the database change (it reads them every 5 seconds), and when the list it holds is 5 minutes old. A request builds and signs nothing: it is answered from the list held, with `Cache-Control: no-cache` and an `ETag`, and `304` when `If-None-Match` is that `ETag`. Before the first list is built it is answered `503` with `{"error": "The signed revocation list is not built yet"}`.

| Member | Value |
|---|---|
| `revocations` | One entry per revoked or deleted agent: `agentDid` (`did:aip:aim_<agent id>`), `reason` (always `revoked`) and `revokedAt`. A deleted agent's entry counts from the delete, or from the revocation when the agent was revoked before it was deleted. |
| `entryCount` | The number of entries. |
| `thisUpdate`, `nextUpdate` | When the list starts and ends. It ends 15 minutes after it starts. |
| `crlNumber` | A number kept in the database that rises with every new list, across restarts and across servers on one database. |
| `signatures` | One signature by the active `atc-issuer` key: its `keyId`, `algorithm` `Ed25519`, and `value`, the base64 Ed25519 signature over the list without `signatures`, in its canonical form (RFC 8785). |

A suspended agent has no entry: a suspension can be undone and is not a revocation. The server issues no new credential for a suspended agent, or for one whose stored status is not `pending` or `verified`: `POST /api/v1/agents/:id/atc` answers `409` with `reasonCode` `agentStatusDenied`, as it answers `409` with `agentRevoked` for a revoked agent (see the [API reference](API.md#post-apiv1agentsidatc)). A credential issued before the suspension lives at most one hour.

Entries are dated by the database's clock. The time of a revocation is written once, in `agents.revoked_at`, and the database decides by that clock which entries are still on the list. An entry stays for 1 hour and 30 seconds after the revocation, then leaves the list. `revokedAt` is the stored time rounded up to the whole minute. The server's clock sets only `thisUpdate` and `nextUpdate` and when the list is 5 minutes old.

The list client accepts a list of at most 10,000 entries and 12,645,536 bytes. The server never cuts the list: a list over either bound is served whole. The server then logs `Issuer revocation list: over the list client's bound (...). It is served whole.`, and `GET /health/ready` reports `dependencies.issuerRevocationList` as `unavailable` with the `reason` `overReaderBound` and `"degraded": true`. Before the first list the `reason` is `noList`. Neither changes `ready` or the status code of `/health/ready`.

**What a client checks before it trusts a list.** The list client the repository ships is `CachedCRLClient` in [`apps/backend/internal/infrastructure/atc/crl_client.go`](../apps/backend/internal/infrastructure/atc/crl_client.go). `aim-issuer-check` ([`apps/backend/cmd/issuer-check`](../apps/backend/cmd/issuer-check)) checks a server's document and list with the same code. The client checks two things before it trusts a list:

- **The signature.** The list must carry a verified Ed25519 signature by a key the discovery document lists.<!--claim:AIM-SERVER-021--> The document is not signed, so this proves only that the document and the list agree with each other.<!--claim:AIM-SERVER-022--> A client that already holds the issuer key names it (`TrustOnly`, or `aim-issuer-check -key <64 hex characters>`).<!--claim:AIM-SERVER-023--> Then a document that does not list that key is refused, and so is a list that another key signed.<!--claim:AIM-SERVER-024-->
- **A crlNumber that rises.** The client keeps the `crlNumber` of the list it holds and refuses a list with a lower one.<!--claim:AIM-SERVER-025--> A list with the same `crlNumber` is taken only when it is the same list read again.<!--claim:AIM-SERVER-026--> Once the client holds a numbered list, it refuses a list without a `crlNumber`.<!--claim:AIM-SERVER-027--> It holds the number in memory only, so after a restart its first list is any list still inside its times.<!--claim:AIM-SERVER-028-->

The server does not read this list when it verifies a credential: it reads the agent's status from its database. No SDK in this repository reads the list.

**Settings.** No setting turns the feature on or off. `AIM_SIGNING_KEY_ATC_ISSUER` is the issuer key that the document lists and that signs the list, given as a base64 32-byte Ed25519 seed. When it is unset, the key is derived from `KEYVAULT_MASTER_KEY`. `AIM_SIGNING_KEY_ATC_ISSUER_RETIRED` (empty by default) holds comma-separated retired public keys. They are served in `/.well-known/jwks.json` and never in the discovery document. See [Issuer Discovery Document and Signed Revocation List](DEPLOYMENT.md#issuer-discovery-document-and-signed-revocation-list).

Read both from a self-hosted stack on localhost:

```bash
curl -s http://localhost:8080/.well-known/atp
curl -s http://localhost:8080/.well-known/atp/revocations
```

## Registry bridge

The Registry bridge is a job in the server that sends counts about MCP servers to the OpenA2A Registry. It sends for an organization only when both of these hold: the operator started the server with `REGISTRY_BRIDGE_ENABLED=true`, and an admin of that organization has said yes. Both are off by default, and neither sends anything alone.

**How an organization says yes, and how it withdraws.** An admin of the organization calls `PUT /api/v1/admin/registry-contribution` with `{"enabled": true}` to say yes and with `{"enabled": false}` to withdraw. The route sets the organization in the caller's token and no other, and each call writes an audit log entry. The dashboard has no control for it. The server stores the time of the yes and clears it on a withdrawal. The bridge reads the setting each time it builds an organization's batch, so a withdrawal holds from the next batch on. The server has no call that takes back what it already sent. See [the route in the API reference](API.md#put-apiv1adminregistry-contribution).

**Where it sends, and when.** Each batch is one `POST` to `/api/v1/contribute` at `REGISTRY_BRIDGE_URL` (default `https://api.oa2a.org`), with the header `User-Agent: aim-server/1.5.0`. The bridge runs every 6 hours, the first time 6 hours after the server starts. An admin of any organization on the server can also run it at once with `POST /api/v1/admin/registry-bridge/push`; that run too covers every organization that said yes and no other. A run needs `REGISTRY_BRIDGE_SECRET` and sends nothing without it. A batch that fails is logged and not sent again; the next run builds a new one from the counts of that time.

**For whom nothing is sent.** No batch is built for an organization that has not said yes, that has withdrawn, or that is inactive. An organization that said yes gets no batch while it has no event to send. An event covers one agent and one MCP server that agent has attested, and only an MCP server registered with both a `packageEcosystem` and a `packageName` yields one.

**What it sends.** The body of a batch is JSON with these fields and no others. `events[]` stands for each event of the batch.

| Field | Meaning | Where the value comes from |
|---|---|---|
| `contributorToken` | Tells the registry that two batches come from the same organization, without naming it | The hex SHA-256 of the organization's id followed by `REGISTRY_BRIDGE_SECRET`; the same in every batch while the secret stays the same |
| `submittedAt` | When the batch was made | The server's clock, UTC |
| `events` | The events of the batch, one per agent and attested MCP server | Built from the organization's agents and their attestations; an event does not say which agent it is about |
| `events[].type` | The kind of event | Always `"interaction"` |
| `events[].tool` | The program that sent it | Always `"aim-server"` |
| `events[].toolVersion` | The version the bridge states for that program | Always `"1.5.0"`, a fixed text and not the version of the running server |
| `events[].timestamp` | When the organization's events were built | The server's clock, UTC |
| `events[].package` | The package the MCP server is published as | The three fields below |
| `events[].package.name` | The package's name | The MCP server's `packageName`, as the caller stated it when registering or editing the server; AIM does not look it up |
| `events[].package.version` | The package's version | The version stored for the MCP server, as a caller stated it; left out when empty |
| `events[].package.ecosystem` | Where the package is published | The MCP server's `packageEcosystem`, `"npm"` or `"pypi"` |
| `events[].behaviorSummary` | Counts about the agent | The three fields below |
| `events[].behaviorSummary.interactions` | How many audit log entries the server holds for the agent, of every kind; not a count of calls to this MCP server | Counted from the audit log, at most 1000; 0 when the audit log cannot be read |
| `events[].behaviorSummary.successRate` | The share, from 0 to 1, of the agent's counted attestations of this MCP server that reported a working connection and a passed health check | Worked out from the attestations counted in `events[].scanSummary.passed`; left out when there is none |
| `events[].behaviorSummary.anomalies` | How many capability violations are recorded for the agent, not only with this MCP server | The violation count on the agent's record |
| `events[].scanSummary` | Counts about the agent's attestations of this MCP server | The nine fields below; left out when the agent has fewer than two attestations of it |
| `events[].scanSummary.totalChecks` | How many attestations of this MCP server the agent has made | Counted from the stored attestations |
| `events[].scanSummary.passed` | How many of them have a signature the server verified and were not revoked or invalidated; one past its expiry time still counts | Counted from the same attestations |
| `events[].scanSummary.critical` | Nothing: the bridge counts no findings | Always 0 |
| `events[].scanSummary.high` | Nothing, as above | Always 0 |
| `events[].scanSummary.medium` | Nothing, as above | Always 0 |
| `events[].scanSummary.low` | Nothing, as above | Always 0 |
| `events[].scanSummary.score` | The percentage of the attestations that passed; not the agent's trust score | `passed` times 100 divided by `totalChecks`, rounded down |
| `events[].scanSummary.verdict` | The score in a word | `"pass"` from 80, `"warn"` from 50 to 79, `"fail"` below 50 |
| `events[].scanSummary.durationMs` | Nothing: the bridge measures no duration | Always 0 |

**What it never sends.** The body has no field for the organization's name or id, an agent's name, id or trust score, a user, the name or URL an MCP server is registered under, the content of an audit log entry or an attestation, or a prompt. The package name and version are text a caller typed, and they are sent as typed.

The setting covers the bridge only. A server with `REGISTRY_ATC_TOKEN` set also sends requests to issue and revoke Agent Trust Credentials to the same address. An issuance request names the agent and carries its trust score, and neither kind of request reads this setting.

## What deleting an agent removes and what it keeps

**What stays.** The agent's audit rows stay after the agent is deleted. They are the entries of the audit log (`audit_logs`), and a row about the agent still gives the agent's id as its resource. In a row about something the agent did itself, the delete empties one column, the one that gives the id of the agent that acted (`agent_id`); the resource and the metadata stay as written. Two kinds of row then give the agent's id nowhere: the row of a triggered honeytoken capability and the row of a refused workload enrollment.

Verification events, API call records, A2A security violations, A2A call chain entries and the MCP servers the agent registered stay too, and the column that links them to the agent is emptied in the same way. The deployment guide says [what a verification event keeps, and what happens to audit rows when a user or an organization is deleted](DEPLOYMENT.md#audit-rows-when-a-user-an-organization-an-agent-or-an-mcp-server-is-deleted).

**What is removed.** The agent itself is removed, and every kind of record in this table is removed with it. A record of the table that links two agents, such as an A2A task, is removed when either of them is deleted. The secrets access log is a record of its own, apart from the audit log, and is removed.

| Removed with the agent | What it is | Database table |
|---|---|---|
| API keys | The API keys issued for the agent | `api_keys` |
| Secret namespaces | The agent's namespaces for stored secrets | `secret_namespaces` |
| Stored credentials | The encrypted credentials AIM holds in those namespaces | `secret_credentials` |
| Secrets access log | The record of each use of those namespaces, allowed or refused | `secret_audit_log` |
| Secret backend settings | Which secret store the agent uses, and its settings | `secret_backend_configs` |
| Capabilities | The capabilities granted to the agent | `agent_capabilities` |
| Capability requests | The agent's requests for more capabilities | `capability_requests` |
| Capability violations | The agent's tries at a capability it does not have | `capability_violations` |
| Capability reports | What capability detection reported about the agent | `agent_capability_reports` |
| Authorization policies | The agent's fine-grained authorization policies | `fga_policies` |
| Security context | The risk summary that the context rules of those policies read | `agent_security_contexts` |
| Tool call history | The calls that the chain check of an authorization reads | `tool_call_history` |
| Privileged access approvals | Requests for a SUPER_PRIVILEGED capability, with the answer | `pending_approvals` |
| Certification decisions | What reviewers decided on the agent's capabilities in certification campaigns | `certification_decisions` |
| Trust score and its history | The agent's trust scores and their changes over time | `trust_scores`, `trust_score_history` |
| User feedback | Ratings and comments people gave on the agent | `user_feedback`, `agent_user_feedback` |
| Execution isolation reports | What the agent reported about its sandbox, network, filesystem and process isolation | `isolation_attestations` |
| NanoMind evaluations | NanoMind's threat scores for the agent | `nanomind_tme_evaluations` |
| Compliance events | Compliance checks of the agent, passed or failed | `agent_compliance_events` |
| Health checks | Uptime checks of the agent and their response times | `agent_health_checks` |
| Recorded actions | Actions of the agent, each with whether it succeeded | `agent_actions` |
| Activity metrics | Hourly counts of the agent's calls, verifications and errors | `agent_activity_metrics` |
| Behavior baselines | The usual behavior that drift is measured against | `agent_behavior_baselines`, `agent_behavioral_baselines` |
| Behavior anomalies | Where the agent departed from its usual behavior | `behavioral_anomalies` |
| Data transfers | The size and destination of the agent's transfers, one by one and in hourly totals | `data_transfers`, `data_transfer_aggregates` |
| MCP server connections | Which MCP servers the agent is connected to | `agent_mcp_connections` |
| MCP server detections | The MCP servers the SDK detected in the agent | `detections`, `agent_mcp_detections` |
| MCP server attestations | The attestations the agent made of MCP servers | `mcp_attestations` |
| Tags on the agent | Which tags the agent has | `agent_tags` |
| A2A agent card | The agent's card for other agents to read | `a2a_agent_cards` |
| A2A skills | The skills listed from that card | `a2a_skills` |
| A2A tasks | The tasks the agent gave to other agents or took from them | `a2a_tasks` |
| A2A messages | The record of the messages the agent sent | `a2a_messages` |
| A2A consent records | Consents to share a person's data between the agent and another agent | `a2a_consent_records` |
| A2A delegations | Which agents the agent may delegate to, and which may delegate to it | `a2a_delegation` |
| A2A dependencies | Which agents the agent depends on, and which depend on it | `a2a_agent_dependencies` |
| A2A attestations | What the agent attested of other agents, and what they attested of it | `a2a_agent_attestations` |
| A2A trust scores | The agent's A2A trust score, and the trust between it and each other agent | `a2a_trust_scores`, `a2a_peer_trust` |
| A2A task reports from other organizations | How many of the agent's tasks another organization reported finished or failed | `a2a_cross_org_task_reports` |
| A2A revocation entry | The agent's entry in the lookup list of A2A verification; the signed revocation list [still lists a deleted agent](API.md#delete-apiv1agentsid) for a time | `a2a_revoked_agents` |
| One-time values | Challenges sent to the agent, and values that stop a signed request from being used twice | `agent_identity_challenges`, `attestation_challenges`, `agent_request_nonces`, `a2a_request_nonces` |

## Web dashboard

Available in Self-hosted and AIM Cloud modes.

![Fleet overview](images/dashboard-security.png)
*Fleet overview: agents monitored, actions blocked, and risk by category.*

![Agent registry](images/agents.png)
*Agent registry with trust scores and verification status per agent.*

![Per-agent trust score breakdown](images/agent-trust-score.png)
*Per-agent 9-factor trust score breakdown with weighted signal contributions.*

![MCP supply chain](images/supply-chain.png)
*MCP server dependencies with multi-agent attestation status.*

## Trust scoring

The local and server trust scores measure different things.

**Local (8 factors)** answers "is the agent's security posture set up correctly?" Computed from local files. Source: [`trust.ts` in the `aim-core` package](https://github.com/opena2a-org/opena2a/blob/main/packages/aim-core/src/trust.ts).

| Factor | Weight | Signal |
|---|---|---|
| Identity | 20% | `identity.json` exists |
| Capabilities | 15% | `policy.yaml` exists |
| Audit log | 10% | `audit.jsonl` exists |
| Secrets managed | 15% | Secretless integration active |
| Config signed | 10% | ConfigGuard signatures present |
| Skills verified | 10% | HMA verification on skills |
| Network controlled | 10% | Egress policy detected |
| Heartbeat monitored | 10% | ARP runtime heartbeat present |

**Server (9 factors)** answers "is the agent behaving in a way that should still be trusted right now?" Recalculated on the events listed under [Trust-gated capabilities](#trust-gated-capabilities), not on each verification request. Source: [`apps/backend/internal/application/trust_calculator.go`](../apps/backend/internal/application/trust_calculator.go).

| Factor | Weight | Source |
|---|---|---|
| Verification status | 25% | Externally attested |
| Uptime | 15% | Observed |
| Action success rate | 15% | Observed |
| Security alerts | 15% | Observed |
| Compliance | 10% | Externally attested |
| Execution isolation | 10% | Externally attested |
| Agent age | 5% | Server-recorded |
| Drift detection | 3% | Observed |
| User feedback | 2% | Human input |
