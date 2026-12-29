# AIM: instructions for an AI coding assistant

This file is for an AI coding assistant helping a developer start using AIM (Agent Identity Management). It says how to get a first agent protected, what the developer will see, what does not work yet, and where things are in this repository. Each statement here is taken from a file in this repository and links to it; when this file and the linked file disagree, the linked file is right.

## What AIM is

If an AI agent calls tools, AIM gives each agent an identity, checks each action against what the agent was granted, and leaves a signed record of each step ([README](README.md)). It runs as a server (AIM Cloud at `aim.opena2a.org`, or self-hosted) with a web dashboard, and agents talk to it through the Python, Java and TypeScript SDKs.

## Shortest path: a protected agent in Python

These are the README quick start's commands and calls ([README.md](README.md#quick-start), [sdk/python/README.md](sdk/python/README.md#quick-start)).

1. Install the SDK and sign in:

   ```bash
   pip install "aim-sdk[rich]"
   aim-sdk login                              # OAuth to aim.opena2a.org
   aim-sdk login --url http://localhost:8080  # or to your self-hosted AIM
   ```

   The `[rich]` extra is optional and only formats the output; plain `pip install aim-sdk` prints the same fields in a panel.

2. Register the agent, in a Python session, with the capability it holds:

   ```python
   from aim_sdk import secure
   agent = secure("my-first-agent", capabilities=["db:read"])
   ```

   `secure()` generates an Ed25519 keypair, registers the agent with the AIM server, and stores credentials at `~/.aim/`, or from aim-sdk 3.0.0 in the system key store where one works.

3. Have an administrator verify the agent: in the dashboard, under Agents.

4. Protect a function with that capability and call it:

   ```python
   customers = {42: {"name": "Ada Lovelace", "plan": "team"}}

   @agent.perform_action(capability="db:read")
   def get_customer(customer_id):
       return customers[customer_id]

   get_customer(42)
   ```

   `@perform_action` signs each call, has the server check it against the agent's granted capabilities and the organization's security policies (step 1 of the 5-step Fine-Grained Authorization engine, [docs/server-features.md](docs/server-features.md#5-step-fine-grained-authorization)), and logs the outcome in the audit log.

### What the developer will see

- After `secure(...)`, the SDK prints `Agent registered: my-first-agent` with `Status: ○ pending`, a trust score and the capabilities ([full output](docs/captures/quick-start.txt)).
- The agent starts `pending` until an administrator verifies it under Agents in the dashboard.
- A new organization starts in **monitoring mode**. There, a pending agent's call runs and AIM raises an `Unverified Agent Action (Monitoring Mode)` alert, and a call for a capability the agent was not granted (for example `db:write` when it holds only `db:read`) runs and is recorded.
- In **strict mode**, every call of a pending agent is refused with `Agent not verified - all actions denied` until it is verified, and a call for an ungranted capability is refused before the function body runs: the decorator raises `aim_sdk.exceptions.ActionDeniedError` with the reason, files a capability request, and the audit log records the denial. `ActionDeniedError` is a `PermissionError`.
- Strict mode is one setting an administrator turns on per organization: dashboard, Security, then Policies, Global Enforcement Mode: Strict (or `PUT /api/v1/admin/enforcement-settings` with `{"enforcementMode": "strict"}`).
- Advise verifying the agent before its first call: on a strict-mode organization, calls refused while pending count against the agent's trust score, and a denied call after that can suspend it ([docs/quick-start.md](docs/quick-start.md#see-it-work)).
- To permit a refused capability, grant it to the agent in the dashboard under Agents.

## Limits already stated in the repository

Tell the developer about these instead of working around them silently.

- **Sign-in differs between aim-sdk 2.0.3 and 3.0.0.** aim-sdk 3.0.0 and later, like the SDK built from this repository, signs in with a device code: `aim-sdk login` prints a code that the developer approves on the dashboard's `/device` page. aim-sdk 2.0.3 and earlier has no device sign-in: `aim-sdk login --url http://localhost:8080` prints `Opening browser for authentication...` and an `/auth/login?...` address, then waits, and the server registers no `/auth/login` route. `aim-sdk --version` prints the installed version. On a self-hosted server, with a version before 3.0.0, use [Sign in from your dashboard](docs/quick-start.md#sign-in-from-your-dashboard) (download the Python SDK under Developers, then SDK & docs, and copy its `.aim/sdk_credentials.json` to `~/.aim/`); [#789](https://github.com/opena2a-org/agent-identity-management/issues/789) tracks publishing this repository's SDK to PyPI.
- **Output differs.** aim-sdk 3.0.0, like the SDK built from this repository, prints `[OK]` where aim-sdk 2.0.3 prints `✓`.
- **CLI commands differ.** aim-sdk 2.0.3 has `login` (with `--url` and `--force`), `logout`, `status`, `version` and `--version`. `init`, `demo`, `login --no-browser` and `login --allow-http` are in 3.0.0 and later, and in a source build: from the root of a clone, `pip install "./sdk/python[rich]"` ([sdk/python/README.md](sdk/python/README.md#cli-commands)).
- **The default mode does not block.** In monitoring mode an ungranted capability runs; the refusal needs strict mode (above).
- **The policy name in a denial varies.** On a stack started from the quickstart defaults, the reason names the built-in `default_policy` instead of 'Capability Violation Detection'.
- **The self-hosted quickstart is not pinned.** `scripts/quickstart.sh` runs from `main` and starts the `aim-server` and `aim-dashboard` images at their `latest` tags; nothing on that path is pinned or verified, so read the script and the compose file first ([README](README.md#install-aim-self-hosted)).
- **TypeScript has no `secure()` call.** Local mode (no server) is in the TypeScript package `@opena2a/aim-core` only. In `@opena2a/aim-sdk` 1.3.1 and earlier, the server client, `verifyAction` does not complete against a self-hosted server; from 1.4.0 it does ([sdk/typescript/README.md](sdk/typescript/README.md#local-mode-with-opena2aaim-core)).
- **Java installs as a Maven dependency or from source.** The `sdk-java-v2.0.0` release tag publishes `org.opena2a:aim-sdk` 2.0.0 to Maven Central, and no earlier version is there ([dependency lines](sdk/java/README.md#maven)). When Maven does not find it, that tag is not published yet: `cd sdk/java && mvn install` ([README](README.md#sdks)).

## Self-hosted AIM

From the [README](README.md#install-aim-self-hosted):

```bash
curl -sSLO https://raw.githubusercontent.com/opena2a-org/agent-identity-management/main/scripts/quickstart.sh
bash quickstart.sh
```

It needs Docker running, `openssl` and `curl`, writes the compose file and a `.env` of generated secrets to `./aim`, and brings up `aim-server`, `aim-dashboard`, PostgreSQL and Redis. Dashboard at `localhost:3000`, API at `localhost:8080`; login credentials print at the end of the run. Then sign in with `aim-sdk login --url http://localhost:8080` (or from the dashboard, as above).

## Where things are

| Path | What to read there |
|---|---|
| [README.md](README.md) | The quick start, deployment modes, SDK table and self-hosted install. Start here. |
| [apps/backend/](apps/backend/) | The Go API server; [apps/backend/README.md](apps/backend/README.md) has its layout (`cmd/server`, `internal/application`, `internal/domain`, `internal/interfaces/http/handlers`) and how to run its tests. |
| [apps/web/](apps/web/) | The web dashboard (Next.js); pages are under `apps/web/app/` (for example `dashboard/agents`, `dashboard/sdk`, `device`). |
| [sdk/python/](sdk/python/) | The Python SDK (`aim_sdk`, CLI `aim-sdk`); [its README](sdk/python/README.md) covers decorators, enforcement mode, CLI commands and manual mode. |
| [sdk/java/](sdk/java/) | The Java SDK (`AIMClient.secure`, `@SecureAction`); see [its README](sdk/java/README.md). |
| [sdk/typescript/](sdk/typescript/) | The TypeScript server client `@opena2a/aim-sdk`, and a pointer to local mode with `@opena2a/aim-core`; see [its README](sdk/typescript/README.md). |
| [docs/quick-start.md](docs/quick-start.md) | The longer quick start: sign-in from the dashboard, the sign-in limit of aim-sdk 2.0.3, what each decision looks like in the audit log. |
| [docs/API.md](docs/API.md) | The REST API reference; [docs/api/direct-api-usage.md](docs/api/direct-api-usage.md) for calling it without an SDK. |
| [docs/USE-CASES.md](docs/USE-CASES.md) | All the jobs AIM does, each linked to a page in [docs/use-cases/](docs/use-cases/) (register, audit, enforce capabilities, embed in an app, fleet governance). |
| [docs/server-features.md](docs/server-features.md) | Server-side features: 5-step authorization, trust-gated capabilities, MCP attestation, privileged access, SIEM adapters, trust scoring. |
| [docs/troubleshooting/](docs/troubleshooting/README.md) | Authentication, registration, dashboard and connectivity problems. |
| [docs/DEPLOYMENT.md](docs/DEPLOYMENT.md) | Image tags, building from source and the first administrator on other setups. |
| [examples/](examples/README.md) | Runnable integrations: flight search agent, LangChain CRUD agent, MCP server demo, A2A multi-agent demo. |
| [scripts/quickstart.sh](scripts/quickstart.sh) | The self-hosted quickstart script. |
| [docker-compose.quickstart.yml](docker-compose.quickstart.yml) | The compose file the quickstart stack runs. |

## Java and TypeScript

- **Java:** `AIMClient.secure("my-first-agent")` registers the agent, and `agent.performAction(...)` or the `@SecureAction(capability = ...)` annotation (with AspectJ) protects a call. Installation, credentials and the API: [sdk/java/README.md](sdk/java/README.md).
- **TypeScript:** there is no `secure()` call. To check capabilities and keep an audit log with no server, use local mode with `@opena2a/aim-core` ([sdk/typescript/README.md](sdk/typescript/README.md#local-mode-with-opena2aaim-core)). The server client `@opena2a/aim-sdk` registers an agent and verifies each action with separate calls ([sdk/typescript/README.md](sdk/typescript/README.md)); read its stated limits there before using it against a self-hosted server.
