# Use Case: Enrol a Machine and Serve It the Organisation's Scan Policy

**Audience:** Administrators of an AIM server, and authors of a tool that enrols with one
**Prerequisites:** A running AIM server and an administrator's sign-in

## Problem

A machine already runs tools: a scanner, a secrets tool, a browser extension. Your organisation wants each of those installations to read one scan policy from its AIM server, and wants to be able to cut one installation off.

This page states what the server does: the routes, how long an enrolment token lives, and what the machine record holds and does not hold. Every statement is taken from the server code and its tests. The examples were not run by a released tool: no command-line tool calls these routes yet, and the bodies below are the ones the server's tests send.

## 1. The routes

A machine calls two routes. Neither takes an `Authorization` header: the evidence is the enrolment token, and then the machine's own key.

| Route | What it does |
|-------|--------------|
| `POST /api/v1/machines/enroll` | Admits a machine by an enrolment token and a proof of its key, and answers `201` with the machine record. Counted per client IP address, 10 requests a minute. |
| `POST /api/v1/machines/scan-policy` | Answers the scan policy of the machine's own organisation to a machine that proves its key. Counted per client IP address, 100 requests a minute. |

An administrator calls the rest. They require the admin role: any other role is answered `403`. Each acts on the organisation in the caller's token and no other; no body names an organisation.

| Route | What it does |
|-------|--------------|
| `POST /api/v1/admin/machine-enrollment-tokens` | Mints an enrolment token and answers `201` with it. |
| `GET /api/v1/admin/machines` | Lists the organisation's machines in any state, the oldest first, as `{"machines": [...], "total": 2}`. |
| `POST /api/v1/admin/machines/{id}/suspend` | Suspends a machine and answers `200` with it. |
| `POST /api/v1/admin/machines/{id}/resume` | Makes a suspended machine active again and answers `200` with it. |
| `DELETE /api/v1/admin/machines/{id}` | Removes a machine and answers `200` with it. The row stays, in the state `removed`. |
| `GET /api/v1/admin/scan-policy` | Answers the organisation's scan policy, the same document a machine reads. |
| `PUT /api/v1/admin/scan-policy` | Replaces the organisation's scan policy and answers the new document. |

A machine of another organisation is answered `404` on the three routes that take an `{id}`, as one that does not exist. Minting a token, each change of a machine's state and each change of the policy writes one audit row with the administrator as its user; no row holds a token or a key.

## 2. The enrolment token and its life

```http
POST /api/v1/admin/machine-enrollment-tokens
{"maxUses": 25, "expiresInSeconds": 86400}
```

```json
{
  "id": "5f0c1f0e-3b0a-4f43-9d6c-6a8f1f6f2a10",
  "organizationId": "2d1f6f43-7d36-4c8e-8a58-0b4f6c0f8e11",
  "token": "aim_me_...",
  "maxUses": 25,
  "expiresAt": "2026-12-28T19:00:00Z"
}
```

- The token starts with `aim_me_`, followed by 32 random bytes in unpadded base64url. It belongs to the organisation of the administrator who minted it.
- It is multi-use: `maxUses` is from 1 to 10000. Each enrolment the server accepts spends one use, also when the same machine enrols again. A refused enrolment spends none.
- It is time-boxed: `expiresInSeconds` is from 60 to 2592000 (30 days). Both fields are required; there is no default.
- The token text is in this one answer and nowhere else. The server stores its SHA-256 and cannot show the token again.
- This change adds no route that lists or revokes a token. A token stops admitting machines when its uses are spent or its time has passed.

## 3. Enrolling

The machine makes an Ed25519 key pair and keeps the private key. It sends:

```http
POST /api/v1/machines/enroll
{
  "token": "aim_me_...",
  "publicKey": "<standard base64 of the 32-byte public key>",
  "proof": "<standard base64 of the signature>",
  "name": "build runner 7",
  "tools": [{"name": "scanner", "version": "1.4.0"}, {"name": "browser-extension", "version": "0.3.1"}]
}
```

`proof` is the Ed25519 signature, by the new key, of these three lines joined by a line feed, with no line feed at the end:

```
aim-machine-enroll-v1
<token>
<publicKey, as sent>
```

- `name` is 1 to 128 characters with no control character. The machine chooses it; the server never fills it in.
- `tools` is optional and holds at most 64 entries. A tool name is 1 to 64 letters, digits and `. _ @ / + -`, and is named once; a version is at most 64 characters. The server knows no tool by name: any tool reports itself the same way.
- A field the body may not carry is refused by name with `400`.

The answer is the machine record (section 5). The organisation is the token's. The same key enrolling again in the same organisation is the same machine: its name, tools and last-seen time are replaced, and its id and first-seen time stay.

## 4. Reading the scan policy

```http
POST /api/v1/machines/scan-policy
{
  "organizationId": "<organizationId of the machine record>",
  "machineId": "<id of the machine record>",
  "timestamp": "2026-12-27T19:00:00Z",
  "signature": "<standard base64 of the signature>"
}
```

`signature` is the Ed25519 signature, by the machine's key, of these four lines joined by a line feed, with no line feed at the end:

```
aim-machine-scan-policy-v1
<organizationId>
<machineId>
<timestamp, as sent>
```

`timestamp` is RFC 3339 and must be within 5 minutes of the server's clock, either way.

```json
{
  "organizationId": "2d1f6f43-7d36-4c8e-8a58-0b4f6c0f8e11",
  "version": 3,
  "hash": "sha256:<64 hex characters>",
  "ignores": [{"path": "vendor/**"}],
  "waivers": [{"rule": "SEC-12", "until": "2027-03-01"}],
  "thresholds": {"failOn": "high"},
  "updatedAt": "2026-12-27T18:40:00Z"
}
```

- The policy is one document for the organisation. `ignores` and `waivers` are JSON arrays and `thresholds` is a JSON object. The server stores what an administrator puts in them and does not interpret it; together they hold at most 256 KiB.
- `version` grows by one each time an administrator replaces the policy. The first is 1.
- `hash` is `sha256:` and the SHA-256 of the JSON object `{"ignores":...,"thresholds":...,"version":...,"waivers":...}` written with the keys of every object sorted and no space between tokens. It changes when the content or the version changes.
- An organisation that has set no policy answers `200` with the empty policy, not an error: `version` 0, `ignores` `[]`, `waivers` `[]`, `thresholds` `{}`, `updatedAt` `null`, and its own `hash`.
- A machine reads the policy of the organisation it enrolled with and no other. A request that names another organisation is refused, whatever it signed.
- Each read the server answers sets the machine's last-seen time.

An administrator replaces the policy with `PUT /api/v1/admin/scan-policy` and a body of `ignores`, `waivers` and `thresholds`; a part left out is empty.

## 5. What the machine record holds, and what it does not

| Field | What it is |
|-------|------------|
| `id` | The id the server gave the machine. |
| `organizationId` | The organisation it enrolled with. |
| `publicKey` | The public key the machine made. |
| `name` | The name the machine gave. |
| `tools` | The tools and versions the machine reported, as `[{"name", "version"}]`. |
| `firstSeenAt` | When it first enrolled. |
| `lastSeenAt` | When it last enrolled or read the policy. |
| `state` | `active`, `suspended` or `removed`. |

That is the whole record. It is a record of an installation, not of a person. It holds no user name, no email, no account id, no host name, no IP address, no operating-system detail and no path. A host name is stored only if the machine chose to send it as its `name`. Enrolment and the policy read write no audit row and add no field to any other record.

## 6. Refusals

A refusal answers `{"error": "machine request refused", "reason": "<code>", "message": "<a sentence the tool can print>"}`.

| `reason` | Status | When |
|----------|--------|------|
| `token_unknown` | `403` | The server never minted this token. |
| `token_expired` | `403` | The token's time has passed. |
| `token_used_up` | `403` | Every use of the token is spent. |
| `bad_key_proof` | `403` | The proof or signature is not the key's signature of the message above. |
| `stale_timestamp` | `403` | The timestamp is not RFC 3339 or is more than 5 minutes from the server's clock. |
| `machine_unknown` | `403` | No machine has this id. |
| `wrong_organization` | `403` | The machine named an organisation other than its own. |
| `machine_suspended` | `403` | An administrator suspended the machine. Its next policy read, and an enrolment with its key, fail until it is resumed. |
| `machine_removed` | `403` | An administrator removed the machine. This is final: the same key is refused at the read and at enrolment, and the installation enrols again with a new key. |
| `invalid_public_key`, `invalid_name`, `invalid_tools` | `400` | The enrolment says something the record cannot hold. |
| `invalid_token_request`, `invalid_policy` | `400` | An administrator's mint or policy is out of the bounds above. |
| `invalid_state_change` | `409` | An administrator tried to resume a removed machine. |
