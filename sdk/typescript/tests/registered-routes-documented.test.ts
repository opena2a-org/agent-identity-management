import { describe, it, expect } from 'vitest';
import { readdirSync, readFileSync } from 'fs';
import { join } from 'path';

/**
 * Every route the server registers is one docs/API.md or a page under
 * docs/api names, apart from the listed gaps.
 *
 * docs-api-routes.test.ts holds the documents to the code: a route a page
 * shows is one the backend registers. This test measures the other
 * direction. A person integrating with AIM who does not find a route in the
 * API reference cannot tell a route that does not exist from one nobody
 * wrote down, and nothing counted how much of the API the reference covers.
 *
 * Registered routes: read as text, with no server, no database and no
 * network, from the server's package, the non-test .go files of
 * apps/backend/cmd/server, which is where the backend registers every route
 * it serves. docs-api-routes.test.ts has the same reader and exports
 * nothing, so the reader stands here too. It follows the router values
 * through the source: `fiber.New()` is the root, `x := y.Group("/p")` adds a
 * prefix, a package function given a router takes the prefixes of every
 * caller's argument, a wrapper type with its own Get/Post methods
 * (bindAgentRoutes, holdAgentRoutes) keeps its group's prefix, and string
 * constants are evaluated. The SDK routes, mounted in a loop over
 * sdkAPIRouteTable, are read from that table. A registration the reader
 * cannot resolve fails the test by name and file:line, since a route it
 * skipped would be missing from the count. One method and path registered
 * twice (the metrics path, on the API listener and on its own) is one route.
 *
 * Documented endpoints: docs/API.md and every Markdown file under docs/api.
 * In each, a logical line (a curl command's `\` continuations joined) names
 * an endpoint when it holds
 *
 *   - a method (GET, POST, PUT, PATCH, DELETE, HEAD, OPTIONS) followed by a
 *     path, with backticks, asterisks, a table's `|` or a host between them:
 *     `POST /api/v1/agents`, `#### GET /api/v1/agents/{id}`,
 *     `GET /.well-known/atp/revocations`;
 *   - a curl command with a URL that has a path: its method is the one -X or
 *     --request names, else POST when it sends data, else GET;
 *   - a table row with a method in one cell and a path in another, in either
 *     order: `| /api/v1/agents/{id} | GET | Get agent details |`;
 *   - a path that follows a method's path in a list and has no method of its
 *     own, which takes that method: "`GET /api/v1/x`, also served at
 *     `/api/v1/y`" names GET /api/v1/y too;
 *   - a call in a code sample that gives the method and then the URL, on one
 *     line or two: `http.NewRequest("POST", base+"/api/v1/agents", body)`,
 *     `axios.post('http://localhost:8080/api/v1/agents', body)`.
 *
 * A host, a query string and a fragment are dropped; a trailing slash is
 * ignored. A path a page names with no method on its line ("`/health` and
 * `/health/ready` sit at the root") names no endpoint, and neither does a
 * path it does not write out (`/trending` for /api/v1/compliance/trending):
 * the comparison is of method plus path.
 *
 * Comparison: method plus path, segment by segment. A path parameter is
 * equal whatever its name or notation: the route's `:id` is the page's
 * `:id`, `{id}`, `<id>`, `$ID`, `${ID}`, `{{id}}` or `AGENT_ID`. A sample
 * value in a page (an id in a curl URL) stands for a parameter too, unless a
 * route has that very text as a fixed segment: `GET /api/v1/agents/stats`
 * names the route with `stats`, not `GET /api/v1/agents/:id`. A route's `*`
 * takes the rest of a page's path. A route registered for every method
 * (fiber's All(), written ALL here) is named by its path under any method.
 *
 * KNOWN_GAPS lists the registered routes those pages did not name when this
 * test was added, each with its method, path and reason. A registered route
 * that is neither named nor listed fails, and so does a listed one that the
 * pages now name or the server no longer registers, so the list stays exact
 * and only shrinks. A listed route whose path a page writes where the reader
 * finds no method fails as well, unless its reason says the page names the
 * path without a method: a way of naming an endpoint that the reader does
 * not know cannot leave a documented route in the list. The counts of routes
 * registered, routes documented and gaps are asserted by one test.
 */

/** A registered route the API reference does not name. Remove the entry when the reference names the route. */
interface Gap {
  method: string;
  /** The path as the backend registers it: `/api/v1/x/:id`. */
  path: string;
  reason: string;
}

const NOT_DOCUMENTED = 'not documented yet';
/** In the reason of a gap whose path a page writes but gives no method. */
const PATH_WITHOUT_METHOD = 'names the path without a method';

/**
 * The registered routes docs/API.md and the pages under docs/api did not name
 * when this test was added, by path and method. The other registered routes
 * were named there.
 */
const KNOWN_GAPS: readonly Gap[] = [
  { method: 'GET', path: '/.well-known/agent.json', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/.well-known/aip', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/.well-known/atp', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/.well-known/jwks.json', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/a2a/agents/:id/attestations', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/a2a/agents/:id/card', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/a2a/agents/:id/peers/:peer_id/trust', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/a2a/agents/:id/skills/:skillId/consensus', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/a2a/agents/:id/trust-score', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/a2a/agents/:id/trust-score/compute', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/a2a/attestations/:agentId/:skillId', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/a2a/capable-of', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/a2a/cards', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/a2a/cards/:id', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/a2a/consensus/:agentId/:skillId', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/a2a/consent', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/a2a/consent/:id/revoke', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/a2a/consent/check', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/a2a/consent/user/:userId', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/a2a/consents', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/a2a/delegations', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/a2a/delegations', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/a2a/delegations/:id', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/a2a/delegations/:id/revoke', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/a2a/delegations/verify', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/a2a/discovery/capable', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/a2a/discovery/route', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/a2a/maintenance/cleanup-nonces', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/a2a/peers', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/a2a/policies/evaluate', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/a2a/security/settings', reason: NOT_DOCUMENTED },
  { method: 'PUT', path: '/api/v1/a2a/security/settings', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/a2a/security/violations', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/a2a/tasks', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/a2a/trust-scores', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/a2a/trust/:id', reason: NOT_DOCUMENTED },
  { method: 'PUT', path: '/api/v1/a2a/trust/:id', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/a2a/trust/:id/interaction', reason: NOT_DOCUMENTED },
  { method: 'ALL', path: '/api/v1/a2a/verify', reason: 'internal: the 405 answer to every method but POST; named once a page names the path with any method' },
  { method: 'POST', path: '/api/v1/a2a/verify', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/admin/alerts/unacknowledged/count', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/admin/audit-logs/:id', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/admin/capability-requests', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/admin/capability-requests/:id', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/admin/capability-requests/:id/approve', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/admin/capability-requests/:id/reject', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/admin/dashboard/stats', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/admin/enforcement-settings', reason: NOT_DOCUMENTED },
  { method: 'PUT', path: '/api/v1/admin/enforcement-settings', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/admin/organization/settings', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/admin/registry-bridge/push', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/admin/security-policies', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/admin/security-policies', reason: NOT_DOCUMENTED },
  { method: 'DELETE', path: '/api/v1/admin/security-policies/:id', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/admin/security-policies/:id', reason: NOT_DOCUMENTED },
  { method: 'PUT', path: '/api/v1/admin/security-policies/:id', reason: NOT_DOCUMENTED },
  { method: 'PATCH', path: '/api/v1/admin/security-policies/:id/toggle', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/admin/users/:id/approve', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/admin/users/:id/deactivate', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/admin/users/:id/reject', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/admin/users/pending', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/admin/verifications/:id/approve', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/admin/verifications/:id/deny', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/admin/verifications/pending', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/agents/:id/activity', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/agents/:id/attestations/revoke-all', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/agents/:id/authorize', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/agents/:id/capabilities', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/agents/:id/capabilities', reason: NOT_DOCUMENTED },
  { method: 'DELETE', path: '/api/v1/agents/:id/capabilities/:capabilityId', reason: NOT_DOCUMENTED },
  { method: 'PUT', path: '/api/v1/agents/:id/capabilities/:capabilityId/honeytoken', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/agents/:id/credentials', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/agents/:id/hybrid-mode', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/agents/:id/key-vault', reason: NOT_DOCUMENTED },
  { method: 'PUT', path: '/api/v1/agents/:id/keys', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/agents/:id/mcp-servers', reason: NOT_DOCUMENTED },
  { method: 'PUT', path: '/api/v1/agents/:id/mcp-servers', reason: NOT_DOCUMENTED },
  { method: 'DELETE', path: '/api/v1/agents/:id/mcp-servers/:mcp_id', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/agents/:id/mcp-servers/detect', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/agents/:id/pqc-key', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/agents/:id/pqc-key', reason: NOT_DOCUMENTED },
  { method: 'PUT', path: '/api/v1/agents/:id/pqc-key', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/agents/:id/rotate-credentials', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/agents/:id/sdk', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/agents/:id/tags', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/agents/:id/tags', reason: NOT_DOCUMENTED },
  { method: 'DELETE', path: '/api/v1/agents/:id/tags/:tagId', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/agents/:id/tags/suggestions', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/agents/:id/trust-score/history', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/agents/:id/violations', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/agents/bulk-status', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/agents/registration-challenges', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/analytics/activity', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/analytics/agents/activity', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/analytics/dashboard', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/analytics/trends', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/analytics/usage', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/analytics/verification-activity', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/attestations/:attestation_id/revoke', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/capabilities', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/compliance/check', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/compliance/evidence', reason: 'docs/API.md names it only as `/evidence`, after GET /api/v1/compliance/metrics' },
  { method: 'GET', path: '/api/v1/compliance/evidence/check/:checkName', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/compliance/snapshot', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/compliance/trending', reason: 'docs/API.md names it only as `/trending`, after GET /api/v1/compliance/metrics' },
  { method: 'GET', path: '/api/v1/crypto/algorithms', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/detection/agents/:id/capabilities/latest', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/detection/agents/:id/report', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/detection/agents/:id/status', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/did/*', reason: NOT_DOCUMENTED },
  { method: 'DELETE', path: '/api/v1/mcp-servers/:id', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/mcp-servers/:id/agents', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/mcp-servers/:id/attest', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/mcp-servers/:id/attestations', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/mcp-servers/:id/capabilities', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/mcp-servers/:id/challenge', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/mcp-servers/:id/connections', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/mcp-servers/:id/consensus-status', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/mcp-servers/:id/detect-capabilities', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/mcp-servers/:id/keys', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/mcp-servers/:id/manual-attest', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/mcp-servers/:id/tags', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/mcp-servers/:id/tags', reason: NOT_DOCUMENTED },
  { method: 'DELETE', path: '/api/v1/mcp-servers/:id/tags/:tagId', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/mcp-servers/:id/tags/suggestions', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/mcp-servers/:id/verification-events', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/mcp-servers/:id/verification-status', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/mcp-servers/:id/verify', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/mcp-servers/:id/verify-capability', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/mcp-servers/by-name', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/mcp-servers/discovered', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/mcp-servers/graph', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/oauth/device/code', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/oauth/device/token', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/oauth/device/verify', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/oauth/token', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/pam/approvals', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/pam/approvals', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/pam/approvals/:id', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/pam/approvals/:id/decision', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/pam/campaigns', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/pam/campaigns', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/pam/campaigns/:id/decisions', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/pam/emergencies', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/pam/emergencies', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/pam/emergencies/:id/extend', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/pam/emergencies/:id/revoke', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/pam/tiers', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/public/agents/register', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/public/forgot-password', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/public/reset-password', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/remediation/recent', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/remediation/remediated', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/remediation/stats', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/remediation/track', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/sdk-api/agents/:id/capabilities', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/sdk-api/agents/:id/capabilities/register', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/sdk-api/agents/:id/capability-requests', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/sdk-api/agents/:id/capability-requests', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/sdk-api/agents/:id/detection/report', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/sdk-api/agents/:id/heartbeat', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/sdk-api/agents/:id/isolation', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/sdk-api/agents/:id/isolation-attestation', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/sdk-api/agents/:id/mcp-connections', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/sdk-api/agents/:id/mcp-servers', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/sdk-api/agents/:id/mcp-servers', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/sdk-api/agents/:id/mcp-servers/by-name', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/sdk-api/agents/:id/mcp-usage-report', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/sdk-api/agents/:identifier', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/sdk-api/verifications', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/sdk-api/verifications/:id', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/sdk-api/verifications/:id/execution-status', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/sdk-api/verifications/:id/result', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/secrets/audit', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/secrets/namespaces', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/secrets/namespaces', reason: NOT_DOCUMENTED },
  { method: 'DELETE', path: '/api/v1/secrets/namespaces/:id', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/secrets/namespaces/:id', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/secrets/namespaces/:id/credentials', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/secrets/namespaces/:id/rotate', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/secrets/resolve', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/security/alerts', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/security/anomalies', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/security/dashboard', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/security/metrics', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/security/threats', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/security/violations', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/status', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/supply-chain/analytics', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/tags', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/tags', reason: NOT_DOCUMENTED },
  { method: 'DELETE', path: '/api/v1/tags/:id', reason: NOT_DOCUMENTED },
  { method: 'PUT', path: '/api/v1/tags/:id', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/tags/popular', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/tags/search', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/users/me/sdk-tokens', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/users/me/sdk-tokens/:id/revoke', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/users/me/sdk-tokens/count', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/users/me/sdk-tokens/revoke-all', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/verification-events', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/verification-events', reason: NOT_DOCUMENTED },
  { method: 'DELETE', path: '/api/v1/verification-events/:id', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/verification-events/:id', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/verification-events/agent/:id', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/verification-events/mcp/:id', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/verification-events/recent', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/verification-events/statistics', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/verification-events/stats', reason: NOT_DOCUMENTED },
  { method: 'POST', path: '/api/v1/verifications', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/api/v1/verifications/:id', reason: NOT_DOCUMENTED },
  { method: 'DELETE', path: '/api/v1/webhooks/:id', reason: NOT_DOCUMENTED },
  { method: 'GET', path: '/health', reason: 'internal: the liveness probe; docs/API.md names the path without a method' },
  { method: 'GET', path: '/health/ready', reason: 'internal: the readiness probe; docs/API.md names the path without a method' },
  { method: 'GET', path: '/metrics', reason: 'internal: the Prometheus scrape path, not part of the API' },
];

const SDK_ROOT = join(__dirname, '..');
const REPO_ROOT = join(SDK_ROOT, '..', '..');
const SERVER_DIR = join(REPO_ROOT, 'apps', 'backend', 'cmd', 'server');
const SERVER_DIR_REL = 'apps/backend/cmd/server';

const METHODS = ['GET', 'POST', 'PUT', 'PATCH', 'DELETE', 'HEAD', 'OPTIONS'] as const;

// --- The route table, read from the Go source ---

interface Registration {
  /** Upper-case method, or ALL for fiber's All(). */
  method: string;
  path: string;
  file: string;
  line: number;
}

interface Unresolved {
  file: string;
  line: number;
  func: string;
  call: string;
  why: string;
}

interface GoFunc {
  file: string;
  /** The function's name, or Type.method for a method. */
  name: string;
  receiverType: string | null;
  params: { name: string; type: string }[];
  results: string;
  body: string;
  /** Offset of the body in the file's text, for line numbers. */
  bodyAt: number;
  text: string;
}

/** The source with every comment blanked to spaces; strings, runes and newlines kept. */
function blankComments(src: string): string {
  const out = src.split('');
  let i = 0;
  while (i < src.length) {
    const c = src[i];
    if (c === '"' || c === "'") {
      i++;
      while (i < src.length && src[i] !== c && src[i] !== '\n') i += src[i] === '\\' ? 2 : 1;
      i++;
    } else if (c === '`') {
      i = src.indexOf('`', i + 1);
      i = i < 0 ? src.length : i + 1;
    } else if (c === '/' && src[i + 1] === '/') {
      while (i < src.length && src[i] !== '\n') out[i++] = ' ';
    } else if (c === '/' && src[i + 1] === '*') {
      const end = src.indexOf('*/', i + 2);
      const stop = end < 0 ? src.length : end + 2;
      for (; i < stop; i++) if (src[i] !== '\n') out[i] = ' ';
    } else {
      i++;
    }
  }
  return out.join('');
}

/** Index just past the bracket that closes the one at `open`, skipping strings and runes. */
function closeOf(text: string, open: number): number {
  const pairs: Record<string, string> = { '(': ')', '{': '}', '[': ']' };
  const stack: string[] = [];
  for (let i = open; i < text.length; i++) {
    const c = text[i];
    if (c === '"' || c === "'") {
      i++;
      while (i < text.length && text[i] !== c && text[i] !== '\n') i += text[i] === '\\' ? 2 : 1;
    } else if (c === '`') {
      i = text.indexOf('`', i + 1);
      if (i < 0) return text.length;
    } else if (pairs[c]) {
      stack.push(pairs[c]);
    } else if (c === ')' || c === '}' || c === ']') {
      stack.pop();
      if (stack.length === 0) return i + 1;
    }
  }
  return text.length;
}

/** The top-level comma-separated pieces of an argument list's inside. */
function splitTop(text: string): string[] {
  const out: string[] = [];
  let depth = 0;
  let start = 0;
  for (let i = 0; i < text.length; i++) {
    const c = text[i];
    if (c === '"' || c === "'") {
      i++;
      while (i < text.length && text[i] !== c && text[i] !== '\n') i += text[i] === '\\' ? 2 : 1;
    } else if (c === '`') {
      i = text.indexOf('`', i + 1);
      if (i < 0) break;
    } else if ('({['.includes(c)) depth++;
    else if (')}]'.includes(c)) depth--;
    else if (c === ',' && depth === 0) {
      out.push(text.slice(start, i).trim());
      start = i + 1;
    }
  }
  const last = text.slice(start).trim();
  if (last) out.push(last);
  return out;
}

/** The arguments of the call whose `(` is at `open`. */
function callArgs(text: string, open: number): string[] {
  return splitTop(text.slice(open + 1, closeOf(text, open) - 1));
}

function lineAt(text: string, at: number): number {
  let n = 1;
  for (let i = 0; i < at && i < text.length; i++) if (text[i] === '\n') n++;
  return n;
}

function goFunctions(file: string, text: string): GoFunc[] {
  const out: GoFunc[] = [];
  const head = /^func\s+(?:\(\s*\w+\s+\*?(\w+)\s*\)\s*)?(\w+)\s*\(/gm;
  for (let m = head.exec(text); m; m = head.exec(text)) {
    const open = m.index + m[0].length - 1;
    const paramsEnd = closeOf(text, open);
    let depth = 0;
    let bodyOpen = -1;
    for (let i = paramsEnd; i < text.length; i++) {
      if (text[i] === '(') depth++;
      else if (text[i] === ')') depth--;
      else if (text[i] === '{' && depth === 0) {
        bodyOpen = i;
        break;
      }
    }
    if (bodyOpen < 0) continue;
    const bodyEnd = closeOf(text, bodyOpen);
    const pieces = splitTop(text.slice(open + 1, paramsEnd - 1));
    const params: { name: string; type: string }[] = [];
    let pendingType = '';
    for (let k = pieces.length - 1; k >= 0; k--) {
      const p = pieces[k].match(/^(\w+)\s+(.+)$/);
      if (p) {
        pendingType = p[2].trim();
        params.unshift({ name: p[1], type: pendingType });
      } else {
        params.unshift({ name: pieces[k], type: pendingType });
      }
    }
    const receiverType = m[1] ?? null;
    out.push({
      file,
      name: receiverType ? `${receiverType}.${m[2]}` : m[2],
      receiverType,
      params,
      results: text.slice(paramsEnd, bodyOpen).trim(),
      body: text.slice(bodyOpen, bodyEnd),
      bodyAt: bodyOpen,
      text,
    });
  }
  return out;
}

const ROUTER_TYPE = /^(?:\*?fiber\.(?:App|Group)|fiber\.Router)$/;
const REGISTER_METHODS = ['Get', 'Post', 'Put', 'Patch', 'Delete', 'Head', 'Options', 'All', 'Add'];

/** The package's string constants, evaluated (a constant may concatenate others). */
function goStringConstants(texts: string[]): Map<string, string> {
  const raw = new Map<string, string>();
  const take = (body: string) => {
    for (const line of body.split('\n')) {
      const m = line.match(/^\s*(\w+)(?:\s+string)?\s*=\s*(.+?)\s*$/);
      if (m) raw.set(m[1], m[2]);
    }
  };
  for (const text of texts) {
    for (const m of text.matchAll(/^const\s*\(([\s\S]*?)^\)/gm)) take(m[1]);
    for (const m of text.matchAll(/^const\s+(\w+(?:\s+string)?\s*=.*)$/gm)) take(m[1]);
  }
  const out = new Map<string, string>();
  for (let changed = true; changed; ) {
    changed = false;
    for (const [name, expr] of raw) {
      if (out.has(name)) continue;
      const v = evalString(expr, out);
      if (v !== null) {
        out.set(name, v);
        changed = true;
      }
    }
  }
  return out;
}

/** A Go string expression of literals and known constants joined by +, or null. */
function evalString(expr: string, consts: Map<string, string>): string | null {
  let out = '';
  for (const part of expr.split('+').map((p) => p.trim())) {
    let m: RegExpMatchArray | null;
    if ((m = part.match(/^"((?:[^"\\]|\\.)*)"$/))) out += m[1].replace(/\\(.)/g, '$1');
    else if ((m = part.match(/^`([^`]*)`$/))) out += m[1];
    else if (consts.has(part)) out += consts.get(part)!;
    else return null;
  }
  return out;
}

/**
 * Table-driven registrations: a function that mounts routes in a loop over a
 * table; the table function's entries give each method and path, with the
 * base path in front.
 */
const TABLE_DRIVEN = [{ registrar: 'mountSDKAPIRoutes', table: 'sdkAPIRouteTable', base: 'sdkAPIBasePath' }];

interface RouteTable {
  routes: Registration[];
  unresolved: Unresolved[];
}

/** The routes the Go package in `dir` registers, read as text. */
function readRouteTable(dir: string = SERVER_DIR, dirRel: string = SERVER_DIR_REL): RouteTable {
  const files = readdirSync(dir)
    .filter((f) => f.endsWith('.go') && !f.endsWith('_test.go'))
    .sort();
  return routeTableFrom(new Map(files.map((f) => [`${dirRel}/${f}`, readFileSync(join(dir, f), 'utf8')])));
}

/** The routes a Go package registers, from its files' source keyed by path. */
function routeTableFrom(sources: Map<string, string>): RouteTable {
  const texts = new Map([...sources].map(([f, src]) => [f, blankComments(src)]));
  const consts = goStringConstants([...texts.values()]);
  const funcs = [...texts].flatMap(([f, t]) => goFunctions(f, t));
  const byName = new Map(funcs.filter((f) => !f.receiverType).map((f) => [f.name, f]));

  // A wrapper type: a type of the package with its own Get or Post method.
  const wrapperTypes = new Set(
    funcs.filter((f) => f.receiverType && /\.(Get|Post)$/.test(f.name)).map((f) => f.receiverType!),
  );
  const wrapperFactories = new Set(
    funcs.filter((f) => !f.receiverType && wrapperTypes.has(f.results)).map((f) => f.name),
  );
  const routerParamFuncs = funcs.filter((f) => !f.receiverType && f.params.some((p) => ROUTER_TYPE.test(p.type)));

  /** Prefixes each function's router parameters receive from its callers. */
  const paramPrefixes = new Map<string, Map<string, Set<string>>>();
  for (const f of routerParamFuncs) {
    paramPrefixes.set(f.name, new Map(f.params.filter((p) => ROUTER_TYPE.test(p.type)).map((p) => [p.name, new Set<string>()])));
  }

  const join2 = (prefixes: Set<string>, path: string) => new Set([...prefixes].map((p) => p + path));

  /** The router variables of one function and their prefixes, as far as they resolve now. */
  const environment = (f: GoFunc, unresolved: Unresolved[] | null) => {
    const env = new Map<string, Set<string>>();
    for (const [name, set] of paramPrefixes.get(f.name) ?? []) env.set(name, new Set(set));
    for (const m of f.body.matchAll(/\b(\w+)\s*:?=\s*fiber\.New\(/g)) env.set(m[1], new Set(['']));
    const assigns = [...f.body.matchAll(/\b(\w+)\s*:?=\s*(\w+)\.Group\(/g)];
    const wrapped = [...f.body.matchAll(/\b(\w+)\s*:?=\s*(\w+)\(/g)].filter((m) => wrapperFactories.has(m[2]));
    const reported = new Set<number>();
    for (let changed = true; changed; ) {
      changed = false;
      for (const m of assigns) {
        const base = env.get(m[2]);
        if (!base || env.has(m[1])) continue;
        const arg = callArgs(f.body, m.index! + m[0].length - 1)[0] ?? '';
        const path = evalString(arg, consts);
        if (path === null) {
          if (reported.has(m.index!)) continue;
          reported.add(m.index!);
          unresolved?.push({ file: f.file, line: lineAt(f.text, f.bodyAt + m.index!), func: f.name, call: `${m[1]} := ${m[2]}.Group(${arg})`, why: 'the group prefix is not a constant string' });
          continue;
        }
        env.set(m[1], join2(base, path));
        changed = true;
      }
      for (const m of wrapped) {
        if (env.has(m[1])) continue;
        const args = callArgs(f.body, m.index! + m[0].length - 1);
        const router = args.find((a) => env.has(a));
        if (router) {
          env.set(m[1], new Set(env.get(router)!));
          changed = true;
        }
      }
    }
    return env;
  };

  // Propagate the prefixes from callers to router parameters until nothing changes.
  for (let changed = true; changed; ) {
    changed = false;
    for (const f of funcs) {
      const env = environment(f, null);
      for (const g of routerParamFuncs) {
        if (g === f) continue;
        for (const m of f.body.matchAll(new RegExp(`(?<![.\\w])${g.name}\\(`, 'g'))) {
          const args = callArgs(f.body, m.index! + m[0].length - 1);
          g.params.forEach((p, i) => {
            if (!ROUTER_TYPE.test(p.type)) return;
            const from = env.get((args[i] ?? '').trim());
            const to = paramPrefixes.get(g.name)!.get(p.name)!;
            for (const prefix of from ?? []) {
              if (!to.has(prefix)) {
                to.add(prefix);
                changed = true;
              }
            }
          });
        }
      }
    }
  }

  const routes: Registration[] = [];
  const unresolved: Unresolved[] = [];
  const tableRegistrars = new Map(TABLE_DRIVEN.map((t) => [t.registrar, t]));
  const callRe = new RegExp(`([\\w.]+)\\.(${REGISTER_METHODS.join('|')})\\(`, 'g');

  for (const f of funcs) {
    const env = environment(f, unresolved);
    const table = tableRegistrars.get(f.name);
    let tableRead = false;
    for (const m of f.body.matchAll(callRe)) {
      const receiver = m[1];
      const method = m[2];
      const open = m.index! + m[0].length - 1;
      const args = callArgs(f.body, open);
      const line = lineAt(f.text, f.bodyAt + m.index!);
      const call = `${receiver}.${method}(${args.slice(0, method === 'Add' ? 2 : 1).join(', ')}, …)`;
      const pathArg = (method === 'Add' ? args[1] : args[0]) ?? '';
      const path = evalString(pathArg, consts);
      const prefixes = env.get(receiver);

      if (!prefixes) {
        // A forwarding call inside a wrapper type's method: its routes are read where the wrapper is used.
        if (f.receiverType && wrapperTypes.has(f.receiverType)) continue;
        // Not a router we know: a header read, an HTTP client. Report it only if it looks like a route.
        if (path !== null && path.startsWith('/')) {
          unresolved.push({ file: f.file, line, func: f.name, call, why: `${receiver} is not a router the reader could follow` });
        }
        continue;
      }
      if (prefixes.size === 0) {
        unresolved.push({ file: f.file, line, func: f.name, call, why: `no caller passes ${receiver} a router with a known prefix` });
        continue;
      }
      let methods: string[];
      if (method === 'Add') {
        const list = (args[0] ?? '').match(/^\[\]string\{(.*)\}$/s);
        const names = list ? splitTop(list[1]).map((a) => (a.match(/^http\.Method(\w+)$/) ? a.slice(11).toUpperCase() : evalString(a, consts))) : null;
        if (!names || names.some((n) => n === null)) {
          unresolved.push({ file: f.file, line, func: f.name, call, why: 'the methods are not constant' });
          continue;
        }
        methods = names as string[];
      } else {
        methods = [method.toUpperCase()];
      }
      if (path === null) {
        if (table) {
          tableRead = true;
          continue;
        }
        unresolved.push({ file: f.file, line, func: f.name, call, why: 'the path is not a constant string' });
        continue;
      }
      for (const prefix of prefixes) {
        for (const verb of methods) routes.push({ method: verb, path: prefix + path, file: f.file, line });
      }
    }

    if (table && tableRead) {
      const tableFunc = byName.get(table.table);
      const base = consts.get(table.base);
      const prefixes = [...(paramPrefixes.get(f.name)?.values() ?? [])].flatMap((s) => [...s]);
      if (!tableFunc || base === undefined || prefixes.length === 0) {
        unresolved.push({ file: f.file, line: lineAt(f.text, f.bodyAt), func: f.name, call: `${table.table}()`, why: 'the route table, its base path or its router could not be read' });
        continue;
      }
      const entries = [...tableFunc.body.matchAll(/Method:\s*http\.Method(\w+)\s*,\s*Path:\s*([^,}\n]+)/g)];
      const methodCount = [...tableFunc.body.matchAll(/\bMethod:/g)].length;
      if (entries.length !== methodCount) {
        unresolved.push({ file: tableFunc.file, line: lineAt(tableFunc.text, tableFunc.bodyAt), func: tableFunc.name, call: `${table.table}()`, why: `${methodCount - entries.length} of its ${methodCount} entries are not written as Method: http.MethodX, Path: …` });
      }
      for (const e of entries) {
        const line = lineAt(tableFunc.text, tableFunc.bodyAt + e.index!);
        const path = evalString(e[2].trim(), consts);
        if (path === null) {
          unresolved.push({ file: tableFunc.file, line, func: tableFunc.name, call: `Path: ${e[2].trim()}`, why: 'the path is not a constant string' });
          continue;
        }
        for (const prefix of prefixes) routes.push({ method: e[1].toUpperCase(), path: prefix + base + path, file: tableFunc.file, line });
      }
    }
  }
  return { routes, unresolved };
}

/** A registered route, once however often it is registered: its method, and its path as the reader first met it. */
interface Route {
  method: string;
  path: string;
  file: string;
  line: number;
}

function segments(path: string): string[] {
  return path.replace(/\/+$/, '').split('/');
}

/** Whether a segment of a registered path is a parameter (`:id`, `:id?`, `*`, `+`). */
function isRouteParam(segment: string): boolean {
  return segment.startsWith(':') || segment === '*' || segment === '+';
}

/** Method plus path with every parameter written `{}`, the key two notations of one route share. */
function routeKey(method: string, path: string): string {
  return `${method} ${segments(path).map((s) => (isRouteParam(s) || DOC_PLACEHOLDER.test(s) ? '{}' : s)).join('/')}`;
}

/** The distinct routes among the registrations, sorted by path and method. */
function distinctRoutes(registrations: readonly Registration[]): Route[] {
  const byKey = new Map<string, Route>();
  for (const r of registrations) {
    const key = routeKey(r.method, r.path);
    if (!byKey.has(key)) byKey.set(key, { method: r.method, path: r.path.replace(/\/+$/, ''), file: r.file, line: r.line });
  }
  const order = (a: string, b: string) => (a < b ? -1 : a > b ? 1 : 0);
  return [...byKey.values()].sort((a, b) => order(a.path, b.path) || order(a.method, b.method));
}

// --- The endpoints the API reference names ---

interface DocEndpoint {
  file: string;
  line: number;
  method: string;
  /** The path with host, query and fragment dropped and no trailing slash. */
  path: string;
}

const PATH = String.raw`\/(?:[A-Za-z0-9_.~{}$:%-]|<[A-Za-z0-9_-]+>|\/)*`;
const HOST = String.raw`(?:https?:\/\/[^\s\/\x60'"]+|\$\{?\w+\}?|localhost:\d+)`;
const METHOD_PATH = new RegExp(String.raw`\b(${METHODS.join('|')})\b[\x60*\s|]*(?:${HOST})?(${PATH})`, 'g');
const CURL_URL = new RegExp(`${HOST}(${PATH})`, 'g');
const CURL_METHOD = new RegExp(String.raw`(?:\s-X\s*|\s--request[\s=])['"]?(${METHODS.join('|')})\b`);
const CURL_DATA = /\s(?:-d|--data(?:-raw|-binary|-urlencode)?|-F|--form|--json)[\s=]/;
/** After a method's path: a list's comma, `and`, `or` or `also served at`, then a path with no method of its own. */
const LISTED_PATH = new RegExp(String.raw`^[\x60*]*\s*(?:(?:,|\band\b|\bor\b|\balso\s+(?:served\s+)?at\b)\s*)+[\x60*]*(?:${HOST})?(${PATH})`);
/** A table cell that holds only methods, and one that holds only a path. */
const METHOD_CELL = new RegExp(String.raw`^[\x60*\s]*(?:${METHODS.join('|')})(?:[\x60*\s,\/]+(?:${METHODS.join('|')}))*[\x60*\s]*$`);
const PATH_CELL = new RegExp(String.raw`^[\x60*\s]*(?:${HOST})?(${PATH})[\x60*\s]*$`);
/** In a code sample, the start of the string that holds the URL: a quote, an `f` before it, then a host, a format verb or an f-string's `{base}`. */
const CODE_URL = String.raw`f?["'\x60](?:${HOST}|%[sv]|\{[\w.]+\})?(${PATH})`;
/** `http.NewRequest("POST", base+"/api/v1/x"`: a quoted method, a comma, and the URL's string in what follows. */
const CODE_METHOD_ARG = new RegExp(String.raw`["'](${METHODS.join('|')})["']\s*,\s*[\w.+(\s]{0,60}?${CODE_URL}`, 'g');
/** `axios.post('http://host/api/v1/x'`, `requests.get(f"{base}/api/v1/x"`: a call named for the method, the URL first. */
const CODE_METHOD_CALL = new RegExp(String.raw`\b\w+\.(${METHODS.map((m) => `[${m[0]}${m[0].toLowerCase()}]${m.slice(1).toLowerCase()}`).join('|')})\(\s*${CODE_URL}`, 'g');

function cleanPath(p: string): string {
  return p.replace(/[.,;:]+$/, '').replace(/\/+$/, '');
}

/** The logical lines of a page, a `\` continuation joined to its line: the text, the 0-based line it starts on and the line after its last. */
function logicalLines(markdown: string): { start: number; end: number; text: string }[] {
  const out: { start: number; end: number; text: string }[] = [];
  const lines = markdown.split(/\r?\n/);
  for (let i = 0; i < lines.length; i++) {
    const start = i;
    let line = lines[i];
    while (/\\\s*$/.test(line) && i + 1 < lines.length) line = line.replace(/\\\s*$/, ' ') + lines[++i];
    out.push({ start, end: i + 1, text: line });
  }
  return out;
}

/** The endpoints a Markdown page names, with the line each starts on. */
function docEndpoints(file: string, markdown: string): DocEndpoint[] {
  const out: DocEndpoint[] = [];
  for (const { start, text: line } of logicalLines(markdown)) {
    const seen = new Set<string>();
    const add = (method: string, raw: string, at: number) => {
      const path = cleanPath(raw);
      if (path === '') return;
      const key = `${at}\0${method}\0${path}`;
      if (seen.has(key)) return;
      seen.add(key);
      out.push({ file, line: start + 1, method, path });
    };
    const covered = new Set<number>();
    for (const m of line.matchAll(METHOD_PATH)) {
      const at = m.index! + m[0].length - m[2].length;
      covered.add(at);
      add(m[1], m[2], at);
      // The paths listed after it with no method of their own take its method.
      let end = m.index! + m[0].length;
      for (let next = line.slice(end).match(LISTED_PATH); next; next = line.slice(end).match(LISTED_PATH)) {
        const nextAt = end + next[0].length - next[1].length;
        covered.add(nextAt);
        add(m[1], next[1], nextAt);
        end += next[0].length;
      }
    }
    if (/^\s*\|/.test(line)) {
      // A table row: the methods of its method cells go with the path of each path cell.
      const methods: string[] = [];
      const paths: { path: string; at: number }[] = [];
      let cellAt = 0;
      for (const cell of line.split('|')) {
        if (METHOD_CELL.test(cell)) methods.push(...cell.match(/[A-Z]+/g)!);
        const p = cell.match(PATH_CELL);
        if (p) paths.push({ path: p[1], at: cellAt + p[0].lastIndexOf(p[1]) });
        cellAt += cell.length + 1;
      }
      for (const p of paths) {
        if (covered.has(p.at)) continue;
        covered.add(p.at);
        for (const method of methods) add(method, p.path, p.at);
      }
    }
    const curl = line.search(/(?<![\w-])curl\s/);
    if (curl >= 0) {
      const command = line.slice(curl);
      const named = command.match(CURL_METHOD);
      const method = named ? named[1] : CURL_DATA.test(command) ? 'POST' : 'GET';
      for (const m of command.matchAll(CURL_URL)) {
        const at = curl + m.index! + m[0].length - m[1].length;
        if (!covered.has(at)) add(method, m[1], at);
      }
    }
  }
  // Calls in code samples, read over the whole page since a call's method and URL may stand on two lines.
  const has = new Set(out.map((e) => `${e.line}\0${e.method}\0${e.path}`));
  for (const call of [CODE_METHOD_ARG, CODE_METHOD_CALL]) {
    for (const m of markdown.matchAll(call)) {
      const path = cleanPath(m[2]);
      const method = m[1].toUpperCase();
      const line = lineAt(markdown, m.index! + m[0].length - m[2].length);
      const key = `${line}\0${method}\0${path}`;
      if (path === '' || has.has(key)) continue;
      has.add(key);
      out.push({ file, line, method, path });
    }
  }
  return out.sort((a, b) => a.line - b.line);
}

/** A path a page writes, after a host or on its own, with or without a method. */
const WRITTEN_PATH = new RegExp(String.raw`(?:${HOST}|(?<![\w}>\/.-]))(${PATH})`, 'g');

/**
 * The listed gaps whose path a page writes on a line where the reader found
 * no endpoint of that path: the page gives it no method the reader knows.
 * Such a gap is not a route nobody wrote down, and its reason says so; a form
 * of naming an endpoint that the reader does not know shows up here.
 */
function gapsWrittenWithoutMethod(
  routes: readonly Route[],
  endpoints: readonly DocEndpoint[],
  gaps: readonly Gap[],
  pages: readonly { file: string; markdown: string }[]
): string[] {
  const listed = new Map(gaps.map((g) => [routeKey(g.method, g.path), g]));
  const found = new Map<string, string>();
  for (const { file, markdown } of pages) {
    for (const { start, end, text } of logicalLines(markdown)) {
      const read = new Set(endpoints.filter((e) => e.file === file && e.line > start && e.line <= end).map((e) => e.path));
      for (const m of text.matchAll(WRITTEN_PATH)) {
        const path = cleanPath(m[1]);
        if (path === '' || read.has(path)) continue;
        for (const r of routesNamedBy(routes, { method: '', path }, true)) {
          const gap = listed.get(routeKey(r.method, r.path));
          if (gap && !found.has(show(gap))) found.set(show(gap), `${show(gap)} (${file}:${start + 1})`);
        }
      }
    }
  }
  return gaps.map((g) => found.get(show(g))).filter((x): x is string => x !== undefined);
}

/** The pages of the API reference, as paths from the repository root: docs/API.md and the Markdown under docs/api. */
function referencePages(root: string = REPO_ROOT): string[] {
  const out = ['docs/API.md'];
  const walk = (rel: string) => {
    for (const entry of readdirSync(join(root, rel), { withFileTypes: true }).sort((a, b) => a.name.localeCompare(b.name))) {
      const path = `${rel}/${entry.name}`;
      if (entry.isDirectory()) walk(path);
      else if (entry.name.endsWith('.md')) out.push(path);
    }
  };
  walk('docs/api');
  return out;
}

// --- Comparison ---

/** A segment of a page's path that a reader substitutes: `{id}`, `<id>`, `:id`, `$ID`, `${ID}`, `{{id}}`, `AGENT_ID`. */
const DOC_PLACEHOLDER = /^(?:\{.*\}|<[^>]+>|:\w+|\$\{?\w+\}?|[A-Z][A-Z0-9]*(?:_[A-Z0-9]+)+)$/;

/**
 * How many of the route's fixed segments the page's path repeats when the
 * path is one the route answers, or -1 when it is not. A parameter of the
 * route takes a placeholder or a sample value, a `*` or `+` takes the rest of
 * the path, and a fixed segment takes only its own text.
 */
function fixedSegmentsMatched(route: string[], doc: string[]): number {
  let fixed = 0;
  for (let i = 0; i < route.length; i++) {
    const r = route[i];
    if (r === '*') return doc.length >= i ? fixed : -1;
    if (r === '+') return doc.length > i && doc[i] !== '' ? fixed : -1;
    if (i >= doc.length) return r.startsWith(':') && r.endsWith('?') && i === route.length - 1 ? fixed : -1;
    if (r.startsWith(':')) {
      if (doc[i] === '') return -1;
    } else if (r !== doc[i] || (i > 0 && DOC_PLACEHOLDER.test(doc[i]))) {
      return -1;
    } else {
      fixed++;
    }
  }
  return route.length === doc.length ? fixed : -1;
}

/**
 * The routes an endpoint of a page names: those of its method that answer its
 * path with the most fixed segments. With `anyMethod`, those of every method:
 * the routes a path written with no method could be.
 */
function routesNamedBy(routes: readonly Route[], endpoint: { method: string; path: string }, anyMethod = false): Route[] {
  const doc = segments(endpoint.path);
  let best = -1;
  let named: Route[] = [];
  for (const r of routes) {
    if (!anyMethod && r.method !== endpoint.method && r.method !== 'ALL') continue;
    const fixed = fixedSegmentsMatched(segments(r.path), doc);
    if (fixed < 0 || fixed < best) continue;
    if (fixed > best) {
      best = fixed;
      named = [];
    }
    named.push(r);
  }
  return named;
}

const show = (r: { method: string; path: string }) => `${r.method} ${r.path}`;

/** The registered routes the pages name and those they do not, and how the latter compare with the list. */
function compare(routes: readonly Route[], endpoints: readonly DocEndpoint[], gaps: readonly Gap[]) {
  const namedAt = new Map<string, DocEndpoint>();
  for (const e of endpoints) {
    for (const r of routesNamedBy(routes, e)) {
      const key = routeKey(r.method, r.path);
      if (!namedAt.has(key)) namedAt.set(key, e);
    }
  }
  const registered = new Set(routes.map((r) => routeKey(r.method, r.path)));
  const listed = new Set(gaps.map((g) => routeKey(g.method, g.path)));
  const documented = routes.filter((r) => namedAt.has(routeKey(r.method, r.path)));
  const undocumented = routes.filter((r) => !namedAt.has(routeKey(r.method, r.path)));
  const stale: string[] = [];
  for (const g of gaps) {
    const key = routeKey(g.method, g.path);
    const at = namedAt.get(key);
    if (!registered.has(key)) stale.push(`${show(g)} (no longer registered)`);
    else if (at) stale.push(`${show(g)} (now documented: ${at.file}:${at.line})`);
  }
  return {
    documented,
    undocumented,
    /** Registered, not named by the pages and not in the list. */
    unlisted: undocumented.filter((r) => !listed.has(routeKey(r.method, r.path))).map((r) => `${show(r)} (${r.file}:${r.line})`),
    /** In the list, and named by the pages now or no longer registered. */
    stale,
  };
}

describe('registered routes and the API reference (docs/API.md, docs/api)', () => {
  const table = readRouteTable();
  const routes = distinctRoutes(table.routes);
  const pages = referencePages();
  const pageTexts = pages.map((file) => ({ file, markdown: readFileSync(join(REPO_ROOT, file), 'utf8') }));
  const endpoints = pageTexts.flatMap((p) => docEndpoints(p.file, p.markdown));
  const result = compare(routes, endpoints, KNOWN_GAPS);

  it('reads registered routes from the backend source, with no registration left unresolved', () => {
    expect(table.unresolved.map((u) => `${u.file}:${u.line} in ${u.func}: ${u.call} (${u.why})`)).toEqual([]);
    expect(routes.length).toBeGreaterThan(0);
    // One of each way a route is registered: the bare app, a nested group, a
    // wrapper over a group, a function given the /api/v1 router, the SDK
    // table, and a constant path on the metrics listener.
    const keys = new Set(routes.map((r) => routeKey(r.method, r.path)));
    for (const [method, path] of [
      ['GET', '/health'],
      ['GET', '/api/v1/agents/:id'],
      ['POST', '/api/v1/agents/:id/trust-score/recalculate'],
      ['GET', '/api/v1/pam/tiers'],
      ['POST', '/api/v1/onboarding/bootstrap-tokens/exchange'],
      ['POST', '/api/v1/sdk-api/agents/:id/heartbeat'],
      ['GET', '/metrics'],
    ]) {
      expect(keys.has(routeKey(method, path)), `${method} ${path}`).toBe(true);
    }
    for (const r of routes) expect(r.path.startsWith('/'), show(r)).toBe(true);
  });

  it('reads endpoints from docs/API.md and the pages under docs/api', () => {
    expect(pages).toContain('docs/API.md');
    expect(pages.some((f) => f.startsWith('docs/api/'))).toBe(true);
    expect(endpoints.length).toBeGreaterThan(0);
    for (const page of pages) {
      expect(endpoints.some((e) => e.file === page), `${page} names no endpoint`).toBe(true);
    }
    expect(result.documented.length).toBeGreaterThan(0);
  });

  it('every registered route is named in the API reference or listed as a known gap', () => {
    expect(result.unlisted).toEqual([]);
  });

  it('lists no gap that the API reference now names or the server no longer registers', () => {
    expect(result.stale).toEqual([]);
  });

  it('lists as a gap no route whose path the pages write, but for the gaps whose reason says the page gives no method', () => {
    // A way of naming an endpoint that the reader does not know (the path
    // before its method, say) leaves the path written and unread: it fails
    // here, and the gap is not taken for a route nobody wrote down.
    const written = gapsWrittenWithoutMethod(routes, endpoints, KNOWN_GAPS, pageTexts);
    expect(written.map((w) => w.replace(/ \([^()]*\)$/, ''))).toEqual(KNOWN_GAPS.filter((g) => g.reason.includes(PATH_WITHOUT_METHOD)).map(show));
    expect(written).toEqual(['GET /health (docs/API.md:37)', 'GET /health/ready (docs/API.md:37)']);
  });

  it('gives each listed gap once, with a method, a path and a reason', () => {
    const keys = KNOWN_GAPS.map((g) => routeKey(g.method, g.path));
    expect(keys.filter((k, i) => keys.indexOf(k) !== i)).toEqual([]);
    for (const g of KNOWN_GAPS) {
      expect(g.method, show(g)).toMatch(/^[A-Z]+$/);
      expect(g.path.startsWith('/'), show(g)).toBe(true);
      expect(g.reason.trim().length, show(g)).toBeGreaterThan(0);
    }
  });

  it('counts the routes registered, the routes documented and the gaps', () => {
    const counts = { registered: routes.length, documented: result.documented.length, gaps: KNOWN_GAPS.length };
    console.log(`API reference coverage: ${counts.registered} routes registered, ${counts.documented} documented, ${counts.gaps} gaps`);
    expect(counts).toEqual({ registered: 335, documented: 121, gaps: 214 });
    expect(result.undocumented.length).toBe(counts.gaps);
    expect(counts.documented + counts.gaps).toBe(counts.registered);
  });

  it('fails on no registered routes and on no documented endpoints', () => {
    expect(routeTableFrom(new Map([['main.go', 'package main\nfunc main() {}\n']])).routes).toEqual([]);
    expect(docEndpoints('d.md', 'A page that names a `GET` and the path /api/v1/agents apart.')).toEqual([]);
    // With nothing registered every listed gap is stale; with nothing named every route is a gap.
    const one: Route[] = [{ method: 'GET', path: '/api/v1/things', file: 'main.go', line: 1 }];
    expect(compare([], [], [{ method: 'GET', path: '/api/v1/things', reason: 'test' }]).stale).toEqual(['GET /api/v1/things (no longer registered)']);
    expect(compare(one, [], []).unlisted).toEqual(['GET /api/v1/things (main.go:1)']);
  });

  it('reads groups, constants and router parameters, and counts a route registered twice once', () => {
    const src = [
      'package main',
      'const base = "/api/v1"',
      'const (',
      '\tpingPath = "/ping"',
      ')',
      'func main() {',
      '\tapp := fiber.New()',
      '\tv1 := app.Group(base)',
      '\tmount(v1)',
      '\t// v1.Get("/commented-out", h)',
      '\tv1.Get(dynamicPath(), h)',
      '\tapp.Get("/health", h)',
      '\tv1.Get("/things/:thingId", h)',
      '}',
      'func mount(r fiber.Router) {',
      '\tg := r.Group("/things")',
      '\tg.Get("/:id", h)',
      '\tr.Post(pingPath, h)',
      '\tr.Add([]string{http.MethodPut}, "/items/:id", h)',
      '}',
    ].join('\n');
    const { routes: read, unresolved } = routeTableFrom(new Map([['main.go', src]]));
    expect(distinctRoutes(read).map(show)).toEqual([
      'PUT /api/v1/items/:id',
      'POST /api/v1/ping',
      'GET /api/v1/things/:thingId',
      'GET /health',
    ]);
    expect(unresolved.map((u) => `${u.func}: ${u.call}`)).toEqual(['main: v1.Get(dynamicPath(), …)']);
  });

  it('reads a method before a path, with or without /api, and the method and URL of a curl command', () => {
    const md = [
      '#### POST /api/v1/agents/{id}/verify',
      '| `GET /api/v1/tags?limit=5` | Lists tags. |',
      'The list is at `GET /.well-known/atp/revocations`, and `GET /health/ready` reports readiness.',
      'curl -s https://aim.example.com/api/v1/agents/abc/ \\',
      '  -H "Authorization: Bearer $T"',
      'curl -X DELETE "$AIM_URL/api/v1/webhooks/{id}"',
      "curl http://localhost:8080/api/v1/public/login -d '{}'",
      'It is also served at `/api/v1/compliance/audit-log/access-review`, and a `POST` to the webhook URL follows.',
    ].join('\n');
    expect(docEndpoints('d.md', md).map((e) => [e.line, show(e)])).toEqual([
      [1, 'POST /api/v1/agents/{id}/verify'],
      [2, 'GET /api/v1/tags'],
      [3, 'GET /.well-known/atp/revocations'],
      [3, 'GET /health/ready'],
      [4, 'GET /api/v1/agents/abc'],
      [6, 'DELETE /api/v1/webhooks/{id}'],
      [7, 'POST /api/v1/public/login'],
    ]);
  });

  it('reads a table row with the method and the path in cells of their own, in either order', () => {
    const md = [
      '| Endpoint | Method | Description |',
      '|----------|--------|-------------|',
      '| `/api/v1/agents/{id}/trust-score` | GET | Get current trust score |',
      '| POST | `/api/v1/agents` | Register a new agent |',
      '| **`/api/v1/tags/{id}`** | `PUT`, `DELETE` | Changes or deletes a tag, see `/api/v1/tags`. |',
      '| `/api/v1/webhooks` | Lists webhooks, the `GET` of the dashboard. |',
      '| `GET /api/v1/alert-channels` | Any user of the organization |',
    ].join('\n');
    expect(docEndpoints('d.md', md).map((e) => [e.line, show(e)])).toEqual([
      [3, 'GET /api/v1/agents/{id}/trust-score'],
      [4, 'POST /api/v1/agents'],
      [5, 'PUT /api/v1/tags/{id}'],
      [5, 'DELETE /api/v1/tags/{id}'],
      [7, 'GET /api/v1/alert-channels'],
    ]);
  });

  it('gives a path listed after a method and its path, with no method of its own, that method', () => {
    const md = [
      '`GET /api/v1/compliance/access-review`, also served at `/api/v1/compliance/audit-log/access-review`, returns the users.',
      '`POST /api/v1/a2a/sign`, `/api/v1/a2a/verify` and `/api/v1/a2a/attestations` answer `403`; `/api/v1/a2a/cards` does not.',
      '`POST /api/v1/a2a/cards`, `PUT /api/v1/a2a/cards/{id}` and the page at `/dashboard/a2a`.',
    ].join('\n');
    expect(docEndpoints('d.md', md).map((e) => [e.line, show(e)])).toEqual([
      [1, 'GET /api/v1/compliance/access-review'],
      [1, 'GET /api/v1/compliance/audit-log/access-review'],
      [2, 'POST /api/v1/a2a/sign'],
      [2, 'POST /api/v1/a2a/verify'],
      [2, 'POST /api/v1/a2a/attestations'],
      [3, 'POST /api/v1/a2a/cards'],
      [3, 'PUT /api/v1/a2a/cards/{id}'],
    ]);
  });

  it('reads the method and the URL of a call in a code sample, on one line or two', () => {
    const md = [
      'req, err := http.NewRequest("POST", "http://localhost:8080/api/v1/agents", bytes.NewBuffer(jsonBody))',
      'req, _ := http.NewRequest("POST", a.BaseURL+"/api/v1/agents", body)',
      'req, _ := http.NewRequest("POST",',
      '    fmt.Sprintf("%s/api/v1/agents/%s/verify-capability", a.BaseURL, a.AgentID),',
      "const response = await axios.post('http://localhost:8080/api/v1/agents', {",
      'const response = await axios.post(',
      '    `http://localhost:8080/api/v1/agents/${agentId}/verify-capability`,',
      'r = requests.get(f"{AIM_URL}/api/v1/agents/{agent_id}", headers=headers)',
      'resp, err := http.Get("http://localhost:8080/api/v1/tags")',
      'The `get("/api/v1/webhooks")` of a helper with no receiver, and `"POST"` with no URL after it.',
    ].join('\n');
    expect(docEndpoints('d.md', md).map((e) => [e.line, show(e)])).toEqual([
      [1, 'POST /api/v1/agents'],
      [2, 'POST /api/v1/agents'],
      [4, 'POST /api/v1/agents/%s/verify-capability'],
      [5, 'POST /api/v1/agents'],
      [7, 'POST /api/v1/agents/${agentId}/verify-capability'],
      [8, 'GET /api/v1/agents/{agent_id}'],
      [9, 'GET /api/v1/tags'],
    ]);
  });

  it('finds a listed gap whose path a page writes where the reader finds no method', () => {
    const some: Route[] = [
      { method: 'GET', path: '/api/v1/things', file: 'main.go', line: 7 },
      { method: 'GET', path: '/api/v1/things/:id', file: 'main.go', line: 8 },
      { method: 'DELETE', path: '/api/v1/things/:id', file: 'main.go', line: 9 },
      { method: 'GET', path: '/health', file: 'main.go', line: 10 },
    ];
    const gaps: Gap[] = some.map((r) => ({ method: r.method, path: r.path, reason: 'test' }));
    const written = (markdown: string) => gapsWrittenWithoutMethod(some, docEndpoints('d.md', markdown), gaps, [{ file: 'd.md', markdown }]);
    expect(written('The things are listed.\n\nSee `/api/v1/things/{id}` (a GET), and http://localhost:8080/health too.')).toEqual([
      'GET /api/v1/things/:id (d.md:3)',
      'DELETE /api/v1/things/:id (d.md:3)',
      'GET /health (d.md:3)',
    ]);
    // A path read with a method is not written without one, and a longer path is another path.
    expect(written('`GET /api/v1/things/{id}` and `GET /api/v1/things/{id}/parts`, with `/api/v1/compliance/health`.')).toEqual([]);
  });

  it('counts a path parameter as equal whatever its name or notation, and a method only for its own route', () => {
    const some: Route[] = [
      { method: 'GET', path: '/api/v1/agents/:id', file: 'main.go', line: 1 },
      { method: 'GET', path: '/api/v1/agents/stats', file: 'main.go', line: 2 },
      { method: 'DELETE', path: '/api/v1/agents/:id', file: 'main.go', line: 3 },
      { method: 'GET', path: '/api/v1/agents/:id/keys/:keyId', file: 'main.go', line: 4 },
    ];
    const named = (method: string, path: string) => routesNamedBy(some, { method, path }).map(show);
    for (const p of ['/api/v1/agents/:id', '/api/v1/agents/:agentId', '/api/v1/agents/{id}', '/api/v1/agents/{agent_id}', '/api/v1/agents/<agent-id>', '/api/v1/agents/${AGENT_ID}', '/api/v1/agents/$AGENT_ID', '/api/v1/agents/AGENT_ID', '/api/v1/agents/3f2a-77']) {
      expect(named('GET', p), p).toEqual(['GET /api/v1/agents/:id']);
    }
    expect(named('GET', '/api/v1/agents/{id}/keys/{keyId}')).toEqual(['GET /api/v1/agents/:id/keys/:keyId']);
    // A fixed segment names its own route, not the parameter beside it.
    expect(named('GET', '/api/v1/agents/stats')).toEqual(['GET /api/v1/agents/stats']);
    expect(named('DELETE', '/api/v1/agents/stats')).toEqual(['DELETE /api/v1/agents/:id']);
    expect(named('PATCH', '/api/v1/agents/{id}')).toEqual([]);
    expect(named('GET', '/api/v1/{group}/{id}')).toEqual([]);
    expect(named('GET', '/api/v1/agents')).toEqual([]);
    expect(routeKey('GET', '/api/v1/agents/:id/keys/:keyId')).toBe(routeKey('GET', '/api/v1/agents/{agentId}/keys/{id}'));
  });

  it('fails a registered route that is neither documented nor listed, and a listed gap that is documented or gone', () => {
    const some: Route[] = [
      { method: 'GET', path: '/api/v1/things', file: 'main.go', line: 7 },
      { method: 'GET', path: '/api/v1/things/:id', file: 'main.go', line: 8 },
    ];
    const page: DocEndpoint[] = [{ file: 'docs/API.md', line: 5, method: 'GET', path: '/api/v1/things' }];
    const gap = (path: string, method = 'GET'): Gap => ({ method, path, reason: 'test' });

    const unlisted = compare(some, page, []);
    expect(unlisted.documented.map(show)).toEqual(['GET /api/v1/things']);
    expect(unlisted.unlisted).toEqual(['GET /api/v1/things/:id (main.go:8)']);

    // The list is exact with the one gap, whatever the parameter is called in it.
    expect(compare(some, page, [gap('/api/v1/things/{thingId}')])).toMatchObject({ unlisted: [], stale: [] });

    expect(compare(some, page, [gap('/api/v1/things/:id'), gap('/api/v1/things')]).stale).toEqual([
      'GET /api/v1/things (now documented: docs/API.md:5)',
    ]);
    expect(compare(some, page, [gap('/api/v1/things/:id'), gap('/api/v1/gone'), gap('/api/v1/things/:id', 'DELETE')]).stale).toEqual([
      'GET /api/v1/gone (no longer registered)',
      'DELETE /api/v1/things/:id (no longer registered)',
    ]);

    // A listed gap is documented by a table that gives its path before its method, too.
    const table = docEndpoints('docs/api/page.md', '| Endpoint | Method |\n|---|---|\n| `/api/v1/things/{id}` | GET |');
    expect(compare(some, table, [gap('/api/v1/things/:id'), gap('/api/v1/things')]).stale).toEqual([
      'GET /api/v1/things/:id (now documented: docs/api/page.md:3)',
    ]);
  });
});
