# [AIM Python SDK](https://opena2a.org/agent-identity-management)

Cryptographic identity, capability authorization, and audit trails for Python AI agents. Apache 2.0.

[![PyPI version](https://img.shields.io/pypi/v/aim-sdk.svg)](https://pypi.org/project/aim-sdk/)
[![Python](https://img.shields.io/pypi/pyversions/aim-sdk.svg)](https://pypi.org/project/aim-sdk/)
[![License: Apache-2.0](https://img.shields.io/badge/License-Apache%202.0-blue.svg)](https://github.com/opena2a-org/agent-identity-management/blob/main/LICENSE)

Part of [Agent Identity Management (AIM)](https://github.com/opena2a-org/agent-identity-management). Managed hosting at [aim.opena2a.org/get-started](https://aim.opena2a.org/get-started); self-host via the [main README](https://github.com/opena2a-org/agent-identity-management#install-aim-self-hosted).

## Upgrading to 2.0.0: a denied action now stops

In every published version before 2.0.0, an action AIM **denied** executed anyway. The denial was raised, fell through a `except Exception` handler, and the wrapped function ran. From 2.0.0 it raises `ActionDeniedError` and the function does not run, **in every enforcement mode, including monitoring, which is the default and which every existing organization was backfilled to.**

Monitoring mode governs what happens when AIM cannot give an answer, not what happens when AIM says no.

Before upgrading a running agent, check whether anything it does is currently being denied and executing regardless (dashboard: Agents, and Settings → Security → Policies). Those calls will start raising. Full detail, including two smaller behaviour changes, is in the 2.0.0 entry of [CHANGELOG.md](https://github.com/opena2a-org/agent-identity-management/blob/main/sdk/python/CHANGELOG.md).

Upgrading from 2.0.3 to 3.0.0, check four things. `from aim_sdk import PolicyCache` raises `ImportError`: import it from `aim_sdk.auto_hooks`. `report_capabilities()` raises `VerificationError` when AIM refuses or fails a registration, where it swallowed the failure, and in strict mode it counts a capability that waits for approval under `pending`, not `granted`. `aim_sdk.cli.print_banner` is removed. And where the operating system's key store can be used, the first command that reads a stored agent key or SDK token moves it from the file under `~/.aim` into that key store, where the Java and TypeScript SDKs do not read it; `AIM_KEY_STORE=file` keeps the files as they are (see Credential storage below). The 3.0.0 entry of the same CHANGELOG.md has every change.

## Quick start

Install the SDK, with the optional `rich` extra for its compact console output (plain `pip install aim-sdk` also works), and authenticate:

```bash
pip install "aim-sdk[rich]"
aim-sdk login                              # OAuth to aim.opena2a.org
aim-sdk login --url http://localhost:8080  # or to your self-hosted AIM
```

From 3.0.0, login uses the OAuth 2.0 device grant (RFC 8628): the CLI prints a code and you approve it on your dashboard's `/device` page. 2.0.3 has no device sign-in: its `login` opens a browser at an `<url>/auth/login?response_type=code&...` address, prints that address, and waits for the browser to be sent back to a port it opens on this machine. Credentials save to `~/.aim/sdk_credentials.json` (mode 0600), or from 3.0.0 to the system key store where one works ([Credential storage](#credential-storage)).

From 3.0.0, an http: address is accepted only on this machine; a self-hosted server on another host needs https (a TLS-terminating proxy, see the [deployment guide](https://github.com/opena2a-org/agent-identity-management/blob/main/docs/DEPLOYMENT.md)) or, on a trusted network, `--allow-http`, which sends the tokens unencrypted. 2.0.3 makes no such check and has no `--allow-http`: it answers `aim-sdk login --allow-http` with `aim-sdk: error: unrecognized arguments: --allow-http` and exits 2.

Then register an agent, in a Python session, with the capability it holds:

```python
from aim_sdk import secure

agent = secure("my-first-agent", capabilities=["db:read"])
```

`secure()` generates an Ed25519 keypair, registers the agent with the AIM backend, and stores credentials at `~/.aim/`, or from 3.0.0 in the system key store where one works ([Credential storage](#credential-storage)).

The agent starts `pending` until an administrator verifies it under Agents in the dashboard, unless the server verified it at registration (next paragraph). On a new organization, which starts in monitoring mode (described below), a pending agent's call runs and AIM raises an `Unverified Agent Action (Monitoring Mode)` alert for it. On a strict-mode organization every call is refused with `Agent not verified - all actions denied` until the agent is verified. Verify the agent before its first call: on a strict-mode organization, calls refused while pending are recorded against the agent's trust score, and a denied call after that can suspend it (measured 2026-09-23; an agent verified first is not affected).

With the SDK built from this repository, against a server that offers the registration challenge, an agent that `secure()` or `register_agent()` registers after a sign-in or with an API key, or that `AIMClient.create_new_agent()` registers, is verified at registration in monitoring mode, because it proves it holds its key, and stays pending in strict mode; an agent registered with `aim-sdk init` sends no proof and stays pending.

Once it is verified, protect a function with the capability the agent holds and call it:

```python
customers = {42: {"name": "Ada Lovelace", "plan": "team"}}

@agent.perform_action(capability="db:read")
def get_customer(customer_id):
    return customers[customer_id]

get_customer(42)
```

`@perform_action` signs every invocation, has the server check it against the capabilities granted to the agent and the organization's security policies, and records the outcome in the audit log. That check is step 1 of the server's 5-step Fine-Grained Authorization engine, which then runs the attribute, context and chain checks of the agent's FGA policy for the capability, or of the default policy when it has none, and hands HIGH and MEDIUM risk calls to the intent check; see [`docs/server-features.md`](https://github.com/opena2a-org/agent-identity-management/blob/main/docs/server-features.md#5-step-fine-grained-authorization).

A new organization starts in monitoring mode: AIM grants a capability the moment the agent registers it and records the call, so on those defaults the `db:write` call below runs. The refusal below needs strict mode, one setting an administrator turns on per organization: in the dashboard, Security, then Policies, then set Global Enforcement Mode to Strict (the API is `PUT /api/v1/admin/enforcement-settings` with `{"enforcementMode": "strict"}`). Check it before the call: the Global Enforcement Mode badge reads STRICT, and `GET /api/v1/admin/enforcement-settings` with an administrator's token returns `"enforcementMode": "strict"`.

Now call something the agent was not granted. `my-first-agent` holds `db:read` only:

```python
@agent.perform_action(capability="db:write")
def delete_customer(customer_id):
    del customers[customer_id]

delete_customer(42)
```

AIM refuses it before the function body runs, and the `ActionDeniedError` it raises says why. Measured with aim-sdk 2.0.3 against a self-hosted stack on 2026-09-22 (server commit ce68f10), with the organization in strict mode: the decorator files a capability request for `db:write`, the server refuses the call, and the audit log for the agent records the denial with the same reason. An `ActionDeniedError` is a `PermissionError`, so an existing `except PermissionError` handler catches it.

An agent program you already have needs no edit. After `aim-sdk login`, put `aim-sdk run --` in front of the command that starts it:

```bash
aim-sdk run -- python agent.py
```

It registers the agent as `secure()` does, writes one line to standard error, and starts the program with the hooks of [Auto-instrumentation](#auto-instrumentation) loaded:

```text
aim-sdk run: agent 'agent', record at https://aim.example.com/dashboard/agents/550e8400-e29b-41d4-a716-446655440000
```

The line is from a run against a stand-in server with made-up values (`tests/test_run_command.py`); yours names your dashboard and your agent. The program's output is passed through and its exit code is the command's. More under [CLI commands](#cli-commands).

`run` is in no release yet: it is in a source build of this repository, which reports its version as `3.0.0+source`. 3.0.0 answers `aim-sdk run -- python agent.py` with `aim-sdk: error: argument command: invalid choice: 'run' (choose from login, init, logout, status, version, help, demo)`, and 2.0.3 with the same line and fewer choices.

To register a first agent without a browser round trip, use `aim-sdk init`. `init` is in 3.0.0 and later. It is not in 2.0.3: 2.0.3 answers `aim-sdk init` with `aim-sdk: error: argument command: invalid choice: 'init' (choose from login, logout, status, version)`. A source build of this repository has it too, and reports its version as `3.0.0+source`: from the root of a clone, `pip install "./sdk/python[rich]"`.

`init` needs an AIM server that has onboarding tokens, which are in builds of this repository's main branch from 2026-10-08 on and in no release yet. A released server answers the token exchange with HTTP 404, which `aim-sdk init` reports as `HTTP 404 from <url>/api/v1/onboarding/bootstrap-tokens/exchange` and the TypeScript SDK's `aim-arp init` as `has no onboarding endpoint (HTTP 404)`.

The dashboard has no screen that mints a bootstrap token yet: a signed-in member, manager or admin mints one with `POST /api/v1/onboarding/bootstrap-tokens` ([API reference](https://github.com/opena2a-org/agent-identity-management/blob/main/docs/API.md#post-apiv1onboardingbootstrap-tokens)). The token is valid for 15 minutes and registers one agent:

```bash
AIM_BOOTSTRAP_TOKEN=aim_ob_... aim-sdk init                       # registers my-first-agent
AIM_BOOTSTRAP_TOKEN=aim_ob_... aim-sdk init --url http://localhost:8080 --name my-agent
```

`init` generates the Ed25519 keypair locally and sends only the public key, saves the credentials to `~/.aim/agents/<name>.json` (mode 0600), or to the system key store where one works, and prints the agent's dashboard URL. `secure("<name>")` then uses that agent. The token is read from `AIM_BOOTSTRAP_TOKEN` only; a flag that carries it is refused, because a flag value is visible in the process list and shell history. A name that holds `/` or `\`, or is `.` or `..`, is refused before the token is sent.

## Framework auto-detection

`secure()` reads `sys.modules` to detect the agent's framework or LLM provider from imports:

| Category | Detected from | Mapped agent_type |
|---|---|---|
| Frameworks | `langchain`, `crewai`, `autogen`, `llama_index`, `haystack`, `semantic_kernel`, `langgraph` | `langchain`, `crewai`, etc. |
| LLM providers | `anthropic`, `openai`, `google.generativeai`, `mistralai`, `cohere` | `claude`, `gpt`, `gemini`, `mistral`, `cohere` |

Frameworks take priority over LLM providers. If both `langchain` and `anthropic` are imported, the agent type is `langchain`.

Override explicitly:

```python
from aim_sdk import secure, AgentType

agent = secure("my-agent", agent_type=AgentType.CREWAI)
```

## Auto-instrumentation

After `secure()` registers the agent, the SDK installs no-op-on-failure hooks for any of these libraries that are present:

- LangChain
- CrewAI
- OpenAI
- Anthropic

What the hooks record: with OpenAI, `chat.completions.create` calls, and with Anthropic, `messages.create` calls, each as one local security log event on the `aim.security` logger. That logger writes where `AIM_SECURITY_LOG_FILE` or `AIM_SECURITY_LOG_STDOUT` points it. `AIM_SECURITY_LOG_STDOUT` accepts `true`, `1`, `yes`, or `on` to enable the stdout handler and `false`, `0`, `no`, or `off` (or unset) to leave it off, case-insensitively with surrounding whitespace stripped, the same spellings as `AIM_STRICT_MODE`. The logger propagates to your root logger, so any handler attached there receives the event whatever level that logger is set to. Under the SDK's own defaults (no logging environment variable set, no handler of your own attached), ERROR-severity security records (for example a failed agent registration) are written to stderr as JSON; WARNING-severity records and below are not written anywhere. With LangChain, a callback handler sends each tool run to AIM's verification route; with CrewAI, a task callback sends each task completion to it. Other client methods, including embeddings, are not recorded. The hooks never raise. A detected library whose hook cannot be installed is logged as a warning and left untouched; a recording failure inside an installed hook is swallowed and the wrapped call proceeds.

`aim-sdk run` loads the same hooks into a program that does not call `secure()`; see [CLI commands](#cli-commands).

Disable: `secure("my-agent", auto_hooks=False)`. The parameter is keyword-only and defaults to `True`; before 2.0.2 it did not exist and this call raised `TypeError`.

### Quieting SDK output

`secure()` and auto-detection print progress lines to stdout. To silence them (in a library, a pipe, or any context where the SDK should not write to your streams):

```python
from aim_sdk import set_quiet

set_quiet()        # suppress the SDK's informational stdout output
agent = secure("my-agent", api_key="aim_abc123")
set_quiet(False)   # restore
```

`set_quiet` suppresses registration banners, auto-detection results, and info/warning/success lines. Errors still print (they accompany raised exceptions), and the security log described above is governed by its own environment variables, not by `set_quiet`.

## Capability decorators

`@agent.perform_action` signs each invocation, has the server check it against the agent's granted capabilities and the organization's security policies, and records the outcome. Risk level auto-detects from the capability string using two lookup tables in [`aim_sdk/risk_detector.py`](https://github.com/opena2a-org/agent-identity-management/blob/main/sdk/python/aim_sdk/risk_detector.py):

- **Namespace prefix** maps `payment:`, `admin:`, `system:`, `billing:`, `finance:` to critical; `email:`, `notification:`, `sms:`, `user:`, `auth:`, `secret:`, `credential:` to high; `db:`, `database:`, `file:`, `storage:`, `cache:` to medium; `api:`, `weather:`, `search:`, `geocode:`, `translate:`, `time:`, `math:`, `util:` to low.
- **Action suffix** maps `:read`, `:fetch`, `:get`, `:list`, `:query`, `:view`, `:check`, `:validate` to low; `:write`, `:update`, `:create`, `:modify`, `:save`, `:upload` to medium; `:delete`, `:send`, `:execute`, `:run`, `:invoke`, `:export`, `:transfer` to high; `:process`, `:refund`, `:charge`, `:approve`, `:drop`, `:truncate`, `:wipe`, `:terminate` to critical.

`SPECIFIC_CAPABILITY_MAP` is read before both tables: a capability it lists takes the level it gives, whatever the tables say (for example `user:delete` is critical and `db:read` is low). For a capability it does not list, when namespace and action disagree the higher risk wins (for example `payment:read` is critical).

```python
@agent.perform_action(capability="db:read")               # low (SPECIFIC_CAPABILITY_MAP entry)
def get_customer(customer_id): ...

@agent.perform_action(capability="db:delete")             # high (SPECIFIC_CAPABILITY_MAP override)
def delete_customer(customer_id): ...

@agent.perform_action(capability="payment:refund",
                      risk_level="critical",
                      jit_access=True,
                      timeout_seconds=300)
def process_refund(order_id, amount): ...                 # waits for admin approval
```

### Declared purpose

`declared_purpose=` states what the decorated call is for, and `purpose_ref=` optionally names the task or credential the statement came from. `agent.verify_capability(...)` takes the same two arguments. Both are in the source of this repository and in no published release yet.

```python
@agent.perform_action(capability="db:read",
                      declared_purpose="Summarise open tickets for the weekly report",
                      purpose_ref="task-7f3a")
def open_tickets(customer_id): ...
```

The purpose is the agent's own statement, free text of at most 280 characters. AIM does not verify it and makes no decision from it: the call is allowed or denied as it is without one. The server drops it unless the deployment stores declared purposes (`AIM_STORE_DECLARED_PURPOSE=true`), which keeps the text, whatever it holds, in the decision's record. Without the argument the request is the one the SDK always sent.

### JIT access

`jit_access=True` pauses execution and creates an approval request in the AIM dashboard. The function returns only after a human approves. An administrator can approve or deny the request on the dashboard's JIT Access Requests page for one hour after it is created; after that the request has expired, the page shows it as expired with no Approve or Deny button, and the agent must ask again. A decision is final. There is no dedicated timeout exception. A request that times out, cannot be verified, or is denied raises through the same enforcement rule as every other verification path: `VerificationUnavailableError` if AIM could not be reached or answer within `timeout_seconds`, `ActionDeniedError` if explicitly denied. Both subclass `AIMError`.

### Enforcement mode

The organization's enforcement mode (configured in dashboard Settings → Security → Policies) controls what happens when a verification **could not be completed**.

> Monitoring mode governs what happens when AIM cannot give an answer, not what happens when AIM says no. A verification that could not be completed is logged and the action proceeds; an explicit denial blocks in every mode, because it is a decision AIM already made with your organization's enforcement mode in hand.

**An explicit denial raises `ActionDeniedError` and blocks the function, in every mode.** `ActionDeniedError` subclasses `PermissionError`, so `except PermissionError` catches it. AIM applies your enforcement mode server-side before it answers (under monitoring a policy refusal is converted to an approval and never reaches your process as a denial), so a denial that does reach the SDK is one the server declined to override while holding your organization's row.

Where the mode does apply is the third case: AIM answered with no decision, or could not be reached at all. That raises `VerificationUnavailableError`, which deliberately does **not** subclass `VerificationError` or `PermissionError`: a handler written for "AIM said no" must not silently absorb "AIM was never asked".

- **Monitoring** (default): an unanswered verification logs a warning and the function executes anyway. For dev and gradual rollout.
- **Strict**: an unanswered verification blocks. For production and compliance.

If the mode cannot be resolved either, a server that answered still blocks, while an unreachable AIM currently runs and warns. That last case becomes a block in 4.0.0; 2.0.0 announced it for 3.0.0, and 3.0.0 does not have it.

`AIM_STRICT_MODE` is a **ratchet**: it can raise enforcement to strict but can never lower it. `AIM_STRICT_MODE=true|1|yes|on` forces strict mode locally, whatever the dashboard says; a false value is ignored with a warning. Use the dashboard to configure production, and the variable only to make a specific process stricter than its organization.

> Before 2.0.0 this section was inverted, and so was the behaviour: the dashboard setting never reached the Python SDK, and the environment variable was the only lever that produced any enforcement at all. If you are upgrading from an earlier version, read [the 2.0.0 entry in CHANGELOG.md](https://github.com/opena2a-org/agent-identity-management/blob/main/sdk/python/CHANGELOG.md) before deploying.

Everything the SDK enforces happens inside the agent's own process, so it is advisory with respect to that agent. It blocks denied actions for an honest operator and for a compromised agent that still routes through the SDK. It is not a control against a hostile operator.

### Cost of an unreachable AIM

A server that refuses connections (down, wrong port, wrong host) fails in a single connection attempt per request, with no retry and no backoff, so a decorated call against an unreachable AIM makes at most two fast connection attempts (the verification request plus one fire-and-forget status report) and returns control in well under a second on a local network. A server that accepts connections but never answers is bounded by the request timeout instead: up to `timeout` seconds per attempt (default 30; the enforcement path is further capped by `enforcement_timeout`, default 5.0s), and timeouts on non-enforcement routes retry up to `max_retries` times (default 3) with 1+2+4s backoff. Tighten or disable with `AIMClient(timeout=..., enforcement_timeout=..., max_retries=..., auto_retry=False)`.

## Capability declaration

The SDK supports three ways to declare capabilities. Decorators are preferred.

1. **Decorators**: `@agent.perform_action(capability="...")` in code. Most accurate.
2. **Config file**: `~/.aim/capabilities.json` with `{"capabilities": ["db:read", ...]}`. For static declarations.
3. **Explicit at registration**: `secure("my-agent", capabilities=["api:call", "db:read"])`.

Auto-detection from `sys.modules` is disabled by default: it's noisy and misleading (almost every Python agent imports the same generic packages).

### Request additional capabilities

After registration, new capabilities require admin approval (prevents privilege escalation per CVE-2025-32711):

```python
result = agent.request_capability(
    capability_type="db:write",
    reason="Need to update user preferences"
)

if result["status"] == "pending":
    print(f"Request {result['id']} submitted - awaiting admin approval")
elif result["status"] == "approved":
    print("Capability granted")
```

## MCP server registration

`secure()` auto-discovers MCP servers via Claude Desktop config and queries each server using the MCP protocol (`tools/list`):

```python
agent = secure("my-agent", mcp_servers=["filesystem", "github"])
# SDK queries each server, discovers actual capabilities, auto-attests.
```

Add an MCP server that is registered in AIM to the agent's list, by its name or ID:

```python
result = agent.register_mcp("my-database-server")
print(result["added_servers"])  # ["my-database-server"], or [] when it was already on the list
```

AIM accepts this only from a signed-in user with the member role or higher, so the call needs the sign-in saved by `aim-sdk login`. A client that holds only an API key or the agent's signing keys gets an `AuthenticationError`.

Discover capabilities without attesting:

```python
from aim_sdk.detection import discover_mcp_capabilities

caps = discover_mcp_capabilities(["filesystem", "github"])
# {"filesystem": ["read_file", "write_file", ...], "github": [...]}
```

## Credential storage

| Path | Contents | Mode |
|---|---|---|
| `~/.aim/sdk_credentials.json` | OAuth tokens (from `aim-sdk login`) | 0600 |
| `~/.aim/agents/<name>.json` | Per-agent Ed25519 keypair + metadata | 0600 |
| `~/.aim/credentials.json` | Legacy combined-store; auto-migrated | 0600 |
| `~/.aim/capabilities.json` | Explicit capability declarations (optional) | 0644 |

Where the agent keys and the SDK token in those files are kept depends on the key store the SDK uses. It decides once in a process, the first time it reads a stored key or token or writes one, and says which in one line on stderr that starts `Key store:`. `aim-sdk status` prints the same line.

| Key store | When | Where a key or token is |
|---|---|---|
| system | The `keyring` package reaches the operating system's key store, and it stores, returns and deletes a probe entry | In the operating system's key store. The file at the path above holds a reference to it and no key or token, so a copy of `~/.aim` is not a copy of the keys |
| file | No key store can be used (a container, a job with no session), or `AIM_KEY_STORE=file` | In the JSON file at the path above, mode 0600 |

`AIM_KEY_STORE` names the key store: `system`, `file`, or `auto` (the default, which is the table above). With `AIM_KEY_STORE=system` and no usable key store the SDK raises `KeyStoreUnavailable` and writes nothing. It does not change from the system key store to files without saying so: the line gives the reason each time the file key store is used.

With the system key store, a key or token that an earlier run left in a file is moved the first time it is read: the SDK writes it to the key store, reads it back, and only then replaces the file with the reference, and prints one line on stderr that names the file. If the key store refuses it, the file stays as it was and one line says so. A file moved this way cannot be read with `AIM_KEY_STORE=file` afterwards, nor by an SDK release that has no system key store.

The Java SDK reads `~/.aim/sdk_credentials.json` and `~/.aim/agents/<name>.json` as files, and the TypeScript SDK reads `~/.aim/sdk_credentials.json`. Neither reads the records the Python SDK keeps in the system key store. Once the Python SDK has moved a file, which any command that reads a stored key or token does (`aim-sdk status` too), those SDKs find a reference there with no token or key, so the sign-in and the agent's key are no longer theirs to read. To share one home folder with them, set `AIM_KEY_STORE=file` before the Python SDK first runs there, and on every run after. This release has no command that writes a moved record back to a file.

With the file key store, a file that holds a reference is not deleted, because the key or token it names is still in the system key store: `aim-sdk logout` prints that the stored credentials could not be removed and exits 1, and `delete_agent_credentials` returns `False`. Nor is one written over: a sign-in or an agent's key saved under the same name is not stored, the SDK prints why, and a token that a downloaded SDK carries is used for that run only. A key that is stored and cannot be read is not taken for no key: when an agent's file is a reference whose key the run cannot read, `secure()` and `register_agent()` raise `ConfigurationError` before any request, and when the token's file is a reference the run could not store over, `aim-sdk login` exits 1 before any request. No public key on the server is replaced, and no agent or sign-in is made that could not be kept. A run that uses the system key store removes both the record and the reference. Where no run can reach that key store, as with a copy of `~/.aim` on another machine, remove the reference by hand before you sign in or register there. Removing a reference by hand leaves the key or token in the key store, so wherever the file is a reference, whichever key store the run uses, the SDK's recovery messages name `aim-sdk logout` and `delete_agent_credentials` in place of `rm`.

The keys are software keys in both key stores: the SDK generates them and signs with them, and the key store keeps them. In the system key store each record is kept with the name of its signature algorithm. No key is bound to hardware.

The private key is returned **once** at registration. The SDK saves it locally. Losing the private key means rotating credentials via the dashboard.

To force a fresh registration that bypasses the local cache and reconnects to the backend:

```python
agent = secure("my-agent", force_new=True)
```

`force_new=True` is for credential rotation, debugging, or post-database-reset recovery. To create an entirely new agent, use a different name.

## CLI commands

The SDK ships with a small CLI for authentication and status:

```bash
aim-sdk login                    # OAuth to AIM Cloud
aim-sdk login --url <URL>        # OAuth to self-hosted instance
aim-sdk init                     # Register my-first-agent with $AIM_BOOTSTRAP_TOKEN
aim-sdk init --url <URL> --name <name>  # ... on a self-hosted instance, with another name
aim-sdk demo                     # Register a demo agent, watch your dashboard come alive
aim-sdk demo --interactive       # Full menu: security demos, JIT approval, MCP
aim-sdk demo --cleanup           # Delete the demo agent again
aim-sdk run -- <program>         # Register an agent program that does not call the SDK, run it, report what it does
aim-sdk run --name <name> --quiet -- <program>  # ... under another name, without the line that names the agent
aim-sdk logout                   # Revoke the session on the server, clear ~/.aim/sdk_credentials.json
aim-sdk status                   # Show the SDK sign-in and the agents saved on this machine
aim-sdk --version                # Show SDK version
```

2.0.3 has `login` with `--url` and `--force`, `logout`, `status`, `version` and `--version`; it does not have `init`, `demo`, `help`, `status --json`, `version --json`, `login --no-browser` or `login --allow-http`, which are in 3.0.0 and later. `run` is in no release yet: neither 2.0.3 nor 3.0.0 has it, and a source build of this repository does.

The demo agent registers in your own organization under agent type `demo`:
visibly a demo in every list, excluded from adoption and trust analytics,
and re-runs reconnect to the same agent instead of creating new ones.

`aim-sdk run -- <program> [argument ...]` runs a Python agent program that has no line about AIM:

- **Name.** `--name <name>`, else the program's file name without `.py`: `agent` for `python agent.py`, and the module
  for `python -m <module>`. Two programs with the same file name are the same agent, so give one of them a `--name`.
  No other argument of the program is read.
- **Registration.** As `secure("<name>")` registers: with the stored sign-in, or by the platform's token when
  `AIM_ENROLL_URL` is set. With neither, the command says to run `aim-sdk login`, starts nothing and exits 1. It never
  starts a sign-in itself.
- **What is reported.** What the hooks report after `secure()`, no more: see [Auto-instrumentation](#auto-instrumentation).
  A hook is installed when the program imports the library. With LangChain and CrewAI that includes tool input and output.
- **Where it goes.** LangChain tool runs and CrewAI task completions go to AIM. OpenAI and Anthropic calls go to the
  security log, as after `secure()`, and under `run` that log is written to the file `AIM_SECURITY_LOG_FILE` names
  and nowhere else: `AIM_SECURITY_LOG_STDOUT` and a handler on your root logger get no copy, since the program's
  output is left as it is. With no `AIM_SECURITY_LOG_FILE` set those calls are recorded nowhere, and the line before
  the program starts ends with
  `; OpenAI and Anthropic calls are recorded nowhere: the security log has no file (AIM_SECURITY_LOG_FILE)`.
  The SDK's other lines stay out of the program's output too, and are written nowhere: the warning for a library
  whose hook could not be installed, the warning for an `AIM_ENFORCEMENT_TIMEOUT_MS` the SDK cannot read, and the
  console line of a report the server failed on. A report the server refuses is a warning in the security log's file.
- **Output.** One line on standard error before the program starts, which `--quiet` leaves out. The exit code is the
  program's, 128 plus the signal's number when a signal ended it, or 127 when the program is not found.
- **How it is loaded.** For the one process it starts, the command puts a folder of this package with a
  `sitecustomize.py` first on `PYTHONPATH`; the program and the programs it starts see `PYTHONPATH` as you set it. No
  file outside the package is written, and the agent's key goes to the program's process through a pipe.
- **Limits.** The program's Python environment must have this SDK, and `python -E`, `-I` and `-S` turn the loading off;
  the program then runs, and a line on standard error says at its end that nothing was reported. Of a program that
  starts others, the first Python process is the one that reports. That holds for a start script that puts its Python
  in the background and ends first: the command ends with the script, and the Python left running reports. While a
  process of the program is still running at that point, the line about nothing reported is left out, since it can
  still start the Python that loads. The command does not run on Windows.

The two paragraphs below describe `aim-sdk login` from 3.0.0. In 2.0.3,
`login` takes `--url` and `--force` (`-f`) only, always tries to open a browser, and answers
`aim-sdk login --no-browser` with `aim-sdk: error: unrecognized arguments: --no-browser` and exit code 2.

`aim-sdk login` exits 0 when you are signed in, 1 when the login did not complete (the code was
denied or expired, or the server refused the request), and 75 when the AIM server was unavailable:
it answered HTTP 502, 503 or 504, or gave no HTTP answer. On 75 nothing is retried or stored, so a
script can run the same command again later. `aim-sdk login --help` lists the codes.

`aim-sdk login` opens a browser only when its output is a terminal and `--no-browser` is not passed (otherwise it
prints the page and the code and says that no browser was opened), and it waits for the approval for up to the lesser
of the code's lifetime the server states and 900 seconds, exiting 1 if the code is not approved in that time.

For SecOps workflows (scanning a codebase, hardening configs, monitoring runtime), see the separate [opena2a CLI](https://github.com/opena2a-org/opena2a).

## Causal-denial telemetry (opt-in)

When a verification is denied, the SDK can join the injection cause, the
classified intent, and the authorization outcome into one local correlated
record so you can see **why** an action was blocked. It is OFF by default and
best-effort: it never changes a verdict and never adds latency to the
enforcement path. Two independent opt-ins gate it:

```python
from aim_sdk import AIMClient
from aim_sdk.telemetry import IntentInput, DetectionInput

client = AIMClient(
    agent_id="...", api_key="aim_abc123", aim_url="https://aim.opena2a.org",
    telemetry={
        "enabled": True,                       # stage 1: capture records locally
        "relay": {                             # stage 2: share indicators
            "enabled": True,                   #   (separate, explicit opt-in)
            "package_name": "my-service",      #   self-declared sensor label
        },
    },
)

# Optional per-action inputs you supply:
client.verify_capability(
    "net:connect", resource="https://example/data",
    telemetry={
        "intent": IntentInput(intent_class="exfiltration", confidence=0.7,
                              blocked=True, source="your-intent-check"),
        "detection": DetectionInput(injection_detected=True, confidence=0.84,
                                    detector="nanomind-guard",
                                    technique_source="interim-mapping",
                                    technique_id="T-2002"),
    },
)

client.close()  # stops the managed joiner/relay threads (or use a `with` block)
```

**Two tiers, by design.** The full correlated record is authoritative and stays
on the machine (`~/.opena2a/correlated-events.jsonl`). Only an **indicator**
may leave, and only when relay sharing is opted in. Its fields are
`schemaVersion`, `sensorToken`, `eventType`, `packageName`, `runtimeEnv`,
`triggeredAt`, `daySinceInstall`, `enforcementOutcome` and `agentCategory`, and
when set `packageVersion`, `techniqueId`, `techniqueSource` and
`detectionConfidence`. `sensorToken` is a hash of the host name, the user name
and a salt kept on the machine: it is the same on every report from one
install. Identifiers (agent ID, resource, capability, credential references,
payloads, the correlation key) are never shared, and the relay egress-validates
technique fields before transmission. Only `denied_injection_attempt`
indicators are uploaded, to the Registry's public, count-only endpoint.

**Producer only, never on the deny path.** Detection output is an inference the
seam records; it never enters `verify_action` or any policy-decision deny path,
and the modules that decide allow/deny (`aim_sdk.enforcement`,
`aim_sdk.decision`) do not import the seam.

**Port stage.** `aim_sdk.telemetry` is stage 1 of 3 of the ARP runtime-protection
port (tracked in issue #441), ported schema-identical to the TypeScript
reference in `sdk/typescript/src/telemetry` so both SDKs write the same
`correlated-events.jsonl`. Stage 2, the guard-socket client, is
`aim_sdk.telemetry.guard` (below). Of stage 3 (the engine port: event engine,
runtime twin, coordinator, monitors, interceptors), the event engine and the
process, network and filesystem interceptors and monitors are part of this
package, as `aim_sdk.telemetry.event_engine`, `aim_sdk.telemetry.interceptors`
and `aim_sdk.telemetry.monitors` (below); the runtime twin (L1) and the
coordinator (L2) are not ported yet. A drift suite (`tests/test_arp_drift.py`)
replays reference cases produced by the TypeScript engine, interceptors and
monitors through both and fails on any difference. See the module docstring for the boundary.

**Guard-socket client.** `NanoMindGuardClient` sends text to the NanoMind-Guard
daemon as one JSON line over its AF_UNIX socket (`NANOMIND_GUARD_SOCK`, default
`/tmp/nanomind-guard.sock`) and returns a `GuardVerdict` built only from the
fields the daemon's Ed25519+ML-DSA-44 signature covers. It returns `None`, never
a benign verdict, when the socket is absent, symlinked or silent, when the reply
is unsigned, signed with another algorithm or key, for different text, or older
than five minutes, and when no guard public key is configured. Checking the
ML-DSA half needs the `pqc` extra (`liboqs-python`); without it every call
returns `None`. There is no fallback to downloading the model from HuggingFace.

```python
from aim_sdk.telemetry import GuardPublicKey, NanoMindGuardClient

guard = NanoMindGuardClient(GuardPublicKey.from_encoded(guard_public_key_json))
verdict = guard.classify(text)   # GuardVerdict or None
```

**Event engine.** `EventEngine` is the L0 rule engine of the TypeScript ARP
(`sdk/typescript/src/arp/engine`), ported on its own. `emit` stamps an event,
passes it to every `on_event` handler, evaluates the alert rules (the TS
defaults unless you pass `rules`), and passes one `EnforcementResult` per
matched rule to every `on_enforcement` handler. Events from two or more monitor
sources within 60 seconds raise one synthetic correlation event. Without an
executor a matched action is not carried out (`outcome="not-executed"`). Nothing
in the SDK creates an engine or feeds it events: it is not connected to
`secure()`, `perform_action` or `verify_action`, and no monitor or interceptor
in the SDK is started for you.

```python
from aim_sdk.telemetry import EventEngine

engine = EventEngine()   # the default rules
engine.on_enforcement(lambda result: print(result.action, result.outcome))
engine.emit({"source": "process", "category": "threat", "severity": "critical",
             "description": "unexpected shell", "data": {}})
# prints: kill not-executed
```

**Interceptors.** `ProcessInterceptor`, `NetworkInterceptor` and
`FilesystemInterceptor` port the TypeScript ARP interceptors of the same names
(`sdk/typescript/src/arp/interceptors`). Once you call `start()`, each wraps the
Python calls behind one kind of operation (`subprocess.Popen` and `os.system`;
`socket.socket.connect` and `connect_ex`; `open`, `os.mkdir`, `os.unlink` and
`os.remove`), hands every call to an engine as the event the TS interceptor
emits, and then makes the call unchanged. `stop()` puts back exactly what was
there. Importing them patches nothing, and nothing in the SDK starts one. As in
the TS SDK, an interceptor never refuses a call itself: a matched rule's action
is carried out by the engine's executor, which runs before the call is made.
The AI-layer interceptors (prompt, MCP, A2A) are not ported yet.

**Monitors.** `ProcessMonitor`, `NetworkMonitor` and `FilesystemMonitor` port
the TypeScript ARP monitors of the same names (`sdk/typescript/src/arp/monitors`).
Where an interceptor sees a call as it is made, a monitor polls the host on a
daemon thread once you call `start()`: the agent's child processes from one `ps`
call (new and terminated children, suspicious binaries, children running as
root, high CPU), the host's established connections from `lsof`, `ss`,
`/proc/net/tcp` or `netstat` (suspicious hosts, new destinations outside
`allowed_hosts`, connection bursts), and the files under the watched
directories (sensitive paths, changes outside `allowed_paths`, files created,
deleted or renamed). Each emits the events the TS monitor emits. `stop()` ends
the thread; nothing in the SDK starts one.

```python
from aim_sdk.telemetry import EventEngine, FilesystemInterceptor

engine = EventEngine()
engine.on_event(lambda event: print(event.category, event.description))
fs = FilesystemInterceptor(engine)
fs.start()
try:
    open(".env").close()   # prints: violation Intercepted read of sensitive path: .env
finally:
    fs.stop()
```

## Manual mode (no OAuth)

For CI environments or pre-configured credentials, skip `aim-sdk login` and pass an API key.
API key mode always requires `aim_url`. There is no default server and no environment-variable
fallback, so `secure()` raises `ConfigurationError` if `api_key` is passed without it:

```python
agent = secure("my-agent", api_key="aim_live_...", aim_url="http://localhost:8080")
```

The key is an agent API key issued for an agent that already exists in your organization:
the `apiKey.key` value the server returns once when an agent is created from the dashboard
(or with `POST /api/v1/agents` and a signed-in member's access token), or a key minted with
`POST /api/v1/api-keys` (dashboard: API keys). `secure()` registers a new agent in that
organization through `POST /api/v1/agents` with the key in `X-API-Key`; the agent's keypair
is generated locally and saved in the local credential store, so no private key travels.
Requires a self-hosted backend built on or after 2026-08-26: the image `latest` names
qualifies, and so does every platform release from 1.1.0 on; 1.0.0 (built 2026-06-01) does not.

Or supply full credentials:

```python
from aim_sdk import AIMClient

client = AIMClient(
    agent_id="550e8400-e29b-41d4-a716-446655440000",
    public_key="<base64-Ed25519>",
    private_key="<base64-Ed25519>",
    aim_url="https://aim.opena2a.org"
)

@client.perform_action(capability="db:read")
def get_customer(customer_id): ...
```

## Enrolment with no person present

A program that starts with no person present (a job, a container, a service) gets its identity
in one call from a token its platform signed. This is in 3.0.0 and later, and
not in 2.0.3. It needs a server that has the route
`POST /api/v1/workload/enroll`, has `WORKLOAD_ENROLL_AUDIENCE` set, and stores a workload
enrolment rule that accepts the platform's tokens; see the
[route](https://github.com/opena2a-org/agent-identity-management/blob/main/docs/API.md#post-apiv1workloadenroll)
and the [rule](https://github.com/opena2a-org/agent-identity-management/blob/main/docs/DEPLOYMENT.md#workload-enrolment-rule).

```bash
export AIM_ENROLL_URL=https://aim.example.com
export AIM_ENROLL_TOKEN_FILE=/var/run/secrets/tokens/aim
```

```python
from aim_sdk import secure

agent = secure("report-runner", capabilities=["read:files"])
```

| Variable | What it holds |
|----------|---------------|
| `AIM_ENROLL_URL` | The server's address. Setting it is the signal to enrol. It is https, or http to this machine only (`localhost`, `127.0.0.1`, `[::1]`), with no user name, query string or fragment. |
| `AIM_ENROLL_TOKEN` | The token the platform signed, as text. |
| `AIM_ENROLL_TOKEN_FILE` | The path of a file that holds the token. It is read as text and the white space around it is dropped. Set exactly one of this and `AIM_ENROLL_TOKEN`. |
| `AIM_ENROLL_AUDIENCE` | The server's `WORKLOAD_ENROLL_AUDIENCE`. Optional when the token's `aud` is one string, which is then used. Needed when `aud` is a list. |

`secure()` enrols when `AIM_ENROLL_URL` is set and not empty, no `api_key` is passed, and the
machine holds no credentials: no file of this agent and no stored sign-in. It then sends one
`POST /api/v1/workload/enroll` to that address with the token, a new Ed25519 public key and a
proof that it holds the key, and with no `Authorization` and no `X-API-Key` header. The answer
is a verified agent, and `secure()` returns its client.

- **Nothing is written.** The key lives in the returned client, in memory. No credential file
  is saved, and the token and the key are in no output line and no line of the security log.
- **Each start enrols again, with a new token.** A token enrols once. By the server's rule a
  later enrolment of the same token subject and the same name is the same agent with a new
  key. Two runs of one job that enrol at the same moment replace each other's key: the key of
  the enrolment the server handled last stays.
- **The token is sent once.** No answer is retried and no redirect is followed. After a
  transport failure the outcome is unknown, and a second send of the same token would be
  answered as `replayed`.
- **A failure is an error, never another way in.** A `403` raises `AuthenticationError` with
  the server's reason code (`audience`, `no_rule`, `replayed` and the others of the API
  reference). A `503` raises `ConfigurationError` that says the server has no enrolment
  audience. Every other answer, a check that fails before the request and a transport failure
  raise `ConfigurationError`. After a failure the call starts no device sign-in and saves no
  file.
- **A stored credential wins.** With the agent's own file, a stored sign-in of the machine or
  an `api_key`, `secure()` does what it does without the variables and reads none of them. A
  machine that holds an old sign-in therefore never enrols: remove it with `aim-sdk logout`.
  `force_new=True` skips only the agent's file.
- **`AIM_ENROLL_URL` is the only signal.** `aim_url` alone never starts an enrolment, and
  neither does a token variable alone. An `aim_url` that names another server than
  `AIM_ENROLL_URL` is refused before any request.
- **Enrolment comes before the device sign-in**, also with a person at a terminal. A developer
  who exported `AIM_ENROLL_URL` in a shell gets the enrolment and its errors, and each error
  says to unset the variable to sign in as a person.
- **The token is never an argument**, so it is not written in source. It is read from the
  environment or from the file only.
- **The audience is read from the token, not checked.** The proof names the audience, and the
  server's audience can differ from the address a workload reaches it by. Without
  `AIM_ENROLL_AUDIENCE` the SDK decodes the token's `aud` and checks no signature; the server
  checks the token.

The route reads `name`, `display_name`, `description`, `agent_type` and `capabilities`. One
warning names each other argument that was given and not applied (`tags`, `metadata`,
`repository_url`, `documentation_url`, `mcp_servers`, `talks_to`, `auto_detect_mcp`, a
`version` other than the default, `sdk_token_id`). One warning names each capability the rule
did not grant.

## Examples

Working examples in [`examples/`](https://github.com/opena2a-org/agent-identity-management/tree/main/sdk/python/examples):

| Example | Shows |
|---|---|
| [`example.py`](https://github.com/opena2a-org/agent-identity-management/blob/main/sdk/python/examples/example.py) | Decorator-based verification, manual mode |
| [`example_auto_detection.py`](https://github.com/opena2a-org/agent-identity-management/blob/main/sdk/python/examples/example_auto_detection.py) | Framework + MCP auto-discovery (no backend required) |
| [`example_one_line_setup.py`](https://github.com/opena2a-org/agent-identity-management/blob/main/sdk/python/examples/example_one_line_setup.py) | Zero-config `secure()` flow (requires backend) |

Framework integration guides:
- [LangChain](https://github.com/opena2a-org/agent-identity-management/blob/main/sdk/python/docs/LANGCHAIN_INTEGRATION.md)
- [CrewAI](https://github.com/opena2a-org/agent-identity-management/blob/main/sdk/python/docs/CREWAI_INTEGRATION.md)
- [MCP servers](https://github.com/opena2a-org/agent-identity-management/blob/main/sdk/python/docs/MCP_INTEGRATION.md)

## Requirements

- Python 3.8+
- `requests` (HTTP)
- `pynacl` (Ed25519)
- `cryptography` (TLS; reads the encrypted copy of the SDK token that earlier releases wrote)
- `keyring` (the operating system's key store, for agent keys and the SDK token)
- `PyJWT` (JWT parsing)
- `rich` (optional: formats the console output)

`pip install aim-sdk`, the SDK's install line, installs all but `rich`, which the Quick start adds with the `[rich]` extra.

## Versioning

[Semantic Versioning 2.0.0](https://semver.org/). Current: `aim_sdk.__version__`, importable from any install:

```python
import aim_sdk
print(aim_sdk.__version__)
```

The SDK and the backend platform are versioned and released independently. See [docs/VERSIONING.md](https://github.com/opena2a-org/agent-identity-management/blob/main/sdk/python/docs/VERSIONING.md#backend-api-compatibility).

See [CHANGELOG.md](https://github.com/opena2a-org/agent-identity-management/blob/main/sdk/python/CHANGELOG.md) for history, [docs/VERSIONING.md](https://github.com/opena2a-org/agent-identity-management/blob/main/sdk/python/docs/VERSIONING.md) for the support policy.

## Related

- [Java SDK](https://github.com/opena2a-org/agent-identity-management/blob/main/sdk/java/README.md): same API shape, AspectJ-based decoration
- [TypeScript SDK](https://github.com/opena2a-org/agent-identity-management/blob/main/sdk/typescript/README.md): local-or-server mode
- [opena2a CLI](https://github.com/opena2a-org/opena2a): codebase auditing, credential migration, runtime monitoring
- [AIM backend](https://github.com/opena2a-org/agent-identity-management): server, dashboard, deployment
- [aicomply](https://github.com/opena2a-org/aicomply): content-compliance companion (`pip install aicomply`); `@guard_io`/`@guard_output` scan the PII, credentials, and regulated data an agent reads and emits, complementing AIM's `@agent.perform_action` capability checks (AIM authorizes the action; aicomply inspects the content)

## License

Apache-2.0. See [LICENSE](https://github.com/opena2a-org/agent-identity-management/blob/main/LICENSE).
