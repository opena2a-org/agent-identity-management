# Use Case: Restrict What My Agent Can Do

**Time:** 5 minutes
**Prerequisites:** An AIM identity ([create one first](register-my-agent.md))

## Problem

Your agent has access to tools it should not use. You want to declare allowed and denied actions, and have the runtime enforce them.

## Step 1: Create a Policy File

Create `policy.yaml`:

```yaml
version: "1.0"
defaultAction: deny
rules:
  - capability: db:read
    action: allow
  - capability: api:call
    action: allow
  - capability: file:read
    action: allow
  - capability: network:fetch
    action: deny
```

The file is one mapping with the keys `version`, `defaultAction` and `rules`. Each rule names a `capability` and the `action` the policy takes on it, `allow` or `deny`.

With `defaultAction: deny` a capability that no rule names is denied, so `db:write`, `db:delete`, `network:fetch` and `file:execute` need no rule; the `network:fetch` rule is there to show what an explicit deny rule looks like.

## Step 2: Load the Policy

The file names no agent. The CLI loads it for the identity it keeps on this machine, the agent `my-agent` you made with `npx opena2a-cli identity create --name my-agent`:

```bash
npx opena2a-cli identity policy --file policy.yaml
```

The command says that the policy is loaded; a file that holds any key other than the ones above is refused whole.

## Step 3: Check an Allowed Capability

```bash
npx opena2a-cli identity check file:read
```

The command says that `file:read` is allowed: the policy has a rule that allows it.

## Step 4: Check a Denied Capability

```bash
npx opena2a-cli identity check network:fetch
```

The command says that `network:fetch` is denied: the policy has a rule that denies it.

The check returns a non-zero exit code on denial, so you can use it in scripts:

```bash
if npx opena2a-cli identity check db:read; then
  echo "Proceeding with database read"
else
  echo "Agent is not allowed to read the database"
fi
```

## Step 5: Verify Trust Score Improvement

Loading a policy improves your trust score:

```bash
npx opena2a-cli identity trust
```

The command shows the trust score of `my-agent`, to compare with the score it had before you loaded the policy.

## Using the SDK

You can load policies and enforce capabilities programmatically using the TypeScript or Python SDKs.

### TypeScript

```bash
npm install @opena2a/aim-core
```

```typescript
import { AIMCore } from '@opena2a/aim-core';

const aim = new AIMCore({ agentName: 'my-agent' });
aim.getIdentity();

// Save a policy that allows and denies the same capabilities as the YAML policy file above
aim.savePolicy({
  version: '1.0',
  defaultAction: 'deny',
  rules: [
    { capability: 'db:read', action: 'allow' },
    { capability: 'api:call', action: 'allow' },
    { capability: 'file:read', action: 'allow' },
    { capability: 'db:write', action: 'deny' },
    { capability: 'db:delete', action: 'deny' },
    { capability: 'network:fetch', action: 'deny' },
    { capability: 'file:execute', action: 'deny' }
  ]
});

// checkCapability returns a boolean (does not throw)
if (aim.checkCapability('db:read')) {
  console.log('db:read is allowed');
} else {
  console.log('db:read is denied');
}

if (aim.checkCapability('network:fetch')) {
  // proceed with network call
} else {
  console.log('network:fetch is denied by policy');
}

// Trust score reflects loaded policy (overall is 0-1, not a grade)
const trust = aim.calculateTrust();
console.log(`Trust: ${trust.overall}`);
```

The example prints that `db:read` is allowed and that `network:fetch` is denied by policy, then `Trust: ` and the agent's overall trust score.

### Python

The Python SDK asks the AIM server about each call, so what happens to a call outside the agent's capabilities depends
on the organization's enforcement mode. A new organization starts in monitoring mode: the decorator registers the
capability the first time the function runs, AIM grants it, and the call runs and is recorded. AIM refuses the call
only in strict mode. An administrator turns strict mode on per organization: Global Enforcement Mode on
`/dashboard/admin/security-policies`, or `PUT /api/v1/admin/enforcement-settings` with
`{"enforcementMode": "strict"}`. Strict mode also refuses every action of an agent that is not verified, so verify
`my-agent` (**Verify agent** on its page in the dashboard) before you run the example.

```bash
pip install -e sdk/python/
```

```python
import sqlite3

import requests

from aim_sdk import register_agent, AgentType

# The database the example reads: one table, in memory
db = sqlite3.connect(":memory:")
db.execute("CREATE TABLE users (name TEXT)")

# Register agent with allowed capabilities
agent = register_agent(
    name="my-agent",
    capabilities=["db:read", "api:call", "file:read"],
    agent_type=AgentType.CLAUDE
)

# Use the decorator pattern to enforce capabilities at runtime
@agent.perform_action("db:read", resource="users_table")
def read_users():
    return db.execute("SELECT * FROM users").fetchall()

# In strict mode, an action not in the capabilities list is denied
@agent.perform_action("network:fetch", resource="external-api")
def fetch_external():
    return requests.get("https://external.example.com")

# In strict mode, read_users() succeeds and fetch_external() raises ActionDeniedError
try:
    read_users()
    print("db:read is allowed")
except Exception:
    print("db:read is denied")

try:
    fetch_external()
    print("network:fetch is allowed")
except Exception:
    print("network:fetch is denied by policy")
```

In strict mode `read_users()` runs, and `fetch_external()` raises `ActionDeniedError` before its body runs.

In monitoring mode AIM allows `fetch_external()`, and its body runs.

The TypeScript SDK uses `checkCapability()` which returns a boolean, from the policy saved on the machine. The Python
SDK uses the `@agent.perform_action()` decorator, which raises `ActionDeniedError` when AIM refuses the call; in strict
mode AIM refuses a capability the agent was not granted.

## Policy Format Reference

```yaml
version: "1.0"              # text or a number
defaultAction: deny         # allow or deny; left out, it is deny
rules:
  - capability: "db:read"   # exact match
    action: allow
  - capability: "api:*"     # wildcard: any api action
    action: allow
  - capability: "network:*" # wildcard: all network actions
    action: deny
  - capability: "file:read"
    action: allow
```

The file's only keys are `version`, `defaultAction` and `rules`, and a rule's only keys are `capability`, `action`, `effect` and `plugins`; a file with any other key is refused. `effect` is read the same way as `action`: give one of the two. `plugins` is a list of at least one plugin name; a rule without it is for every plugin. The same policy written as JSON is accepted from a file whose name ends in `.json`.

Wildcards (`*`) match any suffix after the colon. `api:*` allows `api:call`, `api:list`, `api:delete`, etc.

## Per-Capability Trust Thresholds

Each capability definition on the server carries a minimum trust score (`minTrustScore`), set from its risk level:

| Risk Level | Min Trust Score | Example Capabilities |
|------------|----------------|---------------------|
| low        | 0% (no gate)   | `file:read`, `api:call` |
| medium     | 30%            | `db:write`, `file:write` |
| high       | 50%            | `file:delete`, `network:listen` |
| critical   | 70%            | `system:admin`, `user:impersonate` |

The server checks this minimum on every SDK verification (`POST /api/v1/sdk-api/verifications`) and on `POST /api/v1/agents/:id/verify-capability`, after it finds the capability among the agent's grants. A wildcard grant such as `file:*` is checked against the definition of the action requested, such as `file:delete`. In an organization in strict enforcement mode, an agent whose trust score is below the minimum is denied the action even though the capability is granted. In monitoring mode the action is allowed, as it is for every other check; the `reason` in the answer of `verify-capability` says the agent is below the minimum.

The definition used is the organization's own for that capability, else the core one. A capability outside the core set is registered as a medium-risk definition, with a 30% minimum, when it is first granted through `POST /api/v1/agents/:id/capabilities`. A capability with no definition has no minimum. `GET /api/v1/capabilities` lists the definitions with their minimums; no route changes a minimum.

## Execution Modes

Each granted capability has an execution mode that controls how actions are processed:

| Mode     | Behavior | Default For |
|----------|----------|-------------|
| `auto`   | Execute immediately | low, medium risk |
| `notify` | Execute + create alert | high risk |
| `review` | Queue for human approval | critical risk |

Set the execution mode when granting a capability via API:

```json
{
  "capabilityType": "payment:process",
  "executionMode": "review"
}
```

The SDK verification route (`POST /api/v1/sdk-api/verifications`, and `POST /api/v1/verifications`) reads the mode of the grant that matches the call, after every other check has allowed it. A call that is denied stays denied, whatever the mode.

| Mode     | Organization in strict mode | Organization in monitoring mode |
|----------|-----------------------------|---------------------------------|
| `auto`   | `approved` | `auto-approved` |
| `notify` | `approved`, and an info alert | `auto-approved`, and an info alert |
| `review` | `pending` until an admin approves or denies it | `auto-approved`; the audit entry carries `executionMode: "review"` |

- A `pending` call waits in the same list as a call sent with `jit_access: true`. Its audit entry and verification event carry `serverReason`: `Approval needed: the agent's grant for this capability is in review mode, so an admin decides this call`.
- An approval is for that one call. The next call with the same grant waits again.
- When several grants match a call, the strictest mode holds: `review`, then `notify`, then `auto`.
- A stored mode that is not `auto`, `notify` or `review` counts as `review`, and the audit entry carries `executionModeUnreadable: true`.
- Repeats of a `notify` call by the same agent, for the same capability and resource, are counted on one open alert.
- A grant's mode is set when it is given. To change it, revoke the grant and give it again.

## What You Now Have

- A declarative policy controlling what your agent can do
- Per-capability trust thresholds gating high-risk actions
- Execution modes for granular control (auto, notify, review)
- Runtime enforcement with non-zero exit codes on denial
- Every capability check recorded in the audit log

## Next Steps

- [Audit agent actions](audit-agent-actions.md): review what your agent has done
- [Embed in my app](embed-in-my-app.md): enforce capabilities programmatically in your code
- [Fleet governance](fleet-governance.md): manage policies across multiple agents
