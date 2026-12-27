# Use Case: Enrol a Workload by Its Platform's Token

**Time:** 15 minutes, once for the administrator, nothing per start for the agent
**Prerequisites:** A running AIM server, and an agent that runs where the platform issues it a signed identity token (a JWT)

## Problem

Your agent starts with no person present: no one to sign in and no one to click in the dashboard. The platform it runs on can sign a token that says which workload it is. This path lets AIM verify the agent from that token.

Every statement below is taken from the server code, its tests and the Python SDK's `secure()`. The examples were not run against a real platform token: they are taken from the code and its tests.

## 1. What the path does and when `secure()` takes it

The agent sends the token its platform signed, a new Ed25519 public key and a proof that it holds the key to `POST /api/v1/workload/enroll`. A stored workload enrolment rule accepts the token, and the answer is a verified agent. The request has no `Authorization` header. The route is rate limited by address, 10 requests a minute. Its fields and replies are in the [API reference](../API.md#post-apiv1workloadenroll).

The Python `secure()` takes this path when all three hold:

- the environment variable `AIM_ENROLL_URL` is set and not empty. It carries the enrolment address, the server's address alone, for example `https://aim.example.test`;
- no `api_key` is passed;
- the machine holds no credentials: no file of this agent and no stored sign-in.

A stored credential or an `api_key` wins, and then the `AIM_ENROLL_*` variables are not read. `AIM_ENROLL_URL` comes before the device sign-in, also when a person is present. After a failure the call tries no other way. The address must be `https`, or `http` to this machine only.

## 2. What an administrator sets up once

The server believes a token only through a stored rule. A rule decides which outside issuer's tokens can enrol an agent in your organisation, so only an administrator should hold it: the routes below refuse every other role with `403`.

An organisation may hold more than one rule, one for each issuer or tenant it accepts. A rule comes from one of two places: an administrator creates it through the API, or the server writes it from its environment. In both cases the server needs `WORKLOAD_ENROLL_AUDIENCE`, the one audience a token must carry: this server's own public address. Without it the enrolment route answers `503`.

### Create a rule through the API

```bash
curl -X POST https://aim.example.test/api/v1/admin/workload-enrollment-rules \
  -H "Authorization: Bearer $ADMIN_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "name": "ci",
    "issuer": "https://tokens.example.test",
    "tenantClaim": "org_id",
    "tenantValue": "acme",
    "claimMatches": {"environment": "production"},
    "keySet": {"keys": [{"kty": "RSA", "kid": "key-1", "n": "...", "e": "AQAB"}]},
    "capabilities": ["read:files"]
  }'
```

The rule belongs to your organisation and to you, and is enabled at once. `keySet` is the issuer's public keys as a JWK Set: the server fetches nothing, so put in every key the issuer signs with. `claimMatches` is optional and narrows the rule: each claim it names must be in the token with that value.

- `GET /api/v1/admin/workload-enrollment-rules` lists the rules of your organisation, the `environment` rule among them.
- `POST /api/v1/admin/workload-enrollment-rules/{id}/disable` keeps a rule and stops it from enrolling anyone.
- `DELETE /api/v1/admin/workload-enrollment-rules/{id}` removes a rule.

Disabling or deleting a rule changes no agent it enrolled: revoke or suspend those agents yourself if they should stop. An agent belongs to the rule that enrolled it, so a new rule does not take over the agents of a deleted one: their names are refused as `name_taken`. There is no route that changes a rule or enables a disabled one. Each create, disable and delete is written to the audit log with the rule, the issuer and the id of the administrator who did it. The fields and the refusals are in the [API reference](../API.md#workload-enrolment-rules).

### Write one rule from the environment

The server writes one rule, named `environment`, at start from these variables (see [Workload Enrolment Rule](../DEPLOYMENT.md#workload-enrolment-rule)):

| Variable | Meaning |
|----------|---------|
| `WORKLOAD_ENROLL_AUDIENCE` | The one audience a token must carry: this server's own public address. Without it the route answers `503` and the rule is not written. |
| `WORKLOAD_ENROLL_RULE_ISSUER` | The issuer of the tokens, an `https` URL with a host and without a query or a fragment. |
| `WORKLOAD_ENROLL_RULE_TENANT_CLAIM` | The claim of the tokens that names the tenant of the issuer. Required: a signer that serves many tenants proves only that a token came from its platform. |
| `WORKLOAD_ENROLL_RULE_TENANT_VALUE` | The value of that claim that means your organisation. |
| `WORKLOAD_ENROLL_RULE_JWKS` | The issuer's public keys as a JWK Set, in JSON. The server fetches nothing: the rule holds the key set. A set with a private or symmetric key is refused. |
| `WORKLOAD_ENROLL_RULE_CAPABILITIES` | Comma separated capabilities, at most 64. Of the capabilities an agent asks for, only those listed here are granted. |

This rule belongs to the organisation of the first administrator and to that administrator. It is written only once the database has an administrator. Disabled through the API, it stays disabled over later starts. Deleted, it is written again, enabled, by the next start that still has the variables: to keep it off, disable it, or remove the variables before you delete it.

### What holds for every rule

A rule with no owner, because the owner's account was deleted, admits nobody.

A rule is checked against other organisations twice. It is not saved when another organisation already holds the same issuer, tenant claim and tenant value. And at enrolment a token that more than one rule, of any organisation, accepts is refused with the reason `ambiguous_rule`. That holds for two rules of your own organisation too, so give them different issuers, tenant values or claim matches.

## 3. What the agent's environment must provide

| Variable | Meaning |
|----------|---------|
| `AIM_ENROLL_URL` | The enrolment address. |
| `AIM_ENROLL_TOKEN` or `AIM_ENROLL_TOKEN_FILE` | The token text, or the path of a file that holds it. Exactly one of the two. It is never read from an argument, and it may not be over 16 KiB. |
| `AIM_ENROLL_AUDIENCE` | Optional. The audience the proof names. When it is not set the token's `aud` is used, if that is one string. It must equal the server's `WORKLOAD_ENROLL_AUDIENCE`. |

Then, in the agent:

```python
from aim_sdk import secure

agent = secure("report-runner", capabilities=["read:files"])

@agent.perform_action("read:files", resource="reports")
def read_report(name):
    ...
```

`secure()` reads `name`, `display_name`, `description`, `agent_type` and `capabilities` on this path. A warning names any other argument that was given, and any capability the rule did not list.

## 4. The agent's status after enrolment

The server makes the agent with the status `verified`, also in an organisation in strict mode, because the rule is the standing decision of its administrator. The agent belongs to the rule's organisation and owner. The SDK prints a line of this shape:

```
Agent 'report-runner' enrolled by the platform's token: <agent id>, status verified. Its key is in memory only; nothing was saved.
```

A later enrolment with the same token `sub` and the same `name` answers the same agent and replaces its key. It grants no capability the agent does not hold. The record of which rule and `sub` made an agent is kept by the server and cannot be set through the agent create or update routes.

## 5. What is not stored

The key lives in the client that `secure()` returns, in memory. Nothing is written to disk: no file in `~/.aim/` and no sign-in. When the process ends the key is gone. The next process start enrols again, with a new token, and the server replaces the agent's key with the new one. A token enrols once, so the platform must give each start a fresh token; the same token again is refused as `replayed`.

## 6. The limits

- **Issuers the tests exercise.** The tests use only made-up issuers, such as `https://tokens.example.test`, with keys they generate. No test uses a real platform's token. The token must be signed with an RSA or ECDSA algorithm. Whether a given platform's tokens fit a rule is for you to check.
- **A token enrols once, whatever text it is sent in.** The server knows a token by the text its signature covers, which is the same in every spelling of the token that verifies. A second enrolment is refused with the reason `replayed`. A `jti` is not required, and nothing is asked of the platform for this.
- **A refusal** answers `403` with a body of this shape, and says which check failed and nothing about the token:

  ```json
  {"error": "enrolment refused", "reason": "no_rule"}
  ```

  The reasons are `token_invalid`, `no_rule`, `signature`, `audience`, `expired`, `not_yet_valid`, `tenant`, `claims`, `ambiguous_rule`, `proof`, `name_taken`, `agent_not_active` and `replayed`; each is explained in the [API reference](../API.md#post-apiv1workloadenroll). A server with no `WORKLOAD_ENROLL_AUDIENCE` answers `503` with the reason `not_configured`. In Python a `403` raises `AuthenticationError` and any other failure `ConfigurationError`; the message names the reason and says the token was sent once and is not sent again.
- **Other SDKs.** The TypeScript and Java SDKs do not take this path: neither reads `AIM_ENROLL_URL`. Call the route yourself from those languages.
