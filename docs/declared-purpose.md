# Declared purpose of an access request

An agent can say what a call is for when it asks AIM whether it may make it. This page gives the request and record shapes, what the deployment setting keeps, and what a judge of these records would need next.

The purpose is the agent's own statement. AIM does not verify it, compares it with nothing but a credential the same request presents, and makes no decision from it: the answer to a request is the same with and without a purpose.

## Request

Both routes that decide an access request take the same three optional members.

| Member | Type | Rule |
|---|---|---|
| `declaredPurpose` | string | Free text, 1 to 280 characters, not only white space, valid UTF-8, no NUL. |
| `purposeRef` | string | A reference to the task or credential the purpose came from, at most 128 characters. Only with a purpose. |
| `atx` | object | An ATX credential the caller presents. When it carries `declaredPurpose.statement`, the purpose is read from there. |

- `POST /api/v1/agents/:id/authorize`: members of the JSON body, beside `capability`.
- `POST /api/v1/sdk-api/verifications` (and `POST /api/v1/verifications`): members of the JSON body, beside `riskLevel`. They are outside the signed message, so the signature is the one the request has without them.

```json
{
  "capability": "db:read",
  "resource": "customers",
  "declaredPurpose": "Summarise the open tickets of customer 4411 for the weekly report",
  "purposeRef": "task-7f3a"
}
```

A request that breaks a rule is refused with `400` before any agent is read and before any decision, with the member and the rule in the reason and never the text:

```json
{"error": "Invalid declared purpose: declaredPurpose is longer than 280 characters"}
```

When the request presents an `atx` whose `declaredPurpose.statement` is set, that statement is the purpose. A `declaredPurpose` member that differs from it, by even one character, is refused: `Invalid declared purpose: declaredPurpose differs from the declaredPurpose statement of the presented ATX`. These routes do not check the credential's signature, its issuer or its expiry; the statement read from it is kept as the agent's own text, like one sent in the request.

A verification sent as a signed action-request statement (a body with `signedBytes`) has a closed member set and takes none of the three members: such a body is refused as it was before.

The answer carries nothing new. Allow and deny, the status code and every member of the body are what the same request gets without a purpose.

## What is kept, and the setting

`AIM_STORE_DECLARED_PURPOSE` decides whether the purpose is kept. It is off unless set to `true`.

- **Off (the default).** The members are accepted, checked against the rules above and dropped. Every record is written as it is for a request without a purpose.
- **On.** The purpose of a verification is kept with its decision, in the records below, for as long as those records are kept.

Turning the setting on keeps text the agent wrote. The text can hold whatever the agent was told or was working on: a customer's name, a ticket's content, part of a prompt. Treat the stored purpose as you treat the request's `context`, and turn the setting on only where that is acceptable.

| Record | Where | Written by |
|---|---|---|
| Audit entry | `metadata.declaredPurpose`, `metadata.purposeRef`, `metadata.purposeSource` | The verification routes |
| Verification event | The same three metadata members | The verification routes |

`purposeSource` is `request` when the purpose was a member of the request and `credential` when it was read from a presented ATX. `purposeRef` is present only when the request sent one. The audit entry and the verification event of a request that declared no purpose have none of the three members, with the setting on or off. The purpose is stored as it was sent, character for character.

`POST /api/v1/agents/:id/authorize` writes no audit entry and no verification event; its decision is recorded in the `access_attestations` row, which has no column for a purpose. On that route the purpose is checked and, with the setting on or off, not stored.

### The decision row

The row an intent check's answer belongs in is the decision's `access_attestations` row, which already has `intent_class` and `intent_confidence`. The purpose should share that row, in three columns added by the same migration that starts filling the intent columns:

| Column | Holds |
|---|---|
| `declared_purpose` | `TEXT`, `NULL` when none was declared, otherwise 1 to 280 characters |
| `declared_purpose_ref` | `TEXT`, `NULL` when none was sent, at most 128 characters |
| `declared_purpose_source` | `TEXT`, `NULL`, `request` or `credential` |

These columns do not exist yet. The engine's request already carries the validated purpose to the place the row is written, so the migration and one statement are what is left; a new migration also means timing the upgrade again for the release notes.

The audit export (`GET /api/v1/admin/audit-logs/export`, JSON or CSV) includes the audit entry's metadata, and so the purpose of each verification, with the capability, the resource, the request's `context` and the decision. The agent's page in the dashboard shows the purpose on the action's line of the activity timeline, as plain text and marked as the agent's own statement.

The purpose stays inside the deployment. It is left out of the events forwarded to a SIEM, and it is not written to a log line, a trace span, a metric, a webhook or the Registry bridge. The SDKs do not put it in a causal-denial telemetry record.

## SDKs

Each SDK takes the purpose as one optional argument of its verification call; a call without it sends the request it always sent.

| SDK | Argument |
|---|---|
| Python | `declared_purpose=` (and `purpose_ref=`) on `verify_capability(...)` and `@agent.perform_action(...)` |
| TypeScript | `declaredPurpose` (and `purposeRef`) in the options of `client.verifyAction({...})` |
| Java | a seventh argument, `declaredPurpose`, of `verifyCapability(capability, resource, riskLevel, context, jitAccess, timeoutSeconds, declaredPurpose)` |

## What a judge would need next

Nothing reads the stored purpose today. A model that judges whether a call fits the declared task needs more than these records hold. The list below is input for the signed judging protocol's own design; that protocol is not designed here.

1. **The tool call's arguments in a stable form.** The records keep the capability, the resource and, on the verification route, the request's free-form `context`. A judge needs the call's name and arguments under a fixed schema with a canonical encoding, so the same call always yields the same bytes.
2. **A bound and a redaction rule for those arguments**, since they can hold secrets and personal data that a purpose usually does not.
3. **The purpose in the decision row, and one identifier that joins the purpose, the call and the verdict.** The columns above are not added yet, and the attestation row and the audit entry of one verification share no key; the row needs the verification's id (or the audit entry's) so the offline export and the row can be matched.
4. **A purpose the agent cannot quietly change.** The purpose is outside the signed message. To hold an agent to its statement, the purpose (or its digest) has to be inside the bytes the agent signs, or come from a credential whose signature the route checks.
5. **Verification of a presented ATX on these routes** (signature, issuer, expiry, revocation), before `credential` as a source means more than `request`.
6. **A place for the purpose in the signed action-request statement**, whose member set is closed today.
7. **The judge's verdict fields and who signs them**: which columns beside `intent_class` and `intent_confidence` hold the verdict, the model's version and the signing key's id.
8. **A retention period** for stored purposes and arguments, and a way to delete them for one agent.
