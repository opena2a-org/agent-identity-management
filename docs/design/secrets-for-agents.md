# Secrets for agents: one step to give the use of a secret, and the agent never holds the value: Design Note

**Status:** Draft for the maintainers' decision. This note changes no code. Section 1 says what exists today. Every other section is a proposal, and nothing in it is built unless section 1 says so.
**Date:** 2026-12-28
**Audience:** the maintainers, and whoever builds a row of the table in section 9.

---

## The problem

Three pieces exist. They are not joined.

- This server has a secrets API. Its resolve route answers an agent with the credential, encrypted to the agent's key. The agent's own process then holds the value.
- The authorization specification has a broker profile. Its rule is that an agent's reasoning context holds only a grant reference of the form `grant://name`. A broker resolves the reference. It makes the call itself, or it gets a short-lived credential by assuming a role or by a token exchange.
- A broker exists as a separate program in another repository. It is a local process. An agent can point its API base address at it. It can ask this server whether it knows the agent before it serves a grant.

A developer who wants an agent to use a secret has to learn all three. This note joins them on paper. A developer gives an agent the use of a secret in one step. The agent's code names the secret by a grant name, in one line. The value never enters the agent's process.

Five words are used with one meaning each:

- A **connection** is one thing an agent can be given the use of: a name, a destination, and how a credential for it is had (a stored value, a role, or a token exchange).
- A **grant** gives one agent the use of one connection: who, what, until when, and whether a person is asked.
- A **template** is a ready-made least scope for a grant.
- The **broker** is the process that resolves a grant and makes the call.
- A **use** is one call made under a grant.

## 1. Today, as read

### 1.1 What was read

In this repository, at commit `d88383382eafcd32ec79dc4f6af19c792115ecaa`:

- `apps/backend/internal/interfaces/http/handlers/secrets_handler.go`, `apps/backend/internal/application/secrets_service.go`, the four files of `apps/backend/internal/domain/secrets` and the seven backends under `apps/backend/internal/infrastructure/secrets`;
- the tables the namespaces and the secrets audit entries are kept in, in `apps/backend/migrations/087_create_aim_secrets.sql`, and the two files that write to them, `apps/backend/internal/infrastructure/repository/secret_namespace_repository.go` and `apps/backend/internal/infrastructure/repository/secret_audit_repository.go`;
- where the routes and the backends are set up, in `apps/backend/cmd/server/main.go`;
- the agent route the broker calls, in `apps/backend/internal/interfaces/http/handlers/agent_handler.go`;
- the secrets and grant code of the SDKs under `sdk/python`, `sdk/typescript` and `sdk/java`;
- [trust.md](trust.md), for the answer this note joins a grant to.

In two other repositories, as text, on 2026-12-28, from the main branch of each:

- `opena2a-standards/agent-authorization-protocol`: the page AAP-BROKER-PROFILE.md. Its version line reads 0.5.0-draft plus unreleased changes.
- `opena2a-org/secretless-ai`: the pages run-broker.md, broker-proxy.md and broker-aim-grants.md among its use-case pages, and the folder `src/broker` at commit `270aa8e610f29e8769c2ae3ecae5e0a2b940e8d9`. The folder holds 94 files. Its 38 source files were read, each whole. The other 56 were listed and not read: 48 test files, two of which only support tests, and 8 files of test data and stand-in answers with the notes on them.

Where this note says what the broker does, it repeats those pages or a source file, and each row names which. Nothing was run for this note. No broker was started and no route was called.

### 1.2 The server's secrets routes

Every route is rate limited. A user is a person signed in to this server. A user reaches only the agents of the user's own organisation: any other id answers 404.

| route | who can call it | what the caller receives | what is recorded | file |
| --- | --- | --- | --- | --- |
| `POST /api/v1/secrets/resolve` | An agent. The route takes agent authentication only: an agent trust credential, or a signature with the agent's registered key. | The credential of one namespace, encrypted to the agent's registered key: `encryptedBlob`, `ephemeralPubKey`, `encryptionAlg`. A signed request is answered once. | A secrets audit entry. It holds the namespace, the agent, the operation, the result, the reason of a denial and the id of the trust credential. | `apps/backend/internal/application/secrets_service.go` |
| `POST /api/v1/secrets/namespaces` | A user with the role member, manager or admin. | The new namespace record. No value. | One entry in the organisation's audit log: create, `secret_namespace`, the namespace, the user, the name of the backend. | `apps/backend/internal/interfaces/http/handlers/secrets_handler.go` |
| `GET /api/v1/secrets/namespaces` | A user of any role. | The namespace records of one agent. No value. | Nothing. | `apps/backend/internal/interfaces/http/handlers/secrets_handler.go` |
| `GET /api/v1/secrets/namespaces/:id` | A user of any role. | One namespace record. No value. | Nothing. | `apps/backend/internal/interfaces/http/handlers/secrets_handler.go` |
| `DELETE /api/v1/secrets/namespaces/:id` | A user with the role member, manager or admin. | A message. The namespace is deleted, and its credential where the store lets the server delete it. | One entry in the organisation's audit log: delete, `secret_namespace`. | `apps/backend/internal/interfaces/http/handlers/secrets_handler.go` |
| `POST /api/v1/secrets/namespaces/:id/credentials` | A user with the role member, manager or admin. | A message. No value. | One entry in the organisation's audit log: create, `secret_credential`. Its metadata names the backend and nothing of the credential. | `apps/backend/internal/interfaces/http/handlers/secrets_handler.go` |
| `POST /api/v1/secrets/namespaces/:id/rotate` | A user with the role member, manager or admin, whose session is not revoked. | A message. A new version is kept. It returns no value. | One entry in the organisation's audit log: update, `secret_credential`. A rotation refused for a revoked session is recorded too. | `apps/backend/internal/interfaces/http/handlers/secrets_handler.go` |
| `GET /api/v1/secrets/audit` | A user of any role. | The secrets audit entries of one agent, filtered by `since`, `limit` and `offset`. | Nothing. | `apps/backend/internal/interfaces/http/handlers/secrets_handler.go` |

The fourth column names the kind of record a call writes, and what such a record holds. It says no more about a record than that.

Before it reads the store, the resolve route checks the signature over the namespace, the operation and a nonce, the registered key, the nonce's time and its single use, the trust credential when one is sent, the namespace the request names with the checks against its record, and the capability `secrets:resolve`, read from the trust credential or from the server's own table. The blob is then encrypted to the agent's registered key, and the raw bytes are overwritten with zeros.

What the agent's process does next is in the SDKs. The resolve call of the TypeScript SDK and of the Python SDK decrypts the answer with the agent's private key and hands the credential's bytes to the caller. So the agent's process holds the value.

A namespace record holds the agent, a name, the backend, a list of operations, a list of URL patterns, a status and who created it. It has no end date. It has no field that says a person is asked (`apps/backend/internal/domain/secrets/types.go`).

The web application names no secrets route: no file under `apps/web` holds the path of one. Today a person reads the secrets audit through its route only.

### 1.3 The stores

| backend type | where the blob is kept | turned on by | what the server may do | file |
| --- | --- | --- | --- | --- |
| `aim_native` | The server's own database, in the table `secret_credentials`. | Always on. | Store, rotate, delete. | `apps/backend/internal/infrastructure/secrets/aim_native.go` |
| `hashicorp_vault` | HashiCorp Vault, KV version 2. | `VAULT_ADDR` | Store, rotate, delete. | `apps/backend/internal/infrastructure/secrets/hashicorp_vault.go` |
| `aws_kms` | AWS Secrets Manager. | `AWS_SECRETS_REGION` | Store, rotate, delete. | `apps/backend/internal/infrastructure/secrets/aws_secrets.go` |
| `azure_keyvault` | Azure Key Vault. | `AZURE_KEYVAULT_URL` | Store, rotate, delete. | `apps/backend/internal/infrastructure/secrets/azure_key_vault.go` |
| `gcp_secret_manager` | GCP Secret Manager. | `GCP_SECRETS_PROJECT` | Store, rotate, delete. | `apps/backend/internal/infrastructure/secrets/gcp_secret.go` |
| `1password` | 1Password, through its Connect server. | `OP_CONNECT_HOST` | Store, rotate, delete. | `apps/backend/internal/infrastructure/secrets/onepassword.go` |
| `cyberark_ccp` | CyberArk, read through the Central Credential Provider. | `CYBERARK_CCP_URL` | Read only. The server reads the account and never writes to it. | `apps/backend/internal/infrastructure/secrets/cyberark_ccp.go` |

Every backend has the same interface: store, retrieve, rotate and delete (`apps/backend/internal/domain/secrets/backend.go`). Retrieve hands the blob to the server's process. So a value in the customer's store passes through this server on its way to the agent.

Each backend names the item after the namespace's id. None takes a name the customer chose. A secret that already lies in the customer's store under its own name cannot be pointed at. For CyberArk the customer creates the account under the name the server expects.

The stores are set once for the whole server, from its environment.

### 1.4 The SDKs

| SDK | resolve: the value reaches the agent's process | a grant line | file |
| --- | --- | --- | --- |
| Python | Yes. | Yes, marked provisional. `perform_action` takes `grant="grant://name"`. The wrapped function gets a session. Its `request` sends a method and a path to the broker and returns the result. | `sdk/python/aim_sdk/secrets.py`, `sdk/python/aim_sdk/grant_client.py`, `sdk/python/aim_sdk/client.py` |
| TypeScript | Yes. | None. | `sdk/typescript/src/secrets/SecretsClient.ts` |
| Java | None. No file of the Java SDK's sources names a secrets route. | None. | `sdk/java/src/main/java/org/opena2a/aim/client/AIMClient.java` |

The Python grant line finds the broker at a Unix socket under the user's home folder. It reads the broker's bearer token from a file beside the socket. It sends the agent's signed credential from a member of the client named `atx`. No file of the package sets that member: the caller has to.

The grant client's own note says that on 2026-08-19 a stock broker answered 404 on its `/grant` route, so every call through the grant line failed. The note points to an issue in the specification's repository for the present state. That issue was not read for this note. As read in the broker's source, `/grant` answers 404 on a broker that loaded no grant file.

### 1.5 The broker and its profile

The files and pages in this table are in the broker's repository.

| what the broker does | what it asks of this server | file or page |
| --- | --- | --- |
| It is a local process. It listens on a loopback port and on a Unix socket open to the same user only. Every caller sends a bearer token. The broker writes a new token to a file at each start. | Nothing. | run-broker.md, `src/broker/server.ts` |
| Its `/resolve` route hands the value of a named credential to the caller, when a policy rule allows it. The value comes from the broker's own store, or from the broker's environment. The route is off until a policy file is loaded. | When it was started with this server's address: the agent lookup below, for each call. A rule that sets a minimum trust score or a required capability does not allow with no answer. | run-broker.md, `src/broker/server.ts`, `src/broker/policy.ts`, `src/broker/resolver.ts` |
| Its `/grant` route takes the agent's id, its signed credential, a grant reference and an operation. The broker verifies the credential. It exchanges a signed assertion for a short-lived token at an identity provider. It makes the call itself and returns only the status and the body. The token stays in the broker. The route is off until a grant file is loaded. | When it was started with this server's address: the agent lookup, before the policy is read. The grant goes on only when the server knows the agent and reports it as verified. | run-broker.md, broker-aim-grants.md, `src/broker/grant-resolver.ts`, `src/broker/worker.ts` |
| Its proxy route, `/g/<grant>/<path>`, lets the agent's API client keep its calls. Only the base address changes. It serves one agent for each broker: the one whose credential file is named at start. It forwards JSON bodies only. No header the agent sends reaches the API. | The same as a grant. | broker-proxy.md, `src/broker/proxy.ts` |
| The agent lookup is `GET /api/v1/agents/:id` on this server, with a bearer token and the agent's id in the path. The broker reads four members of the answer: `agentId`, `trustScore`, `capabilities` and `verified`. A 404 is an unknown agent. Any other answer without a readable body counts as no answer. A found agent is kept for a short time and then asked for again. | That route, and `/health` once at start. | `src/broker/aim-client.ts` |
| Every denial of a grant is the same 403 with one word. The reason is a code in the broker's own audit log. | Nothing. | run-broker.md, `src/broker/grant-resolver.ts` |
| The audit log is a file on the broker's machine, with one line for each event. Each line is signed and holds the hash of the line before it. A grant record holds the agent, the grant, the result and a reason code. It holds no value and no token. | Nothing. As read, the broker's daemon sends no record to this server. | run-broker.md, `src/broker/audit.ts`, `src/broker/daemon.ts` |
| The broker can write each decision a second time, as one line of a second file that the operator names. It is off until a file is named. The line holds the decision, a reason code and, where the grant file names them, the grant and the operator's name for the API. It holds no agent id and no value. | Nothing. As read, the line is sent nowhere. | `src/broker/decision-events.ts` |
| The broker's package also has a class for a program that builds on it. The class writes a record for each event in a credential's life to the same log. When the program gives it an address, it posts each record there. The source calls that address this server's audit endpoint and names no route. | Whatever route the program names. As read, no other source file of `src/broker` builds the class. | `src/broker/events.ts` |
| A grant comes from a grant file. A person writes the file by hand. The broker's `connect` command adds one provider and one binding to a file that exists, and creates none. The broker reads the file once, at start, and is restarted after any change. | Nothing. | run-broker.md, `src/broker/connect.ts`, `src/broker/grant-config.ts` |

The profile's rules that this note leans on, as read:

- An agent's reasoning context may hold only a grant reference. It may not hold a secret value, a temporary credential, an address, a product name, or any sign of how the reference is resolved.
- A grant reference is `grant://` followed by a name of unreserved characters. The name carries no structure.
- A broker has three ways to get a credential: retrieve a stored value, assume a role, or exchange a token. The broker's page says that exchange is the only one of the three with a provider in its version. Its source says the same (`src/broker/cpi/index.ts`).
- A broker denies by default. A denial reveals nothing. Every decision is written to a signed audit log that holds no credential value.
- Where a value or a token must exist, it is confined to a worker apart from the agent's process.
- A broker binds each request to its presenter: by the operating system's word for who is at a local socket, or by a signature on an HTTP request.
- The profile defines a broker as a local process that the operator controls.
- The profile lists parts its reference broker may not have yet. It says the broker's own repository records which exist.

### 1.6 Where the pieces do not join

Each point is a reading of two texts side by side. None was tried against a running broker and server.

1. The broker reads `agentId` and `verified` from the agent lookup. The answer this server builds for that route has `id` and `verifiedAt`, and neither of those two members. The broker's file says that a body with no `agentId` counts as no answer. Its page says that a grant is refused when there is no answer.
2. The route reads the id in its path as a UUID and answers 400 to anything else. The broker's page says it looks up the id from the verified credential, and the broker's examples write that id as a DID.
3. A grant given on this server reaches no broker. The broker reads grants from its own file. As read, no source file of `src/broker` asks this server for a grant or for a namespace.
4. A value kept through the server's secrets API can be had only through the resolve route, which hands it to the agent. The broker's grant path reads no value from this server.
5. A use made through a broker is recorded on the broker's machine. As read, the broker's daemon sends no record to this server. The server's secrets audit has entries for resolve and for nothing else.
6. The Python grant line does not obtain the agent's credential itself. The TypeScript and Java SDKs have no grant line.

## 2. The rule

**The value never enters the agent's process where a broker can do the work.**

The agent's code and its reasoning context hold a grant name. The broker holds the value, or a short-lived credential, for as long as one call needs it. The agent receives the result.

A broker can do the work when the secret is used to make a call that the broker can make for the agent. As read, that is an HTTP call with a JSON body. A broker cannot yet do the work when the secret is used in another way: a database driver that speaks its own protocol, a file opened on the agent's machine, a streamed or a binary body. For those uses the rule does not hold yet. The developer is told so in plain words, and question 14 of section 10 lists them.

Which routes of today meet the rule:

| route | where | meets the rule | class, when it does not |
| --- | --- | --- | --- |
| `POST /api/v1/secrets/resolve`, called by the agent that uses the value | this server | No. | The value is handed to the process that the rule keeps it from. |
| The store and rotate routes | this server | Yes. A value goes in and none comes out. | |
| The namespace routes and the audit route | this server | Yes. They carry no value. | |
| `/resolve` | the broker | No. | The same class: the value is handed to the caller. |
| `/grant` and the proxy route | the broker | Yes. The agent receives the result only. | |

The reading for this note also met behaviours of six more classes in today's code. A design that builds on that code must not carry them over:

- a restriction that is recorded and is not applied when a request is decided;
- a limit that, left empty, reads as no limit;
- a use that is answered although its record may not have been written;
- an attempt that leaves no record;
- a record that does not outlive the thing it is about;
- a stored value that is protected only as far as its sender protected it.

This note names the class and stops there. No line of the code stands beside a class, and no value and no step is written. No class is tied to a route, a role, a record or a file, in this section or in any other. A way to use one of them is a security matter. It is handled in private, as the [security policy](../../SECURITY.md) describes, and it is not put in this note, in an issue or in a pull request. Section 1 says what each route and each store does, and what a record holds. It does not say where a class was met. The build order names the files a row changes, without a line, because a row cannot be built otherwise. The design answers each class with a rule for what it adds (section 5.5). Mending the code of today is separate work that does not wait for this design.

## 3. Where the broker runs

The broker can run in three places. The rule holds against a different reader in each.

| place | what the developer does | what it costs | what the rule holds against |
| --- | --- | --- | --- |
| Beside the agent, on the developer's machine | Starts the broker once. Today that is `npx secretless-ai broker start`. Proposed: the same command also pairs the broker with this server, for a developer who is signed in. | One more process to keep running. The broker and the agent run as the same user, so the operating system does not keep the broker apart from the agent's own code. | The agent's reasoning context, and whatever leaks through it. Not the agent's own code. This place is for development, with development credentials. |
| Beside the agent, in production | Adds the broker to the deployment once, as a second container or under a second system user. Gives it an identity to this server and, where the customer's store is used, to that store. | One more workload to run, watch and update for each agent or host. One signing key to keep and rotate. As read, the proxy route serves one agent for each broker. | The agent's reasoning context and the agent's code. The broker's files and memory are out of the agent's reach. |
| Run for the customer, as a service | Runs nothing. Sets one address. | The value, or a short-lived credential, exists for the length of a call in a process the customer does not run. The customer has to trust the service with the use of the secret, and the customer's store has to admit it. Each call gains a network hop and a new thing that can be down. The token file and the socket of a local broker do not apply, so each request carries a signature. | The agent's reasoning context and the agent's code. Not the party that runs the service. |

The profile defines a broker as local and run by the operator. The third place is outside the profile as it is written. Whether it is offered is question 1 of section 10.

### Why the broker is not inside the SDK

Whatever is in the agent's process, the agent's code can read. An SDK is part of the agent's process. A value the SDK has decrypted is a variable. Any line of the agent can read it, log it or send it, and it can reach the model as text. Today's resolve path shows this: the SDK decrypts the answer, and from that line on the value is the agent's.

So the SDK holds no value and no credential for the destination. It is a thin client that finds the broker. It sends the agent's credential, a grant name and an operation. It returns the result.

The SDK looks for the broker in this order:

1. the address the developer set;
2. the local socket in its default place, which is what the Python SDK does today;
3. the address this server names for the agent's organisation, when a broker is run as a service.

When none is found, the grant line fails with one line that says no broker was found and how to start one. It never falls back to resolve.

## 4. The developer's path

### 4.1 Today

To give an agent a grant through the broker today, the broker's pages ask for six steps:

1. Write a grant file by hand: the trusted issuers and their keys, the broker's own issuer name, an identity provider, and a binding for each grant.
2. Start the broker once so that it makes its signing key. Register the public half with each identity provider.
3. Save the agent's signed credential in a file that only the developer can read.
4. Start the broker with the grant file and the credential file.
5. Set the agent's API base address and its token to the broker's. Or call through the Python grant line.
6. To have this server asked, start the broker with the server's address and a token.

As read in the broker's source, three commands help with these steps. One adds a provider and a binding to a grant file that exists. One tests a provider against its real answers. One runs a grant end to end against stand-ins on the same machine. The steps stay six: the rest of the grant file is still written by hand, and the broker is restarted after each change.

A secret kept on this server is a seventh path beside these: a namespace, a stored blob and a capability. The broker reads none of them.

### 4.2 Proposed

| step | who | how often | what happens |
| --- | --- | --- | --- |
| Add a connection | A manager or an admin | Once for each connection | The person names it, gives its destination and says how a credential is had: by reference to an item in the customer's store, by a role, by a token exchange, or by a value that this server keeps. |
| Run a broker | The developer, or whoever deploys | Once for each place an agent runs. Never, when the broker is run as a service. | Section 3. |
| **Give the grant** | The developer | **Once for each agent and connection** | During registration or after, the developer chooses what the agent needs from the list of connections. The least scope is proposed from a template. The developer confirms it in the same step. The step ends by showing one line of code, and one setting for code that cannot be changed. |
| **Use it** | The developer | **One line** | The agent's code names the grant. |

The count is one step and one line for each agent. Two things are done once and are counted apart: a connection exists, and a broker runs. Leaving them out of the count would make it shorter and would not be honest. On a new machine, the first agent takes three steps and one line.

### 4.3 The one line, for each SDK

The examples use a connection named `orders-db`.

Python. This line exists today and is marked provisional (section 1.4). The first line is the one line. The other two show the use.

```python
@agent.perform_action(capability="orders:read", grant="grant://orders-db")
def recent_orders(customer_id, grant):
    return grant.request("GET", "/orders", query={"customer": customer_id})
```

TypeScript. Proposed. The TypeScript SDK has no grant client today. Row 14 of the build order adds it and may change the name.

```typescript
const orders = client.grant('grant://orders-db');
```

Java. Proposed. The Java SDK has no grant client today. Row 15 of the build order adds it and may change the name.

```java
GrantSession orders = agent.grant("grant://orders-db");
```

In all three, the object the line gives takes a method and a path, and returns the result. It has no member that holds a value, a token or an address.

### 4.4 The one setting

Some agents call an API through a client whose code the developer cannot change. For those, one setting is shown in place of the line: the client's base address.

```text
<the broker's address>/g/orders-db
```

As read, the client then also sends the broker's token where it would send the API's key. As read, this route carries JSON only and serves one agent for each broker. Question 14 of section 10 lists what it cannot carry.

### 4.5 How the code names a secret

By grant name only: `grant://` and the name of the connection. The code never names a store, an item in a store, an address, a product or a mode. It never holds a value. Whether `grant://orders-db` stands for a stored value, a role or a token exchange is known to the broker and to the person who added the connection.

## 5. Roles and policies

This section is a proposal. The last column of the first table says what exists today.

### 5.1 What a grant is

| part | what it holds | the nearest thing today |
| --- | --- | --- |
| Who | One agent, by its id on this server. | The agent of a namespace. |
| What | One connection. The actions allowed on it: for an HTTP API, the methods and, where wanted, the starts of paths. The destinations: the connection's own, or fewer. A grant can narrow a connection and cannot widen it. | A namespace, by its name and its backend. |
| Until when | An end time. It is required. There is no grant without an end. | Nothing. A namespace has no end date. |
| Whether a person is asked | Never, always, or for the actions that are named. | Nothing on a namespace. The Python SDK has a flag on an action that waits for an administrator's approval (`jit_access` in `sdk/python/aim_sdk/client.py`). |

### 5.2 Templates first

A developer meets a template, not a policy language. A template fills the four parts with the least scope for one kind of use. The developer confirms it. The names and the numbers below are proposals (section 10, question 6).

| template | actions | destinations | length | a person is asked |
| --- | --- | --- | --- | --- |
| Read | GET | the connection's own | 30 days | never |
| Read and write | GET, POST, PUT, PATCH | the connection's own | 7 days | for every action but GET |
| One change | one named action | the connection's own | 1 hour | always |

No template allows every action. No template has no end.

A person who needs something else changes the four parts of a grant, one field at a time. That is still not a policy language.

The policy languages stay where they are, for the operator: the broker's grant file, the profile's grammar and this server's security policies. A grant is compiled into the broker's form. As read, a broker binding holds what the agent's credential must carry, the mode, the provider, the scope, the destination and a lifetime in seconds. It may also hold the fields of an answer that the agent may read.

### 5.3 Who may do what

The roles are the four this server has today.

| role | may |
| --- | --- |
| Viewer | Read connections, grants and uses. Never a value. |
| Member | Give a grant from a template to an agent of the organisation. End a grant. |
| Manager, admin | Add and end a connection. Choose the templates a connection offers. Give a grant wider than a template. |

Who may add a connection and who may widen a grant is question 7 of section 10.

### 5.4 A grant and the trust answer

[trust.md](trust.md) computes an answer to one question: may this agent do this act, here, now, for this principal? Its section 5.6 gives three decisions: allow, refuse, or ask a person.

A use of a secret is an act. So a use is decided by that answer, and a grant is a part of it. This note calls the part a permission condition. It is a yes or a no, not a standing:

- With no grant in force for the agent, the connection, the action, the destination and the time, the decision is refuse, whatever the standings are.
- With a grant in force, the standings of section 5.6 still bound the act. A revoked component refuses it. A value below the limit refuses it, or asks a person where policy allows that.
- A grant that says a person is asked makes the decision ask a person for the uses it names. This is the same decision as the trust page's own "ask a person", and it goes to the same person in the same place. There is one kind of ask, not two.

The trust page has no part named a condition today, and its answer block shows no line for a permission. Row 12 of the build order adds one. Question 13 of section 10 asks whether the maintainers want it there.

As read, the profile compiles an approval rule into a grant that the broker admits only through a hook, and denies where no hook exists. So "ask a person" needs the broker to ask this server (rows 11 and 19). Until then, a grant that asks a person is refused.

### 5.5 Rules the design keeps

Each rule answers one class of section 2. Each is a rule for what this design adds: a grant, a use record, a value the server keeps for a connection. None is a statement about a route or a record of today.

| rule | where it is built |
| --- | --- |
| A restriction that a grant records is applied at every use. A broker that cannot apply one does not serve the grant. | rows 8 and 16 |
| A part of a grant that is left empty allows nothing. Nothing in a grant reads as "all" unless it says so. | row 1 |
| No record, no use. The server releases no value when the record of the release cannot be written. A broker serves no use that it cannot write to its own log. | rows 9 and 18 |
| Every attempt leaves a record, the refused ones too. An attempt that proves no agent is recorded as such. | row 10 |
| A record outlives what it is about. Ending or deleting a grant, a connection or an agent removes no record of a use. How long a use record is kept is a setting of its own (section 10, question 10). | row 10 |
| A value the server keeps for a connection is sealed before it is stored: encrypted under a key that the database does not hold. | row 24 |

## 6. Where the value is kept

The three places below are a proposal, in order of preference. Only what is marked "as read" or "today" exists.

1. **Nowhere.** The connection names a token exchange or a role. No value is stored. The broker holds one signing key. As read, the profile prefers these two modes, and exchange is the one the broker has today.
2. **In the customer's own store**, through the backends that exist: HashiCorp Vault, AWS Secrets Manager, Azure Key Vault, GCP Secret Manager, 1Password and CyberArk. The connection holds a reference: which store and which item. The broker reads the item with its own identity to the store. The value does not pass through this server. Today each backend of this server names an item after a namespace's id (section 1.3), so reading by a name the customer chose is new work, and it is the broker's (row 17). As read, the broker's own store, which its `/resolve` route reads, can already be a local file, a keychain, 1Password, HashiCorp Vault or GCP Secret Manager.
3. **In the server's own store.** Today the backend `aim_native` keeps a blob under the id of a namespace (section 1.3), and a namespace belongs to one agent (section 1.2). A connection is not one agent's. So a value for a connection is kept in a table of its own in the server's database. Row 24 adds that table and the route that puts the value in, and seals the value before it is stored. The connection holds a reference to it. The server releases it to a broker, encrypted to the broker's key, for a grant in force (row 9). It never releases it to the agent that uses the grant.

The server's interface never shows a value. As read, this holds for every route a user can call today: the namespace routes return records without a blob, the store and rotate routes answer with a message, and the audit metadata names the backend and nothing of the credential. The design keeps it as a rule. A value can be put in and replaced. It cannot be read back. What the interface may show is the name, the store, the reference, the version, when it was last replaced and by whom, the grants and the uses.

Which key seals a value that the server keeps, and who holds that key, is question 16 of section 10.

## 7. What is recorded for each use

One record for each use, allowed, refused or asked. The record and its fields are a proposal. No such record exists on this server today.

| field | holds |
| --- | --- |
| When | The time of the use. |
| Agent | The agent that the credential proved, not the id the request stated. |
| Grant and connection | The grant name and the connection. |
| Action and destination | The method and the host. What is kept of a path is question 10 of section 10. |
| Decision | Allowed, refused or asked, with a reason code. |
| The ask | Who was asked, what they answered and when. |
| Broker | Which broker served the use. |
| Trace | The trace reference, where there is one. |
| Withheld | How many fields of the answer the broker held back, where the grant names fields. |

Never recorded: the value, a token, a header, or the body of a request or of an answer.

The rules of section 5.5 hold for this record: no record, no use; every attempt leaves a record; a record outlives what it is about.

Where a person sees it:

- Today, three places that do not join. The secrets audit entries are read through `GET /api/v1/secrets/audit`. Changes made by a person are in the organisation's audit log. A use made through a broker is in a file on the broker's machine.
- Proposed, one place. The broker reports each use to this server (rows 10 and 18). The server keeps it in a table of its own. A person reads the uses by agent, by grant and by connection, through one route and in the interface (section 9.1). The broker's own log stays, so a use is not lost while the server cannot be reached.

## 8. Abuse

This table is about the design, in the way section 6.2 of [trust.md](trust.md) is about its model. Each risk is named by its class and by no more. The right column says what the design asks for. It says nothing about what exists: section 1 does that.

| rule | turned against a victim, or gamed | what stops it |
| --- | --- | --- |
| The agent's code names a secret by a grant name. | An agent asks for a grant it was not given. | The broker denies by default. It matches the grant against the agent that the credential proves, not against the id the request states. The refusal is the same one word for a grant that does not exist and for a grant given to another agent, so the asker learns nothing. The attempt is recorded under the proven agent. |
| An agent that holds a grant may use it. | A hijacked agent uses a grant it does hold: an injected instruction makes it call the API for someone else's purpose. | The broker cannot tell this use from an honest one. The agent is who it says, and the grant is in force. The design bounds the damage and does not claim to stop it. The grant allows only its actions and destinations, and it ends. The value is never in the agent, so nothing that outlives the grant can be carried off. A grant that asks a person stops at a person. Where a grant names the fields of an answer, the broker hands back only those. Every use is recorded, and a grant can be ended before its next use. Where the trace gives a cause, the trust page bounds the act by its source and reports the author, not the agent. |
| The broker asks the server which grants are in force. | A broker cannot reach the server. Or someone cuts the path so that an ended grant keeps working. | The broker keeps an answer for a short validity and no longer. After that every grant is refused. No answer is never read as yes. A use that needs a person is refused at once, since nobody can be asked. Records wait in the broker's own log and are sent later. |
| The value is kept in a store, and the code names a grant. | A developer pastes the value into code anyway. | The design cannot stop a person who holds a value from pasting it. It removes the reasons. The developer who writes the agent need not hold the value: the connection is added once, by reference where the customer's store keeps it. The server's interface never shows a value, so there is nothing to copy from it. The grant line is shorter than the paste. A rotation in the store breaks the pasted copy and not the grant. A scan of the code for pasted values is outside this note. |
| The broker serves whoever proves to be the agent. | Something that is not the agent calls the broker in the agent's name. | The broker binds each request to its presenter, as the profile's rule asks: by the operating system's word for who is at a local socket, or by a signature on the request. Section 3 says which reader each place holds the rule against. |
| The server releases a value it keeps to a broker. | Something that is not a broker asks for a value as one. | A value is released only to a broker registered for the organisation, on a request signed by its key, and encrypted to that key. An agent's key is never a broker's key. Each release is recorded. |
| A grant is given in one step, from a template. | A member gives a wide grant, or gives a grant to the wrong agent. | A template is the least scope and cannot be widened in the same step. A wider grant needs a higher role. Each grant records who gave it. Every grant has an end. |
| A grant has an end. | A grant outlives its task, or the person who gave it. | There is no grant without an end. An ended grant is refused at its next use. Ending a connection ends its grants. |
| A person is asked. | Someone raises ask after ask until a tired person says yes. | Asks of one agent, grant and action are joined into one. No answer is a refusal. The asks a grant may raise in a time are bounded. An answer is recorded with who gave it. |
| A grant name is all the agent holds. | The name itself tells what stands behind it. | A grant name is a word a person chose. The profile forbids an address, a product name or a mode in it. The server refuses a name that holds the connection's own address. |
| Each use is recorded. | A record is read to learn a secret, or a customer's data. | A record holds no value, no token and no body. What it keeps of a path is question 10 of section 10. |
| Each use is recorded. | Someone tries to leave no trace of a use, or of an attempt. | Every attempt leaves a record, the refused ones too, and a record outlives what it is about (section 5.5, row 10). Who ended a grant is written to the organisation's audit log (row 4). |
| The server knows the connections. | Someone who reads the server's database learns the values. | For a connection by a role or by a token exchange, there is no value to learn. For a connection in the customer's store, the server holds a reference and no value. A value the server keeps is sealed under a key that the database does not hold (section 5.5, row 24), so a copy of the database alone gives no value. |
| The rule has an exception where a broker cannot do the work. | A developer says a broker cannot do the work, so that the agent goes on taking the value itself. | An organisation can turn off, for its agents, the path that hands an agent a value (row 23). While it is on, each value an agent takes that way is written as a use (rows 10 and 23), so the interface can show which agents still take one. |

## 9. Build order

| step | what | files | its test | needs | waits |
| --- | --- | --- | --- | --- | --- |
| 1 | The types: connection, grant, template. No table, no caller. | apps/backend/internal/domain/secrets/grant.go (NEW), apps/backend/internal/domain/secrets/grant_test.go (NEW) | TestGrantWithNoEndIsRefused. TestGrantNameHoldsUnreservedCharactersOnly. TestEmptyActionsAllowNothing. No existing file changes. | | |
| 2 | Templates: a fixed list in code. Each names actions, destinations, a length and whether a person is asked. | apps/backend/internal/domain/secrets/grant_templates.go (NEW), apps/backend/internal/domain/secrets/grant_templates_test.go (NEW) | TestEveryTemplateNamesActionsDestinationsALengthAndTheAsk. TestNoTemplateAllowsEveryAction. | 1 | Which templates, which lengths? (question 6) |
| 3 | The records: connections and grants, in the organisation's database, behind one repository. A connection row holds a reference and no value. | apps/backend/migrations/NNN_secret_connections_and_grants.sql (NEW), apps/backend/internal/infrastructure/repository/secret_grant_repository.go (NEW) | TestOneOrganisationNeverReadsAnothersGrant. TestAConnectionRowHoldsNoValue. With no writer the tables stay empty. | 1 | Is a grant a new record, or a wider namespace? (question 8) How long is an ended grant kept? (question 10) |
| 4 | The routes a person calls: list connections, add one, give a grant from a template, end a grant. A connection is added by reference, by a role or by a token exchange. No route of this row takes a value in: row 24 does that. No route answers with a value. Each change is written to the organisation's audit log. | apps/backend/internal/application/secret_grants_service.go (NEW), apps/backend/internal/interfaces/http/handlers/secret_grants_handler.go (NEW), apps/backend/cmd/server/main.go | TestGiveAGrantFromATemplateInOneRequest. TestNoGrantRouteAnswersWithAValue. TestNoGrantRouteTakesAValueIn. TestAViewerCannotGiveAGrant. TestAGrantForAnotherOrganisationsAgentIsNotFound. Today's secrets routes answer as before. | 2, 3 | Who may add a connection, who may widen a grant? (question 7) |
| 5 | Registration: the request may name connections. The answer holds, for each, the grant that was given and the one line. | apps/backend/internal/application/agent_service.go, apps/backend/internal/interfaces/http/handlers/agent_handler.go | TestRegistrationWithAConnectionGivesTheTemplateGrant. TestRegistrationWithNoConnectionAnswersAsBefore. | 4 | |
| 6 | A broker is known to the server: it is registered for one organisation and proves itself by a key. | apps/backend/internal/domain/secrets/broker.go (NEW), apps/backend/migrations/NNN_secret_brokers.sql (NEW), apps/backend/internal/interfaces/http/handlers/secret_brokers_handler.go (NEW), apps/backend/cmd/server/main.go | TestARequestSignedByAnUnregisteredKeyIsRefused. TestABrokerOfOneOrganisationReadsNothingOfAnother. | 3 | How does a broker prove itself? (question 2) |
| 7 | The agent lookup and the broker agree. One test holds the broker's reading of the answer against the answer the server builds. The side that changes is decided first. | apps/backend/internal/interfaces/http/handlers/agent_handler.go, or (the broker's repository) | TestTheAgentLookupCarriesWhatTheBrokerReads. A lookup by the id the broker sends finds the agent. | | Which side changes, and which id is looked up? (question 3) |
| 8 | The route a broker asks for grants: the grants in force for one agent, in the form a broker loads, each with every restriction it records. An agent that calls it is refused. | apps/backend/internal/interfaces/http/handlers/secret_brokers_handler.go, apps/backend/internal/application/secret_grants_service.go | TestABrokerReceivesOnlyGrantsInForce. TestAGrantIsServedWithEveryRestrictionItRecords. TestAnEndedGrantIsNotServed. TestAnAgentCallerIsRefusedOnTheBrokerRoute. | 4, 6 | How long may a broker keep an answer? (question 11) |
| 9 | Release of a value the server keeps: a route of its own answers a broker for a grant in force, encrypted to the broker's key. The server writes the release as a use, in the table of row 10, before the value leaves. When that record cannot be written, it releases nothing. An agent that calls it is refused. Today's resolve route is not changed in this row. | apps/backend/internal/application/secret_release_service.go (NEW), apps/backend/internal/application/secret_release_service_test.go (NEW), apps/backend/internal/infrastructure/repository/secret_use_repository.go, apps/backend/internal/interfaces/http/handlers/secret_brokers_handler.go, apps/backend/cmd/server/main.go | TestAValueForAGrantIsEncryptedToTheBrokersKey. TestAReleaseIsWrittenAsAUseBeforeTheValueLeaves. TestNoRecordNoRelease. TestAnAgentCallerIsRefusedOnTheReleaseRoute. | 6, 8, 10, 24 | |
| 10 | A use is recorded: the route a broker reports each use to, and a table of its own. A refused use is recorded too. A use record is kept when its grant, its connection or its agent ends or is deleted. One route reads the uses by agent, by grant and by connection. | apps/backend/migrations/NNN_secret_uses.sql (NEW), apps/backend/internal/infrastructure/repository/secret_use_repository.go (NEW), apps/backend/internal/interfaces/http/handlers/secret_uses_handler.go (NEW), apps/backend/cmd/server/main.go | TestAUseRecordHoldsNoValueAndNoToken. TestAUseReportedTwiceIsRecordedOnce. TestAUseOfAnotherOrganisationIsNotRead. TestARefusedUseIsRecorded. TestAUseThatProvesNoAgentIsRecorded. TestEndingOrDeletingAGrantRemovesNoUseRecord. | 6 | What of a path is kept, and for how long? (question 10) |
| 11 | Ask a person: a use under a grant that asks waits for a person's answer. The answer is recorded with who gave it. | apps/backend/internal/application/secret_grants_service.go, apps/backend/internal/application/capability_request_service.go | TestAUseUnderAnAskingGrantWaitsForAPerson. TestNoAnswerIsARefusal. TestAnApprovalDoesNotOutliveTheGrant. | 8, 10 | One queue with today's approvals and the trust page's ask? (question 12) |
| 12 | The trust page: the answer gains a permission part, and the block of its section 5.6 shows it. | docs/design/trust.md | The page's own citation test passes. | | Is a grant a part of the answer? (question 13) |
| 13 | Python SDK: the grant line leaves its provisional state. It obtains the agent's credential, finds the broker in the order of section 3, and never falls back to resolve. | sdk/python/aim_sdk/grant_client.py, sdk/python/aim_sdk/client.py, sdk/python/tests/test_grant_line.py (NEW) | test_grant_line_sends_a_grant_name_and_an_operation_only. test_no_broker_found_is_one_line_and_no_resolve. | 7 | Which credential does the broker accept from this server's agents? (question 4) |
| 14 | TypeScript SDK: a grant client. | sdk/typescript/src/grant/GrantClient.ts (NEW), sdk/typescript/src/grant/GrantClient.test.ts (NEW), sdk/typescript/src/client/AIMClient.ts, sdk/typescript/src/index.ts | "a grant call sends the grant name and the operation, and returns the result only". "no broker found throws one line and resolves nothing". | 7 | The same question 4. |
| 15 | Java SDK: a grant client. | sdk/java/src/main/java/org/opena2a/aim/grant/GrantSession.java (NEW), sdk/java/src/test/java/org/opena2a/aim/grant/GrantSessionTest.java (NEW), sdk/java/src/main/java/org/opena2a/aim/client/AIMClient.java | GrantSessionTest: sendsTheGrantNameAndTheOperationOnly, noBrokerFoundIsOneLine. | 7 | The same question 4. |
| 16 | Broker, in its own repository: grants are loaded from this server (row 8), beside the grant file, and kept for the validity the server names. | (the broker's repository) | A grant given on the server is served without a restart. An ended grant is refused at its next use. A grant with a restriction the broker cannot apply is not served. With the server out of reach past the validity, every grant is refused. | 8 | How does a broker prove itself? (question 2) How long may it keep an answer? (question 11) |
| 17 | Broker, in its own repository: a provider of the retrieve mode. It reads an item of the customer's store by reference, or asks this server (row 9), and makes the call itself. | (the broker's repository) | The agent's side receives the result and no value. The value is in no audit record. | 9 | Which stores first? (question 5) |
| 18 | Broker, in its own repository: each use is reported to this server (row 10). Its own log stays. | (the broker's repository) | A use made while the server is out of reach is reported when it answers. A report holds no value and no token. A use that cannot be written to the broker's own log is not served. | 10 | |
| 19 | Broker, in its own repository: the ask. A use under a grant that asks goes to this server (row 11) and waits. | (the broker's repository) | With no answer the use is refused. | 11 | |
| 20 | Broker, in its own repository: one command starts it paired with this server, on a developer's machine. | (the broker's repository) | A first start by a signed-in developer ends with a broker that the server lists. | 6 | How does a broker prove itself? (question 2) |
| 21 | The specification, in its own repository: whether a broker run as a service conforms, and under which binding. | (the specification's repository) | Its own conformance text. | | Is the service offered? (question 1) |
| 22 | The page a developer follows, written from a saved run when the rows it needs are done. | docs/use-cases/secrets-for-agents.md (NEW) | Every output block is from the saved run. | 4, 5, 13, 16 | |
| 23 | Resolve for an agent is marked. The SDKs' resolve calls and their pages say that a broker is the way where one can do the work. An organisation may turn resolve off for its agents. A resolve an agent still makes is written as a use (row 10). | sdk/python/aim_sdk/secrets.py, sdk/typescript/src/secrets/SecretsClient.ts, apps/backend/internal/application/secrets_service.go | TestResolveForAnAgentIsRefusedWhereTheOrganisationTurnedItOff. TestAResolveByAnAgentIsWrittenAsAUse. With the setting absent, resolve answers as before. | 9, 10, 17 | Does resolve for agents stay? (question 9) |
| 24 | A value the server keeps for a connection. One route puts a value in or replaces it, and answers with no value. The value is sealed before it is stored, under a key that the database does not hold. It is stored in the server's own database, in a table of its own that this row adds. The connection's row holds a reference to it. The change is written to the organisation's audit log, with nothing of the value. The release of row 9 opens the value for a broker and for nobody else. | apps/backend/migrations/NNN_secret_connection_values.sql (NEW), apps/backend/internal/infrastructure/secrets/sealed_value.go (NEW), apps/backend/internal/infrastructure/secrets/sealed_value_test.go (NEW), apps/backend/internal/application/secret_grants_service.go, apps/backend/internal/interfaces/http/handlers/secret_grants_handler.go, apps/backend/cmd/server/main.go | TestASealedValueIsNotOpenedWithoutItsKey. TestAConnectionValueIsSealedBeforeItIsStored. TestTheValueRouteAnswersWithNoValue. | 4, 10 | Which key, and who holds it? (question 16) |

In the files column, a name in brackets stands for work in another repository. This note changes nothing there. A migration is written with NNN where its number will be. It takes the next free number when its row is built.

One row is one pull request. A number names its row and is not its place in the order. The order is the `needs` column: a row is started when every row it needs is done. Rows 1 and 2 are types and a list with no caller, so each lands without changing what the server does. Row 7 needs nothing and can land first: it shows whether the lookup of today and the broker agree, which sections 1.5 and 1.6 only read. Rows 3, 6, 10 and 24 each add a table. Rows 16 to 20 are built in the broker's repository, and row 21 in the specification's. Every row with a `waits` cell needs a person's decision first.

The order keeps the rules of section 5.5 for a value the server keeps. Row 24 is the only row that takes such a value in. It seals the value and says where it is stored in the same row. Row 9 is the only row that releases one. Row 24 needs row 10, and row 9 needs rows 10 and 24. So no value is taken in or released before it is sealed and before its use can be recorded. Row 17 is the broker's side of a release and needs row 9. Row 4 takes no value in.

### 9.1 What the interface must be able to show

Nothing in the web application is designed here. No screen, no layout and no file under `apps/web` is proposed. This is the list of what an interface built on rows 4 to 11 and on row 24 must be able to show, in whatever form its builder chooses:

- the connections: name, kind, destination, store and reference, when the value was last replaced and by whom. Never a value, and no control that reveals one;
- for a connection: the grants on it and its last use;
- during registration and after: the list of connections to choose from, and for each choice the scope its template proposes, before the developer confirms;
- for an agent: its grants, each with its connection, actions, destinations, end time and whether a person is asked;
- for a grant: the one line of code for each SDK, the one setting, and a way to end the grant;
- the uses, read by agent, by grant and by connection: time, action, destination, decision and reason code;
- the asks that wait for a person, with a way to answer, and the past asks with who answered;
- the brokers known to the organisation, and when each last asked;
- which agents still call resolve.

## 10. What this page could not settle

Questions 1 to 13 and question 16 are the `waits` cells of the table. A row with a question is not started before the question is answered.

1. **Row 21: the service.** The profile defines a broker as a local process that the operator controls. Is a broker run for the customer offered at all? If it is, under which binding does an agent prove itself to it, and what does the customer have to trust?
2. **Rows 6, 16 and 20: how a broker proves itself to this server.** By a key registered for the organisation, or by a token as today? What may a broker read: one agent's grants, or all of an organisation's?
3. **Row 7: the agent lookup.** Section 1.6 reads two mismatches between what the broker expects and what the server answers. Which side changes? Is an agent looked up by this server's id, or by the DID of its credential?
4. **Rows 13 to 15: the agent's credential.** As read, the broker verifies a signed credential of one version, from an issuer its grant file trusts. Does a credential that this server gives its agents pass? How does each SDK obtain it?
5. **Row 17: the retrieve mode.** As read, exchange is the only mode the broker has a provider for. Until row 17 is built, the grant path covers a token exchange only, and a stored value can be had only through a route that hands it to the agent. Which stores come first?
6. **Row 2: the templates.** Which templates, with which actions and lengths?
7. **Row 4: the roles.** Who may add a connection? Who may give a grant wider than a template? Section 5.3 is a proposal.
8. **Row 3: grant or namespace.** Is a grant a new record, or does the namespace of today gain an end time and an ask? What becomes of the capability `secrets:resolve`?
9. **Row 23: resolve for agents.** Does it stay as it is, stay with a warning, or become a setting an organisation turns off?
10. **Rows 3 and 10: what is kept, and for how long.** A path can hold a customer's id. Is the path kept, or only its shape? Is the principal of a use kept? How long are use records and ended grants kept?
11. **Rows 8 and 16: the validity.** How long may a broker serve a grant it was told about when it cannot reach the server?
12. **Row 11: one queue.** This server has approvals for capabilities today. The trust page has its own "ask a person". Is a grant's ask the same record and the same queue as both?
13. **Row 12: the trust page.** It has no part named a condition. Is a grant shown as a permission part of the answer, as section 5.4 proposes?

Questions 14, 15 and 17 were found while writing this note.

14. **What the proxy route cannot carry.** As read, it forwards JSON bodies only, drops the agent's request headers, supports no streamed or binary answer, and serves one agent for each broker. Some API clients cannot be pointed at it. For which uses is the one setting of section 4.4 offered, and what is the developer told for the others?
15. **Cost.** A call through a broker adds a hop. The added time was not measured.
16. **Row 24: the key for a value the server keeps.** Section 5.5 asks that such a value be sealed under a key that the database does not hold. Which key is it, where is it kept, and who can use it? Is it one key for the server, or one for each organisation?
17. **Fields of an answer.** As read, a broker binding can name the fields an agent may read. Does a template carry such a list, or is that left to the operator?
