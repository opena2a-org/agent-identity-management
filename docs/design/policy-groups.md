# Policy groups: a new agent is placed in a group with preset policies, by what it is: Design Note

**Status:** Draft for the maintainers' decision. This note changes no code. Section 1 says what exists today. Every other section is a proposal, and nothing in it is built unless section 1 says so.
**Date:** 2026-12-29
**Audience:** the maintainers, and whoever builds a row of the table in section 6.

---

## The problem

An organisation runs agents of several kinds. An agent that handles claims should work under other limits than an agent that answers questions about opening hours. Today an administrator can write a policy for every agent, for one agent by its id, or for one type of agent (T6 in section 1). Nothing says "an agent of this kind works under this set of policies" (T6), and a registration puts a new agent under no such set (T25).

This note proposes that. An administrator makes a group with a set of preset policies. A rule places each new agent in one group by what the agent is: its organisation, its repository or workload label, or the role its developer states. An agent that no rule matches is placed in a named default group.

Four words are used with one meaning each:

- A **policy group** is a name, a set of preset policies, and who made it.
- A **preset policy** is one policy of a group. It applies to the agents of that group and to no other agent.
- A **placement rule** reads one field of a new agent and names the group for it.
- A **placement** is the record that one agent is in one group, with its cause.

## 1. Today, as read

### 1.1 What was read

In this repository, at commit `31f245451bc177f78aba46f63eb53e0891b6f66f`:

- the table of security policies, its model, the service that evaluates it, its repository and its handler;
- the list of default policies and the two places that add it;
- the registration of an agent: the request, the two handlers, the service, and the record of the change;
- the enrolment of a workload: the request, the rule, the token's claims, and what an enrolment keeps and records;
- the sign-in of a person through an identity provider, the user roles, the tags, and the audit entry;
- the routes of all of these, in the server's main file.

The words policy group were searched for, in any spelling, in the tracked files of that commit. The search found no line outside this page.

Nothing was run for this note. Each statement below has a number. The rest of the page speaks of today's code only by these numbers. Section 8 lists every statement again with its file and line.

### 1.2 How a policy is stored and how it reaches an agent

| no. | what the code does today | read at |
| --- | --- | --- |
| T1 | Security policies are the rows of one table. A row belongs to one organisation. It holds a name, a type, an enforcement action, a severity threshold, rules as JSON, a scope text, an enabled flag, a priority and the user who made it. | `apps/backend/migrations/009_create_security_policies_table.sql:5-20` |
| T2 | A policy's name is unique in its organisation. | `apps/backend/migrations/009_create_security_policies_table.sql:30` |
| T3 | The scope column holds the text `all` unless a row says otherwise. Its comment names three forms: all, one agent by id, one type of agent. | `apps/backend/migrations/009_create_security_policies_table.sql:14`, `apps/backend/migrations/009_create_security_policies_table.sql:38` |
| T4 | There are ten policy types: six for agents and four for tool servers. | `apps/backend/internal/domain/security_policy.go:17-30` |
| T5 | There are three enforcement actions: alert only, block and alert, and allow. | `apps/backend/internal/domain/security_policy.go:35-39` |
| T6 | A policy reaches an agent through its scope text, and one function reads that text. The text `all` applies to every agent. A text that starts with `agent_id:` applies to that one agent. A text that starts with `agent_type:` applies to the agents of that type. A text that starts with `trust_score_below:` applies to the agents whose trust value is below the number. Any other text applies to every agent. | `apps/backend/internal/application/security_policy_service.go:171-200` |
| T7 | For a capability violation the service reads the organisation's enabled policies of that type, the highest priority first. The first policy that applies to the agent decides: block and alert, alert only, or allow. | `apps/backend/internal/application/security_policy_service.go:130`, `apps/backend/internal/infrastructure/repository/security_policy_repository.go:204-209`, `apps/backend/internal/application/security_policy_service.go:142-163` |
| T8 | Where the organisation has no policy of that type, or no policy applies to the agent, the answer is block and alert. | `apps/backend/internal/application/security_policy_service.go:135-139`, `apps/backend/internal/application/security_policy_service.go:165-167` |
| T9 | The six policy routes (list, read, create, update, delete, toggle) are in the admin group. That group needs a signed-in user with the administrator role. | `apps/backend/cmd/server/main.go:2276-2278`, `apps/backend/cmd/server/main.go:2335-2340` |
| T10 | The create handler builds the row from the request, the caller's organisation and the caller's user id, and hands it to the service. The service hands it to the repository. Neither writes an entry to the audit log. | `apps/backend/internal/interfaces/http/handlers/security_policy_handler.go:92-130`, `apps/backend/internal/application/security_policy_service.go:284-286` |
| T11 | A second kind of policy is kept for one agent and one capability. A row names the agent and the capability, and the pair is unique. | `apps/backend/migrations/078_create_fga_policies.sql:5-8`, `apps/backend/migrations/078_create_fga_policies.sql:38` |
| T12 | A third kind is kept for calls between agents. A row belongs to an organisation and names the agents and the skills it applies to. An empty list means all. | `apps/backend/migrations/066_create_a2a_tables.sql:302-313` |

### 1.3 The default policies and when they are made

| no. | what the code does today | read at |
| --- | --- | --- |
| T13 | The default list holds twelve policies. The first six are enabled. The last six are of the types for tool servers and are disabled. | `apps/backend/internal/infrastructure/seed/default_policies.go:44-165` |
| T14 | Each is inserted with the scope `all`. A policy the organisation already has under that name is left as it is. | `apps/backend/internal/infrastructure/seed/default_policies.go:170-176` |
| T15 | The list is added when the first administrator is made, in the same transaction. Two places do it: the server's start that makes the administrator, and the default run of the bootstrap command. | `apps/backend/cmd/server/auto_init.go:92-93`, `apps/backend/cmd/bootstrap/main.go:551-553` |
| T16 | The comment on the list says that the two migrations with the same policies insert them only when one named administrator account exists, so on a fresh database the migrations insert nothing. | `apps/backend/internal/infrastructure/seed/default_policies.go:28-38` |
| T17 | A service method that gives an organisation three default policies exists. The file that lists the service methods with no caller names it. That file says the decision is open whether a new organisation is given default policies. | `apps/backend/internal/application/security_policy_service.go:203-270`, `apps/backend/internal/application/uncalled_service_methods.tsv:86` |
| T18 | A separate command adds policies to the organisations that exist, from a list of its own. Its rows carry the scope text `all_agents`. | `apps/backend/cmd/backfill_policies/main.go:13`, `apps/backend/cmd/backfill_policies/main.go:122` |

### 1.4 What an agent says about itself

| no. | what the code does today | read at |
| --- | --- | --- |
| T19 | A registration request states a name, a display name, a description, a type, a version, a public key, a certificate address, a repository address, a documentation address, the tool servers the agent talks to, capabilities, tag ids, a free map of metadata, a declared purpose and a proof of possession. | `apps/backend/internal/application/agent_service.go:339-360` |
| T20 | The request does not carry the organisation. The handler takes the organisation and the user from the caller's sign-in and hands both to the service. The route takes a member's sign-in or an API key. | `apps/backend/internal/interfaces/http/handlers/agent_handler.go:391`, `apps/backend/internal/interfaces/http/handlers/agent_handler.go:426`, `apps/backend/cmd/server/main.go:2161` |
| T21 | The public registration route has a request of its own: a name, a display name, a description, a type, a version, an organisation domain, a user email, a repository address and a documentation address. Its handler takes the user and the organisation from the caller's sign-in. | `apps/backend/internal/interfaces/http/handlers/public_agent_handler.go:44-54`, `apps/backend/internal/interfaces/http/handlers/public_agent_handler.go:125-126`, `apps/backend/cmd/server/main.go:2021` |
| T22 | The type of an agent is one of a list of constants. | `apps/backend/internal/domain/agent.go:13-49` |
| T23 | The request marks the declared purpose as never an input to authorization. | `apps/backend/internal/application/agent_service.go:353-356` |
| T24 | A new agent starts pending. It records the user who made it, and the SDK token or the API key that was used. | `apps/backend/internal/application/agent_service.go:517-522` |
| T25 | The registration writes the agent and its first capabilities in one recorded change. The trigger of that change is the registration baseline, the actor is the requesting user, and each capability names that user as its granter. The set of triggers is closed, and this trigger is classed as an expansion. | `apps/backend/internal/application/agent_service.go:730-746`, `apps/backend/internal/record/transition/transition.go:93`, `apps/backend/internal/record/transition/transition.go:98`, `apps/backend/internal/record/transition/transition.go:131` |
| T26 | The tags a registration names are put on the agent after the agent is made. A name that matches no tag makes a new tag of the category custom. | `apps/backend/internal/application/agent_service.go:555`, `apps/backend/internal/application/agent_service.go:845-853` |
| T27 | A workload enrols with a platform token, a public key, a proof, a name, a display name, a description, a type and the capabilities it asks for. | `apps/backend/internal/application/workload_enrollment_service.go:91-99`, `apps/backend/cmd/server/main.go:2011` |
| T28 | An enrolment rule belongs to one organisation. It names an issuer, a tenant claim with its value, further claims that must match exactly, the issuer's keys, a list of capabilities and an owner. An administrator lists, creates, disables and deletes the rules. | `apps/backend/internal/domain/workload_enrollment_rule.go:64-86`, `apps/backend/migrations/143_workload_enrollment_rules.sql:21-37`, `apps/backend/cmd/server/main.go:2313-2316` |
| T29 | A verified token gives its issuer, its subject and its expiry, and holds every claim as it was decoded. A claim is read by its name when it is a string. | `apps/backend/internal/infrastructure/oauth/workload_token.go:65-76`, `apps/backend/internal/infrastructure/oauth/workload_token.go:81-84` |
| T30 | A first enrolment is granted, of the capabilities it asks for, those the rule lists. The others are dropped. | `apps/backend/internal/application/workload_enrollment_service.go:389-397` |
| T31 | The enrolled agent is made for the rule's organisation and the rule's owner. Its metadata keeps the rule's id, the issuer and the subject. | `apps/backend/internal/application/workload_enrollment_service.go:400-409` |
| T32 | An enrolment writes one audit entry. It holds the event, the outcome, the rule's id, the issuer, the subject and the capabilities granted and dropped. In the entry of a refusal the issuer and the subject are held to 255 bytes, because they are read from a token nobody verified. | `apps/backend/internal/application/workload_enrollment_service.go:431-441`, `apps/backend/internal/application/workload_enrollment_service.go:68-70` |
| T33 | The sign-in of a person through an identity provider reads the person's email and refuses one that is not verified. A user made at such a sign-in gets the role the organisation's configuration names. | `apps/backend/internal/application/oidc_sign_in_service.go:561-563`, `apps/backend/internal/application/oidc_sign_in_service.go:661-666` |

### 1.5 What an administrator can group today

| no. | what the code does today | read at |
| --- | --- | --- |
| T34 | A user has one of four roles: admin, manager, member, viewer. | `apps/backend/internal/domain/user.go:14-17` |
| T35 | A tag belongs to an organisation and has a key, a value and one of five categories. A second table links agents to tags. | `apps/backend/migrations/021_create_tags_tables.sql:6-17`, `apps/backend/internal/domain/tag.go:13-19`, `apps/backend/migrations/021_create_tags_tables.sql:20-25` |
| T36 | A member can make a tag, put tags on an agent and take one off. A manager can delete a tag. | `apps/backend/cmd/server/main.go:2542`, `apps/backend/cmd/server/main.go:2546`, `apps/backend/cmd/server/main.go:2550-2551` |
| T37 | A list of agents can be narrowed by status and by type. | `apps/backend/internal/domain/agent.go:129-132` |
| T38 | An audit entry holds the organisation, the user, the agent, the action, the type and the id of the resource, the address, the user agent, a map of metadata and the time. | `apps/backend/internal/domain/audit_log.go:103-114` |

### 1.6 What is missing

- An administrator can aim a policy at every agent, at one agent or at one type of agent (T6). The scope text has no form for a group, and a text the function does not know applies to every agent (T6).
- Tags group agents (T35). The function that decides whether a policy applies reads no tag (T6). A member can change an agent's tags (T36).
- A registration states what the agent is (T19, T21, T27). It writes the agent and its capabilities (T25) and writes no policy.
- The default policies are made once, with the first administrator, for every agent of that organisation (T13, T14, T15).

So the two halves of the idea are missing: a named set of policies for agents of one kind, and the step that puts a new agent under it.

## 2. The model

### 2.1 A policy group

A policy group belongs to one organisation. It holds:

- a name, unique in the organisation, and a description;
- a set of preset policies;
- who made it: the administrator's user id, or the word server for a group the server made itself;
- a revision, a whole number that goes up by one with every change to the group or its presets;
- whether it is enabled, and whether it is the organisation's default group.

A preset policy has the type, the enforcement action, the severity threshold, the rules and the enabled flag of a security policy (T1). It has no scope text: its scope is its group. It has no priority: within a group the strictest preset that applies gives the group's answer.

Presets are kept in a table of their own and not as rows of the security policies. The reason is T6: a reader that does not know a scope form applies the row to every agent. A preset kept apart is never read by that function, so a preset never reaches an agent outside its group, on this version of the server or an older one.

An agent is in one group at a time. Its group's presets apply beside the organisation's policies, never in their place (section 4.2).

A group can be made in two ways: by hand, or from a preset list the server ships, as the default policies are shipped today (T13). A shipped list is a starting point. The group made from it belongs to the administrator who made it and is changed like any other.

### 2.2 The placement rule

A placement rule belongs to one organisation. It holds:

- one field from the list of section 2.3;
- one value, compared exactly, or for a repository by the start of its path;
- the group it places in, which is a group of the same organisation;
- a position, a whole number unique in the organisation;
- a revision, whether it is enabled, and who made it.

A rule has one condition. Two conditions are two rules or one field that carries both. This keeps a rule readable in one line and the order of section 3.2 the only place where rules meet.

A rule is read once for an agent: when the agent is made, by a registration (T20, T21) or by a first enrolment (T31). A later enrolment of the same agent, a change to its tags or its metadata, and a change to a rule move no agent. After that only an administrator moves an agent (section 3.4).

### 2.3 What a rule may read

The list is closed. A field that is not on it is refused when the rule is written.

| field | where it comes from | stated or proven | what a placement keeps of it |
| --- | --- | --- | --- |
| The organisation | The caller's sign-in (T20, T21), or the enrolment rule (T31). | Proven. | Nothing new. A rule and the agents it reads are always of one organisation, so a rule with no further field is the default group of section 3.1. |
| The type of the agent | The request (T19, T22, T27). | Stated by the registering side. | The type the request states (T19). |
| The stated role | A new optional member of the registration request and of the enrolment request: one short name of lower-case letters, digits and hyphens, at most 64 characters, such as claims. | Stated by the registering developer. | The role, kept on the agent and marked as stated. |
| The repository, as stated | The repository address of the request (T19, T21), compared as a host and a path. | Stated. | The host and the path that matched. |
| A workload label | One string claim of the verified platform token (T29), named in the rule by the administrator from a list the server holds of claims about a workload: a repository, an environment, a namespace. | Proven by the platform's signature. | The claim's name and the matched value, held to 255 bytes as T32 holds a token's text. The token is not kept. |
| The enrolment rule | The rule that admitted the workload (T28, T31). | Proven. | The rule's id, which the agent keeps today (T31). |
| A person's groups | A claim of the identity provider about the registering developer. | Proven by the provider, about a person. | See section 2.5. Off unless an administrator turns it on. |

A stated field is what the registering side says. A proven field is one the server checked. Every placement says which kind placed it. An administrator who wants a group that cannot be chosen by a statement writes its rule on a proven field and gives it an earlier position than the rules on stated fields.

### 2.4 What a rule never reads

- **Free text:** the agent's name, its display name, its description, and the free map of metadata (T19). A pattern over free text places by accident.
- **The declared purpose.** It is marked as never an input to authorization (T23), and a group narrows what an agent may do.
- **Tags.** A member can put a tag on an agent and take it off (T36), and a registration can make a new tag by naming it (T26). The stated role is the one stated field for this use. Tags stay a way to organise.
- **What the agent does:** its trust value, its status, its history. A rule places by what an agent is when it is made. The scope form that reads a trust value (T6) stays where it is.
- **Secrets and proofs:** a key, a proof of possession, a token, an API key, a credential.
- **The caller's address and user agent.**
- **The content of a repository.** A rule compares an address. Nothing is fetched.
- **Anything about a person other than the groups of section 2.5:** a name, an email address, any other claim. A claim of a platform token that names a person, such as who started a run, is not on the server's list of claims about a workload, so no rule can name it.
- **Anything of another organisation.**

### 2.5 A person's groups

A claim from an identity provider about a person's groups is personal data. The design treats it so.

- **The rule works without it.** Every other field of section 2.3 places an agent with no claim about a person. Rows 1 to 14 of the build order use none. Where the setting is off, a rule on this field is refused when it is written. Where the setting is on and a person has no such claim, the rule does not hold and the next rule in the order is read.
- **Off unless turned on.** An administrator turns it on for the organisation. That act is recorded with the administrator and the time.
- **What is read.** At the person's sign-in through the provider, the groups claim, once. Today that sign-in reads the email and gives a role from the organisation's configuration (T33). The read of the groups claim is an addition.
- **What is kept.** Only the group names that an enabled rule of the organisation names, with the time they were read, beside the user. Never the person's whole list. Nothing on the agent. No group name in an audit entry.
- **For how long.** Until the person's next sign-in, which replaces what is kept. At most 30 days. A name is deleted sooner when the rule that names it is disabled or deleted, when the setting is turned off, and when the account is deleted.
- **What a placement says.** The rule's id, its revision and the kind of the field. The name of the group stands in the rule and not in the placement.

## 3. No match, two matches, a change, and who may act

### 3.1 No rule matches: the default group

Every organisation has one default group. It is named `default` when it is made. An agent that no rule matches is placed in it, with the cause default. An agent is never without a group: the placement is written in the transaction that writes the agent, and a registration whose placement cannot be written fails as a whole.

The default group cannot be deleted or disabled. An administrator can change its presets and can pass the default mark to another group. Both are recorded.

The default group is made in the transaction that makes the organisation's first administrator, where the default policies are added today (T15). For an organisation that exists, a migration makes it and places the organisation's agents in it with the cause backfill. It starts with no preset. The organisation's policies go on applying to every agent in it (T6, T14), so the migration changes no answer.

"Never no policy" holds in two parts. An agent always has a group. And a group never takes a policy away: the organisation's policies apply whatever the group, and where the organisation holds no policy for a capability violation the answer is block and alert (T8). For the other policy types an organisation that was made after the first may hold no policy at all (T17). That is question 1 of section 7, and row 16 waits on it.

### 3.2 Two rules match: one order

The rules of an organisation stand in one order, by position. The enabled rules are read from the lowest position up. The first that holds places the agent. The others are not read. A new rule takes the last position. Two rules cannot share a position, so there is no tie. An administrator changes the order, and the change is recorded with the order before and after.

### 3.3 A group's policies change

A preset is read when an agent is evaluated. No copy is kept for each agent. So a change to a group reaches every agent in the group at its next evaluation, and reaches no other agent.

Each change is recorded once, on the group: who, when, the preset before and after, the group's new revision, and how many agents were in the group at that time. A change to a rule is recorded the same way and moves no agent that is already placed.

### 3.4 Who may make or change a group

| act | who | recorded |
| --- | --- | --- |
| Read the groups, their presets, the rules and their order | Every signed-in user of the organisation. | Nothing. |
| Read the group of one agent with its cause | Every signed-in user of the organisation. A developer sees what the administrator sees. | Nothing. |
| Make, change, enable or disable a group or a preset | An administrator, the role the policy routes need today (T9, T34). | One audit entry for each change, as section 3.3 says. |
| Pass the default mark | An administrator. | One audit entry. |
| Write, order, enable or disable a rule | An administrator. | One audit entry for each change. |
| Move one agent, or every agent of one group, to another group | An administrator, with a reason. | One audit entry and one recorded change for each agent moved. |
| Delete a group | An administrator, and only when no agent and no rule names it. | One audit entry. |
| Turn the reading of a person's groups on or off | An administrator. | One audit entry. |

No route for these acts takes an agent's credential or an API key. A registration places an agent. It never makes a group or a rule.

## 4. Trust: a placement is an act with a cause

### 4.1 How a placement is attributed and audited

A placement names:

- the agent, the group and the group's revision;
- the cause: a rule, the default, a move, or the backfill;
- for a rule: its id and its revision, the field, whether the field was stated or proven, and the value that matched when the field is not about a person;
- the actor: the user of the registration (T24), the owner of the enrolment rule (T31), or the administrator who moved the agent;
- for a move: the reason the administrator gave, and the group before;
- the time.

It is written in three places, in one transaction:

1. The placement itself, one row for each agent, replaced by a move.
2. The registration's recorded change (T25). The agent's state in that record gains its group, so the agent's history says from its first line where it was placed and why. A move is a recorded change with a trigger of its own. The set of triggers is closed (T25), so row 8 adds one.
3. One audit entry of the organisation, in the form of T38: the user, the agent, the action, and the fields above as its metadata.

Creating a policy writes no audit entry today (T10). The entries for groups and rules are new.

A placement is not evidence about an agent. It raises no standing in the answer of [trust.md](trust.md). It is shown beside that answer.

### 4.2 A group only narrows

An agent may do what its owner was granted for it: the capabilities the registering user gave it at registration (T25), or those the enrolment rule lists (T30). A group can lower that. It can never raise it. Six rules hold this.

1. **A group grants nothing.** It holds no capability, gives none, verifies no agent and changes no trust value.
2. **The stricter of two answers.** For one agent and one check there are two answers: the organisation's, as today (T7, T8), and the group's, from its presets. The result is the stricter of the two. Block and alert is stricter than alert only, and alert only is stricter than allow. A group with no preset for a check gives no answer, and the organisation's stands.
3. **No preset allows.** A preset with the action allow (T5) is refused when it is written. Under rule 2 it could change nothing, so it would only mislead a reader.
4. **Presets are kept apart.** A preset is not a row of the security policies, so no reader applies it to an agent outside its group (section 2.1).
5. **A placement removes nothing.** It takes no policy of the organisation away from an agent, and it lifts no suspension and no revocation.
6. **One organisation.** A group, its presets, its rules and its placements carry their organisation, and every read names it. A group of another organisation answers as not found.

The test of rule 2 is a property over every pair of answers: the result with a group is never less strict than the result without it.

### 4.3 What must never happen

| what must never happen | how the design prevents it | tested in row |
| --- | --- | --- |
| An agent may do more because it is in a group. | The six rules of section 4.2. | 3, 14 |
| An agent is left with no group. | The placement is written with the agent, and the registration fails as a whole without it. The default group cannot be deleted. | 2 |
| A preset reaches an agent outside its group. | Presets are kept apart from the organisation's policies. | 1, 3 |
| A false statement by the registering side gets an agent out from under the limits meant for it, unseen. | Every placement says whether its field was stated or proven, and names the registering user. A group never raises what an agent may do, so the most a false statement reaches is the organisation's own answer. A rule on a proven field can stand first. | 5, 9, 12 |
| A member moves an agent by changing a tag or its metadata. | A rule reads neither, and is read once, when the agent is made. | 8 |
| One change loosens many agents with no record. | Each change to a group is one audit entry with what was there before and after and the number of agents in the group. | 6 |
| A person's groups are kept or shown beyond need. | Section 2.5: off unless turned on, only the names a rule names, at most 30 days, in no audit entry. | 15 |
| A rule or a group of one organisation reads or places an agent of another. | Every row carries its organisation, and every read names it. | 6, 7 |
| A token or a key is kept by a placement. | A placement holds a claim's name and one matched value, never the token. | 5, 12 |

## 5. What the interface must be able to show and do

The screens are designed apart. This is what any interface needs from the server, as one list. An administrator must be able to:

- see every group with its presets, who made it, its revision, how many agents are in it, and which group is the default;
- see the rules in their order, and for each its field, whether that field is stated or proven, its value and its group;
- see for one agent its group, the cause, the rule, the actor and the time;
- see which agents were placed by a stated field;
- see the history of changes to one group and to the order of the rules;
- make a group, by hand or from a shipped list, and change, enable or disable it and its presets;
- pass the default mark to another group;
- write a rule, change the order, and enable or disable a rule;
- try a rule against a sample registration and see which group it would name, with nothing saved;
- move one agent, or every agent of a group, with a reason;
- turn the reading of a person's groups on or off.

A developer must be able to see the group of their own agent and its cause, in the answer of the registration and afterwards.

## 6. Build order

| step | what | files | its test | needs | waits |
| --- | --- | --- | --- | --- | --- |
| 1 | The smallest end to end: one group with one preset, one rule on the type of the agent, read when a registration makes the agent. Four tables: groups, presets, rules, placements. No route: the test writes the group and the rule through the repository. | apps/backend/migrations/NNN_policy_groups.sql (NEW), apps/backend/internal/domain/policy_group.go (NEW), apps/backend/internal/infrastructure/repository/policy_group_repository.go (NEW), apps/backend/internal/application/policy_group_placement.go (NEW), apps/backend/internal/application/policy_group_placement_test.go (NEW), apps/backend/internal/application/agent_service.go | TestNewAgentLandsInItsGroupWithItsPolicies. A group holds one preset and a rule names the type custom. A new agent of that type has a placement that names the group and the rule, and the presets read for the agent are the group's. An agent of another type has no placement. Before the change there is no placement to read, so the test fails. | | |
| 2 | The default group. Every organisation has one. An agent that no rule matches is placed in it. A registration whose placement cannot be written fails as a whole. A migration makes the default group of each organisation that exists and places its agents with the cause backfill. | apps/backend/migrations/NNN_policy_group_default.sql (NEW), apps/backend/internal/application/policy_group_placement.go, apps/backend/internal/application/policy_group_default_test.go (NEW), apps/backend/internal/infrastructure/seed/default_policies.go, apps/backend/cmd/server/auto_init.go, apps/backend/cmd/bootstrap/main.go | An agent of a type no rule names is in the group named default. With the placement made to fail, no agent row is left. After the migration every agent has one placement and every answer for a capability violation is the one before. | 1 | |
| 3 | The stricter of two answers, for a capability violation. A preset with the action allow is refused. | apps/backend/internal/application/policy_group_evaluation.go (NEW), apps/backend/internal/application/policy_group_evaluation_test.go (NEW), apps/backend/internal/application/security_policy_service.go | TestGroupNeverWidens. For every pair of an organisation's answer and a group's answer the result is at least as strict as the organisation's. A preset of block and alert blocks where the organisation's policy alerts only. With a group that has no preset the answer is the one before. | 1 | |
| 4 | One order. The first enabled rule that holds places the agent. | apps/backend/internal/application/policy_group_placement.go, apps/backend/internal/application/policy_group_order_test.go (NEW) | Two rules hold for one agent. The agent is in the group of the lower position. With the positions exchanged it is in the other. Two rules with one position are refused. A disabled rule places nobody. | 1 | |
| 5 | The record. A placement is part of the registration's recorded change and writes one audit entry with its cause. | apps/backend/internal/record/transition/transition.go, apps/backend/internal/application/agent_service.go, apps/backend/internal/application/policy_group_placement.go, apps/backend/internal/application/policy_group_record_test.go (NEW) | The entry names the agent, the group, the rule, the field, stated or proven, and the registering user. A placement by default names no rule. No entry holds a token or a key. | 1, 2 | |
| 6 | An administrator makes, changes, enables and disables a group and its presets, by routes in the admin group. Each change is one audit entry and raises the revision. Every role reads. | apps/backend/internal/application/policy_group_service.go (NEW), apps/backend/internal/interfaces/http/handlers/policy_group_handler.go (NEW), apps/backend/internal/interfaces/http/handlers/policy_group_handler_test.go (NEW), apps/backend/cmd/server/main.go | A manager, a member and a viewer are refused a change and can read. A group of another organisation answers as not found. A changed preset is one audit entry with what was there before and after and the number of agents in the group, and the next evaluation of an agent in the group uses it. The default group is not deleted or disabled. | 3, 5 | |
| 7 | An administrator writes, orders, enables and disables rules, and tries a rule against a sample registration. | apps/backend/internal/interfaces/http/handlers/policy_group_rule_handler.go (NEW), apps/backend/internal/interfaces/http/handlers/policy_group_rule_handler_test.go (NEW), apps/backend/internal/application/policy_group_service.go, apps/backend/cmd/server/main.go | A field outside the list of section 2.3 is refused by its name. A rule that names a group of another organisation is refused. A new rule takes the last position. The trial writes no row. | 4, 6 | |
| 8 | An administrator moves one agent, or every agent of a group, with a reason. A group that an agent or a rule names is not deleted. | apps/backend/internal/application/policy_group_move.go (NEW), apps/backend/internal/application/policy_group_move_test.go (NEW), apps/backend/internal/interfaces/http/handlers/policy_group_handler.go, apps/backend/internal/record/transition/transition.go | A move with no reason is refused. Each moved agent has one record that names the administrator and the group before. A changed rule, a changed tag and changed metadata move no agent. | 5, 6 | Who may move an agent to a group with fewer presets? (question 8) |
| 9 | The stated role: an optional member of the registration request and of the enrolment request, kept on the agent as stated, and a field of a rule. | apps/backend/migrations/NNN_agent_stated_role.sql (NEW), apps/backend/internal/application/agent_service.go, apps/backend/internal/application/workload_enrollment_service.go, apps/backend/internal/application/policy_group_placement.go, apps/backend/internal/application/policy_group_role_test.go (NEW) | A role with a character outside the form is refused by name. A registration with no role is accepted as before. A rule on the role claims places an agent whose stated role is claims. The placement marks the field as stated. | 4 | Is the set of roles closed? (question 7) |
| 10 | The SDKs send the stated role. | sdk/python/aim_sdk/client.py with its test (NEW), and the registration call under sdk/typescript and under sdk/java, each found by the row's task, each with its test (NEW) | In each SDK a registration with a role sends the member, and a registration without one sends none. | 9 | |
| 11 | The repository, as stated: a rule compares the host and the path of the repository address. | apps/backend/internal/application/policy_group_placement.go, apps/backend/internal/application/policy_group_repository_field_test.go (NEW) | Two spellings of one repository hold for the same rule. An address on another host does not. A rule's value that is no host and path is refused. Nothing is fetched. | 4 | |
| 12 | Workload labels: a rule on the enrolment rule that admitted a workload, or on one named string claim of its verified token. | apps/backend/internal/application/workload_enrollment_service.go, apps/backend/internal/application/policy_group_placement.go, apps/backend/internal/application/policy_group_workload_test.go (NEW) | A workload whose claim holds the rule's value is in the rule's group, and the placement marks the field as proven. A claim the rule does not name is not read. A claim that is not a string holds for nothing. A rule on a claim outside the server's list is refused. The token is not kept. | 4, 5 | |
| 13 | The answer of a registration and of an enrolment, and the read of an agent, name the agent's group and its cause. | apps/backend/internal/interfaces/http/handlers/agent_handler.go, apps/backend/internal/interfaces/http/handlers/public_agent_handler.go, apps/backend/internal/interfaces/http/handlers/policy_group_answer_test.go (NEW) | A developer reads the group of their own agent with its cause. An agent of another organisation answers as not found. An answer with no group cannot be made. | 5 | |
| 14 | The five other policy types for agents take the stricter of two answers, as row 3 does for the first. | apps/backend/internal/application/security_policy_service.go, apps/backend/internal/application/policy_group_evaluation.go, apps/backend/internal/application/policy_group_evaluation_test.go | The property of row 3 holds for each of the five types. | 3 | Which kinds of policy may a preset be? (question 5) |
| 15 | A person's groups from the identity provider, off unless an administrator turns it on. | apps/backend/migrations/NNN_user_matched_groups.sql (NEW), apps/backend/internal/application/oidc_sign_in_service.go, apps/backend/internal/application/policy_group_person_groups.go (NEW), apps/backend/internal/application/policy_group_person_groups_test.go (NEW), apps/backend/cmd/server/main.go | With the setting off no claim is read, nothing is kept, and a rule on the field is refused. With it on, only the names an enabled rule names are kept. A kept name is gone after 30 days, at the next sign-in, when its rule is disabled, and with the account. No audit entry holds a group name. | 5, 7 | May a rule read a person's groups at all? (question 2) |
| 16 | An organisation made after the first is given the default policies when it is made. | apps/backend/internal/infrastructure/seed/default_policies.go, and the place an organisation is made, found by the row's task, with its test (NEW) | A new organisation holds the default list. A policy it already holds under that name is left as it is. | 2 | Is a new organisation given default policies? (question 1) |

In the files column a migration is written with NNN where its number will be. A file marked NEW does not exist today and is made by its row. A file whose name starts with policy_group and has no mark is made by an earlier row. Every other file with no mark exists today and was read for section 1, save the three SDK places of row 10 and the place of row 16, which the row's task finds.

Each test fails before its row and passes after it: what it reads does not exist before, or answers as today.

The split is one row for one pull request. The order is the `needs` column. Row 1 needs no other row and waits on no question, so it is free to start. Rows 1 to 5 add no route: an administrator cannot reach a group until row 6, and until then nothing changes for an organisation with no group. A row that turns out too large for one pull request is split by its row's task, which says so.

## 7. Open questions

Each has who can answer it, and a recommendation.

1. **Is an organisation made after the first given the default policies?** The code records this as not decided (T17). Who: the project lead. Recommended: yes, in the transaction that makes the organisation, so that "never no policy" holds for every policy type and not for capability violations alone.
2. **May a rule read a person's groups at all, and is 30 days the right time?** Who: the project lead decides whether the server can do it. In each organisation that runs the server, whoever answers there for the protection of personal data decides whether it is turned on. Recommended: build it last, off by default, as section 2.5 says.
3. **One group for an agent, or several?** Who: the maintainers. Recommended: one. With several, an agent's answer needs an order among groups as well as among rules.
4. **Should a group also hold a ceiling of capabilities,** so that a capability outside it is dropped at registration as an enrolment rule drops one today (T30)? Who: the maintainers. Recommended: not in these rows. It narrows, so it fits the model, and it can be added as a row of its own.
5. **Which kinds of policy may a preset be?** The six types for agents are in rows 3 and 14. The four types for tool servers (T4), the policies for one agent and one capability (T11) and the policies for calls between agents (T12) are other kinds, and no evaluator of theirs was read for this note. Who: the maintainers who own those kinds. Recommended: the six types for agents first.
6. **What should a scope text that the function does not know mean?** Today it means every agent (T6), and one command writes such a text (T18). Who: the maintainers, as a security decision. This design does not wait on it, because presets are kept apart.
7. **Is the set of stated roles closed?** Who: the project lead. Recommended: no list of roles. The values are the ones the administrator's rules name. A role no rule names is kept as stated and places nobody.
8. **Who may move an agent to a group with fewer presets?** Who: the project lead. Recommended: one administrator, with a reason, as section 3.4 says. A second administrator's consent can be added later for organisations that ask for it.
9. **Open server or another build?** Who: the project lead. Recommended: groups, rules, the default group and the record belong in the open server. What another build adds comes through the extension points of [extension-points.md](extension-points.md).
10. **Does the answer of the trust page name an agent's group?** Who: the maintainers of [trust.md](trust.md). Recommended: the group is shown beside the answer and counts as no evidence, as section 4.1 says.

## 8. Where each statement was read

Every statement of this page about what the code does today is one of T1 to T38. Each was read at commit `31f245451bc177f78aba46f63eb53e0891b6f66f`, at the file and the lines below. The problem, section 1.6 and sections 2 to 7 speak of today's code by these numbers and add no statement of their own. One sentence of section 1.1 reports a search that found no line, so it has none here.

| no. | the statement, in short | file | lines |
| --- | --- | --- | --- |
| T1 | Security policies are rows of one table, each of one organisation. | `apps/backend/migrations/009_create_security_policies_table.sql` | 5-20 |
| T2 | A policy's name is unique in its organisation. | `apps/backend/migrations/009_create_security_policies_table.sql` | 30 |
| T3 | The scope column holds `all` by default, and its comment names three forms. | `apps/backend/migrations/009_create_security_policies_table.sql` | 14, 38 |
| T4 | Ten policy types: six for agents, four for tool servers. | `apps/backend/internal/domain/security_policy.go` | 17-30 |
| T5 | Three enforcement actions. | `apps/backend/internal/domain/security_policy.go` | 35-39 |
| T6 | One function reads the scope text. A text it does not know applies to every agent. | `apps/backend/internal/application/security_policy_service.go` | 171-200 |
| T7 | A capability violation reads the organisation's enabled policies of that type, the highest priority first. | `apps/backend/internal/application/security_policy_service.go` | 130, 142-163 |
| T7 | The same: the query and its order. | `apps/backend/internal/infrastructure/repository/security_policy_repository.go` | 204-209 |
| T8 | With no policy, or none that applies, the answer is block and alert. | `apps/backend/internal/application/security_policy_service.go` | 135-139, 165-167 |
| T9 | The policy routes are in the admin group, which needs the administrator role. | `apps/backend/cmd/server/main.go` | 2276-2278, 2335-2340 |
| T10 | The create handler writes no audit entry. | `apps/backend/internal/interfaces/http/handlers/security_policy_handler.go` | 92-130 |
| T10 | The same: the service hands the row to the repository. | `apps/backend/internal/application/security_policy_service.go` | 284-286 |
| T11 | A second kind of policy, for one agent and one capability. | `apps/backend/migrations/078_create_fga_policies.sql` | 5-8, 38 |
| T12 | A third kind, for calls between agents. | `apps/backend/migrations/066_create_a2a_tables.sql` | 302-313 |
| T13 | The default list holds twelve policies. | `apps/backend/internal/infrastructure/seed/default_policies.go` | 44-165 |
| T14 | Each is inserted with the scope `all`, and an existing name is left. | `apps/backend/internal/infrastructure/seed/default_policies.go` | 170-176 |
| T15 | The server's start that makes the administrator adds the list. | `apps/backend/cmd/server/auto_init.go` | 92-93 |
| T15 | The default run of the bootstrap command adds the list. | `apps/backend/cmd/bootstrap/main.go` | 551-553 |
| T16 | The comment on the list: on a fresh database the migrations insert nothing. | `apps/backend/internal/infrastructure/seed/default_policies.go` | 28-38 |
| T17 | A method that gives an organisation three default policies. | `apps/backend/internal/application/security_policy_service.go` | 203-270 |
| T17 | The method has no caller, and the decision is recorded as open. | `apps/backend/internal/application/uncalled_service_methods.tsv` | 86 |
| T18 | A separate command adds policies from a list of its own, with the scope text `all_agents`. | `apps/backend/cmd/backfill_policies/main.go` | 13, 122 |
| T19 | What a registration request states. | `apps/backend/internal/application/agent_service.go` | 339-360 |
| T20 | The handler takes the organisation and the user from the caller's sign-in. | `apps/backend/internal/interfaces/http/handlers/agent_handler.go` | 391, 426 |
| T20 | The route takes a member's sign-in or an API key. | `apps/backend/cmd/server/main.go` | 2161 |
| T21 | The request of the public registration route, and where its handler takes the organisation from. | `apps/backend/internal/interfaces/http/handlers/public_agent_handler.go` | 44-54, 125-126 |
| T21 | The public registration route. | `apps/backend/cmd/server/main.go` | 2021 |
| T22 | The type of an agent is one of a list of constants. | `apps/backend/internal/domain/agent.go` | 13-49 |
| T23 | The declared purpose is never an input to authorization. | `apps/backend/internal/application/agent_service.go` | 353-356 |
| T24 | A new agent starts pending and records who made it. | `apps/backend/internal/application/agent_service.go` | 517-522 |
| T25 | The registration writes the agent and its first capabilities in one recorded change. | `apps/backend/internal/application/agent_service.go` | 730-746 |
| T25 | The set of triggers is closed, and the registration baseline is an expansion. | `apps/backend/internal/record/transition/transition.go` | 93, 98, 131 |
| T26 | Tags named at registration are put on the agent, and an unknown name makes a tag. | `apps/backend/internal/application/agent_service.go` | 555, 845-853 |
| T27 | What a workload states when it enrols. | `apps/backend/internal/application/workload_enrollment_service.go` | 91-99 |
| T27 | The enrolment route. | `apps/backend/cmd/server/main.go` | 2011 |
| T28 | What an enrolment rule names. | `apps/backend/internal/domain/workload_enrollment_rule.go` | 64-86 |
| T28 | The table of enrolment rules. | `apps/backend/migrations/143_workload_enrollment_rules.sql` | 21-37 |
| T28 | An administrator lists, creates, disables and deletes the rules. | `apps/backend/cmd/server/main.go` | 2313-2316 |
| T29 | What a verified token gives, and how a claim is read. | `apps/backend/internal/infrastructure/oauth/workload_token.go` | 65-76, 81-84 |
| T30 | A first enrolment is granted what the rule lists of what it asks. | `apps/backend/internal/application/workload_enrollment_service.go` | 389-397 |
| T31 | The enrolled agent's organisation, owner and kept record. | `apps/backend/internal/application/workload_enrollment_service.go` | 400-409 |
| T32 | The audit entry of an enrolment, and the bound of 255 bytes. | `apps/backend/internal/application/workload_enrollment_service.go` | 431-441, 68-70 |
| T33 | The sign-in through an identity provider reads the email and gives a configured role. | `apps/backend/internal/application/oidc_sign_in_service.go` | 561-563, 661-666 |
| T34 | Four user roles. | `apps/backend/internal/domain/user.go` | 14-17 |
| T35 | The table of tags and the table that links agents to tags. | `apps/backend/migrations/021_create_tags_tables.sql` | 6-17, 20-25 |
| T35 | Five categories of tag. | `apps/backend/internal/domain/tag.go` | 13-19 |
| T36 | A member makes a tag and tags an agent, and a manager deletes a tag. | `apps/backend/cmd/server/main.go` | 2542, 2546, 2550-2551 |
| T37 | A list of agents is narrowed by status and by type. | `apps/backend/internal/domain/agent.go` | 129-132 |
| T38 | What an audit entry holds. | `apps/backend/internal/domain/audit_log.go` | 103-114 |
