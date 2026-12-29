# Unregistered agents and tool servers, found by a passive sweep: Design Note

**Status:** Draft for the project lead's decision. Nothing in this note is built.
**Date:** 2026-12-28
**Audience:** the project lead, the maintainers, and whoever builds a row of the table at the end.

---

## 1. The problem

An organisation registers its agents and tool servers with this server. It cannot see the ones on its machines that are not registered.

On 2026-12-28 the project lead asked for a way to show them, to users and to enterprise users. The request set three limits. The identity server cannot sit in the path of a call. The piece that looks must be passive and must not intrude. It must use few resources. The request also asked whether a small piece of the scanner could do it, perhaps as part of the command line tool.

This note answers with a sweep. Four statements hold everywhere below:

- A sweep is a read of one machine, made by a program its owner chose to run.
- A sweep is never a proxy, a hook in a call, or a scan of other machines.
- The server learns of an unregistered thing only from a sweep that an enrolled machine sent.
- What is found is evidence with its source and its time. It is not a verdict.

The note changes no code. It proposes no screen: section 8 lists what an interface would need to show, and the interface is designed elsewhere. It adds no enforcement: nothing in it blocks, slows or fails an agent's call.

## 2. What exists today

### 2.1 The command

The command `opena2a detect` lives in the repository opena2a-org/opena2a, in the file packages/cli/src/commands/detect.ts. It was read on 2026-12-28 from that repository's main branch. It is not in this repository, so no line is cited and no test here holds these statements.

- It asks the system for the process table once, with a limit of five seconds. It tests each line against a fixed list of 20 program names in two classes: assistants and local model runtimes. It keeps the name, the process id and the class.
- It reads tool server configuration from fixed places: four files under the home folder, one more file of one client, one named file in each plugin folder of that client, one named file in each extension folder of one editor, and three named files in the start folder. The start folder is the folder the command is pointed at, by default the one it was started in. From each entry it keeps the name, the transport, the place, and the package that the launch command runs.
- It looks for 22 named AI configuration files in the start folder. It opens each one, up to 1 MB, and tests its text against two patterns. It keeps the file's name and a risk word.
- It checks by existence only: an identity file in the start folder, one in the user's own folder of the tool, the identity files of signed tool servers, a soul file and five policy file names.
- It prints text or JSON, and it writes a report file and an inventory file when asked. It runs once, by hand, and exits.
- The file itself opens no connection. Its only network use is through the registry's modules, and the lookup runs only with the registry option. Nothing in it names this server.

### 2.2 This server

Checked against commit `ffc79179c879`.

- `POST /api/v1/detection/agents/:id/report` takes a report of tool servers from the agent named in the path, and only that agent may send it (`apps/backend/cmd/server/main.go:2130`). The SDK form is `POST /api/v1/sdk-api/agents/:id/detection/report` (`apps/backend/cmd/server/sdk_api_routes.go:251`).
- The service refuses a report whose agent is not in the caller's organisation (`apps/backend/internal/application/detection_service.go:66`).
- Both detection tables hang every row on an agent id (`apps/backend/migrations/034_create_detections_table.sql:7`, `apps/backend/migrations/035_create_agent_mcp_detections_table.sql:7`).
- A tool server that a registered agent uses and has not registered is recorded as drift on that agent (`apps/backend/internal/domain/verification_event.go:167`).
- So there is no route for a finding about a thing that has no agent id, and no list of unregistered things for an administrator.
- An agent's name is unique in its organisation, and its record holds a public key (`apps/backend/migrations/001_initial_schema.sql:60`, `:51`).
- A tool server's record holds the package it is published as, as its registrant stated it (`apps/backend/migrations/152_mcp_server_package_identity.sql:24`, `:29`).
- A person signs a terminal in with the device sign-in, `POST /api/v1/oauth/device/code` and `POST /api/v1/oauth/device/token` (`main.go:2058`, `:2059`). A device code has a scope field (`apps/backend/internal/domain/device_code.go:35`).
- A workload with no person present enrols through `POST /api/v1/workload/enroll`, with its platform's token, under a rule an administrator stored (`main.go:2006`, the rules at `:2308` to `:2311`). A token is accepted once (`apps/backend/migrations/144_workload_enrollment_tokens.sql:3`).
- The Python SDK keeps an agent's credentials under the keys `agent_id`, `public_key`, `private_key` and `aim_url` (`sdk/python/aim_sdk/client.py`).

### 2.3 The pages this one builds on

`docs/design` was searched for the main nouns of this note: detection, machine, host, enrol, unregistered, tool server, process, personal data, retention, device sign-in, hardware address. The folder holds three pages, and each covers a part. None speaks of enrolment or of an unregistered thing. Two pages outside the folder describe pieces this note reuses.

| page | what it already settles | used here |
| --- | --- | --- |
| [Trust](trust.md), section 3 | A network address is not an identity. No hardware address is collected. Only a proven identity may drive an automatic effect. | The sweep sends neither address (section 5). A sweep has no automatic effect (section 8). |
| [Trust](trust.md), sections 5.2 and 5.5 | Evidence is one recorded statement with its recorder and its time. A subject with no evidence is unknown. What a subject says about itself never raises its standing. | A found thing is such a statement (section 6). A sweep is a machine speaking about itself, so it raises nothing. |
| [Trust](trust.md), sections 7.5 and 8 | Matching against a user's inventory happens on the user's machine. Every new field has a row: personal or not, where kept, how long. | Section 6 says why this matching cannot stay on the machine. Section 10 keeps the form of the rows. |
| [Verifying an agent without a trip to the dashboard](verification-without-the-dashboard.md), sections 2.7, 3 and 6.2 | The device sign-in has a scope field, and by that page nothing read it when the page was written. Unknown means the most careful case. What a platform's hardware can attest was not checked in this repository. | Section 7 gives the scope a use. An unreadable thing is unknown (section 6). No hardware proof of a machine is asked for (section 12, question 1). |
| [Extension points](extension-points.md), section 6 and the build order | How a migration takes its number. One row of the table for one pull request, each with its own test. | The build order at the end has the same form. |
| [Enrol a workload](../use-cases/enrol-a-workload.md) | A platform's signed token is accepted under a rule an administrator stored. | The second proof of section 7. |
| [Auto-detection](../sdk/auto-detection.md) | What the SDK of a registered agent reports about itself. | The line between that report and a sweep (section 4). |

## 3. The sweep

### 3.1 What it reads

The sweep reads five sources and nothing else. It opens only paths from a fixed list that is part of the tool. It walks no folder tree.

| source | read | kept |
| --- | --- | --- |
| The process table, once | One call, limited to the processes of the user who runs the sweep. It asks for the program's name and its command line, in memory, and for no other column. | Only for a line that matches the fixed list of program names: the listed name, its class and a count from 1 to 9. Nothing of the command line. No process id. |
| Tool server configuration, at the fixed places of section 2.1 | In each entry the keys that name the launch command, its arguments, the address and the transport. The arguments are read only to find the package the command runs. | The entry's name, the transport, the package's ecosystem, name and version, and a digest of a remote address's host and port. |
| Identity files, at their fixed places | Whether the file is there. In the SDK's credentials file the keys `agent_id`, `public_key` and `aim_url`. | The agent id, a digest of the public key, and the host of the server address. |
| Installed packages | One listing of the global package folder of the runtime the tool runs on, names only. For a package that a found tool server entry names, the name and version keys of its manifest. | A name that is on the fixed list of agent framework and tool server packages, with its version. Every other name is dropped. |
| A start folder, only in a sweep a person starts inside one | Whether each of the 22 named AI configuration files is there. None of them is opened. The three named tool server files are read as the second row says. | The id of each name that was found. |

The test of a file's text that the command makes today (section 2.1) stays in the command's own audit. The engine does not make it for a sweep, and the payload has no field for it.

A file that is read is parsed in memory, and only the named keys leave the reader. A test holds that the reader's result has no field for any other key.

### 3.2 What it never reads

- **No content.** No file beyond the named keys of section 3.1. No source code, document, history or browser data.
- **No prompt.** No conversation, no model output, no log of an agent.
- **No credential.** The sweep keeps, prints and sends no private key and no token. A configuration file or an identity file can hold one beside the named keys. Its bytes pass through the parser, and only the named keys leave the reader (section 3.1). The environment of a process and the system key store are not opened at all.
- **No traffic.** It opens no listening socket, captures no packet, sets no proxy and no hook, and loads nothing into another process. It connects to no local port, so it does not probe a local model.
- **No other machine.** No scan of a network, no range of addresses, no lookup of a neighbour.
- **Nothing that names the hardware or the person.** No hardware address, no network address, no serial number, no user name, no host name.
- **Nothing that needs more rights.** It reads what the user who runs it may read. It asks for no administrator rights. It attaches to no process and signals none.
- **Nothing about use.** No start time and no running time of a program, so a sweep is not a record of when a person worked.

### 3.3 Cost bounds

Each bound is a number a test can hold. The fixed sample is a machine with 500 processes and 50 configuration files, replayed from files, with a clock the test controls.

| bound | number | how a test holds it |
| --- | --- | --- |
| Wall time of one sweep, from start to exit | At most 5 seconds. At 5 seconds the run stops and marks the sweep as partial. | The sample runs under the controlled clock. A reader that hangs ends the run at the limit. |
| Processor time of the run, its child included | At most 1 second. | Read from the run's own usage figures on the sample. |
| Memory | At most 64 MB more than the tool needs to print its version. | Two runs are measured and compared. |
| Files opened | At most 200, each at most 1 MB. A larger file is skipped and counted. | The readers count. |
| Folder listings | At most 3, each at most 500 names. | The readers count. |
| Child processes | At most 1, for the process table, stopped after 2 seconds. | The readers count. |
| Payload | At most 64 KB and 200 found things. The rest is counted, not sent, and the sweep is marked partial. | The payload function is given 1,000 things. |
| Requests in the preview | 0. | The test fails on any connection. |
| Requests when sending | With a platform token, 2: one for the grant, one for the sweep. With a person present, the requests of the device sign-in, then 1 for the sweep. A refused sweep is not sent again in the same run. | A stand-in server counts. |
| How often | A scheduled sweep runs once in 24 hours on one machine, at a minute chosen at random when the entry is written. The server accepts at most 1 sweep an hour from one machine. | The entry is checked as text. The server's test sends two. |
| Left on the machine | Four small files: the machine id, the digest key, the last payload and a notice. Together under 100 KB. No queue. The scheduler's entry, when one was written. | The tool's folder is listed after a run. |

### 3.4 One shot first, then a schedule

The first form is one shot. A person runs the command, reads the result, and the program exits.

The scheduled form uses the system's own scheduler. The tool prints the entry for the scheduler of the system it runs on, and writes it only when asked. Each run starts, sweeps and exits. There is no resident process and nothing that must stay up. A test holds that no process of the tool is left after a run. A run that was missed is not made up: the next one is a fresh sweep.

```text
opena2a sweep                     prints the exact payload and sends nothing
opena2a sweep --send              sends that payload and prints the server's answer
opena2a sweep schedule            prints the entry for the system's scheduler
opena2a sweep schedule --install  writes that entry
opena2a sweep schedule --remove   removes it
```

The names are proposals (section 12, question 4).

## 4. Where it lives

**One engine.** The reads of section 3.1 become one module of the command line tool, in the tool's own repository, where `opena2a detect` already is. The module has no output code and no network code. It is a set of pure functions over readers it is handed, so every test replays files and no test touches the machine.

**Two callers.** `opena2a detect` calls the engine and prints its audit as today. It sends nothing. The new form `opena2a sweep` calls the same engine, builds the payload, and sends it only with its send option.

**Why not a second scanner.**

- Two lists of program names and of places drift apart. The developer's screen and the administrator's list would then disagree about one machine.
- The promise of section 3.2 is held by one test in one place.
- The bounds of section 3.3 are measured once.
- A second program on a machine is a second thing to install, to update and to trust.

**Why not the SDK.** The SDK runs inside a registered agent and reports for that agent, through the routes of section 2.2. An unregistered thing has no SDK identity to report with. The SDK's report and the sweep stay two things: one is an agent speaking about itself, the other is a machine's owner listing what is there.

**What stays in this repository.** The form of the payload, the matching, the enrolment, the stored rows and the routes. The tool keeps a copy of the payload's form and tests against it.

**What the scanner product adds.** Depth on one thing. The sweep says what is there. The scanner examines one package and says what it found in it. The sweep never installs the scanner, never starts it, and no field of the payload comes from it. A scan stays a separate act that its owner starts. Whether a scan's result should one day stand beside a found tool server is question 8 of section 12.

## 5. What leaves the machine

### 5.1 The payload, field by field

| field | what it is | reduced how | personal data |
| --- | --- | --- | --- |
| `schema` | The version of this form. | Nothing to reduce. | No |
| `sweepId` | A random id made for this run. | Random. | No |
| `machineId` | A random id the tool made at its first sweep and keeps in its own folder. | Made from nothing of the machine: no hardware, no address, no host name, no user. | Can be. It stands for one person's machine. |
| `machineLabel` | A label the developer typed, at most 64 characters. Empty by default. | Never filled from the host name. | Can be. The developer chooses the text. |
| `systemFamily` | One of three fixed words for the kind of operating system. | No version, no build. | No |
| `toolVersion`, `listVersion` | The tool's version and the version of its fixed lists. | Nothing to reduce. | No |
| `startedAt`, `tookMs` | When the sweep began and how long it took. | One time for each sweep, none for each program. | No |
| `scope` | Whether a start folder was read. | A fixed word. | No |
| `partial`, `skipped` | Whether a bound stopped the sweep, and counts by reason. | Counts only. | No |
| `found[].kind` | Agent program, agent identity, tool server, local model, AI configuration file or framework package. | A fixed word. | No |
| `found[].knownName` | The name from the tool's fixed list. | Never text taken from the machine. | No |
| `found[].entryName` | For a tool server, the name of its configuration entry. | Sent only when it is at most 64 characters, each a letter, a digit, a dot, a dash, an underscore, an at sign or a slash. Left out and counted otherwise. | Can be. A developer chose it. |
| `found[].place` | The id of the fixed place it was found at. | An id from the list, never a path. | No |
| `found[].folderDigest` | For a thing found in a start folder, a keyed digest of the folder's path. | The key is random and stays on the machine. The server cannot turn the digest back or compare it across machines. | No |
| `found[].package` | Ecosystem, name and version of the package a tool server runs, or of a framework package. | Nothing of the arguments beside it. | No |
| `found[].remoteHostDigest` | For a remote tool server, a digest of the host and port of its address. | The path, the query and the user part of the address are not read. | No |
| `found[].transport` | One of three fixed words. | A fixed word. | No |
| `found[].agentId` | The agent id an identity file names. | As written in the file. | No |
| `found[].publicKeyDigest` | A digest of the public key an identity file holds. | A private key beside it never leaves the reader. | No |
| `found[].serverHost` | The host of the server address an identity file names. | The path is dropped. | No |
| `found[].processCount` | How many processes matched, from 1 to 9. | No process id. | No |

Not in the payload, in any form: a user name, a host name, a home folder, any path, a process id, a command line, an argument, an environment, a file's text, a guess about what a tool server can do, a risk word.

### 5.2 Names of people and paths under a home folder

**Names of people are not sent.** The user name and the host name are not asked for, and no reader has a field for them. The server knows who sent a sweep from the grant it was sent with (section 7): a signed-in member, or a workload named by its platform. That is the only person a row is tied to, and it is the person who chose to send.

**Paths are not sent.** A fixed place is sent as its id in the list. A start folder is sent as a keyed digest, so the same folder is the same thing in the next sweep and is nothing more to anyone else. The developer's own screen shows the path beside the digest, with the home folder written as a tilde.

### 5.3 The preview

`opena2a sweep` with no option prints the exact payload and sends nothing. The bytes printed are the bytes the send option would send: one function makes both. Under the payload a second block, marked as staying on this machine, shows the clear value each digest stands for. The first send on a machine shows the payload and asks once.

```json
{
  "schema": 1,
  "sweepId": "7b1e6c1e-2f0a-4d57-9a55-0c5d7e3a1f10",
  "machineId": "c0a8e1f4-58d2-4c1b-b8a1-3f2d9e7a6b55",
  "machineLabel": "",
  "systemFamily": "family-a",
  "toolVersion": "0.0.0",
  "listVersion": 1,
  "startedAt": "2026-12-28T09:00:00Z",
  "tookMs": 310,
  "scope": "home",
  "partial": false,
  "skipped": { "tooLarge": 0, "unreadable": 0, "timeLimit": 0, "overCount": 0 },
  "found": [
    {
      "kind": "agent-program",
      "knownName": "listed-assistant",
      "place": "process-table",
      "processCount": 2
    },
    {
      "kind": "agent-identity",
      "place": "sdk-credentials",
      "agentId": "2f6f0f6e-8d1c-4a3b-9c1d-5e6f7a8b9c0d",
      "publicKeyDigest": "sha256:1f0c22aa",
      "serverHost": "aim.example.test"
    },
    {
      "kind": "tool-server",
      "entryName": "files",
      "place": "client-config-2",
      "transport": "stdio",
      "package": { "ecosystem": "ecosystem-a", "name": "example-files-server", "version": "1.2.0" }
    },
    {
      "kind": "tool-server",
      "entryName": "tickets",
      "place": "client-config-2",
      "transport": "sse",
      "remoteHostDigest": "sha256:9a41c07e"
    }
  ]
}
```

The digests in the sample are cut short to be read. A real one has 64 digits. Where a real payload holds a word from a list (a program, a system family, a package ecosystem), the sample holds a neutral word.

### 5.4 The developer sees what the administrator sees

- The last payload sent is kept on the machine, and the tool shows it again when asked.
- The server refuses a field that is not in the form, so a tool cannot send more than the preview showed.
- Everything the server adds to a found thing is shown to its sender too: the state, its reasons, and any act an administrator took. The answer to a send carries them. A member who is signed in the ordinary way can read the rows of their own machines at any time.
- An administrator's note on a row is shown to the sender. There is no hidden remark.
- A change of the form is a new `schema` number, and the preview prints it.

## 6. Matching on the server

Matching cannot stay on the machine, as it does in section 7.5 of the trust page. To match there, each machine would need the organisation's whole list of agents. So the machine sends the reduced payload, and the server compares it with the sender's own organisation and with nothing else.

Matching is a pure function. It takes one found thing, the other things of the same sweep, and the organisation's registered agents and tool servers. It returns a state and its reasons. The state is computed when the list is read and is not stored, so a registration made later changes the state with no row rewritten.

### 6.1 The four signals

| signal | what it can show | what it cannot show |
| --- | --- | --- |
| Identity file | That an identity is installed at a known place, with the agent id it names. | That the id is real, or that any program uses it. |
| Key | With the id: that the public half of a registered agent's key is on this machine. | That the private half is there. A public key can be copied. |
| Name | That a registered agent or tool server has the same name. | Anything else. A name is free text. |
| Host | That this machine id sent a registered identity before. The server address in an identity file also shows whether the identity belongs to this server. | Who a program is. The server holds no host name, and a network address is not an identity. |

### 6.2 The states

| found | evidence | state |
| --- | --- | --- |
| Agent identity | The id and the key digest equal those of one registered agent of the sender's organisation, and that agent is not revoked. | Registered |
| Agent identity | The server address is another server's, or the sender's organisation holds no agent with this id. | Registered elsewhere |
| Agent identity | The organisation holds the id and the key digest differs. Or the agent is revoked. Or the file could not be read. | Unknown |
| Agent program | The sweep holds no agent identity. | Unregistered |
| Agent program | The sweep holds an agent identity, and nothing ties it to this program. | Unknown |
| Tool server | Its package's ecosystem and name equal the stated package of a registered tool server of the organisation. Or its host digest equals the digest of a registered tool server's address. | Registered |
| Tool server | Only its entry name equals a registered tool server's name. | Unknown |
| Tool server | Nothing matches. | Unregistered |
| Local model, AI configuration file, framework package | These kinds hold no identity. | No state. Shown as context beside the machine. |

Every state is shown with its reasons and with the sweep it rests on. Where a package matches and its version differs from the registered one, the reasons show both versions. Registered means that a registered identity or package is installed on that machine. It does not mean that the registered agent runs there.

### 6.3 How a false match is avoided

1. **Only a key gives registered for an agent.** The id and the key digest must come from one identity file, and both must equal one registered agent.
2. **A name never gives registered.** A name adds a line to the reasons and changes no state.
3. **Nearness is not a match.** An identity file on a machine says nothing about a program that runs on the same machine. The payload carries identities and programs as two lists, and the server ties them only when a person does (section 8).
4. **A conflict gives unknown.** Where two pieces of evidence disagree, the state is unknown, never the better of the two.
5. **One organisation.** A lookup never leaves the sender's organisation. An id that another organisation holds gets the same answer as an id nobody holds, so the route cannot be used to ask who is registered.
6. **An old list is not an absence.** The payload names the version of the tool's lists. A program that a newer list knows is not counted as absent on a machine with an older tool.

Whether a stronger proof should be asked, a signature by the agent's own key, is left out. The sweep never touches a private key. The server has an identity challenge for a registered agent (`apps/backend/migrations/147_agent_identity_challenges.sql:16`), and a later page may join the two.

## 7. Enrolment of a machine

### 7.1 No secret on the machine

A machine holds no secret for sweeping. It holds a machine id, which is an identifier and opens nothing. It holds a digest key, which hides folder paths and opens nothing either. A sweep is accepted only with a grant, and the grant is asked for fresh, each time, with one of two proofs.

**Proof A: a person is present.** The tool starts the device sign-in of section 2.2 and asks for the scope `sweep`. A member of the organisation approves it in a browser. The answer is a grant, not a session: it opens the sweep route and nothing else, and no refresh token comes with it.

**Proof B: the platform vouches.** The scheduled run asks its platform for a signed token, as a workload does today, and hands it to the server. A rule that an administrator stored for the purpose `sweep` accepts it. A rule made to enrol agents gives no grant, and a rule made for sweeps enrols no agent.

A machine belongs to the organisation because a member said so by signing in, or because a platform the administrator named said so. Nothing else is taken as proof. The machine id is recorded with the first grant that used it, and a sweep for that id from another sender is refused.

### 7.2 The grant

- It lasts 10 minutes.
- It names one organisation and one sender.
- It is good for one accepted sweep, and it takes the machine id of that sweep.
- It opens no other route. It cannot read the list, register an agent or change a record.

A machine with no platform token cannot send without a person. There the scheduled run sweeps and sends nothing. It compares the result with the last payload. When something is new it leaves a notice, and the tool prints the notice the next time a person uses it. Question 1 of section 12 asks whether that is enough.

### 7.3 What an attacker gains by sending false sweeps

A sweep changes no agent, no tool server, no trust value and no decision. So a false sweep can only make the list wrong. The rows say how far.

| who | what they can do | how it is bounded |
| --- | --- | --- |
| Someone with no sign-in and no platform token | Nothing. The sweep route refuses a request with no grant. | The two routes that give a grant are limited by address, as the enrolment route is today. |
| A member of the organisation | Send a sweep about their own machine that leaves things out, or that lists things that are not there. | Every row names its sender. One machine sends one sweep an hour, with at most 200 things. One member holds at most 10 machine ids, and more need an administrator. |
| A member who copies a registered agent's id and public key into a sweep | Make a row read registered. | The list says what that state proves: a copy of the public half is on the machine. No decision reads the list. |
| Someone who takes a grant | Send one sweep within 10 minutes, for one machine, under the sender's name. | One use, short life, one route. The sender sees the sweep in their own rows. |
| Someone who copies a machine id | Nothing by itself. With their own grant the sweep is refused, since the id belongs to its first sender. | The id is not a credential. |
| Someone who controls a platform that a rule names | Enrol machines that are not the organisation's. | The rule's claim matches narrow it. A rule has a limit of machines. An administrator disables the rule, and every row sent under it can be removed in one act. |
| Anyone who probes with ids | Learn whether an id is registered in another organisation. | They cannot. Rule 5 of section 6.3 gives one answer for both cases. |
| Anyone who floods | Fill the table. | The hourly limit for a machine, a daily limit for an organisation, 64 KB for a payload. The same thing seen again is the same row. |

## 8. What the administrator can do, and what the developer is told

### 8.1 What an interface would need to show

This note designs no screen. Whatever shows the list needs these, and no more:

- for each found thing: its kind, its name, its package or host digest, the machine by label or short id, the sender, the state with its reasons, when it was first and last seen, and the act taken on it, if any;
- for each machine: its last sweep, whether that sweep was partial, and how long ago it was. A machine that stopped sending is shown as stale, not as empty;
- no count and no ranking by person. The list is about things.

### 8.2 The three acts

Each act is a record with who took it, when and why. None of them blocks, stops or changes anything on a machine or in an agent's call.

1. **Invite the owner to register.** The owner is the sender of the sweep. The invite holds the steps of [Register my agent](../use-cases/register-my-agent.md). The sender reads it in the answer to their next send, and gets it by the server's mail where the installation has mail set up. The text is fixed, so the act cannot be used to send a person anything else. One invite for one thing in 7 days. For a sweep sent under a rule, the invite goes to the administrator who owns the rule.
2. **Mark as known.** A person states what the thing is: a named registered agent or tool server, or a thing that needs no registration. This is the only way a program is tied to an identity (rule 3 of section 6.3). The row leaves the open list and keeps its mark.
3. **Ignore with a reason.** The reason is one of a fixed list, with a note of at most 200 characters. An ignore with no reason is refused. It holds until someone withdraws it.

An act is withdrawn by a second record. Nothing is edited in place.

### 8.3 What the developer is told, and when

| when | what the developer is told |
| --- | --- |
| Before anything is sent | The exact payload, in the preview. The first send asks once. |
| At a send | What was sent, to which server, under which sender, and the server's answer: each thing's state with its reasons. |
| When an administrator acts on a row of theirs | Every act is in the answer to their next send, and in the read of their own rows. An invite also comes by mail at once, where the installation has mail set up. |
| When a schedule is written | Which entry was written and how to remove it. A schedule that the person did not write themselves is announced once by the notice, the next time they use the tool. |
| Never | Nothing about them goes to another member. No row is hidden from them. |

### 8.4 No blocking

This page adds no enforcement. No state, act or count of this page is read by a decision of the server: not by verification, not by policy, not by trust. A row cannot suspend an agent, refuse a call or lower a score. If enforcement is ever wanted, it is a new page with its own abuse section.

## 9. Abuse and privacy

| risk | answer |
| --- | --- |
| Surveillance of employees | The sweep reads a fixed list about AI programs and nothing about a person's work: no content, no prompt, no history, no time of use (section 3.2). The payload names no person. The developer sees every field before it leaves and everything the administrator sees and does (section 5.4). A schedule announces itself. One sweep a day cannot serve as a log of activity. The list has no count by person (section 8.1). Rows are deleted 90 days after the thing was last seen (section 10). |
| A noisy machine | One accepted sweep an hour for a machine, 200 things and 64 KB for a sweep, a daily limit for an organisation. A refused send is not retried. The same thing seen again updates one row. A machine over its limits is shown once as noisy, not as many rows. |
| A machine that hides things | It can. The sweep is run by the machine's owner and reads what that user may read, so a person who wants to hide a program will. The list therefore never shows clean. It shows what a sweep found, at a time. A partial sweep is marked, and a machine that stopped sending is stale. Since no decision reads the list, hiding gains nothing. The list finds what was forgotten or never known. It is not a control against a person who cheats. |
| A sweep used to map a company | A sweep reads one machine and scans no other. The payload holds no network address, no host name and no neighbour. An unregistered remote tool server is held as a digest of its host, so the stored list is not a clear map of internal services. A digest of a host that can be guessed can be confirmed by a guess: it stops a casual reader, not someone who holds the table. Sending needs a grant. The list is read by administrators of the one organisation, an export of it is written to the audit log, and a member reads their own rows only. The payload goes to the organisation's own server and nowhere else: not to the registry, not to the project. |

## 10. Data

Every new table and field, how long it is kept and who can read it. Nothing is added by this note. The names are proposals. Each table carries the organisation's id and stands in the list of tenant-scoped tables. A migration takes the next free number when its row is built. The highest today is 153.

| table or field | holds | personal data | kept | read by | added by |
| --- | --- | --- | --- | --- | --- |
| `sweep_machines` | Organisation, machine id, label, system family, the sender that enrolled it (a member's id, or a rule's id with the workload's name), first seen, last sweep, tool version. | Yes: the sender, and the label when a person wrote one. | 90 days after its last sweep. Sooner when its sender leaves the organisation, or withdraws it (section 12, question 5). | Administrators of the organisation. The sender, for their own machines. | row 5 |
| `sweep_machines.last_payload` | The last payload accepted from the machine, at most 64 KB. | Can be, as the payload is (section 5.1). | Replaced by the next sweep. Gone with the machine's row. | The same. | row 6 |
| `sweeps` | One row for each accepted sweep: its id, machine, sender, times, the partial mark, the counts of what was skipped, the versions, the number of things. | Yes: the sender. | 90 days. | The same. | row 6 |
| `sweep_findings` | One row for each thing on each machine: the fields of section 5.1 for it, first seen, last seen, the first and the last sweep that held it. No state: the state is computed when read. | Can be: the entry name. | 90 days after it was last seen. | The same. | row 6 |
| `sweep_finding_acts` | The row it is about, the act, who took it, when, the reason, the note, and for a mark the agent or tool server it names. A withdrawal is a row of its own. | Yes: who took it. | While the row it is about is kept. The audit log keeps its own entry. | The same. The sender sees the acts on their rows, with the note. | row 8 |
| `sweep_grants` | The digest of a grant that was used, its sender, its machine id, its end. Never the grant. | Yes: the sender. | Until the grant's end, then removed by the cleanup that removes used workload tokens today. | Nobody through a route. | row 5 |
| `workload_enrollment_rules.purpose` | Whether a rule enrols agents or accepts sweeps. Every existing rule reads as one that enrols agents. | No | While the rule is kept. | Administrators. | row 5 |
| The scope `sweep` of a device code | A new value in a field that exists. No new field. | No | As the device code is today. | As today. | row 5 |
| Audit log entries, in the table that exists | A sweep accepted (counts only), an act taken, the list exported. | Yes: the actor. | As long as the organisation's audit records are held. This note does not say that anything removes them by age today. | As the audit log is today. | rows 6 and 8 |
| On the machine: the machine id, the digest key, the last payload, the notice | Section 3.3. | Can be. | Until the developer removes them. The tool has a command that does. | The user of the machine. They are sent nowhere but as the payload. | rows 4 and 7 |

Rows are deleted by a job at their time. Row 6 builds the job with the tables, so no table exists before the thing that empties it.

## 11. What is real today, what is new, and the build order

**Real today.**

- The command and its reads (section 2.1), in the tool's repository.
- The detection routes for a registered agent, the device sign-in with its scope field, the workload enrolment with its rules, the package of a tool server, the audit log (section 2.2).

**New.**

- The engine as a module, and the form `opena2a sweep` with its preview, its send option and its schedule, in the tool's repository.
- In this repository: the form of the payload, the matching, the grant, five tables, one field on a table that exists, and the routes that give a grant, take a sweep, serve the list and record an act.
- No screen, no proxy, no hook and no enforcement.

### Build order

| step | what | files | its test | needs | waits |
| --- | --- | --- | --- | --- | --- |
| 1 | The form of a sweep as types with one pure check that refuses a value that was not reduced. No route, no table. | apps/backend/contracts/sweep.schema.json (NEW), apps/backend/internal/domain/sweep.go (NEW), apps/backend/internal/domain/sweep_test.go (NEW) | A sample sweep with a thing of every kind passes. A field outside the form is refused by name. A value that holds a path under a home folder is refused by field. No existing file changes. | | |
| 2 | Matching: a pure function from one found thing with the organisation's registered agents, tool servers to a state with its reasons. | apps/backend/internal/application/sweep_matching.go (NEW), apps/backend/internal/application/sweep_matching_test.go (NEW) | An id with its key digest gives registered. The same id with another key gives unknown. A name alone never gives registered. An agent of another organisation answers as no agent. No caller yet, so no behaviour changes. | 1 | |
| 3 | The engine: the reads of the existing command behind one module of pure functions over readers it is handed. | (the command line tool's repository) | The command's output on the fixed sample is the one before, byte for byte. The module imports no network code. A planted file outside the list is never opened. | | |
| 4 | The payload preview: the new form prints the exact payload, sends nothing. | (the command line tool's repository) | The printed payload passes the form of row 1. No connection is opened. Every bound of section 3.3 holds on the fixed sample. | 1, 3 | |
| 5 | A machine is enrolled: a grant for one sweep, given for a member's sign-in with the scope or for a platform token under a rule for sweeps. | apps/backend/internal/application/sweep_grant.go (NEW), apps/backend/internal/interfaces/http/handlers/sweep_grant_handler.go (NEW), apps/backend/internal/infrastructure/repository/sweep_grant_repository.go (NEW), apps/backend/migrations/NNN_sweep_machines.sql (NEW), apps/backend/cmd/server/main.go | A grant ends after 10 minutes, after one use. A rule made for agents gives no grant. A sign-in without the scope gives none. A machine id is refused for a second sender. With no rule for sweeps every route answers as before. | 1 | Which proofs enrol a machine, what may a machine with no platform token do? (question 1) |
| 6 | The server takes a sweep, keeps what was found, answers with each state, deletes rows at their time. | apps/backend/internal/application/sweep_service.go (NEW), apps/backend/internal/interfaces/http/handlers/sweep_handler.go (NEW), apps/backend/internal/infrastructure/repository/sweep_repository.go (NEW), apps/backend/migrations/NNN_sweep_findings.sql (NEW), apps/backend/cmd/server/sweep_retention.go (NEW), apps/backend/cmd/server/main.go | A sweep with no grant is refused. One organisation never reads another's. The same thing sent twice is one row. A second sweep within the hour is refused. A row past its time is gone after one run of the job. No agent record changes, no trust value changes. | 2, 5 | How long is a found thing kept? (question 3) |
| 7 | The tool sends: the send option of the new form, with the entry for the system's scheduler. | (the command line tool's repository) | What is sent is the previewed payload, byte for byte. A refused send is not retried. After a run no process of the tool is left. With no platform token the scheduled run sends nothing, leaves the notice. | 4, 6 | |
| 8 | The list is served with its three acts, each one a record. | apps/backend/internal/application/sweep_acts.go (NEW), apps/backend/internal/interfaces/http/handlers/sweep_list_handler.go (NEW), apps/backend/migrations/NNN_sweep_finding_acts.sql (NEW), apps/backend/cmd/server/main.go | A member reads the rows of their own machines alone. An act with no reason is refused. A second invite within 7 days is refused. An act changes no agent, blocks nothing. A withdrawal is a second record. | 6 | Who reads the list, who may act? (question 2) |

In the files column a name in brackets stands for work in another repository, which this note does not change. A migration is written with NNN where its number will be.

The split is one row for one pull request. The order is the `needs` column. Rows 1 to 4 are pure functions and the preview: nothing leaves a machine and the server does nothing new, so each lands alone and can be judged alone. Rows 1 and 3 need no other row and wait on no question, so they are free to start. Rows 5, 6 and 8 each add a table and wait for a decision. Row 7 is the first row in which anything is sent. A row that turns out too large for one pull request is split by its row's task, which says so.

## 12. Open questions for the project lead

Each is the project lead's to decide. Each has a recommendation. The first three are the `waits` cells of the table. A row with a question is not started before the question is answered.

1. **Row 5: a machine with no platform token.** Most laptops have none. Three choices. One: the scheduled run sweeps and sends nothing, and a person sends when present (section 7.2). Two: the scheduled run may use a sign-in the developer already keeps on the machine. Three: a key in the machine's hardware store, enrolled once by a person. Recommended: the first for now. The second puts a long-lived secret to a new use. The third needs the check of platforms that the verification page says was never made.
2. **Row 8: who reads the list and who acts.** Recommended: administrators read and act. A member reads their own rows. No other role reads the list until an organisation asks for it.
3. **Row 6: how long a row is kept.** Recommended: 90 days after the thing was last seen, the same for every organisation at first, a setting later.
4. **The name of the form.** `sweep` with a send option, or a report option on `detect`? Recommended: `sweep`. The command already has an option that writes a report file, so the word report would mean two things. A form that prints by default and sends only when told is the safer default.
5. **May a sender withdraw their machine?** Recommended: yes. The machine's found things are deleted, and the list shows for 90 days that the machine was withdrawn, by whom and when.
6. **The host of an unregistered remote tool server: digest or clear?** Recommended: digest. An organisation that wants the clear host can turn it on for itself, and the preview then shows it.
7. **Open server or enterprise build?** The sweep, the preview and a developer's own rows belong in the open tool and the open server. Recommended: build the organisation's list here as well, in the open server. What an enterprise build adds comes through the extension points: installing the schedule on many machines, and exports.
8. **Should a scan's result stand beside a found tool server?** Recommended: not in this plan. The sweep stays light, and a scan stays an act its owner starts (section 4).
9. **More ecosystems and systems.** The first lists cover what the command reads today. Recommended: add a place or a package ecosystem as a new entry of the list with its own test, one at a time, and never as a new kind of read without a change to section 3.1.
