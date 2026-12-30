# From install to a first result, and on to enforcement, with no edit of the application's code: Design Note

- Status: draft for the maintainers' decision. This note changes no code. Part 1 says what exists today. Parts 2 and 3 are a proposal, and nothing in them is built.
- Date: 2026-12-30
- Audience: the maintainers, and whoever builds a step of Part 3.
- Marks: everything said about existing code was read at commit `656aa2e25274bccdb9739974c154051c67ac7fd8` and carries a path and a line. A name in a code span exists at that commit. A name this page proposes (a command, a setting, a file or a function that does not exist yet) is written in bold, and not as code. Words that were searched for stand in quotation marks.

---

## The problem

To bring an application under AIM today, a developer finds the functions that matter and calls the SDK there. That search is what stops a trial, and a trial of a security tool is won or lost on the time from install to the first result. This page plans that time for the three SDKs. It decides how an application comes under AIM with no edit of its own code: a first useful result within minutes of the install, and enforcement a few acts later.

Part 1 maps what the default path does today. Part 2 takes twelve decisions, each with its reason. Part 3 orders the build. Two closing lists say which routes were not walked and what could not be held at the source.

## Part 1. What exists: a map of the default path

The default path is the entry point alone: every setting at its default, and not one further call typed. For Python that is `aim-sdk run -- python agent.py`, or one call of `secure()` in the program. A boundary is a place where a call can be seen: the tool dispatch of two agent frameworks, the two model clients, the MCP client, and the MCP server (the application itself serves tools).

How the Python default path starts:

- `aim-sdk run` registers the agent with `auto_hooks=False` (`sdk/python/aim_sdk/run_command.py:173`), and the started program installs the hooks as each library is imported (`sdk/python/aim_sdk/run_command.py:435-448`). `secure()` installs them itself: its `auto_hooks` starts as True (`sdk/python/aim_sdk/client.py:5084`).
- The hooks are four: `langchain`, `crewai`, `openai`, `anthropic` (`sdk/python/aim_sdk/auto_hooks.py:418-423`). The module's own description of them is at `sdk/python/aim_sdk/auto_hooks.py:7-9`: instrumentation, with each wrapped call proceeding unchanged. Search S0 below is the check of that.
- On a machine that is not signed in, the command prints one line and stops before the program starts (`sdk/python/aim_sdk/run_command.py:82-86`, `:162-170`). On Windows it stops the same way (`:199-201`).

In the table a short path is read from the SDK's own source folder: `sdk/python/aim_sdk/` for rows 1 to 6, `sdk/typescript/src/` for rows 7 to 12, `sdk/java/src/main/java/org/opena2a/aim/` for rows 13 to 18. A citation that starts with a colon names the file of the citation before it. R1 and M1 are the two notes under the table, and S0 to S11 the searches under those.

| row | boundary | entry point on the default path | what is recorded, and where the record goes | the setting, and its default | what the developer types today to get a refusal |
| --- | --- | --- | --- | --- | --- |
| 1 | Python, tool dispatch of `langchain` | `aim-sdk run -- python agent.py`, where the started program installs the hook (`run_command.py:435-448`), or one call of `secure()` (`client.py:5084`). | Under the default of `auto_hooks`: after each finished tool call, one verification request with the tool's name, sent to the AIM server once the tool has run (`integrations/langchain/callback.py:133-155`). The tools' names and classes go to a proposal file when the program calls `observe_tools()` (`tool_observation.py:252`), a call the default path does not make (`auto_hooks.py:390-392`). | `auto_hooks` of `secure()`, default True (`client.py:5084`). Under `aim-sdk run` the hook is installed with the default of every setting (`run_command.py:173`). | Wrap each tool in `AIMToolWrapper` (`integrations/langchain/tools.py:13`) or decorate it with `aim_verify` (`integrations/langchain/decorators.py:12`). Refused by rule R1; its setting is `AIM_STRICT_MODE`, default unset. |
| 2 | Python, tool dispatch of `crewai` | As row 1. | Under the default of `auto_hooks`: one verification request to the AIM server for each completed task: the hook sets a callback on each task (`auto_hooks.py:184-190`, `integrations/crewai/callbacks.py:100`). For a hook at the tool call itself, see S2. | As row 1. | Start the crew through `AIMCrewWrapper`, which refuses the whole run (`integrations/crewai/wrapper.py:102-141`), or decorate a task with `aim_verified_task` (`integrations/crewai/decorators.py:14`). The refusal follows the server's answer; the setting is the organisation's mode, default `monitoring` (M1). |
| 3 | Python, model client `openai` | As row 1. | One line for each `chat.completions.create` call, with the model's name, in the SDK's security log (`auto_hooks.py:210-221`). Under `aim-sdk run` the line is dropped while `AIM_SECURITY_LOG_FILE` is unset, which is its default, and the command says so on the line that names the agent (`run_command.py:91-93`). | `AIM_SECURITY_LOG_FILE`, default unset; `AIM_SECURITY_LOG_STDOUT`, default off; `AIM_SECURITY_LOGGING_ENABLED`, default on (`security_logging.py:815-818`). | The hook passes each call on (`auto_hooks.py:222-224`). The developer wraps the call in `perform_action` (`client.py:3992`). Refused by rule R1; its setting is `AIM_STRICT_MODE`, default unset. |
| 4 | Python, model client `anthropic` | As row 1. | As row 3, for each `messages.create` call (`auto_hooks.py:245-256`). | As row 3. | As row 3; the hook passes each call on at `auto_hooks.py:257-259`. |
| 5 | Python, MCP client | The default path installs its hooks for four packages (`auto_hooks.py:461-466`). For the MCP package, see S1. | On the default path, see S1. When the program calls `verify_mcp_action`, a call that is absent by default, one verification request for the server and the action (`integrations/mcp/verification.py:12-82`). | A call the developer writes; its default is that it is absent (S1). | Call `verify_mcp_action` before each MCP call, or use `MCPActionWrapper` (`integrations/mcp/verification.py:143`). The refusal follows the server's answer; the setting is the organisation's mode, default `monitoring` (M1). |
| 6 | Python, MCP server | See S3. | See S3: 0 hits, so the default path has 0 records at this boundary. | Not applicable: S3 finds 0 hooks to set. | Decorate each served function with `aim_verify` (`decorators.py:45`). Refused by rule R1; its setting is `AIM_STRICT_MODE`, default unset. |
| 7 | TypeScript, tool dispatch, first framework | The package's entry exports `AIMClient`, `createClient` and `registerAgent` (`index.ts:70`). For a `secure()`, see S4. For a hook on a framework or a model client, see S5. | See S5: 0 hits, so the default path has 0 records at this boundary. | Not applicable: S5 finds 0 hooks to set. | Call `verifyAction` on the client before each tool call (`client/AIMClient.ts:556`). It throws on `denied` and on `pending` and returns on `auto-approved` (`:547-551`). The setting is the organisation's mode, default `monitoring` (M1). |
| 8 | TypeScript, tool dispatch, second framework | As row 7. | As row 7. | As row 7. | As row 7. |
| 9 | TypeScript, first model client | As row 7. | As row 7. | As row 7. | As row 7. |
| 10 | TypeScript, second model client | As row 7. | As row 7. | As row 7. | As row 7. |
| 11 | TypeScript, MCP client | The developer constructs `AgentRuntimeProtection` in the program (`arp/index.ts:334`), and it adds `MCPProtocolInterceptor` when `aiLayer.mcp.enabled` is set (`arp/index.ts:473-474`). The shipped command has `init`, `telemetry`, `version` and `help` (`arp/cli/aim-arp-main.ts:46-62`). | With `aiLayer.mcp.enabled` set, the interceptor scans MCP tool calls for three classes of pattern and holds a list of allowed tools (`arp/interceptors/mcp-protocol.ts:7-12`). Where its events are kept was not read (see "Not verified"). | `aiLayer.mcp.enabled`, read as optional (`arp/index.ts:473`). Its value in a loaded configuration was not read. | As row 7. |
| 12 | TypeScript, MCP server | `ARPProxy` stands between clients and an upstream service (`arp/proxy/server.ts:99-103`). Its command `proxy` is at `arp/cli/index.ts:39`. For that file in the build, see S6. | Alerts: with `blockOnDetection` at its default, unset, the proxy reports (`arp/proxy/server.ts:103`). | `blockOnDetection`, an optional field, default unset (`arp/types.ts:494`). | Construct `ARPProxy` in a program of the developer's own with `blockOnDetection` set, which by default it is not (`arp/proxy/server.ts:541`). |
| 13 | Java, tool dispatch, `langchain4j` | The developer constructs `AIMToolExecutor`, registers each tool and calls `execute` (`integration/langchain4j/AIMToolExecutor.java:27-37`). For a Java agent, see S7. For an auto-configuration, see S8. | Each execution, in the SDK's security log, with logging at its default, enabled (`integration/langchain4j/AIMToolExecutor.java:233`, `:257`, `:274`). | The log's four variables (`security/SecurityLogger.java:136-139`); logging starts enabled (`:62`). | As built the block is off and the threshold is CRITICAL (`integration/langchain4j/AIMToolExecutor.java:64-65`). Two calls switch a refusal on: `setBlockHighRisk(true)` (`:339`) and `setApprovalThreshold` with a lower level (`:330`). |
| 14 | Java, tool dispatch, `spring` | The developer constructs `AIMFunctionCallingAdvisor`, registers each function and calls `execute` (`integration/spring/AIMFunctionCallingAdvisor.java:91`, `:116`). | Each execution, in the SDK's security log, with logging at its default, enabled (`integration/spring/AIMFunctionCallingAdvisor.java:130`, `:150`). | As row 13. | As built the block is off and the threshold is CRITICAL (`integration/spring/AIMFunctionCallingAdvisor.java:67-68`). `setBlockWithoutApproval(true)` switches a refusal on at the threshold's level and above (`:247`); `requireApprovalFor` moves the threshold (`:238`). |
| 15 | Java, model client, `langchain4j` | The developer constructs `AIMChatModelListener` and calls `onRequest` and `onResponse` around the model call (`integration/langchain4j/AIMChatModelListener.java:92`, `:133`). | Each request and answer, in the SDK's security log, with logging at its default, enabled (`integration/langchain4j/AIMChatModelListener.java:113`, `:164`). | As row 13. | The developer wraps the model call in `performAction`, which throws when the verification fails (`client/AIMClient.java:1401-1403`). The setting is the organisation's mode, default `monitoring` (M1). |
| 16 | Java, model client, `spring` | The developer constructs `AIMChatClientInterceptor` and calls it around the model call (`integration/spring/AIMChatClientInterceptor.java:54`). | Each request and answer, in the SDK's security log, with logging at its default, enabled (`integration/spring/AIMChatClientInterceptor.java:110`, `:149`). | As row 13. | As row 15. |
| 17 | Java, MCP client | The developer calls the static methods of `MCPIntegration` (`integrations/mcp/MCPIntegration.java:91`, `:277`, `:345`). | A tool's use, when the program calls `recordToolUsage`, a call that is absent by default (`integrations/mcp/MCPIntegration.java:277`). Where the record goes was not read (see "Not verified"). | A call the developer writes; its default is that it is absent (S7, S8). | Call `verifyAction` and refuse on false: it answers a boolean (`integrations/mcp/MCPIntegration.java:345`). The setting is the organisation's mode, default `monitoring` (M1). |
| 18 | Java, MCP server | See S9. | See S9: 0 hits, so the default path has 0 records at this boundary. | Not applicable: S9 finds 0 hooks to set. | As row 15, around each served tool. |

Notes.

- R1. The Python entry points that verify before they run go through one rule (`sdk/python/aim_sdk/enforcement.py:4-7`). By its table (`sdk/python/aim_sdk/enforcement.py:22-29`) a denial is refused in every mode, and an answer that could not be had is refused in strict mode and passed with a warning in monitoring mode. `AIM_STRICT_MODE` is the local switch to strict. Unset, which is its default, it does not apply (`sdk/python/aim_sdk/strict_mode.py:87-90`).
- M1. An organisation's mode starts as `monitoring` (`apps/backend/migrations/054_add_enforcement_mode_to_organizations.sql:5`) and is changed through `enforcement-settings` (`apps/backend/cmd/server/main.go:2304-2305`).

Searches. Each was run with git's grep on the tree of the commit named at the top. The claim is the search and its count.

- S0. "raise" as a word, in `sdk/python/aim_sdk/auto_hooks.py`: 4 hits. Three are in descriptions (`:8`, `:45`, `:437`) and one is in `PolicyCache.check` (`:123`). 0 are in a hook's wrapper.
- S1. "mcp", any case, in `sdk/python/aim_sdk/auto_hooks.py` and `sdk/python/aim_sdk/run_command.py`: 0 hits.
- S2. "crewai", any case, in `sdk/python/aim_sdk/tool_observation.py`: 0 hits. The tool boundaries `observe_tools()` supports are listed at `sdk/python/aim_sdk/auto_hooks.py:390-392`: one key, `langchain`.
- S3. "FastMCP" or "mcp.server", any case, under `sdk/python/aim_sdk`: 0 hits.
- S4. "secure(" as a word, under `sdk/typescript/src`: 0 hits.
- S5. An import or a require of "openai", "@anthropic-ai/sdk", "@langchain/" and a name, "langchain", "llamaindex", "crewai" or "@modelcontextprotocol/" and a name, under `sdk/typescript/src`: 0 hits.
- S6. "arp/cli/index" in `sdk/typescript/tsup.config.ts`: 0 hits. The build's entries are at `sdk/typescript/tsup.config.ts:4-10`.
- S7. "premain" or "javaagent", any case, under `sdk/java`: 0 hits.
- S8. "AutoConfiguration", any case, under `sdk/java`: 0 hits.
- S9. "McpServerFeatures", "McpSyncServer" or "tools/call", any case, under `sdk/java/src/main`: 0 hits.
- S10. "aim-proposed-policy", "DEFAULT_PROPOSED_POLICY_FILE" or "PROPOSED_POLICY_KIND", under `sdk` and `apps`, with tests and Markdown left out: 8 hits, each in `sdk/python/aim_sdk/tool_observation.py`.
- S11. "/policies" in the Go files of `apps/backend/cmd/server` that are not tests: 1 hit, `apps/backend/cmd/server/main.go:2663`.

Where the step from a proposed policy to an enforced one is missing. `observe_tools()` writes `aim-proposed-policy.json` (`sdk/python/aim_sdk/tool_observation.py:42`), and the file's own description calls it a proposal (`sdk/python/aim_sdk/tool_observation.py:18-19`). By S10 the file has one writer and 0 readers. The hooks are instrumentation (S0), and the policy they would fetch is the route that `PolicyCache` names (`sdk/python/aim_sdk/auto_hooks.py:29-33`): by S11 the server registers one route whose path holds "/policies", the a2a evaluation at `apps/backend/cmd/server/main.go:2663`, which is another route. On the server a decision passes `verify-capability`, `log-capability` and `authorize` (`apps/backend/cmd/server/main.go:2187-2190`), the organisation's `enforcement-settings` (`:2304-2305`) and its `security-policies` (`:2335-2340`); by S10 the proposal is read by 0 of them. So three pieces are missing between a proposal and a refusal: an act that approves a proposal, a form of the approved policy that a decision reads, and a point in the hook where that decision is taken before the tool runs. Part 3 starts there.

## Part 2. Decisions

### 1. Where the gate sits

The gate sits at two boundaries inside the process: the framework's tool dispatch and the model client's call. No tool of ours inserts a call into an application's code, rewrites one of its files or opens a change against it.

- At the tool boundary the gate decides one call, from the tool's name and its class. A refusal is raised into the framework as the tool's error. The framework and the model see a failed tool, and the rest of the run goes on.
- At the model client's boundary the gate reads the two things the hook already holds: the tools a request offers and the tool calls an answer asks for. This is where a tool call is seen when the program dispatches by hand (decision 12). In ENFORCE, an answer that asks for a refused tool with no tool hook behind it is not handed to the program: the refusal is raised from the model call.
- The decision is taken in the process, from the approved policy (decision 4). The server is told afterwards, in batches. It is not asked for each call.

Reason. The hooks already stand at these two boundaries on the default path (`sdk/python/aim_sdk/auto_hooks.py:418-423`), and the tool hook wraps the two methods every executor crosses (`sdk/python/aim_sdk/auto_hooks.py:292-295`). What is missing is a decision, not a place. Editing code was set aside for three reasons. A tool that writes to a repository needs an access a trial has not earned. An inserted call is a change the developer has to read, which brings the search back. And an edit goes stale when the code moves, while a hook at a boundary does not. A local decision keeps the identity server out of the path of a call, the limit that section 1 of `docs/design/unregistered-agents.md` records.

### 2. Three stages

| stage | what the gate does | what the developer sees |
| --- | --- | --- |
| OBSERVE | Decides nothing. Records each tool with its class, and each call. | The agent, its tools and their classes, when the run ends. |
| SHADOW | Computes each decision from the approved policy and records it. The call proceeds whatever the answer. | One "would have been refused" line for each call ENFORCE would refuse, with the tool, the class and the reason. |
| ENFORCE | Computes the same decision and applies it. | The refusal as the tool's error, and the same line without "would have been". |

One act moves a stage. **aim-sdk policy approve** moves an agent from OBSERVE to SHADOW. **aim-sdk stage enforce** moves it to ENFORCE. **aim-sdk stage shadow** and **aim-sdk stage observe** move it back. The stage is read from the setting **AIM_STAGE**, else from the agent's approved policy, else it is OBSERVE. A value that is not one of the three stops the start, with a line that names the three: a program does not run in a stage nobody chose. Where two sources name a stage, a platform and a developer for instance, the stricter one holds.

SHADOW and ENFORCE run the same code up to the last line. One function returns the decision, and the stage says what is done with it.

Reason. A refusal nobody saw in SHADOW is found in production. The SDK's present rule already keeps deciding apart from applying: in the table of `sdk/python/aim_sdk/enforcement.py:22-29` monitoring mode runs and warns where strict mode blocks. SHADOW gives the developer the same for a tool policy, on their own machine, before anything is refused. The stricter of two stages holds because `AIM_STRICT_MODE` already works that way: it can make a program stricter than its organisation and cannot make it looser (`sdk/python/aim_sdk/strict_mode.py:80-90`). One act for each stage, because each further act loses part of a trial's audience.

### 3. Three rings

| ring | what switches it on | whose act | where the identity comes from |
| --- | --- | --- | --- |
| One program | `aim-sdk run -- python agent.py` | The developer, at a terminal. | The developer's sign-in, or none yet (decision 10). |
| One service | One import at the top of the entry module, **import aim_sdk.auto**. Or one environment setting: the folder that **aim-sdk start-path** prints, added to the path Python imports from. | The service's owner, in the service's start configuration. | The service's own registration. |
| A platform | An injected start, set once at deploy for many services: the same folder for Python, the --import flag for Node given through NODE_OPTIONS, an agent for Java given through JAVA_TOOL_OPTIONS. | The platform team. | Workload enrolment. |

A platform's stage is a floor: a service may be stricter than its platform and not looser (decision 2). A platform sets **AIM_STAGE** beside the injected start, and each service keeps its own agent and its own approved policy.

Reason. The platform ring is built on two things that exist. `aim-sdk run` already loads the SDK into a program through a `sitecustomize` module in a folder it puts on the path (`sdk/python/aim_sdk/_child_start/sitecustomize.py:4-9`), so the platform ring for Python is that folder, put there by the deployment in place of a parent command. And workload enrolment already gives a program an identity with no person present: when `AIM_ENROLL_URL` is set the SDK sends the token the platform signed, with a new public key (`sdk/python/aim_sdk/client.py:5126-5136`), to `workload/enroll` (`apps/backend/cmd/server/main.go:2011`), and an administrator writes the rules that admit a workload (`apps/backend/cmd/server/main.go:2313-2315`). The platform ring adds the hooks and the stage to that. It adds no second way to enrol.

### 4. From observation to policy

- The proposal names each tool with its capability class, its risk, the decision proposed for it, and how often it was called. Today's file holds the name, whether and how often it was called, and the class (`sdk/python/aim_sdk/tool_observation.py:13-16`).
- The risk comes from a table of class to risk that step 1 adds. It does not come from `risk_detector.py`, which answers its default level for any name with no colon (`sdk/python/aim_sdk/risk_detector.py:231-232`), and the classes carry none (`sdk/python/aim_sdk/capability_detection.py:481-503`). A class with no row is proposed as refused. `unclassified` has no row.
- Who approves, and where. For one program, the developer approves in the terminal with **aim-sdk policy approve**. It shows each tool with its class, risk and proposed decision, takes **--allow** and **--refuse** for single tools, and writes **aim-policy.json** beside the proposal with who approved it, when, and from which proposal. For a service or a platform, **aim-sdk policy submit** sends that file to the server, and it becomes the agent's policy when an administrator or a manager approves it, from a terminal, with **aim-sdk policy approve --agent**. Those are the roles that verify an agent today (section 2.3 of `docs/design/verification-without-the-dashboard.md`). The server keeps the approved policy and its history and serves it to the agent's SDK. No screen is added.
- A local approval can refuse and cannot grant. What the server answers for a capability stays what it is, and the stricter of the two holds.
- A tool first seen after approval is added to the next proposal in OBSERVE, recorded as "would have been refused: not in the approved policy" in SHADOW, and in ENFORCE refused and reported: in the run's record, on standard error, and to the server when the agent is registered. A tool whose name, description or argument schema changed since the approval counts as first seen.

Reason. `classify_tool` places a name by exact match and answers `unclassified` for every other name (`sdk/python/aim_sdk/capability_detection.py:506-538`), so most tools an application wrote arrive with no class: the approval is where a person names one. An approval that could widen would make a file on one disk an authority over the organisation. One that narrows asks for no more authority than a developer has over their own program, which is why the first approval needs no account. "Unknown means highest" is a principle of `docs/design/verification-without-the-dashboard.md` (its section 3), and a tool nobody approved is the unknown.

### 5. What a model may do

- A small local model may name a capability class and a risk for a tool, from the tool's name, its description and its argument schema. It runs on the developer's machine and is off until the developer asks for it with **aim-sdk policy propose --local-model**. Its answer is a line of the proposal marked as named by a model. It approves nothing, and it cannot give a class a lower risk than the table of step 1 does.
- What this page proposes calls no hosted model and sends no application code anywhere: no source, no prompt, no value of an argument.
- A coding assistant the developer already uses may follow an instructions file, for a hand-written dispatch loop. The repository ships such a file for coding assistants today (`llm-instructions.md`). **aim-sdk instructions** prints one section for it, which the developer adds to their own repository's instructions. The assistant's edit is then the developer's own change, made and reviewed under the developer's terms. The section must say six things:
  1. Where: the one place where the program takes a tool call out of a model's answer and calls a function for it.
  2. What: one call of **aim_sdk.gate** with the tool's name and its arguments, before the function runs. No other call of AIM, no change of the function, no new dependency beside the SDK.
  3. The refusal is an exception the loop does not swallow: it is given back to the model as the tool's error, or left to rise.
  4. No class, no policy and no stage is written in the code. They live in the policy file.
  5. The check: **aim-sdk coverage** shows 0 unseen tool calls for a run that goes through the loop.
  6. Nothing is uploaded, and the section names no service.

Reason. `classify_tool` states that it matches by no resemblance, description or model (`sdk/python/aim_sdk/capability_detection.py:515-517`), and that stays the default. A model's guess helps exactly where the exact match answers `unclassified`, and it is safe as a line a person reads before approving. A model on the developer's machine keeps the promise that a trial sends nothing out. The assistant's edit is not ours, so decision 1 holds.

### 6. Coverage is a number

**aim-sdk coverage** prints three counts for an agent's last run, and `aim-sdk run` prints the same three when the program ends.

| count | how it is known |
| --- | --- |
| Tools registered | The tool hook counts each tool the framework constructs, and those alive before the hook was installed (`sdk/python/aim_sdk/auto_hooks.py:292-293`, `:369-372`). |
| Tools behind a hook | Of those, the tools whose dispatch method is the hook's wrapper when the count is taken. It is read from each tool's class, not assumed. |
| Tool calls a model asked for that no hook saw | The model hook counts each tool call an answer asks for, by name and call id. The tool hook counts each dispatch. A call that was asked for and not dispatched through a hook by the end of the run is unseen. |

The hooks write the counts to the run's record, **aim-run.json**, beside the proposal. No count rests on the security log. The third count is a floor, and the line says so: a model call made without a hooked client is not seen, so the line reads "of the model calls seen".

Reason. Under `aim-sdk run` the security log has no file unless `AIM_SECURITY_LOG_FILE` is set (`sdk/python/aim_sdk/run_command.py:91-93`), and `AIM_SECURITY_LOGGING_ENABLED` switches it off whole (`sdk/python/aim_sdk/security_logging.py:818`). A count that fell to zero with a log setting would read as full coverage. A developer acts on a number they can check, and each of the three is counted where the call happens.

### 7. With no SDK in the process

Two places hold when no SDK is loaded.

- The gateway at the MCP boundary. A process stands between a program and its MCP servers, reads the same approved policy and the same stage, and decides each tool call by the server's name and the tool's. The program is pointed at it in its MCP configuration, which is configuration and not code. The nearest existing piece is the proxy of the TypeScript SDK, which reports by default and blocks under one option (`sdk/typescript/src/arp/proxy/server.ts:99-103`, `:541`), and whose command is outside the build (Part 1, row 12). Step 17 builds the gateway from it.
- The secrets broker. `docs/design/secrets-for-agents.md` rules that a value does not enter the agent's process where a broker can do the work (its section 2), and says where a broker runs (its section 3). An act that needs a credential passes the broker, so the broker is where such an act is refused when the agent's approved policy refuses its class. This page gives the broker one more input, the agent's stage and policy. Grants, templates, where a value is kept and what is recorded for each use stay as that page writes them.
- `docs/design/unregistered-agents.md` finds the agents and tool servers that are not registered, and by its section 8.4 it refuses nothing. This page is where a found row goes next: the first ring for a program a developer can start, the gateway for a tool server, the broker for a credential. The sweep stays passive.

Reason. A hook inside a process holds against what a model asks for. It does not hold against the process's own code. The secrets page says the same of a broker that runs as the agent's user (the first row of the table in its section 3). The gateway and the broker are other processes, so they hold where a hook cannot.

### 8. Starter defaults from the trust data

- What is asked: for an MCP server package or a tool package seen in OBSERVE, the tools it is known to have, with their classes, and whether the package at that version is known. Section 7.1 of `docs/design/trust.md` proposes that the registry holds public evidence about exact public things, a tool server package among them.
- Exactly what is sent: by default, nothing. The proposal is filled from two tables inside the SDK's package: the table of known tool names (`sdk/python/aim_sdk/capability_detection.py:481-503`) and the table of step 1. With the lookup on, the name and the version of each MCP server package or tool package are sent. No argument, no description the application wrote, no path, no agent name and no organisation is sent.
- Whether it is on at first run: no. **aim-sdk policy propose --lookup** switches it on for one command. It prints the names first and sends them on a yes, the preview rule of section 5.3 of `docs/design/unregistered-agents.md`.
- A starter default fills a line of the proposal. It approves nothing, and a package the trust data does not know leaves its tools as they were: with no class, proposed as refused.
- How this meets `docs/design/policy-groups.md`. That page places a new agent in a group with preset policies (its section 2), gives every agent a group (3.1) and lets a group narrow and not widen (4.2). Starter defaults work one level down, on tools, and before an approval. Once the agent is registered its group's presets apply as that page says, and the stricter of a preset and the approved tool policy holds. This page asks one thing of that one: that a preset may name a class to refuse, which then stands in the proposal as a line an approval cannot loosen. Whether it does is for that page's open questions (its section 7).

Reason. The first run has to print a useful result with no account and no network, and the two shipped tables give that. A lookup that sent descriptions or arguments would send application data. The names of public packages are what the trust data is keyed by, so they are all it needs.

### 9. Parity

The mechanisms are the same in the three SDKs: the policy file and its reader, the one function that decides, the three stages, the run's record with its three counts, a hook at the tool dispatch and at the model client, and a start that needs no edit. The build order is Python, then TypeScript, then Java. Python has the hooks and the command (rows 1 to 6). TypeScript has a client and a proxy (rows 7 to 12). Java has classes the developer calls by hand, and as built its two blocks are off (rows 13 and 14).

| order | TypeScript | Java |
| --- | --- | --- |
| First | The policy reader and the deciding function. `verifyAction` stays as it is. | The same two, beside `AIMToolExecutor`. The stage drives the two blocks of rows 13 and 14. |
| Second | A preload module, loaded with Node's --import flag, that wraps the tool dispatch of two frameworks and the two model clients. | A Spring Boot auto-configuration that registers the gate with one dependency and one property: the service ring. |
| Third | The platform ring: the same module through NODE_OPTIONS at deploy. | A Java agent: the program ring and the platform ring. |
| The hardest part | Modules. A CommonJS dependency can be wrapped when it is required. The exports of an ES module are sealed, so wrapping them needs the runtime's module hooks, which differ between Node releases. A framework that ships both formats has to be wrapped in both; the SDK meets the same split in its own build (`sdk/typescript/tsup.config.ts:19-24`). And an application bundled into one file imports nothing by name, so no hook fires. | Bytecode. An agent has to find the tool dispatch method in each framework version it supports and rewrite it inside a class loader it did not make. A native image admits no agent at run time. |

Reason. A policy approved for a Python agent has to mean the same for a Node or a Java agent of the same team, so the file and the decision come first in each SDK and are held to one shared table of cases (steps 18 and 20). The start with no edit comes last in each because it is the part that depends most on the runtime.

### 10. The first five minutes

The walk starts from an empty machine: a runtime and a package installer, no account and no server.

| act | what the developer types | what the terminal shows |
| --- | --- | --- |
| 1 | `pip install aim-sdk` | The install. |
| 2 | `aim-sdk run -- python agent.py` | First the agent's name, the stage OBSERVE, and that the machine is not signed in and the record stays on it. When the program ends: each tool with its class and its risk, the three counts, and the next act. |
| 3 | **aim-sdk policy approve** | The approved policy, the stage SHADOW, and for the run just observed one "would have been refused" line for each call the approved policy refuses. |

Target: 0 edits of the application, 3 acts at most, and 0 trips out of the terminal through OBSERVE and SHADOW. The first "would have been refused" line needs no second run: the approval replays the calls recorded in act 2 against the policy just approved. Every later run prints the lines as the calls happen.

Sign-in is a later act, `aim-sdk login`, for the developer who wants the agent on the server. This is the one change to present behaviour: today `aim-sdk run` stops before the program starts on a machine that is not signed in (`sdk/python/aim_sdk/run_command.py:82-86`, `:162-170`), and this page proposes that it starts the program in OBSERVE, keeps the record on the machine and says so in its first line. Everything else is added beside what exists: lines after the program ends, files beside the program, new commands and new settings. `secure()` keeps its sign-in, and a signed-in `aim-sdk run` registers as it does today.

How the walk is measured. Step 11 adds one test that runs the walk in a fresh container holding the runtime and a sample agent with two tools, one in the shipped table and one with no class, and a model client pointed at a local stand-in. It counts four things. Acts: the commands the script types. Edits: the digest of the sample's tree before and after. Trips: the container has no browser, and the test fails when a command asks for input or prints an address to open. Time: the wall clock from the start of act 1 to the first "would have been refused" line, written out on every run. The page sets a limit of five minutes for the test and promises no figure beyond it.

Reason. The three results are the ones a trial is judged on: the agent is there, its tools are named, and the tool shows what it would stop. A walk nobody measures drifts, so the target is a test.

### 11. Verification stands

`docs/design/verification-without-the-dashboard.md` stands as written. This page changes nothing about when an agent that holds its own key is verified, by whom, or what a verification records.

- What OBSERVE and SHADOW allow a pending agent: what they allow a verified one. Neither refuses a call, and neither asks the server for a decision. A pending agent's records are taken as reports and shown as a pending agent's. They grant no capability, no verification and no score.
- ENFORCE and a pending agent: the gate in the process refuses by the approved policy whatever the agent's status, since a refusal needs no verification. What the server answers for a pending agent stays: it denies an agent that is not verified unless the organisation's mode is monitoring (`apps/backend/internal/application/agent_service.go:1556-1568`). ENFORCE turns no such denial into an allow.

Reason. The stages narrow and report. Verification is the act that widens, and its rules are that page's. Keeping the two apart lets a developer reach SHADOW before anyone has verified anything, which is the trial, without giving a pending agent anything it does not hold today.

### 12. What stays honest

| the case no hook sees | what is still seen | what the page offers: ring and stage |
| --- | --- | --- |
| A hand-written dispatch loop | The tool calls the model asks for, at the model client. The dispatch is not seen, and each such call is counted as unseen (decision 6). | The program and service rings. SHADOW and ENFORCE at the model client's boundary (decision 1), and the instructions section of decision 5 for a gate at the call itself. |
| A tool that runs in another process or another language | The call that starts it, where that is itself a hooked tool. | The gateway for an MCP tool and the broker for a credential (decision 7), in each of the three stages. |
| A model called over plain HTTP with no client library | Nothing at the model boundary. The summary says "0 model calls seen" and does not say "0 unseen". | The broker: the model's key is a credential. OBSERVE states the gap. |
| A program that does not load the start: flags that skip the site module, a frozen binary, a one-file bundle, a native image | `aim-sdk run` says that the program did not load the instrumentation (`sdk/python/aim_sdk/run_command.py:87-90`). | The service ring's one import where the program can take it. Else the gateway and the broker. |
| Windows under `aim-sdk run` | The command stops and says so (`sdk/python/aim_sdk/run_command.py:199-201`). | The service ring. |
| A reference to the original function taken before the hook | The second count: the tool is registered and not behind a hook. | Hooks installed at import narrow the case. The count shows what is left. |
| Hostile code inside the process | A hook is no wall against the code it runs within. | The gateway and the broker, which are other processes. ENFORCE in the process is stated as holding against what a model asks for. |

One rule covers them all: the number says so. A run with unseen calls says how many. A ring that cannot see a boundary names the boundary in its first line. No summary shows ENFORCE for a boundary with no hook behind it.

Reason. A security tool that overstates what it covers loses the trial later and worse. Each row therefore has a count or a line the developer can check, and a ring that does hold.

## Part 3. Build steps

Each step is one change. The order is the list's: first the gap between a proposed and an enforced policy in Python (steps 1 to 5), then SHADOW (6 and 7), then the count of decision 6 (8), then the rest. New files are in bold.

1. *Outcome:* every capability class has a risk from one table, and a class with no row is proposed as refused. *Files:* **sdk/python/aim_sdk/class_risk.py**, `sdk/python/aim_sdk/tool_observation.py` (each entry of the proposal gains its risk and its proposed decision). *Test:* **sdk/python/tests/test_class_risk.py**: each class `classify_tool` can answer has a row or is proposed as refused; `unclassified` is refused; the proposal's risk is not asked of `risk_detector.py`. *Needs:* nothing.
2. *Outcome:* **aim-sdk policy approve** turns a proposal into an approved policy file that names who approved it, when, and from which proposal. *Files:* **sdk/python/aim_sdk/policy_file.py**, `sdk/python/aim_sdk/cli.py`. *Test:* **sdk/python/tests/test_policy_approve.py**: a file of another kind or version is refused with a line that says why; **--refuse** and **--allow** change one entry each; a tool with no class cannot be allowed until a class is named; the proposal is left as it was. *Needs:* 1.
3. *Outcome:* one function answers allow or refuse, with a reason, for a tool and an approved policy, and asks no server. *Files:* **sdk/python/aim_sdk/gate.py**, **sdk/python/tests/fixtures/gate_cases.json**. *Test:* **sdk/python/tests/test_gate.py**, over the table of cases: a listed and allowed tool is allowed; a listed and refused tool is refused; a tool that is not listed is refused as first seen; a tool whose name, description or schema changed is refused as changed; a policy that cannot be read refuses every tool. *Needs:* 2.
4. *Outcome:* a program started by `aim-sdk run` has its tool boundary hooked and leaves a proposal, with no call of `observe_tools()` in it. *Files:* `sdk/python/aim_sdk/run_command.py`, `sdk/python/aim_sdk/auto_hooks.py`, `sdk/python/aim_sdk/tool_observation.py`. *Test:* **sdk/python/tests/test_run_observes_tools.py**: an unchanged sample program with two tools leaves a proposal that names both; its standard output and its exit code are what they are without the command. *Needs:* nothing.
5. *Outcome:* with **AIM_STAGE** set to enforce, the tool hook asks the gate before the tool runs and raises the refusal as the tool's error. *Files:* `sdk/python/aim_sdk/auto_hooks.py`, `sdk/python/aim_sdk/exceptions.py`, `sdk/python/aim_sdk/run_command.py`. *Test:* **sdk/python/tests/test_enforce_tool_boundary.py**: the body of a refused tool does not run; the error names the tool, its class and the reason; an allowed tool runs unchanged; with no approved policy the command stops before the program starts; a value that is not a stage stops the start. *Needs:* 3, 4.
6. *Outcome:* in SHADOW each decision is computed by the same function and written as "would have been refused" while the call proceeds, and **aim-sdk stage** moves an agent one stage in one act. *Files:* `sdk/python/aim_sdk/auto_hooks.py`, **sdk/python/aim_sdk/run_record.py**, `sdk/python/aim_sdk/cli.py`. *Test:* **sdk/python/tests/test_shadow.py**: the body of a tool ENFORCE refuses runs; the run's record holds one line for it with the tool, the class and the reason; the line goes to standard error when the run ends and not to the program's output; the decision equals the one step 5 applies for every case of step 3; of two stages named, the stricter holds. *Needs:* 5.
7. *Outcome:* **aim-sdk policy approve** prints, for the run just observed, each call the approved policy refuses, so the first "would have been refused" line needs no second run. *Files:* `sdk/python/aim_sdk/cli.py`, **sdk/python/aim_sdk/policy_file.py**, **sdk/python/aim_sdk/run_record.py**. *Test:* **sdk/python/tests/test_approve_replays.py**: after one observed run that called a tool with no class twice, the approval prints one line for the tool with the count two; after a run with no such call it prints that no call would have been refused. *Needs:* 2, 4, 6.
8. *Outcome:* **aim-sdk coverage** prints the three counts of decision 6 from the run's record. *Files:* `sdk/python/aim_sdk/auto_hooks.py` (the two model hooks read the tool calls each answer asks for), **sdk/python/aim_sdk/run_record.py**, `sdk/python/aim_sdk/cli.py`. *Test:* **sdk/python/tests/test_coverage_counts.py**: a framework program counts 0 unseen; a program with a hand-written loop that runs one function a model asked for counts 1; a tool whose dispatch was replaced after the hook is registered and not behind a hook; the counts are the same with `AIM_SECURITY_LOGGING_ENABLED` off and with `AIM_SECURITY_LOG_FILE` unset. *Needs:* 4, 6.
9. *Outcome:* in ENFORCE an answer that asks for a refused tool with no tool hook behind it is refused at the model client, and in SHADOW it is recorded. *Files:* `sdk/python/aim_sdk/auto_hooks.py`, **sdk/python/aim_sdk/gate.py**. *Test:* **sdk/python/tests/test_enforce_model_boundary.py**: the hand-written loop of step 8 does not receive the refused tool call; a tool with a hook behind it is left to the tool boundary; a streamed answer is decided when its tool call is complete. *Needs:* 5, 8.
10. *Outcome:* `aim-sdk run` starts the program in OBSERVE on a machine that is not signed in, keeps the record on the machine and says so in its first line. *Files:* `sdk/python/aim_sdk/run_command.py`. *Test:* **sdk/python/tests/test_run_not_signed_in.py**: with no stored sign-in and `AIM_ENROLL_URL` unset the program starts; the first line names the stage and says the machine is not signed in; no request leaves the machine; SHADOW works from a local approval. *Needs:* 4.
11. *Outcome:* the walk of decision 10 is run and measured on every change. *Files:* **sdk/python/tests/walk/first_five_minutes.sh**, **sdk/python/tests/walk/sample_agent.py**, **sdk/python/tests/test_first_five_minutes.py**. *Test:* the test itself: three acts, the sample's digest unchanged, no input asked and no address to open, the first "would have been refused" line present, the time written out and under the limit. *Needs:* 7, 10.
12. *Outcome:* the tool boundary of `crewai` is hooked at the tool call, as that of `langchain` is. *Files:* `sdk/python/aim_sdk/auto_hooks.py`. *Test:* **sdk/python/tests/test_crewai_tool_boundary.py**: steps 4 to 6 hold for a crew's tools. *Needs:* 6.
13. *Outcome:* one import, or one folder on the path, brings a service under the same hooks and stages with no parent command. *Files:* **sdk/python/aim_sdk/auto.py**, `sdk/python/aim_sdk/_child_start/sitecustomize.py`, `sdk/python/aim_sdk/cli.py` (**aim-sdk start-path**). *Test:* **sdk/python/tests/test_service_ring.py**: a program with the one import, and a program with the folder set and no import, each behave as under step 4; a platform's stage is a floor for the service's. *Needs:* 6.
14. *Outcome:* the server keeps an agent's approved policy and stage, takes a submitted one, records who approved it, and serves it at the route `PolicyCache` already fetches (`sdk/python/aim_sdk/auto_hooks.py:29-33`). *Files:* a new migration, a handler and a service of the backend, their registration in `apps/backend/cmd/server/main.go`, and **aim-sdk policy submit** in `sdk/python/aim_sdk/cli.py`. *Test:* a handler test: a member's submission waits; an administrator's or a manager's approval makes it the served policy and writes an audit entry; a viewer's approval is refused; an agent of another organisation is not served it. *Needs:* 3.
15. *Outcome:* a platform switches the hooks on at deploy for many services, each with its own identity through workload enrolment. *Files:* `sdk/python/aim_sdk/_child_start/sitecustomize.py`, `sdk/python/aim_sdk/client.py`. *Test:* **sdk/python/tests/test_platform_ring.py**: with the folder, **AIM_STAGE** and `AIM_ENROLL_URL` set and no person present, a sample service enrols, runs in the platform's stage and reports under its own agent. *Needs:* 13, 14.
16. *Outcome:* a tool called through the Python MCP client passes the gate as a framework's tool does. *Files:* `sdk/python/aim_sdk/auto_hooks.py`. *Test:* **sdk/python/tests/test_mcp_client_boundary.py**: steps 4 to 6 hold for it, and the proposal names the server and the tool. *Needs:* 6.
17. *Outcome:* the gateway of decision 7: the TypeScript proxy is built as a command, reads the approved policy and the stage, and decides each MCP tool call. *Files:* `sdk/typescript/src/arp/proxy/server.ts`, `sdk/typescript/tsup.config.ts`, `sdk/typescript/package.json`. *Test:* **sdk/typescript/tests/gateway-stages.test.ts**: one upstream tool server and three stages give the decisions of step 3's cases. *Needs:* 18.
18. *Outcome:* the TypeScript SDK reads the policy file and gives the decisions Python gives. *Files:* **sdk/typescript/src/gate/policy.ts**, **sdk/typescript/src/gate/gate.ts**. *Test:* **sdk/typescript/tests/gate-parity.test.ts**: the cases of step 3, read from the one shared file, get the same answers. *Needs:* 3.
19. *Outcome:* a Node program is hooked with no edit, through a preload module. *Files:* **sdk/typescript/src/auto/preload.ts**, `sdk/typescript/tsup.config.ts`, `sdk/typescript/package.json`. *Test:* **sdk/typescript/tests/preload-hooks.test.ts**: an unchanged sample in each module format is observed, shadowed and enforced, and a bundled sample is told that it was not hooked. *Needs:* 18.
20. *Outcome:* Java decides from the same policy file, and the stage drives its two blocks in place of the setter calls of rows 13 and 14. *Files:* **sdk/java/src/main/java/org/opena2a/aim/gate/Gate.java**, `sdk/java/src/main/java/org/opena2a/aim/integration/langchain4j/AIMToolExecutor.java`, `sdk/java/src/main/java/org/opena2a/aim/integration/spring/AIMFunctionCallingAdvisor.java`. *Test:* **GateParityTest**: the cases of step 3 from the shared file. *Needs:* 3.
21. *Outcome:* a Spring service comes under the gate with one dependency and one property. *Files:* **sdk/java/src/main/java/org/opena2a/aim/integration/spring/AIMGateAutoConfiguration.java**. *Test:* **AIMGateAutoConfigurationTest**: an unchanged sample service is observed, shadowed and enforced. *Needs:* 20.
22. *Outcome:* a Java program is hooked with no edit, through a Java agent. *Files:* **sdk/java/agent/**. *Test:* **GateAgentTest**: the sample of step 21 with the dependency removed and the agent given at start. *Needs:* 20.
23. *Outcome:* the lookup of decision 8, off until asked for. *Files:* **sdk/python/aim_sdk/starter_lookup.py**, `sdk/python/aim_sdk/cli.py`. *Test:* **sdk/python/tests/test_starter_lookup.py**: with the lookup off no request is made; with it on the request holds package names and versions and equals what was printed first; a no sends nothing. *Needs:* 2.
24. *Outcome:* the local model of decision 5 names a class and a risk for a tool with no class. *Files:* **sdk/python/aim_sdk/local_classifier.py**. *Test:* **sdk/python/tests/test_local_classifier.py**: no socket is opened; each answer is marked as a model's; no answer is an approved entry or lowers a class's risk. *Needs:* 2.
25. *Outcome:* **aim-sdk instructions** prints the section of decision 5, and **aim_sdk.gate** is the one call it names. *Files:* `llm-instructions.md`, `sdk/python/aim_sdk/cli.py`, **sdk/python/aim_sdk/gate.py**. *Test:* **sdk/python/tests/test_instructions_section.py**: the section holds the six points; a loop that calls the gate is counted as seen by step 8. *Needs:* 3, 8.
26. *Outcome:* the broker reads an agent's stage and approved policy as one more input to its decision. *Files:* those the build order of `docs/design/secrets-for-agents.md` names (its section 9); this page names none. *Test:* a credential use of a refused class is refused in ENFORCE, recorded in SHADOW and passed in OBSERVE. *Needs:* 14, and the rows of that page the broker waits on.

## Routes not walked

Part 1 maps the default path. These routes into the same classes were seen and not walked. A reader who finds that one of them changes a decision of Part 2 or a step of Part 3 should say which.

- Python: the four wrappers of `aim_verify` (`sdk/python/aim_sdk/decorators.py:246-273`), `track_action` (`sdk/python/aim_sdk/client.py:4162`), `wrap_tools_with_aim` (`sdk/python/aim_sdk/integrations/langchain/tools.py:176`), `use_mcp_tool` (`sdk/python/aim_sdk/integrations/mcp/registration.py:209`), `PolicyCache.check` (`sdk/python/aim_sdk/auto_hooks.py:111`), and the modules `a2a.py`, `secrets.py` and `isolation.py` of the package.
- TypeScript: the Express and Fastify middlewares (`sdk/typescript/src/integrations/express.ts:113`, `sdk/typescript/src/integrations/fastify.ts:132`), `verifyActionLocally` (`sdk/typescript/src/client/AIMClient.ts:723`), the monitors and interceptors of the runtime protection other than the MCP one, its intelligence layer, its kill switch, and the commands of `sdk/typescript/src/arp/cli/index.ts` other than `proxy`.
- Java: `AIMAgentCallback`, `AIMLangChain4jConfig`, `AIMSpringAIConfig`, `AIMSpringAIProperties`, the MCP discovery classes, `AttestationCache`, and the packages for annotations and isolation.
- Server: the handlers behind the routes Part 1 cites, the steps of the authorize flow, the evaluation of a security policy, the a2a evaluation, and the workload enrolment service.

## Not verified

What this page says and could not hold at the source.

- Which server route the verification requests of rows 1, 2 and 5 reach. The hook's client was read to `sdk/python/aim_sdk/run_command.py:406-415` and not to the request it sends.
- Whether `AIMToolWrapper`, `AIMCrewWrapper` and `aim_verified_task` follow rule R1. The rule's own list of entry points (`sdk/python/aim_sdk/enforcement.py:4-7`) does not name them.
- Where an event of the TypeScript MCP interceptor is kept, the value of `aiLayer.mcp.enabled` in a loaded configuration, and how a call reaches the interceptor (row 11).
- Where a line of the Java security log goes when none of its variables is set, and where `recordToolUsage` sends its record (rows 13 to 17).
- `performAction` in Java was read by its signature and its description (`sdk/java/src/main/java/org/opena2a/aim/client/AIMClient.java:1401-1403`), not by its body.
- That every executor of a framework crosses the two wrapped methods. It is the hook's own description (`sdk/python/aim_sdk/auto_hooks.py:292-295`); the frameworks' source is not in this repository.
- What Node's module hooks and a Java agent can do in each release of their runtime. Nothing in this repository shows it, and decision 9 rests on general knowledge of the two runtimes.
- Whether the trust data can answer for a package's tools by name. Section 7 of `docs/design/trust.md` is itself a proposal.
- The other design pages are cited by section. Their headings and the passages used here were read; they were not read line by line, and `llm-instructions.md` was read at its first lines.
- The searches of Part 1 count lines that hold the words. A hook written without any of the words searched would not be found by them.
