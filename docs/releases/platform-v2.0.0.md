# AIM Platform 2.0.0 release notes

Draft notes for the `platform-v2.0.0` tag of the AIM platform (backend and dashboard). They are written from
`CHANGELOG.md`, section `[2.0.0]`, as it stood under `[Unreleased]` at commit `c694174a`; an entry added after that commit is not in these notes,
except a Security heading, which the security table cites, and the entry *Security: a password change ends every
session signed in before it, and the API enforces a required password change*, which a change that needs action also
describes.
Each item names the [CHANGELOG.md](../../CHANGELOG.md) heading that carries its detail, written as
its kind, a colon and its text; the changelog itself separates the kind from the text with a dash.

Three values exist only once the tag is published. They appear below as named placeholders:

| Placeholder | Value |
|-------------|-------|
| `<RELEASE_URL>` | the release page of the `platform-v2.0.0` tag |
| `<AIM_SERVER_DIGEST>` | the index digest of `aim-server:2.0.0` |
| `<AIM_DASHBOARD_DIGEST>` | the index digest of `aim-dashboard:2.0.0` |

## Artifacts

- Release page: `<RELEASE_URL>`.
- Container images for `linux/amd64` and `linux/arm64`, built and signed by the publish workflow from the tag:
  - `ghcr.io/opena2a-org/aim-server:2.0.0` and `docker.io/opena2a/aim-server:2.0.0`, index digest `<AIM_SERVER_DIGEST>`
  - `ghcr.io/opena2a-org/aim-dashboard:2.0.0` and `docker.io/opena2a/aim-dashboard:2.0.0`, index digest `<AIM_DASHBOARD_DIGEST>`

To check an image's signature and its build provenance attestation:

```bash
cosign verify ghcr.io/opena2a-org/aim-server@<AIM_SERVER_DIGEST> \
  --certificate-identity https://github.com/opena2a-org/agent-identity-management/.github/workflows/docker-publish.yml@refs/tags/platform-v2.0.0 \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com

curl -s https://api.github.com/repos/opena2a-org/agent-identity-management/attestations/<AIM_SERVER_DIGEST>
```

The SDKs release on their own tags and are not part of this release. The Java SDK is built from source in `sdk/java`;
see [For Java SDK users](#for-java-sdk-users).

## What changed for operators

### Changes that need action

A deployment that pulls the `latest` tag receives these changes with 2.0.0; see [Pinned tags](#pinned-tags).

Each item here and under [Also removed, renamed or changed since 1.0.0](#also-removed-renamed-or-changed-since-100)
carries a key, a name in code marks or a fixed phrase, that the "Moving from 1.0.0" part of the CHANGELOG carries in
the same form. `apps/backend/cmd/server/moving_from_platform_v1_0_0_test.go` lists the keys and fails, naming the
key, when one page has an item the other lacks.

- **Prometheus scrapes.** `/metrics` leaves the API port for its own listener at `METRICS_LISTEN_ADDR`, default
  `127.0.0.1:9464`. A scrape job that reads `/metrics` on port 8080, or through the dashboard without a token, stops
  receiving data. A listener on any address other than loopback requires `METRICS_AUTH_TOKEN`, and without it the
  backend refuses to start. CHANGELOG: *Changed, breaking: `/metrics` moves off the API port to its own listener,
  loopback by default*.
- **API listen address.** Outside a container the API listens on `127.0.0.1` unless `HOST` is set; 1.0.0 listened on
  every address. The server counts as in a container when `/.dockerenv` or `/run/.containerenv` exists or
  `KUBERNETES_SERVICE_HOST` is set, and the `aim-server` image sets `HOST=0.0.0.0`. A server started from the binary
  on a host answers only on that host until `HOST` names the address other hosts reach, such as `HOST=0.0.0.0`. The
  last line of the startup summary names the address. CHANGELOG: *Security: the API server listens on 127.0.0.1
  outside a container unless `HOST` is set (#757)*.
- **OpenTelemetry and Prometheus names.** An OTLP endpoint written as `host:port` whose host is not `localhost`, in
  `127.0.0.0/8` or `::1`, connects with TLS unless `OTEL_EXPORTER_OTLP_INSECURE=true`; 1.0.0 always connected in
  plaintext. For a collector that serves plaintext on another host, set `http://host:port` or
  `OTEL_EXPORTER_OTLP_INSECURE=true`. The gauge `aim_mcp_servers_total` is served as `aim_mcp_servers`, and a query,
  alert or dashboard on the old name matches nothing until it uses the new one. CHANGELOG: *Changed: every HTTP
  request emits an OpenTelemetry server span, the OTLP exporters choose TLS as the OTLP specification defines, and the
  gauge `aim_mcp_servers_total` is renamed `aim_mcp_servers`*.
- **Secrets the server checks at start.** The API refuses to start without `KEYVAULT_MASTER_KEY` unless `ENVIRONMENT`
  is `development` or `test`, refuses a `KEYVAULT_MASTER_KEY` of 32 zero bytes, and refuses the `JWT_SECRET`
  placeholder from `.env.example`. The refusal for a missing key names one remedy, the key and how to generate it.
  Agent private keys are encrypted under `KEYVAULT_MASTER_KEY`, so set the value 1.0.0 ran with. A 1.0.0 server that
  ran without the variable outside `production` generated a new key at every start, and agent keys stored under an
  earlier generated key cannot be decrypted; rotating those agents' credentials replaces them. As 1.0.0 did, a
  server whose `ENVIRONMENT` is `production` also refuses to start with a `POSTGRES_PASSWORD` that is empty or
  `postgres` while `POSTGRES_HOST` holds neither `localhost` nor `127.0.0.1`; that check reads `POSTGRES_PASSWORD`
  and no password from `PGPASSWORD` or a password file. CHANGELOG: *Changed:
  the API refuses to start without `KEYVAULT_MASTER_KEY` unless `ENVIRONMENT` is `development` or `test`*; *Security:
  the server refuses a `KEYVAULT_MASTER_KEY` of 32 zero bytes*; *Security: the server refuses to start with the
  `JWT_SECRET` placeholder from `.env.example`*; *Security: the startup refusal for a missing `KEYVAULT_MASTER_KEY`
  names only the key*.
- **Rate limits in development.** The general and strict rate limits now apply when `ENVIRONMENT` is `development`:
  `ENVIRONMENT=development` no longer loosens them.
  CHANGELOG: *Security: the rate limits no longer loosen when ENVIRONMENT is development*.
- **Stored agent private keys.** At its first start, 2.0.0 re-encrypts each stored agent private key bound to its own
  agent row, under a data key of its own, and the request path refuses the earlier format. Stop every 1.0.0 instance
  before the first 2.0.0 instance starts. 1.0.0 cannot read the new format, so rolling back after that start leaves
  server-generated agent keys unreadable until the agents' credentials are rotated; back up the database first.
  The server's log line that begins `Agent private key migration to v2` reads `failures=0` and `recorded=true` when
  every key converted.
  CHANGELOG: *Security: a stored agent private key decrypts only in the agent row it was written for*; *Changed: each
  agent private key the server stores is encrypted under a data key of its own, which is stored encrypted under
  `KEYVAULT_MASTER_KEY`*, and
  [Database migrations and the application role](../DEPLOYMENT.md#database-migrations-and-the-application-role).
- **Sessions and SDK credentials issued by 1.0.0.** 2.0.0 accepts only session and refresh tokens that carry a token
  type, the `typ` claim, and 1.0.0 mints none. After the upgrade every dashboard user signs in again, and an SDK
  install that holds credentials issued by 1.0.0 needs new ones. CHANGELOG: the `### Security` list entry that begins
  "Session tokens carry a type".
- **Downloaded SDK credentials.** A downloaded SDK's credential ends `SDK_TOKEN_FAMILY_MAX_AGE` after its download,
  `8760h` (365 days) by default, however often it is refreshed. A refresh past that is answered 401, and the holder
  downloads a new SDK with a sign-in. `GET /api/v1/sdk/download`, `POST /api/v1/auth/sdk/recover`,
  `POST /api/v1/oauth/device/approve` and `POST /api/v1/api-keys` answer 401 to an access token minted by refreshing
  an SDK-download token, so a downloaded SDK's credential cannot download, recover or approve a new credential or
  create an API key; that takes a sign-in. CHANGELOG: *Changed: a downloaded SDK's credential ends
  `SDK_TOKEN_FAMILY_MAX_AGE` after its download, and a credential-minting route needs a sign-in's access token*;
  *Security: creating an API key requires a live sign-in session*.
- **Password changes end sessions and SDK credentials.** A password change or reset ends every session signed in
  before it, and every SDK-download token minted before it: their tokens are answered 401, so an SDK install whose
  user changes or resets the password needs a new download. The user's list of SDK tokens shows those tokens
  revoked, with the reason `password_changed`, and SDK token recovery does not restore them. While an account must
  change its password (`force_password_change`), the auth middleware admits its session only to
  `GET /api/v1/auth/me` and `POST /api/v1/auth/change-password`; every other route behind the middleware, and
  `POST /api/v1/auth/refresh`, answers 403 with the code `passwordChangeRequired`. CHANGELOG: *Security: a password
  change ends every session signed in before it, and the API enforces a required password change*.
- **Sign-in through the `Authorization` header only.** Sign-in no longer sets `access_token` or `refresh_token`
  cookies, and the API no longer accepts them in place of the header. A sign-in ends 8 hours after it began by default
  (`JWT_SESSION_MAX_AGE`), however often it is refreshed. CHANGELOG: *Security: the API no longer uses cookies for
  sign-in*; *Security: the API accepts a sign-in only from the Authorization header*; *Security: a sign-in ends a
  fixed time after it began, however often it is refreshed*.
- **Verification events are written by the server.** `POST /api/v1/verification-events` answers every authenticated
  member with 403 and the code `verificationEventWriteNotAccepted`. The server's own verification paths still record
  events, and the read routes and `DELETE` are unchanged. CHANGELOG: the `### Security` list entry that begins
  "`POST /api/v1/verification-events` accepted a verification outcome reported by the caller".
- **Agent credentials.** A JWT is no longer accepted as an agent's ATC; the server accepts the CBOR ATC only. An agent
  credential acts only on its own agent ID on the SDK-API, detection and A2A agent and card write routes: when the
  caller authenticates as an agent, a path ID other than its own is refused `403` with the `reasonCode`
  `agent_path_mismatch`. CHANGELOG:
  *Removed: a JWT is no longer accepted as an agent's ATC*; *Security: an agent credential acts only on its own
  agent ID on the SDK-API, detection and A2A agent and card write routes*.
- **Agents in hybrid mode.** `PQCAgentMiddleware` admits an agent whose hybrid mode is on only by a request signed
  with both Ed25519 and ML-DSA (`X-Algorithm` `Ed25519+ML-DSA-44`, `Ed25519+ML-DSA-65` or `Ed25519+ML-DSA-87`). The
  routes that verify an Ed25519 signature alone answer such an agent 401 with the `reasonCode`
  `hybridSignatureRequired`: the routes behind `Ed25519AgentMiddleware`, `POST /api/v1/oauth/token`,
  `POST /api/v1/sdk-api/verifications`, `GET /api/v1/sdk-api/verifications/:id` and `POST /api/v1/a2a/verify`.
  Until such an agent's client signs with both keys, turn its hybrid mode off with
  `POST /api/v1/agents/:id/hybrid-mode` and a user's access token. Turning hybrid mode on takes the manager or admin
  role. CHANGELOG: *Security: `PQCAgentMiddleware` admits an agent
  in hybrid mode only by a request signed with both Ed25519 and ML-DSA, and `Ed25519AgentMiddleware` refuses it*;
  *Security: the token endpoint and the SDK verification routes refuse an agent in hybrid mode that signs with
  Ed25519 alone (#740)*; *Security: `POST /api/v1/a2a/verify` reports a request from an agent in hybrid mode signed
  with Ed25519 alone invalid (#748)*; *Changed: turning on hybrid mode takes the manager or admin role*.
- **Webhooks.** `POST /api/v1/webhooks` and `PUT /api/v1/webhooks/:id` answer 400 to a body key they do not take and to
  an event outside the server's list, both of which 1.0.0 accepted. The create answer carries the webhook's signing
  `secret` once, and `POST /api/v1/webhooks/:id/rotate-secret` stores a new one and returns it once. No answer of 1.0.0
  carried a webhook's secret, so rotate the secret of a webhook created on 1.0.0 before its receiver checks
  signatures. Each delivery carries `X-Webhook-Timestamp` and `X-Webhook-Signature: v1=<hex>`, the HMAC-SHA256 under
  the webhook's secret of `<timestamp>.<raw body>`; [Verifying a delivery](../API.md#verifying-a-delivery) gives the
  receiver's checks. CHANGELOG: *Changed: a webhook's signing secret reaches its owner once, can be rotated, and a
  subscription to an unknown event or with an unknown field is refused*; *Security: a webhook signature covers the
  time the attempt was sent, so a receiver can refuse a replayed delivery*.
- **First administrator.** `ADMIN_PASSWORD` seeds the first administrator and no longer resets a password that was
  changed. CHANGELOG: *Changed: `ADMIN_PASSWORD` seeds the first administrator and no longer resets a changed
  password*.
- **Dashboard addresses.** Compliance is at `/dashboard/compliance`, and `/dashboard/admin/compliance` answers with a
  308 redirect to it. API keys and SDK tokens are listed at `/dashboard/credentials`. CHANGELOG: *Changed: the
  dashboard's Compliance and Credentials pages have new addresses*.
- **Platform admins.** An admin whose address is on `AIM_PLATFORM_ADMINS` is a platform admin only when the start
  seed (`ADMIN_EMAIL` and `ADMIN_PASSWORD`) or `aim-bootstrap` made the account. The first start marks, once, the
  active admins of the `admin.opena2a.org` organization whose address is on the list at that start. A listed admin of
  another organization, and an address listed later, is answered `403` by
  `GET /api/v1/platform-admin/onboarding-metrics` until `aim-bootstrap` is run for it once. CHANGELOG: *Changed: no
  approval creates an administrator, and a listed platform admin address gets its account only from the start seed or
  `aim-bootstrap`*.
- **Removed metric families.** `aim_trust_score` and `aim_mcp_attestations_total` are no longer served, and nothing
  replaces them; `aim_trust_score_distribution` stays. A query, alert or dashboard on either name matches nothing.
  CHANGELOG: *Changed, breaking: `/metrics` moves off the API port to its own listener, loopback by default*.
- **Removed community-intelligence routes.** These are gone, each named by its path and then its method:
  `/api/v1/community-intelligence/enable` (POST), `/api/v1/community-intelligence/disable` (POST),
  `/api/v1/community-intelligence/status` (GET), `/api/v1/community-intelligence/benchmarks` (GET) and
  `/api/v1/admin/community-intelligence/push` (POST). The six-hourly push job is gone with them. CHANGELOG: the
  `### Removed` list entry that begins "The community-intelligence push".

### Also removed, renamed or changed since 1.0.0

The "Moving from 1.0.0" part of the CHANGELOG has a line for each of these, with the file it was read from. Each is
named here with the entry behind it.

- Upgrade the dashboard with or before the API: every earlier dashboard opens pages only when the `access_token`
  cookie is present and sends visitors back to sign-in without it. CHANGELOG: *Security: the API no longer uses
  cookies for sign-in*.
- The `features` object of `GET /api/v1/status` has no `oauth` member. CHANGELOG: *Fixed: `GET /api/v1/status` reports
  no `oauth` feature, and the trust-score paragraph names both verification routes (#685)*.
- The entries of `GET /api/v1/revocations` carry no `name` and no `revokedAt`. CHANGELOG: the `### Security` list
  entry that begins "The revocation list no longer exposes `name`".
- Three dashboard controls and the client methods `testMCPConnection`, `healthCheckMCP` and `deleteA2AAgentCard` are
  removed. CHANGELOG: *Removed: three dashboard controls that called routes the server does not have*.
- `jit_access: true` no longer changes the answer to a verification the server does not allow in monitoring mode.
  CHANGELOG: *Changed: a verification the server does not allow is denied in monitoring mode with or without
  `jit_access`*.
- An SDK credential's access token is answered `403` on routes the SDKs do not call, and the default API key of
  `POST /api/v1/agents` is valid for 90 days instead of 365. CHANGELOG: *Changed: an access token from an SDK
  credential reaches the routes the SDKs call and no administrator route*.
- The trust score routes answer `"score": null` for an unscored agent. CHANGELOG: *Changed: an agent with no
  verification events is unscored on the trust score routes (AIP-SPEC §6.1, algorithm version 2)*.
- The Registry bridge sends only for an organization whose administrator turned its setting on, with
  `PUT /api/v1/admin/registry-contribution`; `REGISTRY_BRIDGE_ENABLED=true` alone sends nothing. CHANGELOG: *Changed:
  the Registry bridge sends only for an organization whose administrator turned its setting on, and sends a counted
  success rate and a typed package identity or leaves them out*.
- `/.well-known/aip` names other `trustScore` and `audit` routes. CHANGELOG: *Fixed: `/.well-known/aip` names the
  trust score, audit log and verification routes the server serves*.
- `limit` and `offset` are capped on four list routes. CHANGELOG: *Security: the agent alert, agent violation, admin
  alert and A2A violation routes cap limit and offset (#855)*.
- The quick start, `docker-compose.quickstart.yml`, publishes the API and the dashboard on `127.0.0.1`. CHANGELOG:
  *Changed: the quick-start publishes the API and the dashboard on `127.0.0.1`, and the guide says
  `docker-compose.yml` publishes them on every interface (#792)*.
- The `path` label of the HTTP request metrics, `aim_http_requests_total` and `aim_http_request_duration_seconds`, is
  the route's path. CHANGELOG: *Fixed: HTTP request metrics count a
  request a route served under that route's path, so the values a caller puts in a path add no series*.
- `ATC_CRL_ENDPOINT` has no default. CHANGELOG: *Added: with `REGISTRY_URL` set, the server reads the revocation list
  an authority's discovery document names, and `ATC_CRL_ENDPOINT` has no default*.
- The `aim-dashboard` image takes no `NEXT_PUBLIC_API_URL` build argument. CHANGELOG: *Changed: the `aim-dashboard`
  image takes no `NEXT_PUBLIC_API_URL` build argument, and its browser code holds no `http://localhost:8080`*.
- `docker-compose.yml` reads the dashboard's API URL from `FRONTEND_API_URL`. CHANGELOG: *Fixed: `docker-compose.yml`
  takes the dashboard's API URL from `FRONTEND_API_URL`, and the deployment guide says to set it behind a reverse
  proxy*.
- The dashboard reads `NEXT_PUBLIC_API_URL` from its environment. CHANGELOG: *Fixed: the dashboard reads
  `NEXT_PUBLIC_API_URL` from its environment when it renders a page, and the page's `connect-src` lists that API*.
- The webhook signature is `X-Webhook-Signature: v1=<hex>` over the timestamp and the body, and the bare-hex form is
  no longer sent. CHANGELOG: *Security: a webhook signature covers the time the attempt was sent, so a receiver can
  refuse a replayed delivery*.
- A webhook subscription to an unknown event or with an unknown field is refused. CHANGELOG: *Changed: a webhook's
  signing secret reaches its owner once, can be rotated, and a subscription to an unknown event or with an unknown
  field is refused*.
- `GET /api/v1/detection/agents/:id/capabilities/latest` answers 204 where it answered 404. CHANGELOG: *Changed:
  `GET /api/v1/detection/agents/:id/capabilities/latest` answers 204 for an agent that has sent no capability report*.
- A downloaded SDK's credential ends `SDK_TOKEN_FAMILY_MAX_AGE` after its download. CHANGELOG: *Changed: a downloaded
  SDK's credential ends `SDK_TOKEN_FAMILY_MAX_AGE` after its download, and a credential-minting route needs a
  sign-in's access token*.
- `PUT /api/v1/a2a/cards/:id` replaces the agent card document. CHANGELOG: *Changed: `PUT /api/v1/a2a/cards/:id`
  replaces the agent card document*.
- A reverse proxy in front of a `-frontend` dashboard passes the public host name on in `Host`. CHANGELOG: *Security:
  every dashboard page is served with a Content-Security-Policy*.
- Three fields, `lastCapabilityCheckAt`, `lastHeartbeat` and `keyRotationGraceUntil`, leave the `agent` object of the
  suspend, reactivate and revoke responses, and a credential's
  `capabilities` are the active grants. CHANGELOG: *Changed: an agent's trust credential carries its active capability
  grants, not the list reported at registration*.
- A credential issuer behind `POST /api/v1/agents/:id/atc` has to sign with both suites and read the 0-100 scale.
  CHANGELOG: *Fixed: an issued trust credential is returned only when it carries both signature suites and the values
  AIM asked for*.
- `ENVIRONMENT=development` no longer loosens the rate limits. CHANGELOG: *Security: the rate limits no longer loosen
  when ENVIRONMENT is development*.
- The dashboard no longer proxies `/metrics`. CHANGELOG: *Changed: breaking: `/metrics` moves off the API port to its
  own listener, loopback by default*.
- Webhook, MCP server and agent card requests follow no redirect. CHANGELOG: *Fixed: webhook, MCP server and agent
  card requests follow no redirect and connect only to the addresses registration admits*.
- An agent's activity, `GET /api/v1/agents/:id/activity`, returns no network address, user agent or personal metadata
  to a non-admin. CHANGELOG: *Fixed:
  an agent's activity returns no network address, user agent or personal metadata to a non-admin*.
- The per-agent and per-MCP-server audit logs, `GET /api/v1/agents/:id/audit-logs` and
  `GET /api/v1/mcp-servers/:id/audit-logs`, do the same. CHANGELOG: *Fixed: the per-agent and per-MCP-server audit
  logs return no network address, user agent or metadata to a non-admin*.
- With `AIM_BASE_URL` set, an assertion has to sign `AIM_BASE_URL` as `aud`. CHANGELOG: *Fixed: the token endpoint
  accepts an assertion addressed to the server's address and port when `AIM_BASE_URL` is unset*.
- `POST /api/v1/public/agents/register` answers 401 without a user access token. CHANGELOG: *Fixed:
  `POST /api/v1/public/agents/register` answers 401 without a user access token, and the API reference says it needs
  one*.
- The backend scripts that approved registrations and signed admin tokens are removed. Approve a registration with
  `POST /api/v1/admin/registration-requests/:id/approve`, and create the first admin with `aim-bootstrap`. CHANGELOG:
  *Removed: backend scripts that approved registrations and signed admin tokens outside the service*.
- A reset link sent before the upgrade stops working. CHANGELOG: *Fixed: password reset tokens are stored as a SHA-256
  digest*.
- `docker-compose.yml` passes `DEFAULT_ADMIN_PASSWORD` only to `docker compose run --rm bootstrap`. CHANGELOG:
  *Changed: the developer compose stack passes `DEFAULT_ADMIN_PASSWORD` only to a one-shot bootstrap run*.
- `/dashboard/api-keys` and `/dashboard/sdk-tokens` redirect to `/dashboard/credentials`. CHANGELOG: *Changed: the
  dashboard's Compliance and Credentials pages have new addresses*.
- The old success URL of a newly registered agent, `/dashboard/agents/:id/success`, redirects to the agent's page.
  CHANGELOG: *Changed: a newly registered agent's page shows its first-run steps, and the old success URL redirects*.
- Migration 114 puts `rules.minTrustScore` of the MCP policies on the 0 to 1 scale. CHANGELOG: *Fixed: MCP security
  policy rules mean what the admin page says*.
- A lifecycle act the agent's status does not allow answers 409 `agentStatusTransitionRefused`. CHANGELOG: *Fixed: a
  revoked agent can no longer be reactivated, verified or suspended*.
- A deployment that pinned the previous shared signing key pins the `atc-issuer` key instead. CHANGELOG: *Changed:
  each server signing purpose has its own key, and the public keys are published*.
- The SDK token list returns `parentToken` and `rotatedFrom`. CHANGELOG: *Changed: the SDK token list returns token
  metadata with camelCase keys*.
- The device code poll interval that `POST /api/v1/oauth/device/code` hands out is 10 seconds. CHANGELOG: *Fixed: a
  CLI login on a production stack is no longer throttled while it waits for approval*.
- `providerDid` in `/.well-known/aip` is `did:web:` and the host of `FRONTEND_URL`. CHANGELOG: *Changed:
  `/.well-known/aip` identifies the provider as `did:web:<provider-host>`*.
- `ADMIN_PASSWORD` no longer resets a changed password. CHANGELOG: *Changed: `ADMIN_PASSWORD` seeds the first
  administrator and no longer resets a changed password*.
- Migration 112 rewrites the `trust_score_low` thresholds. CHANGELOG: *Fixed: a trust-score policy is evaluated at the
  threshold it is seeded with*.
- MCP servers registered before the upgrade get a calculated trust score on the 0 to 1 scale. CHANGELOG: *Fixed: MCP
  servers registered before the upgrade get a calculated trust score*.
- A sign-in ends `JWT_SESSION_MAX_AGE` after it began. CHANGELOG: *Security: a sign-in ends a fixed time after it
  began, however often it is refreshed*.
- `PUT /api/v1/a2a/trust/:id` answers 405, and the A2A composite scores no agent it has no data for. CHANGELOG:
  *Changed: the A2A composite no longer scores an agent it has no data for, and its PUT refuses*.
- `/_next/image` returns 404. CHANGELOG: the `### Security` list entry on the self-hosted image optimizer.
- `/result` of an SDK verification no longer writes the decision, and it and `/execution-status` need agent
  authentication. CHANGELOG: the `### Security` list entry on the two SDK verification routes that served
  unauthenticated writes.
- `POST /api/v1/oauth/token` requires `aud` and `exp`. CHANGELOG: the `### Security` list entry that begins
  "`POST /api/v1/oauth/token` had no agent-status check".
- Service tokens carry their own issuer and no role. CHANGELOG: the `### Security` list entry that begins "OAuth
  service tokens carried".
- An agent's credentials and SDK download, `GET /api/v1/agents/:id/credentials` and `GET /api/v1/agents/:id/sdk`,
  require a signed-in member. CHANGELOG: the `### Security` list entry on the
  two routes that return an agent's private key material.
- The rate limiter reads the rightmost `X-Forwarded-For` hop that is not in `TRUSTED_PROXIES`. CHANGELOG: the
  `### Security` list entry that begins "The public `did:aip` resolver answers a pending".
- The FGA context check denies when `contextRules.onUnavailable` is absent. CHANGELOG: the `### Security` list entry
  that begins "The FGA context check no longer fails open".
- Migration 106 makes every `TIMESTAMP` column `TIMESTAMPTZ`. CHANGELOG: the `### Fixed` list entry that begins
  "Timestamp columns no longer depend on the writer's time zone".
- The column `users.password_reset_expires`, which no code read, is dropped by migration
  `125_drop_unread_password_reset_expires.sql`. CHANGELOG: *Removed: the unread `users.password_reset_expires` column
  and its index*.
- The image tag `edge` is no longer written, and stays on the 2026-10-02 build; see [Pinned tags](#pinned-tags).

### Added for operators

- `aim-server migrate` applies the pending migrations and exits, and can provision a database role for the server that
  is not a superuser. CHANGELOG: *Added: `aim-server migrate` applies the migrations and can provision a role that is
  not a superuser*.
- Each server signing purpose has its own key, set by `AIM_SIGNING_KEY_CARD_ATTESTATION` and
  `AIM_SIGNING_KEY_ATC_ISSUER` or derived from `KEYVAULT_MASTER_KEY` when unset, and the public keys are published at
  `/.well-known/jwks.json`. CHANGELOG: *Changed: each server signing purpose has its own key, and the public keys are
  published*.
- Audit record chains: admins can read the state of their organization's chain, and `aim-breakglass chain status`
  reads it for the operator. CHANGELOG: *Added: admins can read the state of their organization's audit record
  chain*; *Added: `aim-breakglass chain status`, the operator's read of an organization's audit record chain*.
- CHANGELOG: *Added: the server forwards every audit log entry it writes to a Splunk HTTP Event Collector (#657)*.
- With SIEM forwarding configured, failed sign-ins, FGA denials, alerts and successful secrets management requests
  reach the SIEM too. `/metrics` carries the gauge `aim_siem_forwarding_failing`, `1` while delivery is failing, and
  the counters `aim_siem_events_sent_total`, `aim_siem_events_failed_total` and `aim_siem_events_dropped_total`, and
  requires `METRICS_AUTH_TOKEN` off loopback; `/health/ready` does not report the SIEM.
  [SIEM Forwarding](../DEPLOYMENT.md#siem-forwarding) states the loss bound. CHANGELOG: *Added: failed sign-ins and
  FGA denials reach the SIEM next to the audit log entries*; *Added: alerts and secrets management requests reach the
  SIEM*; *Added: a refused or unreachable SIEM shows in `/health/ready` and `/metrics`, and the loss bound is stated*;
  *Changed: `/health/ready` reports the dependencies the service needs to answer; SIEM delivery is read on `/metrics`*.
- Every HTTP request other than `/metrics` emits an OpenTelemetry server span, and the `fga.authorize` spans carry
  `gen_ai.agent.id`. `OTEL_EXPORTER_OTLP_CERTIFICATE`, `OTEL_EXPORTER_OTLP_CLIENT_CERTIFICATE` and
  `OTEL_EXPORTER_OTLP_CLIENT_KEY` name the CA that verifies the collector and a client certificate and its key, and an
  endpoint in URL form now exports; [Observability](../DEPLOYMENT.md#observability) gives the endpoint forms. CHANGELOG:
  *Changed: every HTTP request emits an OpenTelemetry server span, the OTLP exporters choose TLS as the OTLP
  specification defines, and the gauge `aim_mcp_servers_total` is renamed `aim_mcp_servers`*; *Added: the
  `fga.authorize` spans carry `gen_ai.agent.id`, the AIP identifier of the agent AIM resolved*.
- The server delivers events to the active webhooks subscribed to them. A delivery makes at most 5 retries, and at
  most 1,000 deliveries are pending at once, 100 for one webhook; the changelog entry names the events not sent yet.
  CHANGELOG: *Added: the agent and API key services send agent, trust score and API key webhook events (#672)*;
  *Added: the server delivers agent, trust score, alert and API key events to subscribed webhooks, within limits on
  retries and pending deliveries (#672)*.
- An organization's alerts reach Slack, PagerDuty, a Microsoft Teams workflow and email addresses through its alert
  channels, each with a severity floor. Members, managers and admins manage them through `/api/v1/alert-channels` and
  the dashboard's Alert channels tab (`/dashboard/alert-channels`), and a test message checks a channel; a PagerDuty
  test opens an alert on the PagerDuty service. An email channel sends through the server's email service, which
  [Email](../DEPLOYMENT.md#email) describes with its three providers; [Alert channels](../API.md#alert-channels) gives
  the routes, the message formats and the retry rule. Migration `131_alert_channels.sql` creates the table, and
  `132_alert_channels_teams_email.sql` admits the Teams and email kinds. CHANGELOG: *Added: an organization's alerts
  reach Slack and PagerDuty in each service's format, with a severity floor per channel*; *Added: alert channels also
  deliver to a Microsoft Teams workflow and to email addresses*; *Added: the dashboard adds, edits, tests and deletes
  alert channels*; *Changed: a message the `smtp` email provider sends carries a `Message-ID`, STARTTLS and
  `AUTH PLAIN` are tested against a server, and the email providers are documented*.
- `KEYVAULT_MASTER_KEY` can be rotated. `KEYVAULT_MASTER_KEY` is the current key and `KEYVAULT_MASTER_KEY_ID` its id
  (1 when unset); each `KEYVAULT_MASTER_KEY_<id>` adds an earlier key under its id, which the server decrypts under
  and never encrypts under. At each start with more than one key in the ring, a sweep moves the stored agent private
  keys to the current key. The procedure is in
  [Rotating `KEYVAULT_MASTER_KEY`](../DEPLOYMENT.md#rotating-keyvault_master_key). CHANGELOG: *Added:
  `KEYVAULT_MASTER_KEY` can be rotated with a ring of master keys and a startup sweep*.
- At start the server prints
  `KeyVault: master key source=<environment|ephemeral> storageKeyId=<n> masterKeyIdentity=<32 lowercase hex>`. The
  identity is an HMAC under the key, the same at every start with the same key, so two instances can be checked for
  the same `KEYVAULT_MASTER_KEY` without printing it. CHANGELOG: *Added: the server prints one line at start that
  names its KeyVault master key*.
- An agent that registers with its own `publicKey` is verified at registration, in an organization in monitoring mode,
  only by `possessionProof: {challengeId, signature}`: its Ed25519 signature over a challenge from
  `POST /api/v1/agents/registration-challenges`, valid for five minutes and bound to the organization and the user that
  asked. The proof counts only for a public key that is 32 bytes, canonical, not of small order and a point on the
  curve. An otherwise valid registration succeeds even when the proof is not accepted; the agent stays pending, and
  the answer carries `pendingReason`. A registration whose `publicKey` is not an acceptable Ed25519 key is refused with
  400, as any invalid key is, and stores nothing. A
  registration that names a challenge with an id that parses as a UUID uses it up, whatever the rest of the proof
  holds; one whose `challengeId` does not parse uses none. If the store fails to use the challenge, the agent stays
  pending and the challenge may be left unused. The five minutes are judged when the challenge is used, not when the
  registration starts. The organization's mode is read once per registration: strict mode, and an organization that
  cannot be read, leave every agent pending. Migration `142_agent_registration_challenges.sql` creates the table of
  challenges. CHANGELOG: *Added: a registration is verified on a signed challenge when the agent holds its own key, in
  monitoring mode*.
- `POSTGRES_POOL_ROLE` names a database role the request pool switches to with `SET ROLE`, and
  `POSTGRES_SCOPE_CENSUS=on` makes the request pool count its statements that name a tenant-scoped table, and those of
  them that run outside a transaction that declared a tenant or the service scope. Both are off when unset.
  CHANGELOG: *Added: an opt-in request-pool role and a row security census, both off by default*.
- `GET /health/ready` reports the `version` and `commit` the image was built from. CHANGELOG: *Fixed: the backend
  image stamps the version and commit that `/health/ready` reports*.
- With `POSTGRES_PASSWORD` empty, the server reads the database password from `PGPASSWORD` or the password file. An
  empty `REDIS_HOST` or `OTEL_EXPORTER_OTLP_ENDPOINT` turns that client off. CHANGELOG: *Fixed: with
  `POSTGRES_PASSWORD` empty, the server takes the database password from `PGPASSWORD` or the password file, as
  `aim-bootstrap` does (#709)*; *Fixed: an empty `REDIS_HOST` or `OTEL_EXPORTER_OTLP_ENDPOINT` turns that client off
  (#688)*.

The other `[Unreleased]` entries of `CHANGELOG.md`, among them changes to API answers, the dashboard and the SDKs, are
not repeated here; each is under its own heading there.

## Security fixes

Every fix below is in platform 2.0.0, the `aim-server` and `aim-dashboard` 2.0.0 images, except where the table says
otherwise. Advisories this repository has published are listed at
<https://github.com/opena2a-org/agent-identity-management/security/advisories>.

**Advisory pending, 2026-10-17.** As of 2026-10-17 the advisory for the `POST /api/v1/verification-events` fix is not
published. Platform 1.0.0 carries the affected route, and 2.0.0 is the fixed version. The advisory's link is added to
this line when it is published.

### Entries with their own heading

| `CHANGELOG.md` heading | Fixed in |
|------------------------|----------|
| Security: `POST /api/v1/a2a/skills`, `/attestations`, `/security/check` and `/sign` scope the acting agent they take from the request body to the caller's organization | 2.0.0 |
| Security: the Java SDK and the Java A2A example took jackson 2.18.8 before 2.18.11, and use bouncycastle 1.85 (#340, #511) | `sdk/java` source at `platform-v2.0.0` |
| Security: `POST /api/v1/verification-events` refuses every write, so a verification event records only an outcome the server derived (#556) | 2.0.0 |
| Security: the dashboard uses Next.js 16.4.5 and sharp 0.35.5, and its image installs exactly what its committed lockfile pins (#493, #568) | 2.0.0 |
| Security: the TypeScript SDK resolves js-yaml 4.3.2 (#374) | `sdk/typescript` source at `platform-v2.0.0` |
| Security: the agent alert, agent violation, admin alert and A2A violation routes cap limit and offset (#855) | 2.0.0 |
| Security: a password change ends every session signed in before it, and the API enforces a required password change | 2.0.0 |
| Security: an ATC whose agent is suspended, revoked or not stored is refused, and an ATC whose agent's status cannot be read is answered 503 with `Retry-After` | 2.0.0 |
| Security: the API server listens on 127.0.0.1 outside a container unless `HOST` is set (#757) | 2.0.0 |
| Security: the startup refusal for a missing `KEYVAULT_MASTER_KEY` names only the key | 2.0.0 |
| Security: `POST /api/v1/a2a/verify` reports a request from an agent in hybrid mode signed with Ed25519 alone invalid (#748) | 2.0.0 |
| Security: registering an agent or an MCP server applies only tags of the caller's organization (#749) | 2.0.0 |
| Security: a webhook signature covers the time the attempt was sent, so a receiver can refuse a replayed delivery | 2.0.0 |
| Security: a logout with any token of an SDK token family ends the family, with or without a revocation store | 2.0.0 |
| Security: creating an API key requires a live sign-in session | 2.0.0 |
| Security: SDK credential recovery refuses a token family that has ended | 2.0.0 |
| Security: the token endpoint and the SDK verification routes refuse an agent in hybrid mode that signs with Ed25519 alone (#740) | 2.0.0 |
| Security: A2A policy evaluation reads no trust score of another organization's agent (#740) | 2.0.0 |
| Security: the downloaded Python SDK writes the agent's name and the server's URL as escaped Python strings (#740) | 2.0.0 |
| Security: a capability verification is denied when the organization's enforcement mode cannot be read (#740) | 2.0.0 |
| Security: four registration log lines name ids instead of the registrant's address (#740) | 2.0.0 |
| Security: `PQCAgentMiddleware` admits an agent in hybrid mode only by a request signed with both Ed25519 and ML-DSA, and `Ed25519AgentMiddleware` refuses it | 2.0.0 |
| Security: refusing an agent key that is not recognised costs the signature verification an invalid signature costs | 2.0.0 |
| Security: the demo render keeps its run secrets in a directory `mktemp` creates | `docs/demo/render.sh` at `platform-v2.0.0` |
| Security: A2A policy evaluation reads the policies of the caller's organization (#652) | 2.0.0 |
| Security: a logged-out SDK-download token is not recovered, with or without a revocation store (#612) | 2.0.0 |
| Security: a verification event logged for an unknown or unreadable agent answers the same error as a foreign agent | 2.0.0 |
| Security: a reused SDK-download token is recorded as the same client or a different one | 2.0.0 |
| Security: sign-in failure and lock alert log lines name no email address | 2.0.0 |
| Security: the SDK download leaves out the SDK's tests and tooling and states no schedule | 2.0.0 |
| Security: a refused A2A card URL is a 400 with a fixed reason, and MCP verify and detect keep the cause in the server log | 2.0.0 |
| Security: webhook test deliveries send the event-delivery headers, are recorded as deliveries and log their failures, and a refused webhook URL is a 400 with a fixed reason | 2.0.0 |
| Security: an access token ends with the sign-in it belongs to | 2.0.0 |
| Security: webhook, MCP server and agent card requests refuse the Dummy IPv6 Prefix and the unassigned part of 2001::/23 | 2.0.0 |
| Security: the welcome and approval mail lines and three approval lines log ids instead of the user's address | 2.0.0 |
| Security: webhook, MCP server and agent card requests refuse eight more special-purpose address ranges | 2.0.0 |
| Security: every message the SMTP mail service sends asks the relay not to track it | 2.0.0 |
| Security: a revoked session's access token is refused on the routes behind the session middleware | 2.0.0 |
| Security: a revoked session's access token cannot create an API key, take or replace an agent's key, rotate a secret, or create or change a webhook | 2.0.0 |
| Security: every dashboard page is served with a Content-Security-Policy | 2.0.0 |
| Security: a stored agent private key decrypts only in the agent row it was written for | 2.0.0 |
| Security: a check fails on token-shaped literals in tracked files | repository check at `platform-v2.0.0` |
| Security: the rate limits no longer loosen when ENVIRONMENT is development | 2.0.0 |
| Security: a reused SDK-download token ends the chain that grew from it | 2.0.0 |
| Security: `/metrics` was readable without authentication on the API port and the dashboard origin | 2.0.0 |
| Security: an agent credential acts only on its own agent ID on the SDK-API, detection and A2A agent and card write routes | 2.0.0 |
| Security: agent-signature authentication reads an agent's status only after the signature verifies | 2.0.0 |
| Security: the Java SDK and the Java A2A example use jackson 2.18.11 | `sdk/java` source at `platform-v2.0.0` |
| Security: the server refuses a `KEYVAULT_MASTER_KEY` of 32 zero bytes | 2.0.0 |
| Security: the server refuses to start with the `JWT_SECRET` placeholder from `.env.example` | 2.0.0 |
| Security: MCP server and tag routes answer only for the caller's organization | 2.0.0 |
| Security: a reused refresh token is recorded as the same client or a different one | 2.0.0 |
| Security: the API no longer uses cookies for sign-in | 2.0.0 |
| Security: the API accepts a sign-in only from the Authorization header | 2.0.0 |
| Security: the SDK credential recovery route mints only for the account that is signed in | 2.0.0 |
| Security: a revoked session cannot mint a new credential with its still-valid access token | 2.0.0 |
| Security: two presentations of one refresh token in the same instant no longer both rotate | 2.0.0 |
| Security: a sign-in ends a fixed time after it began, however often it is refreshed | 2.0.0 |
| Security: a reused refresh token ends the sign-in, and logout ends the whole session | 2.0.0 |

### Entries in the `### Security` list

These entries sit under the plain `### Security` heading near the end of `[Unreleased]`. Each is named by the subject
its entry begins with.

| Entry | Fixed in |
|-------|----------|
| `POST /api/v1/auth/refresh` and `POST /api/v1/auth/sdk/recover` minted access tokens from the refresh token's own claims instead of the user record | 2.0.0 |
| `GET /api/v1/a2a/cards` returned every organization's agent cards to any authenticated caller | 2.0.0 |
| `GET /api/v1/a2a/consents` and `GET /api/v1/a2a/trust-scores` returned every organization's rows, and their counts | 2.0.0 |
| `GET /api/v1/a2a/consent/check` answered for consent records of any organization | 2.0.0 |
| `POST /api/v1/a2a/consent` accepted a grantor agent the caller does not own | 2.0.0 |
| `GET /api/v1/revocations` always returned an empty list, and the list no longer carries revoked agents' names | 2.0.0 |
| Java SDK: `CrlCache` and `LocalAtxVerifier` read a revocation list with null entries as one that revokes nothing | `sdk/java` source at `platform-v2.0.0` |
| A NULL in a nullable column failed the whole row on most agent read paths | 2.0.0 |
| Dependency updates: dashboard `next` 16.3.5, `sharp`, `postcss` and `nanoid`; backend `golang.org/x/crypto`, `golang.org/x/net`, `golang.org/x/text`, `google.golang.org/grpc` and `go-jose`; dashboard runtime base alpine 3.21.8 | 2.0.0 |
| Java SDK dependency updates: jackson and bouncycastle | `sdk/java` source at `platform-v2.0.0` |
| Java SDK: a JSON string is refused wherever the SDK binds a `Double`, `double`, `Float`, `float`, `BigDecimal` or `Number` from JSON | `sdk/java` source at `platform-v2.0.0` |
| The dashboard's self-hosted image optimizer is closed, and `/_next/image` returns 404 | 2.0.0 |
| Java SDK: `LocalAtxVerifier` accepted a forged ML-DSA-65 signature when the Ed25519 signature was intact | `sdk/java` source at `platform-v2.0.0` |
| Java SDK: `LocalAtxVerifier` took the authorities allowed to sign a credential from the credential's own `issuerChain` without requiring them to be trusted issuers | `sdk/java` source at `platform-v2.0.0` |
| Java SDK: `LocalAtxVerifier` rejects a duplicate object member before any field is read | `sdk/java` source at `platform-v2.0.0` |
| `POST /api/v1/verification-events` accepted a verification outcome reported by the caller | 2.0.0 |
| `POST /api/v1/sdk-api/verifications/:id/result` and `.../execution-status` served unauthenticated writes | 2.0.0 |
| `POST /api/v1/oauth/token` minted service tokens for a revoked agent | 2.0.0 |
| Secrets namespaces took the agent ID from the request with no owner check | 2.0.0 |
| A revoked or suspended agent authenticated on the Ed25519, post-quantum signature and API-key paths | 2.0.0 |
| OAuth service tokens reached every member-gated route | 2.0.0 |
| `GET /api/v1/agents/:id/credentials` and `GET /api/v1/agents/:id/sdk` were reachable with an organization-scoped API key | 2.0.0 |
| `POST /api/v1/agents/:id/mcp-servers/detect` opened a file path from the request body without validation | 2.0.0 |
| Session tokens carry a type, and a refresh token is no longer accepted as an access token | 2.0.0 |
| The public `did:aip` resolver answers a pending agent as it answers an unknown DID | 2.0.0 |
| The device grant's token endpoint minted a session for an account suspended, deactivated or deleted after approval | 2.0.0 |
| Dashboard: after sign-in the browser follows only a same-origin return path | 2.0.0 |
| Dashboard: the landing page no longer adopts a `token=` query parameter as the session | 2.0.0 |
| The FGA context check no longer fails open | 2.0.0 |
| `GET /metrics` served the full Prometheus scrape without authentication | 2.0.0 |

## Upgrading from 1.0.0

### Pinned tags

Measured on 2026-10-12 and again on 2026-10-17, with the same digests on `ghcr.io` and `docker.io`:

| Tag | `aim-server` | `aim-dashboard` |
|-----|--------------|-----------------|
| `1.0.0`, `1.0`, `1` | `sha256:c13d7f3cb2785ba141bfe70ea522cac1d7073719cd96b281e710e7ee296397e5` | `sha256:0c176ac9c927b0f794185d547088ff3cbb1502615cc50d191c3988d8f0b41a96` |
| `latest`, `edge` | `sha256:464fcfe00d026458216e1df18cc1223b8d3b43a8241db72b365b4c4a4a98ebd7` | `sha256:65e0fb56b96213de1215fa0bc8b1a546838e075b858a04866c0900083887da58` |

The `1.0.0`, `1.0` and `1` tags name the 1.0.0 images. `latest` and `edge` name builds of `main` at commit `3ab8285e`,
made on 2026-10-02. The publish workflow now builds images only from a `platform-v*` tag, and it writes `2.0.0`, `2.0`,
`2` and `latest` for this release:

- A deployment that pulls `latest` runs 2.0.0 after its next pull, with every item under
  [Changes that need action](#changes-that-need-action). Both compose files at the repository root,
  `docker-compose.yml` and `docker-compose.quickstart.yml`, name the `aim-server` and `aim-dashboard` images by
  `latest`, so `docker compose pull` fetches 2.0.0.
- `1.0.0`, `1.0` and `1` stay on 1.0.0.
- `edge` is no longer written, and stays on the 2026-10-02 build.
- To choose when the upgrade happens, pin each image by digest: `ghcr.io/opena2a-org/aim-server@<AIM_SERVER_DIGEST>`
  and `ghcr.io/opena2a-org/aim-dashboard@<AIM_DASHBOARD_DIGEST>`.

To read the digest a tag names now:

```bash
docker buildx imagetools inspect ghcr.io/opena2a-org/aim-server:latest
```

### An unsigned image on `latest` and `edge` in August 2026

From 16:37 UTC on 2026-08-12 until 12:32 UTC on 2026-08-13, the `latest` and `edge` tags of `aim-server` on both
registries named `sha256:9299a4b2e9c9264e4cf00f3bd3a293fb5c2dbf1e5d9b0eec430206c3b48bd002`, a build of `main` that
carries no cosign signature and no build provenance attestation: its
[publish run](https://github.com/opena2a-org/agent-identity-management/actions/runs/31617620055) pushed the tags and
stopped before the signing step. The next publish run moved both tags to a signed build. To check whether a host
pulled that image, and that the digest has no attestation:

```bash
docker image ls --digests ghcr.io/opena2a-org/aim-server
docker image ls --digests opena2a/aim-server
curl -s https://api.github.com/repos/opena2a-org/agent-identity-management/attestations/sha256:9299a4b2e9c9264e4cf00f3bd3a293fb5c2dbf1e5d9b0eec430206c3b48bd002
```

The last command answers `"message": "Not Found"`. Replace that image with a pinned 2.0.0 digest. An earlier
[publish run](https://github.com/opena2a-org/agent-identity-management/actions/runs/26201603961), on 2026-05-21 at
02:20 UTC, also pushed `aim-server` `latest` and `edge` and then failed at its signing step; its log has expired, so
that digest is not named here. The next publish run started at 02:22 UTC and finished with a signed build.

### Upgrade steps

1. Read [Changes that need action](#changes-that-need-action). Set `KEYVAULT_MASTER_KEY` to the value 1.0.0 ran with,
   set `JWT_SECRET` to a generated value if it still holds the `.env.example` placeholder, set
   `METRICS_LISTEN_ADDR` and `METRICS_AUTH_TOKEN` if Prometheus scrapes the backend from another host, and set `HOST`
   if the server runs outside a container and other hosts reach it.
2. Back up the database:

   ```bash
   pg_dump --format=custom --file aim-1.0.0.dump --host <host> --username <user> <database>
   ```

3. Stop every 1.0.0 instance of `aim-server`.
4. Point each deployment at the 2.0.0 images, pinned by digest, and pull them. With the root `docker-compose.yml`,
   whose images are named by `latest`:

   ```bash
   docker compose pull
   ```

5. Apply the migrations as the role that owns the schema, with the 2.0.0 image. With the root `docker-compose.yml`:

   ```bash
   docker compose run --rm backend ./aim-server migrate
   ```

   The server also applies pending migrations when it starts, so this step can be left to the first start. A 1.0.0
   image has no `migrate` command: run it only after step 4.
6. Start the 2.0.0 server and dashboard. At its first start the server converts the stored agent private keys; its log
   line that begins `Agent private key migration` reports `failures=0` and `recorded=true` when every key converted.
7. Check the running version:

   ```bash
   curl -s http://localhost:8080/health/ready
   ```

   `version` reads `2.0.0`.
8. Sign in to the dashboard again, and give each SDK install that used credentials issued by 1.0.0 new ones.

To roll back, restore the backup from step 2 and run the 1.0.0 images.

### Measured migration time

Upgrading from 1.0.0 applies 56 migrations, `098_mcp_manifest_baselines.sql` to
`154_audit_rows_stay_when_a_user_or_organization_is_deleted.sql`. Measured on 2026-12-28 on an Apple M5 Ultra machine
with PostgreSQL 18.7: a
database was migrated with the 97 migration files of `platform-v1.0.0`, each applied in its own transaction with its
row in `schema_migrations`, recorded by file name as the 1.0.0 server does at start; a 1.0.0 image has no `migrate`
command, so each file was applied with `psql` and its row inserted in the same transaction. Then `aim-server migrate`,
built from a tree whose last migration is `154_audit_rows_stay_when_a_user_or_organization_is_deleted.sql`, was timed
against it with `/usr/bin/time -p`, three runs on separate copies, each copy followed by a `CHECKPOINT` before its run,
while the machine ran other work and its one-minute load average read 60.29 before the runs and 63.15 after them; the
first run was the first run of that binary. Each run logged `Successfully applied 56 pending migration(s)`:

| 1.0.0 database | Wall time, three runs |
|----------------|-----------------------|
| only the rows the migrations write, 14 MB | 1.32 s, 0.53 s, 0.48 s |

The machine ran a different amount of other work during each set of runs, so the times of one set are not compared
with another's. The same database was timed earlier on 2026-12-28 on the same machine, when the upgrade applied 55
migrations and `153_intent_check_results.sql` was the last, without
`154_audit_rows_stay_when_a_user_or_organization_is_deleted.sql`: 0.66 s, 0.33 s and 0.26 s, with a one-minute load
average of 40.07 before the runs and after them. It was timed on 2026-12-27 on the same machine, when the upgrade
applied 55 migrations and `154_audit_rows_stay_when_a_user_or_organization_is_deleted.sql`, then numbered 153, was
the last, without `153_intent_check_results.sql`: 0.60 s, 0.34 s and 0.28 s, with a one-minute load average of 37.53
before the runs and 36.92 after them. It was timed twice on 2026-12-26 on the same machine. When the upgrade applied 54
migrations and `152_mcp_server_package_identity.sql` was the last, without
`154_audit_rows_stay_when_a_user_or_organization_is_deleted.sql`: 0.73 s, 0.31 s and 0.41 s, with a one-minute load
average of 26.14 before the runs and 28.53 after them. When it applied 51 migrations and
`154_audit_rows_stay_when_a_user_or_organization_is_deleted.sql`, then numbered 149, was the last, without the five
files `149_a2a_cross_org_task_reports.sql` to `153_intent_check_results.sql`: 0.87 s, 0.58 s and 0.44 s, with a
one-minute load average of 27.75 before the runs and 30.65 after them. It was timed four times on 2026-12-25 on the
same machine. When the upgrade applied 53
migrations and `151_deleted_agent_revocations.sql` was the last: 0.83 s, 0.40 s and 0.51 s, with a one-minute load
average of 49.58 before the runs and 50.02 after them. The other three were each timed before
the upgrade applied `148_agent_security_contexts.sql` together with the three files numbered after it. When it applied
52 migrations, `149_a2a_cross_org_task_reports.sql`, `150_users_operator_created.sql` and
`151_deleted_agent_revocations.sql`, then numbered 148, 149 and 150, and not `148_agent_security_contexts.sql`:
0.68 s, 0.19 s and 0.19 s, with a one-minute load average of 44.74 before and after. When it applied 50 migrations and
`148_agent_security_contexts.sql` was the last, without those three: 1.05 s, 1.75 s and 1.82 s, with a one-minute load
average of 56.91 before the runs and 55.87 after them. When it applied 51 migrations and
`150_users_operator_created.sql`, then numbered 149, was the last, without `148_agent_security_contexts.sql` and
`151_deleted_agent_revocations.sql`: 0.50 s, 0.13 s and 0.13 s, with a one-minute load average of 32.71 before and
after. It was timed four times on 2026-12-24 on the same machine, each time before the
upgrade applied all three of `147_agent_identity_challenges.sql`, `149_a2a_cross_org_task_reports.sql` and
`150_users_operator_created.sql`. When it applied 50 migrations, the last two of the three, then numbered 147 and 148,
and not the first: 0.48 s, 0.10 s and 0.11 s, with a one-minute load average of 13.92 before and after. When it
applied 49 migrations and `147_agent_identity_challenges.sql` was the last, without the other two: 0.50 s, 0.12 s and
0.14 s, with a one-minute load average of 13.60 before and after. When it applied 49 migrations and
`149_a2a_cross_org_task_reports.sql`, then numbered 147, was the last, without the other two: 0.56 s, 0.16 s and
0.18 s, with a one-minute load average of 27.26 before and after. When it applied 49 migrations and
`150_users_operator_created.sql`, then numbered 147, was the last, without the other two: 0.51 s, 0.13 s and 0.15 s,
with a one-minute load average of 17.37 before and after. It was timed three times on 2026-12-10 on the same
machine, when the upgrade applied 48 migrations and `146_extension_attachments.sql` was the last: 0.71 s, 0.33 s and
0.32 s, with a one-minute load average of 56.04 before and 55.48 after. It was timed three times on 2026-12-04 on the
same machine. When the upgrade applied 47
migrations and `145_agent_revoked_at.sql` was the last: 0.49 s, 0.13 s and 0.12 s, with a one-minute load average of
10.24 before and after. When it applied 46 migrations
and `144_workload_enrollment_tokens.sql` was the last: 0.51 s, 0.13 s and 0.12 s, with a one-minute load average of
11.23 before and after. When it applied 45 migrations and `143_workload_enrollment_rules.sql` was the last: 0.47 s,
0.11 s and 0.11 s, with a one-minute load average of 11.65 before and after.

The two larger databases of the earlier measurements were not built again for this count. They were timed on
2026-11-25 on the same machine, when the upgrade applied 44 migrations and `142_agent_registration_challenges.sql` was
the last: with 1,000,000 rows in `api_calls` and 1,000,000 in `audit_logs`, 1,062 MB, 1.73 s, 1.59 s and 1.42 s; and
the same with 10,000 of the `audit_logs` rows role changes that hold a `user_email` and name no user, 1,066 MB, 2.38 s,
2.47 s and 2.62 s. `143_workload_enrollment_rules.sql` only adds a table and an index and reads no existing row, and
so does `144_workload_enrollment_tokens.sql`. `145_agent_revoked_at.sql` adds a column and an index to `agents` and a
table of one row, and writes the new column, and no other, on each row of a revoked agent. The database timed above
holds no agent, so in these runs that statement wrote no row; it was not timed on a database that holds revoked
agents. `146_extension_attachments.sql` only adds a table and reads no existing row, and so do
`148_agent_security_contexts.sql` and `149_a2a_cross_org_task_reports.sql`. `147_agent_identity_challenges.sql` only
adds a table and an index and reads none. `150_users_operator_created.sql` adds a boolean column with a constant
default to `users`, which PostgreSQL records without rewriting the table, and writes no row.
`151_deleted_agent_revocations.sql` only adds a table and an index and reads no existing row.
`152_mcp_server_package_identity.sql` adds two text columns to `mcp_servers`, each with a constant default, which
PostgreSQL records without rewriting the table, and a check, and writes no row. The database timed above holds no MCP
server; the migration was not timed on a database that holds many. `153_intent_check_results.sql` only adds a table
and two indexes and reads no existing row.

`154_audit_rows_stay_when_a_user_or_organization_is_deleted.sql` replaces the five foreign keys and one check of
`audit_logs` and `verification_events`, and adds one index and four triggers. It rewrites and deletes no row, and
reads each of the two tables once, while it is locked, to check the new foreign keys and the check and to build the
index. Both tables are empty in the database timed above. It was timed alone on 2026-12-26 on the same machine, when it
was numbered 149, on three copies of a database with the migrations up to `148_agent_security_contexts.sql` applied
that held 1,000,000 rows in `audit_logs` and 1,000,000 in `verification_events`, 583 MB, half of the verification
events started by a user: `aim-server migrate` applied that one migration in 6.73 s, 3.78 s and 2.88 s, with a
one-minute load average of 37.49 before and 32.74 after, and both tables held their 1,000,000 rows afterwards.

The time grows with the size of the tables the migrations alter or index. The third database of the earlier
measurement was the second with 10,000 of its `audit_logs` rows written as such role changes;
`137_user_delete_removes_registration_requests_and_audit_copies.sql` removes `user_email` from them once, as it does
from the audit rows about users deleted before it ran. `138_user_delete_removes_email_from_access_review_evidence.sql`
rewrites, once, each admin access review stored as compliance evidence that holds an entry with an email whose id names
no user. These databases hold no compliance evidence. That statement was not timed again on the machine above: on a
migrated copy of the first database with 10,000 such reviews of three admins each, it took 389 ms, 316 ms and 1,545 ms
in three runs of `EXPLAIN ANALYZE`, measured on 2026-10-21 on an Apple M4 Max laptop with PostgreSQL 18.3, when the
upgrade applied 43 migrations. Nor do the databases hold rows
in `a2a_consent_records`, `community_intelligence_reports` or `device_codes`, the three tables whose foreign key to
`organizations` `140_organization_references_allow_organization_delete.sql` replaces. The agent private key
conversion runs at the server's first start, not in `aim-server migrate`, and is not in these times; it reads every
agent row that holds a stored private key.

### For Java SDK users

The Java SDK is built from source in `sdk/java` and keeps the coordinates `org.opena2a:aim-sdk:1.0.0` in this release,
so the version number does not tell a build from the 1.0.0 source from one from the 2.0.0 source. The 1.0.0 source
sets `jackson.version` to 2.16.1, and the 2.0.0 source sets 2.18.11. CHANGELOG: *Security: the Java SDK and the Java
A2A example use jackson 2.18.11*.

Check the source you build from; this prints `2.18.11` for the 2.0.0 source:

```bash
mvn -q -f sdk/java/pom.xml help:evaluate -Dexpression=jackson.version -DforceStdout
```

Check what your application resolves, from its own directory; `jackson-databind`, `jackson-core` and
`jackson-annotations` should read 2.18.11:

```bash
mvn dependency:tree -Dincludes=com.fasterxml.jackson.core
```

To fix an older version, run `mvn install` in `sdk/java` from the 2.0.0 source and rebuild your application. If your
build sets the jackson version itself, through a BOM or its own `jackson.version` property, set it to 2.18.11.
