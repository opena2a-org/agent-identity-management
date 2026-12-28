# Machine enrolment and the organization's scan policy

A machine that runs tools enrols with an AIM server once, and from then on reads one scan policy that its organization
keeps on the server. This page states the routes, how long an enrolment token lives, and what the server holds about a
machine and what it does not.

Every statement below is taken from the server code and its tests. No tool in this repository calls these routes yet:
the examples show what a tool sends and what the server answers, and were not run from a released tool.

## What the server holds about a machine

A machine record is the record of one installation, not of a person. It holds exactly these fields:

| Field | What it is |
|-------|------------|
| `id` | The identifier the server gave the machine when it enrolled. |
| `organizationId` | The organization of the enrolment token the machine enrolled with. |
| `publicKey` | The Ed25519 public key the machine made, in standard base64. The private key never leaves the machine. |
| `name` | The name the machine gave itself, at most 200 characters. |
| `tools` | The tools and versions the machine reported when it enrolled, as a list of `{"name", "version"}`, at most 50, each name and version at most 100 characters. |
| `firstSeenAt` | When the machine enrolled. |
| `lastSeenAt` | When the machine last read the policy. |
| `state` | `active`, `suspended` or `removed`. |

The record holds no user name, no account and no address of the machine. It holds a host name only if the machine sent
one as its `name`. It does not hold the enrolment token the machine used. No tool name has a meaning to the server: a
scanner, a secrets tool and a browser extension are reported the same way and read the same policy.

## The enrolment token

An administrator mints an enrolment token for their own organization:

```
POST /api/v1/admin/machine-enrollment-tokens
{"maxUses": 25, "expiresInSeconds": 86400}
```

The answer, `201`, carries the token's text once, with its `id`, `maxUses` and `expiresAt`. The text begins
`aim_enroll_`. The server stores the SHA-256 of the text and not the text, so a token that is lost is minted again.

- `maxUses` is how many machines the token admits, from 1 to 10000. Each machine that enrols uses one.
- `expiresInSeconds` is how long the token admits machines, from 60 seconds to 2592000 seconds (30 days). Both fields
  are required.
- A machine that is refused uses up nothing.

## A machine enrols

```
POST /api/v1/machines/enroll
{
  "token": "aim_enroll_...",
  "publicKey": "<standard base64 of the 32 bytes of an Ed25519 public key>",
  "name": "build-box-7",
  "tools": [{"name": "scanner", "version": "0.9.1"}],
  "timestamp": 1796115600,
  "signature": "<standard base64 of the Ed25519 signature>"
}
```

The route takes no sign-in: the evidence is the token and the proof of the key. `timestamp` is the Unix time in seconds
at which the machine signed, and must be within five minutes of the server's clock. `signature` is the signature, by
the private key of `publicKey`, of this text, where `tokenHash` is the SHA-256 of the token's text in lowercase hex and
`publicKey` is the string sent in the body:

```
"aim-machine-enroll-v1\n" + tokenHash + "\n" + publicKey + "\n" + timestamp
```

The answer, `201`, is the machine record above, in state `active`. The machine keeps `id` and `organizationId`.

A refusal carries `error`, a line the tool can print, and `reason`, a fixed word the tool can branch on:

| Status | `reason` | When |
|--------|----------|------|
| `400` | `invalid_request` | The body is not the shape above, names a field the route does not know, or carries a key that is not an Ed25519 public key. |
| `401` | `token_unknown` | The server holds no token with this text. |
| `401` | `token_expired` | The token's time has passed. |
| `401` | `token_used_up` | The token has admitted as many machines as it allows. |
| `401` | `bad_proof` | The signature is not the key's signature of the text above, or the signed time is outside the five minutes. |
| `409` | `key_already_enrolled` | A machine already holds this key. A machine enrols once; one that was removed enrols again with a new key. |

## An enrolled machine reads the policy

```
GET /api/v1/machines/policy
X-AIM-Organization-ID: <organizationId>
X-AIM-Machine-ID: <id>
X-AIM-Machine-Timestamp: 1796115660
X-AIM-Machine-Signature: <standard base64 of the Ed25519 signature>
```

The signature is by the machine's private key, of this text, with the two identifiers as they are sent and the time
within five minutes of the server's clock:

```
"aim-machine-policy-v1\n" + organizationId + "\n" + machineId + "\n" + timestamp
```

The answer, `200`, is the organization's scan policy as one document:

```json
{
  "organizationId": "5d0c7c3e-6a51-4d1f-9a43-0d3a3a7b8f10",
  "version": 3,
  "hash": "sha256:...",
  "policy": {
    "ignores": [{"path": "testdata/**"}],
    "thresholds": {"failOn": "high"},
    "waivers": [{"finding": "CVE-2026-0001", "until": "2027-01-31"}]
  },
  "updatedAt": "2026-12-01T09:00:00Z"
}
```

- `version` goes up by one each time an administrator writes the policy.
- `hash` is `sha256:` and the hex SHA-256 of the policy document as the server stores it: compact JSON, the three parts
  in the order `ignores`, `thresholds`, `waivers`, and the keys of every object inside them sorted. A tool keeps the
  hash and compares it with the next one to see whether the policy changed.
- An organization that has written no policy is answered `200` with `version` `0`, `updatedAt` `null` and the empty
  policy `{"ignores":[],"thresholds":{},"waivers":[]}`. It is not an error.

A machine reads the policy of the organization it enrolled in and no other. The refusals:

| Status | `reason` | When |
|--------|----------|------|
| `400` | `invalid_request` | One of the four headers is missing or is not what it should be. |
| `401` | `bad_proof` | The machine is not known in the organization it names, or the signature or the signed time does not verify. The answer is the same in each case, and the same for a machine of another organization. |
| `403` | `machine_suspended` | An administrator suspended the machine. `error` reads `this machine is suspended by an administrator of its organization`. |
| `403` | `machine_removed` | An administrator removed the machine. |

`machine_suspended` and `machine_removed` are answered only to a request whose signature verifies, so only the holder
of the machine's key learns its state. A signed request can be sent again within its five minutes; it reads the same
policy and changes nothing but `lastSeenAt`.

`POST /api/v1/machines/enroll` carries the server's strict rate limit, as its other routes that take a credential with
no sign-in do. `GET /api/v1/machines/policy` carries the server's general rate limit.

## What an administrator does

Each route below acts on the caller's own organization and refuses every role below administrator with `403`.

| Route | What it does |
|-------|--------------|
| `POST /api/v1/admin/machine-enrollment-tokens` | Mints an enrolment token, as above. |
| `GET /api/v1/admin/machines` | Lists the organization's machines, the oldest first, as `{"machines": [...], "total": 2}`. |
| `PUT /api/v1/admin/machines/{id}/state` | With `{"state": "suspended"}`, `{"state": "active"}` or `{"state": "removed"}`, changes a machine's state and answers the machine. A removed machine stays removed, and the route answers `404` for it and for a machine of another organization. |
| `GET /api/v1/admin/scan-policy` | Reads the organization's policy, in the same form a machine reads it. |
| `PUT /api/v1/admin/scan-policy` | Writes the policy. The body is the policy document: an object with `ignores` (a list of objects), `waivers` (a list of objects) and `thresholds` (an object). A part left out is empty, any other field is refused by name, and the document holds at most 262144 bytes. |

What an ignore, a waiver or a threshold says is for the tools to read; the server keeps the three parts as they are
written and does not interpret them.

Minting a token, changing a machine's state and writing the policy each write one row to the audit log, with the
administrator as its user. The row of a mint holds the token's `maxUses` and `expiresAt` and not its text.

## Suspending and removing

A suspended or removed machine's next policy read is refused with `403` and the reason above. A suspended machine reads
again once an administrator makes it `active`. Removing is final. Deleting an organization deletes its machines, its
enrolment tokens and its policy.
