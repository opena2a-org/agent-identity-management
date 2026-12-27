# Extension points of the backend and the web application: Design Note

**Status:** Draft for the maintainers' decision. Nothing in this note is built.
**Date:** 2026-12-10
**Audience:** the maintainers, and whoever builds a row of the table at the end.

---

## 1. The problem

Today the only way to add behaviour to the backend or the web application is an edited copy of the source. A copy falls behind. Every change here has to be merged into it by hand, and nothing here tests that the copy still works.

This note proposes nine named points where a build outside this repository adds behaviour without copying or editing a file here. Each point has a default that changes nothing, a neutral sample and a test. `internal/` stays private. The last section is the plan: a table with one row for each pull request, each with its files and its own test, so a row is built and judged alone.

Every statement about the present tree cites the file and line it was checked against, at commit `98d8f3514bf8`. The shapes are proposals. The row that builds a point may change a name, and says so.

What the tree holds today:

- **No public Go package and no shared web package.** There is no `apps/backend/ext` folder and no `packages/` folder. The root workspace already names `packages/*` (`package.json:8`). The backend's module is rooted at `apps/backend` (`apps/backend/go.mod:1`).
- **The server is `package main`** (`apps/backend/cmd/server/main.go:1`), which another module cannot import. It has one wiring function (`main.go:59`), global middleware that ends at `main.go:288`, and one mount of the API routes (`main.go:352`, defined at `main.go:1855`). It uses the web framework's types (`main.go:18`).
- **Readiness** has four fixed checks (`apps/backend/cmd/server/health_ready.go:183`, mounted at `main.go:313`). Its contract takes a dependency of any name (`apps/backend/contracts/health-ready.schema.json:51`, `:53`). A test holds the body to the contract (`apps/backend/cmd/server/aim07_health_ready_test.go:229`).
- **Configuration** has one loader and one validation (`apps/backend/internal/config/config.go:399`, `:661`). The server reads the environment only through it (`apps/backend/cmd/server/environment_census_test.go:76`).
- **Jobs** are started by functions that return their stop (`main.go:3036`).
- **Events.** Nothing subscribes in process. One function raises a webhook event (`apps/backend/internal/application/webhook_service.go:529`), of a closed list of kinds (`apps/backend/internal/domain/webhook.go:18`).
- **Sign-in** uses concrete provider types (`apps/backend/internal/infrastructure/oauth/oidc_provider.go:60`), a closed list of provider names (`apps/backend/internal/domain/oauth.go:13`) and one registration service (`apps/backend/internal/application/registration_service.go:63`).
- **Records.** An agent is made on one path (`apps/backend/internal/application/agent_service.go:366`). The highest migration is 145 (`apps/backend/migrations/145_agent_revoked_at.sql:1`). A lint checks tenant scoping (`.github/workflows/ci.yml:92`).
- **Web.** There is one package (`apps/web/package.json:2`). The dashboard layout renders no slot (`apps/web/app/dashboard/layout.tsx:18`, `:62`). The root layout has a test beside it (`apps/web/app/layout.test.tsx:40`).
- **Guards that stay.** `migrate create` takes the highest number plus one (`apps/backend/cmd/migrate/main.go:468`). Tests pin the route gates (`apps/backend/cmd/server/routes_gate_test.go:31`).

## 2. The promise

- **A default that changes nothing.** With no extension, every point does what the tree does today: the same routes, the same readiness body, the same queries, the same markup. Each row's test says so in its own words.
- **Two public trees.** `apps/backend/ext/...` and `packages/web-core` are public. Everything else stays private.
- **Breaking changes wait.** A breaking change to a point is named in the changelog and waits for a major version. A change that leaves every existing extension compiling and behaving as before may land in any version.
- **An extension is trusted code.** A build links it in. A point limits what an extension is handed. It does not confine code that runs in the same process or the same page. Under "Cannot", each point lists what its shape refuses, and says where a limit is a rule and not a check.

## 3. The nine points

In this proposal an extension is a Go value with a name. It takes part in a point by implementing that point's small interface, which the point's package declares. The server keeps one list of extensions (`apps/backend/cmd/server/extensions.go`, new in row 2). The list is empty in this repository. At each hook the server asks every extension in the list, in order, whether it implements the point. An extension that implements nothing adds nothing.

A name is lower-case letters, digits and hyphens. Two extensions with one name are refused at startup. "Refused at startup" means the same everywhere below: the server names the extension and the reason, and does not start.

The web point has the same form in TypeScript (section 3.9).

### 3.1 E1: routes and middleware (row 11)

- **For.** An extension serves routes of its own and runs middleware of its own.
- **Shape.**

```go
package server // apps/backend/ext/server

// Extension is what the entry is handed. Name is its only required method.
type Extension interface {
	Name() string
}

// Router mounts a handler at a method and a path under the extension's prefix.
type Router interface {
	Handle(method, path string, h http.Handler)
}

// Routes is implemented by an extension that serves routes or adds middleware.
type Routes interface {
	Prefix() string                                // for example "/ext/sample"
	Mount(r Router, c core.Core)
	Middleware() []func(http.Handler) http.Handler // may be empty
}
```

- **Default.** No extension, no route and no middleware. The route table is the one before.
- **Cannot.**
  - Take the web framework's type. The router is this tree's own small interface, so a framework feature the interface leaves out is not offered.
  - Mount outside its prefix.
  - Serve, replace or wrap a path the server serves. A clash is refused at startup, so the pinned route gates (`routes_gate_test.go:31`) cannot be loosened from outside.
  - Run before the server's own global middleware (`main.go:276` to `main.go:288`), or remove one of them.
  - Ask the server who the caller is. The first shape hands a route no session check (section 8, question 7).
- **Hook.** Middleware goes after the last global middleware (`main.go:288`) and before the first route (`main.go:291`). Routes go after the API routes are mounted (`main.go:352`), so the clash check reads the finished route table. A handler is a `net/http` handler, adapted to the web framework (`apps/backend/go.mod:19`) at the hook. The hook in `extensions.go` names no type of `ext/server`: it takes a prefix, a function that is handed `Handle` and the facade, and the middleware list. Section 5 says why.
- **Sample.** `apps/backend/ext/sample/routes.go`: one extra route that answers a fixed line.
- **Test.** The sample route answers. A path the server serves is refused at startup. With no extension the route table is the one before.

### 3.2 E2: sign-in (rows 9 and 10)

- **For.** A person signs in through a provider the tree does not ship (part one). A policy decides what happens to a registration (part two).
- **Shape.**

```go
package signin // apps/backend/ext/signin

// Identity is what a provider vouches for.
type Identity struct {
	Provider      string // the provider's id
	Subject       string // the provider's own stable id for the person
	Email         string
	EmailVerified bool
	Name          string
}

// Provider begins a sign-in and completes it to an identity.
type Provider interface {
	ID() string
	Begin(ctx context.Context, returnTo string) (redirectURL, state string, err error)
	Complete(ctx context.Context, state string, answer url.Values) (Identity, error)
}

// Providers is implemented by an extension that brings providers.
type Providers interface {
	SignInProviders() []Provider
}

// Decision is a policy's answer for one registration.
type Decision int

const (
	Hold   Decision = iota // an administrator decides, as today
	Allow                  // approved at once
	Refuse                 // no request is stored
)

// Registration is what a policy is asked about.
type Registration struct {
	Email    string
	Provider string // "" for a registration with a password
}

// Policy is implemented by an extension that decides registrations.
type Policy interface {
	DecideRegistration(ctx context.Context, r Registration) (Decision, error)
}
```

- **What an identity holds.** Five fields: the provider's id, the provider's own id for the person, an email address, whether the provider verified that address, and a display name. The last four are what the OIDC sign-in reads from a provider today (`oidc_provider.go:256`). An identity holds no role, no organisation, no token and no password. The server decides those as it does today. It refuses an identity whose address is empty or not verified, as the OIDC path does (`apps/backend/internal/application/oidc_sign_in_service.go:562`).
- **Default.** With no provider the sign-in routes are the ones before (`main.go:2007`, `:2008`). With no policy the registration service decides as today: every request is held for an administrator, whatever its address (`registration_service.go:117`), and an approved request makes a viewer. An address on `AIM_PLATFORM_ADMINS` is the one exception, with or without a policy: nothing is stored for it and no approval or policy makes its account, which comes only from the start seed (`ADMIN_EMAIL` and `ADMIN_PASSWORD`) or from `aim-bootstrap`.
- **Cannot.**
  - A provider cannot name a role or an organisation, or mint a session.
  - A provider cannot use the id of a built-in provider (`oauth.go:13` to `:16`). That is refused at startup.
  - A policy cannot choose a role or see a password.
  - A policy that returns an error, or an answer outside the three, holds. `Hold` is the zero value.
- **Hook.** Part one: a login route and a callback route for each provider, beside the OIDC pair in the rate-limited group (`main.go:1997`, `:1998`), mounted only when a provider exists. The provider is wired where the OIDC sign-in service is (`main.go:1215`). Part two: the line before a request is stored, where every request is held today (`registration_service.go:117`).
- **Sample.** `apps/backend/ext/sample/signin.go`: a provider that completes to one fixed test identity and no other. `apps/backend/ext/sample/policy.go`: a policy that holds one fixed address and allows the rest.
- **Test.** Row 9: the sample signs in one fixed test identity, no other; a built-in provider's id is refused at startup; with no extension the sign-in routes are the ones before. Row 10: the sample holds one address for approval and allows the rest; with no policy the registration tests pass unedited.

### 3.3 E3: limits (row 6)

- **For.** An extension is asked before a record is made, and may refuse it.
- **Shape.**

```go
package limits // apps/backend/ext/limits

// Request names one record about to be made.
type Request struct {
	Kind           string // "agent" is the one kind asked about at first
	OrganizationID uuid.UUID
}

// Limiter is implemented by an extension that limits what is made.
// A nil error allows. An error made by Refuse refuses, and the caller is shown its reason.
type Limiter interface {
	Allow(ctx context.Context, r Request) error
}

// Refuse makes the error that refuses.
func Refuse(reason string) error
```

- **Default.** With no limiter nothing is asked and the record is made. The create path's tests pass unedited.
- **Cannot.**
  - Change the record or read the request's body.
  - Be asked about anything but an agent in the first version. Every other kind of record is missed.
  - Be read as allowing when it fails. An error that `Refuse` did not make fails the create and is logged.
  - Make a hard cap by itself. It is asked before the insert and outside any transaction, so two creates at the same moment can both pass.
- **Hook.** In `CreateAgent` (`agent_service.go:366`), at the insert (`agent_service.go:524`), so a call that writes no row asks nothing. The service takes the limiter through a setter, as it takes its other optional parts (`agent_service.go:99`), where the service is built (`main.go:981`).
- **Sample.** `apps/backend/ext/sample/limits.go`: allows an organisation's first two agents and refuses the third, counting in memory.
- **Test.** The sample refuses an organisation's third agent. With the default the create path's tests pass unedited.

### 3.4 E4: attached data (row 7)

- **For.** An extension keeps a value of its own beside a record, with no column in the record's table.
- **Shape.**

```go
package attach // apps/backend/ext/attach

// Key names one value.
type Key struct {
	OrganizationID uuid.UUID
	Kind           string // the kind of record, for example "agent"
	RecordID       uuid.UUID
	Namespace      string // the extension's name
}

// Store reads and writes values by key.
type Store interface {
	Put(ctx context.Context, k Key, value json.RawMessage) error
	Get(ctx context.Context, k Key) (value json.RawMessage, found bool, err error)
	Delete(ctx context.Context, k Key) error
}
```

- **Default.** With no extension the table stays empty and no existing query changes.
- **Cannot.**
  - Add a column or a constraint to a table of this repository.
  - Be read by a query of the server.
  - Read across organisations. The organisation id is part of the key and of every statement.
  - Keep two extensions apart by force. The namespace is the extension's name by rule; the store does not check who calls.
- **Hook.** One new table (`apps/backend/migrations/146_extension_attachments.sql`) and one new repository (`apps/backend/internal/infrastructure/repository/attachment_repository.go`). The table's columns are `organization_id`, `record_kind`, `record_id`, `namespace`, a JSON `value` and two timestamps. The first four are its key. 146 is the next number at this commit (`145_agent_revoked_at.sql:1`). The row takes the number `migrate create` gives on the day it is built (`apps/backend/cmd/migrate/main.go:468`).
- **Sample.** `apps/backend/ext/sample/attach_test.go`: puts a counter beside an agent and reads it back.
- **Test.** A value put is the value got. One organisation never reads another's. With no extension the table stays empty and no existing query changes.
- **Waits.** On question 1 of section 8.

### 3.5 E5: jobs (row 5)

- **For.** An extension runs work of its own on an interval.
- **Shape.**

```go
package jobs // apps/backend/ext/jobs

// Job is one piece of work run every Interval.
type Job struct {
	Name     string
	Interval time.Duration
	Run      func(ctx context.Context) error // one tick
}

// Provider is implemented by an extension that has jobs.
type Provider interface {
	Jobs(c core.Core) []Job
}
```

- **Default.** With no extension no goroutine is started.
- **Cannot.**
  - Run two ticks of one job at once. A tick that outlasts the interval delays the next.
  - Outlive shutdown. The stop cancels the tick's context and waits for the tick, as the stop of the server's own jobs does (`main.go:3036`). It waits up to a bound, so a tick that ignores its context cannot hold shutdown.
  - Stop the server by failing. An error or a panic in a tick is logged and the next tick runs.
  - Run more often than once a second. A shorter interval is refused at startup.
- **Hook.** After the server's own jobs are started (`main.go:363` to `main.go:439`), in the same form: a start that returns its stop, and a deferred stop (`main.go:402`, `:403`).
- **Sample.** `apps/backend/ext/sample/jobs.go`: a counter of ticks.
- **Test.** The sample job counts its ticks and stops when told. With no extension no goroutine is started.

### 3.6 E6: readiness (row 2)

- **For.** A named check of an extension is shown in the readiness body.
- **Shape.**

```go
package health // apps/backend/ext/health

// Check is one named readiness check.
type Check struct {
	Name  string                          // the key in the body's dependencies
	Probe func(ctx context.Context) error // a nil error reads as ok
}

// Checker is implemented by an extension that has readiness checks.
type Checker interface {
	ReadinessChecks() []Check
}
```

- **Default.** With no extension the body is the one before, with the four dependencies it has today (`health_ready.go:192`).
- **Never required.** An extension's check is never required. Its entry always says `required: false`. When it fails, the body says `degraded`. `ready` and the status code stay what the database check alone decides (`health_ready.go:234`). An extension cannot take a deployment out of rotation.
- **Cannot.**
  - Use a name the server uses (`database`, `redis`, `revocationState`, `issuerRevocationList`) or one another extension uses. That is refused at startup.
  - Put text of its own in the body. The route is served without authentication (`health_ready.go:179`), so a failed check reports one of the two fixed reasons (`health_ready.go:74`, `:75`) and its error goes to the log.
  - Hold the probe. Each check runs under the bounded runner (`health_ready.go:102`) inside the handler's deadline (`health_ready.go:59`).
  - Change the contract. The schema already admits a dependency of any name (`health-ready.schema.json:53`) and stays byte for byte the same, as its pinned hash requires (`aim07_health_ready_test.go:36`).
- **Hook.** The handler's constructor (`health_ready.go:183`) takes the extensions' checks after its fixed ones. The call at `main.go:313` passes the list's.
- **Sample.** `apps/backend/ext/sample/health.go`: a check named `sample` that is always ok.
- **Test.** With the sample the body holds its dependency and keeps the contract. With no extension the body is the one before. No package under `ext` but the entry imports one under `internal`.

### 3.7 E7: configuration (row 4)

- **For.** An extension reads settings of its own the way the server reads its own.
- **Shape.**

```go
package config // apps/backend/ext/config

// Reader reads the variables under one prefix. A name is the variable's whole
// name, such as "SAMPLE_BATCH_SIZE". An empty value reads as unset.
type Reader interface {
	String(name, fallback string) string
	Int(name string, fallback int) int
	Duration(name string, fallback time.Duration) time.Duration
}

// Section is implemented by an extension that has configuration.
type Section interface {
	ConfigPrefix() string      // for example "SAMPLE_"
	LoadConfig(r Reader) error // called once, before anything starts
}

// Invalid is the error LoadConfig returns for a variable whose value it
// refuses; the startup line then names the variable.
func Invalid(key, reason string) error
```

- **Default.** With no section the configuration loads as before. The table that pins every variable the server reads is unchanged (`apps/backend/internal/config/environment_table_test.go:15`).
- **Cannot.**
  - Read a name outside its prefix through the reader. The reader refuses it: the read gives its fallback, the environment is not asked, and startup stops on a line that names the section and the name.
  - Take a prefix whose first word, the text before its first underscore, begins a variable the server reads. The words are a list in `internal/config`. For the server's own variables a test that reads the server's source holds the list complete, so a name the server builds at run time is covered by its word. The list also holds the words of the variables that the libraries the server is built with read themselves, such as `IDENTITY_`, `IMDS_` and `MSI_` of the Azure sign-in; those are kept by hand, at the versions `apps/backend/go.mod` pins. That is refused at startup, and the line names the extension and the server.
  - Take a prefix another section took, or one that lies under another section's or holds it. That is refused at startup, and the line names both extensions. Every prefix is checked before any section loads.
  - Start with a bad value. An error from `LoadConfig` stops startup on one line that names the extension, the section and, for an error made with `Invalid`, the variable, beside the server's own validation (`config.go:661`). A number or a duration that does not parse stops startup the same way; here a section differs from the server's own variables, where such a value gives the default.
  - Keep the reader. It reads nothing once `LoadConfig` has returned.
  - Be stopped from reading the environment itself. That is a rule, not a check: a section that does so loses the loader's one rule for empty and unset values (`config.go:391`).
- **Hook.** The loader's one reader of the environment (`config.go:746`). `internal/config` gains one exported function that returns a reader bound to a prefix. The server calls each section after its own load (`main.go:81`), so the server's package still reads no variable itself (`environment_census_test.go:76`).
- **Sample.** `apps/backend/ext/sample/config.go`: one number read under `SAMPLE_`, `SAMPLE_BATCH_SIZE`, from 1 to 100.
- **Test.** The sample section reads its own prefix. A section that fails stops startup, by name. With no section the configuration loads as before.

### 3.8 E8: events (row 8)

- **For.** A function of an extension is called when something happens to a record.
- **Shape.**

```go
package events // apps/backend/ext/events

// Kind is one of the webhook kinds, for example "agent.created".
type Kind string

// Event is one thing that happened, told after its write.
type Event struct {
	Kind           Kind
	OrganizationID uuid.UUID
	At             time.Time
	Data           map[string]any // a copy of what the webhook payload carries
}

// Subscription names a kind and the function called for it.
type Subscription struct {
	Kind   Kind
	Handle func(ctx context.Context, e Event) error
}

// Subscriber is implemented by an extension that listens.
type Subscriber interface {
	Subscriptions(c core.Core) []Subscription
}
```

- **Default.** With no subscriber the function that raises a webhook event does what it does today, and the webhook tests pass unedited.
- **Cannot refuse the write.** The function is called after the write. It is called from the one function that raises a webhook event (`webhook_service.go:529`). For an agent, that call (`agent_service.go:629`) comes after the insert (`agent_service.go:524`). Nothing the function returns reaches the code that wrote. Its error is logged. It fails no request, undoes no write and stops no webhook.
- **Cannot.**
  - Hear a write that raises no webhook event, or a kind outside the webhook list (`webhook.go:18`, listed in full at `webhook.go:41`). Both are missed.
  - Subscribe to a kind that is not in the list. That is refused at startup.
  - Slow a request. A subscriber is called off the request's goroutine, in order, through a bounded queue. When the queue is full the event is dropped and the drop is logged.
  - Change what a webhook sends. It is handed a copy.
  - Count on delivery. An event is told at most once, in this process only, and is lost if the process stops first.
- **Hook.** At the top of `TriggerEvent`, before it reads the organisation's webhooks (`webhook_service.go:531`), so an organisation with no webhook (`webhook_service.go:551`) is still heard.
- **Sample.** `apps/backend/ext/sample/events.go`: counts `agent.created`.
- **Test.** The sample hears one agent made, once. Its error fails no request and stops no webhook. With no subscriber the webhook tests pass unedited.

### 3.9 W1: web slots (rows 15 and 16)

- **For.** An extension shows a component of its own in a named place of the dashboard.
- **Shape.**

```ts
// packages/web-core/src/extension.ts
import type { ComponentType } from "react";

/** The places the dashboard layout offers. */
export type SlotName = "dashboard.before-content" | "dashboard.after-content";

/** What a slot's component is given. */
export interface SlotProps {
  /** The signed-in user's role as the layout knows it; undefined until it is known. */
  role?: "admin" | "manager" | "member" | "viewer";
}

export interface WebExtension {
  /** Lower-case letters, digits and hyphens. Unique in the list. */
  name: string;
  slots?: Partial<Record<SlotName, ComponentType<SlotProps>>>;
}

/** The list the application renders from. It is empty in this repository. */
export const extensions: readonly WebExtension[] = [];
```

```tsx
// packages/web-core/src/slot.tsx
export function Slot(props: {
  name: SlotName;
  extensions: readonly WebExtension[];
  slotProps?: SlotProps;
}): React.ReactElement | null;
```

- **Default.** With an empty list `Slot` returns `null`, which adds no node. The layout's markup is the one before.
- **Cannot.**
  - Replace or wrap the header, the navigation, the route gate (`layout.tsx:49`) or a page.
  - Add a page or a route.
  - Fill a place the layout does not name. `SlotName` is a closed list of two.
  - Be kept from what the page can read. A slot's component runs in the page like any component of the application. The type hands it the role (`apps/web/lib/permissions.ts:8`) and nothing else, and that is a rule, not a check.
- **Hook.** Two places in the content column of the dashboard layout (`layout.tsx:59`). `dashboard.before-content` sits between the hub tabs (`layout.tsx:61`) and `main` (`layout.tsx:62`). `dashboard.after-content` sits between `main` and the end of the column (`layout.tsx:63`).
- **Sample.** A component inside the two test files that renders one fixed line.
- **Test.** Row 15: the sample satisfies the type; the slot renders nothing for no extension and the sample's component for one; the web application's build is the one before. Row 16: with no extension the rendered layout is the markup before; with the sample both slots show its component. Row 16's test renders the layout to markup as the root layout's test does (`apps/web/app/layout.test.tsx:18`).
- **Two lock files.** The web application is installed from two lock files. The root one holds its entry (`package-lock.json:25`) and is what the frontend job installs from (`.github/workflows/ci.yml:556`, `:559`). `apps/web/package-lock.json` is what the image installs from (`infrastructure/docker/Dockerfile.frontend:25`, `:32`). So row 16, which changes `apps/web/package.json`, changes both.

## 4. The facade `ext/core`

The facade is what an extension is handed. Row 3 builds it. Jobs, events and routes use it (rows 5, 8 and 11).

```go
package core // apps/backend/ext/core

// Core is what an extension is handed.
type Core interface {
	Logger() *slog.Logger
	DB() Queries
	Agent(ctx context.Context, organizationID, agentID uuid.UUID) (Agent, error)
}

// Queries runs statements on the extension's own tables.
type Queries interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Agent is the public read of one agent.
type Agent struct {
	ID             uuid.UUID
	OrganizationID uuid.UUID
	Name           string
	DisplayName    string
	AgentType      string
	Status         string
	CreatedAt      time.Time
}

// ErrNotFound answers for a record that is missing or belongs to another organisation.
var ErrNotFound = errors.New("core: not found")
```

- **A logger.** It writes where the server's log goes, with the extension's name on every line.
- **A handle for queries on its own tables.** It has the three `database/sql` methods above and nothing else: no transaction of the server's, no pool setting, no close. "Its own tables" is a rule the handle does not check (section 8, question 6).
- **Typed reads of a few records.** `Agent` is the first. A read takes the organisation id and the record id. It gives one answer, `ErrNotFound`, for a record that is missing and for one of another organisation, so a read cannot be used to probe. A later read is added the same way: a small struct declared in `ext/core`.
- **Never an internal type.** No exported name of `ext/core` has a type from `internal/` in it. The row's test reads every exported declaration.
- **Nothing without an extension.** With an empty list the facade is not built and adds no query. It is built in `extensions.go` from the request pool (`main.go:547`) and the repositories the server already holds.

## 5. The entry and its open question

Rows 2 to 11 build every hook inside the server's package, on a list that is empty here. Only rows 12 to 14 need the server to be callable from another module. Today it is not: its files are `package main` (`main.go:1`).

The entry is one function in `apps/backend/ext/server/run.go`:

```go
// Run starts the server with the given extensions and returns when ctx is done or startup fails.
func Run(ctx context.Context, extensions ...Extension) error
```

Whichever way is chosen, the wiring function changes in three places. It runs from `main.go:59` to `main.go:496` and ends the process in 8 places; the entry returns an error instead. It waits for a signal (`main.go:450`); the entry waits for its context, and the small `main` that is left turns the signal into a cancel. It reads two subcommands from the command line (`main.go:70`, `:76`); they stay in `main`.

The open question is how the server's package becomes importable. There are two ways.

**Way A: the package clause is changed in place, and a small new main folder is added.**

- Changes: the package clause of all 135 Go files in `apps/backend/cmd/server` (23 that are not tests, 112 tests), one line each. A new folder holds a `package main` of a few lines.
- Breaks every command that builds or runs `cmd/server` as a program. There are 34 such lines outside the folder, among them the build in CI (`.github/workflows/ci.yml:831`). The image build is one more: its command spans lines and the count misses it (`infrastructure/docker/Dockerfile.backend:31`).
- Breaks the link stamps. The image build sets `main.buildVersion` and `main.buildCommit` (`Dockerfile.backend:30`). The variables are in the server's package (`health_ready.go:23`, `:32`, `:40`), which would no longer be `main`. The linker drops a stamp with no target, so the readiness body would lose its commit with no error. Two tests pin today's form (`aim07_health_ready_test.go:334`, `sdk/typescript/tests/dockerfile-backend-build-stamp.test.ts:156`).
- Keeps every path. No line that names a file under the folder changes.
- Leaves the server's package public by position. It is not under `internal/`, so another module could import it, and "everything else stays private" would hold for it by promise only.

**Way B: the files are moved, and `cmd/server` keeps a small `main.go`.**

- Changes: the folder's 136 tracked files move (135 Go files and one file of test data), for example to a folder under `internal/`. A new small `main.go` stays behind.
- Breaks every line that names a file under the folder. Outside the folder there are 182 such lines in 67 files (113 lines in 66 files with the changelog left out). 99 of the 182 name `main.go`, which would still be there but would hold none of the lines they point at.
- Breaks tests that read the folder by path. Inside the folder 54 lines in 40 files name it. Of the 104 files outside the folder that name it, 52 are tests, some in the SDKs' suites.
- Keeps every build command. It keeps the link stamps too, if the three variables stay in the small `main.go` and are handed to the entry.
- Makes the server's package private by the compiler's rule, if it moves under `internal/`. That is the one import the test of row 2 allows the entry.

The counts come from these commands, run at the repository's root. The ones that search outside the folder leave this page out, so they give the same numbers before and after it.

```sh
git ls-files apps/backend/cmd/server | wc -l                                    # 136
git ls-files 'apps/backend/cmd/server/*.go' | wc -l                             # 135
git ls-files 'apps/backend/cmd/server/*.go' | grep -c '_test\.go$'              # 112
git grep -l -E '^package main$' -- 'apps/backend/cmd/server/*.go' | wc -l       # 135
awk 'NR>=59 && NR<=496 && /log\.Fatal/' apps/backend/cmd/server/main.go | wc -l # 8
git grep -n -I 'cmd/server' -- apps/backend/cmd/server | wc -l                  # 54
git grep -l -I 'cmd/server' -- apps/backend/cmd/server | wc -l                  # 40

# Outside the folder, this page left out.
out() { git grep -I "$@" -- . ':!apps/backend/cmd/server' ':!docs/design/extension-points.md'; }
out -n -E 'go (build|run|install) .*cmd/server' | wc -l                         # 34
out -n -E 'cmd/server/[A-Za-z0-9_]+\.[a-z]+' | wc -l                            # 182
out -l -E 'cmd/server/[A-Za-z0-9_]+\.[a-z]+' | wc -l                            # 67
out -n -E 'cmd/server/[A-Za-z0-9_]+\.[a-z]+' | grep -v -c '^CHANGELOG\.md:'     # 113
out -l -E 'cmd/server/[A-Za-z0-9_]+\.[a-z]+' | grep -v -c '^CHANGELOG\.md$'     # 66
out -n -E 'cmd/server/main\.go' | wc -l                                         # 99
out -l 'cmd/server' | wc -l                                                     # 104
out -l 'cmd/server' | grep -c -E '_test\.go$|\.test\.tsx?$|/tests?/'            # 52
```

**One thing binds both ways.** Row 11 puts the route types in `ext/server`, and row 12 puts the entry in the same package. The entry imports the server's package. Go refuses a cycle of imports. So:

- The server's package can never import `ext/server`. That is why the E1 hook names no type of `ext/server`, and why every other point's types live in a package of their own that imports nothing of the server.
- After row 12, a test inside the server's package cannot import `ext/server` either, directly or through `ext/sample`. `apps/backend/ext/sample/routes.go` imports `ext/server` for `Router`. So from row 12 on, every test that rows 2 to 11 wrote inside the server's package with a sample would stop compiling, and row 12 would have to move them.
- A package of their own for the route types, as every other point has, removes both costs. Question 4 of section 8 asks for it.

## 6. Migration numbers

Migration numbers 200 to 299 are left for builds outside this repository. This repository numbers its own files up to 199 and then goes on at 300. Row 1 builds the guard: a test refuses a file numbered 200 to 299 in `apps/backend/migrations`, and `migrate create` goes from 199 to 300.

- Both runners record a migration by its full file name (`apps/backend/cmd/migrate/migration_numbers_test.go:14`), and the server's runner applies the files in the order of their names (`main.go:2795`, `:2816`). A number is written with three digits (`apps/backend/cmd/migrate/main.go:468`), so the order of names is the order of numbers up to 999.
- The highest number today is 145 (`145_agent_revoked_at.sql:1`), so 54 numbers are left before the gap.
- The reserve sits in the middle of the order. On a new database a file in the reserve is applied after 199 and before 300. A file in the reserve can rely on what the files up to 199 make. It cannot rely on what 300 and later make (section 8, question 10).
- A file in the reserve must not share a full name with a file of this repository. The numbers make that so.

## 7. Not in this plan

- **A check of compatibility between versions.** Nothing in the table proves that an extension built against one version works with the next. The promise of section 2 is kept by review and by the changelog until such a check exists.
- **Any feature built on a point.** The table builds the points, their samples and their tests. A sample is neutral: an extra route, a fixed test identity, a counter of ticks. No feature that would use a point is designed here.

## 8. Open questions for the maintainers

The first three are the `waits` cells of the table. A row with a question is not started before the question is answered.

1. **Row 7.** Does the table carry an organisation id and a place in the list of tenant-scoped tables, and is `extension_attachments` its name? The tree has no row security to put it under: no migration in this repository enables row-level security, and no policy reads the session variables (`apps/backend/internal/infrastructure/database/tenant_scope.go:17`). What the tenant tables have is an organisation column, scoping in each repository's own SQL (`tenant_scope.go:28`), and, for eleven of them, a place in a list that only the row security census reads (`tenant_scope.go:106`).
2. **Row 12.** Which way does the server become callable: the package clause changed in place, or the files moved? Section 5 gives what each breaks.
3. **Row 14.** Is the call that records listed migration names as applied part of this plan? It writes to the runner's record and runs nothing, for a database that already holds what those migrations make. No other row needs it.

The rest were found while writing this note.

4. **Rows 11 and 12.** Should the route types have a package of their own, so that `ext/server` holds the entry only? Section 5 gives the cost of one package for both. The answer changes the first path of row 11.
5. **Rows 7 and 10.** Neither row names a file of the server's package, and row 13 adds a test only. Which row hands an extension the attachment store, and reads an extension's registration policy at startup? And may a test file under `ext/` import `internal/`, as the test of row 7 needs to reach the repository?
6. **The facade's query handle.** Is it the request pool (`main.go:547`), with "its own tables" a rule kept by review? Or a second database role that can reach only the extension's tables?
7. **E1 and the caller.** Should the router offer the server's own session check, with a typed read of the caller in the facade? Without it a route of an extension cannot tell who calls.
8. **Row 16 and the image.** The web application's image copies `apps/web/` alone (`infrastructure/docker/Dockerfile.frontend:25`, `:35`). How does it get `packages/web-core`? If the image copies the package, row 16 also changes the image file and the paths filter that a lint holds to it (`.github/workflows/security.yml:64`, `scripts/lint-docker-paths-filter.sh:2`). And which job runs the tests of `packages/web-core`? The frontend job runs in `apps/web` (`.github/workflows/ci.yml:562`).
9. **The web hand-over.** The table has no row for how a build outside this repository hands its list to the web application. `extensions` is a constant in the package. Is that row wanted now, or after W1 is used once?
10. **The reserve's order.** Is it accepted that a file numbered 200 to 299 cannot rely on this repository's 300 and later (section 6)?
11. **Versions.** Which version does "a major version" count? The release workflow knows the tag `platform-v*` and one form for each SDK (`.github/workflows/release.yml:8` to `:11`). Go reads a nested module's versions from tags that begin with the module's folder, and the workflow has no such form for `apps/backend`.
12. **A policy's allow.** Which role does a registration get when a policy allows it? Today no registration is approved at once: every request is held for an administrator (`registration_service.go:117`), and an approval makes a viewer, never an administrator. A policy's allow does not reach an address on `AIM_PLATFORM_ADMINS`: its account comes only from the start seed or from `aim-bootstrap`.
13. **A limiter's refusal.** Which status answers a create that a limiter refuses?
14. **Attached data and deletion.** Is a value removed when its record is? The key holds a kind and an id, so the database cannot do it by a foreign key.

## Build order

| step | what | files | its test | needs | waits |
| --- | --- | --- | --- | --- | --- |
| 1 | Migration numbers 200 to 299 are reserved: a test refuses a file numbered there, create goes from 199 to 300. | apps/backend/cmd/migrate/migration_numbers_test.go, apps/backend/cmd/migrate/main.go, apps/backend/cmd/migrate/commands_test.go | A planted file numbered 200 is refused by name. Create after 199 writes 300. Create after today's highest writes the next number, as before. | | |
| 2 | The ext tree's rules, its first point, E6 readiness: an extension's named check is shown in the readiness body. | apps/backend/ext/doc.go (NEW), apps/backend/ext/architecture_test.go (NEW), apps/backend/ext/health/health.go (NEW), apps/backend/ext/sample/health.go (NEW), apps/backend/cmd/server/extensions.go (NEW), apps/backend/cmd/server/health_ready.go, apps/backend/cmd/server/main.go | With the sample the body holds its dependency, keeps the contract. With no extension the body is the one before. No package under ext but the entry imports one under internal. | | |
| 3 | The facade ext/core: a logger, a query handle and a typed read of an agent as a public struct. | apps/backend/ext/core/core.go (NEW), apps/backend/cmd/server/extensions.go | The read gives an agent of the caller's organisation, none of another. No exported type is an internal one. With no extension no query is added. | 2 | |
| 4 | E7 configuration: an extension's section loads through the configuration's reader, validates at startup. | apps/backend/ext/config/config.go (NEW), apps/backend/ext/sample/config.go (NEW), apps/backend/internal/config/config.go, apps/backend/cmd/server/main.go | The sample section reads its own prefix. A section that fails stops startup, by name. With no section the configuration loads as before. | 2 | |
| 5 | E5 jobs: an extension's job runs at its interval, stops at shutdown. | apps/backend/ext/jobs/jobs.go (NEW), apps/backend/ext/sample/jobs.go (NEW), apps/backend/cmd/server/extensions.go, apps/backend/cmd/server/main.go | The sample job counts its ticks, stops when told. With no extension no goroutine is started. | 2, 3 | |
| 6 | E3 limits: a limiter is asked before an agent is made; the default allows. | apps/backend/ext/limits/limits.go (NEW), apps/backend/ext/sample/limits.go (NEW), apps/backend/internal/application/agent_service.go, apps/backend/cmd/server/main.go | The sample refuses an organisation's third agent. With the default the create path's tests pass unedited. | 2 | |
| 7 | E4 attached data: one table, read and written by record kind, record id and namespace. | apps/backend/ext/attach/attach.go (NEW), apps/backend/ext/sample/attach_test.go (NEW), apps/backend/internal/infrastructure/repository/attachment_repository.go (NEW), apps/backend/migrations/146_extension_attachments.sql (NEW) | A value put is the value got. One organisation never reads another's. With no extension the table stays empty, no existing query changes. | 2 | Does the table carry an organisation id and a place in the list of tenant-scoped tables, and is this its name? |
| 8 | E8 events: a function subscribed to a kind is called after the write. | apps/backend/ext/events/events.go (NEW), apps/backend/ext/sample/events.go (NEW), apps/backend/internal/application/webhook_service.go, apps/backend/cmd/server/extensions.go | The sample hears one agent made, once. Its error fails no request, stops no webhook. With no subscriber the webhook tests pass unedited. | 2, 3 | |
| 9 | E2 sign-in, part one: a provider from an extension begins a sign-in, completes it to an identity. | apps/backend/ext/signin/signin.go (NEW), apps/backend/ext/sample/signin.go (NEW), apps/backend/cmd/server/extensions.go, apps/backend/cmd/server/main.go | The sample signs in one fixed test identity, no other. A built-in provider's id is refused at startup. With no extension the sign-in routes are the ones before. | 2 | |
| 10 | E2 sign-in, part two: a registration policy answers allow, hold or refuse. | apps/backend/ext/signin/policy.go (NEW), apps/backend/ext/sample/policy.go (NEW), apps/backend/internal/application/registration_service.go | The sample holds one address for approval, allows the rest. With no policy the registration tests pass unedited. | 9 | |
| 11 | E1 routes, middleware: an extension mounts routes under its own prefix, adds middleware after the server's own. | apps/backend/ext/server/extension.go (NEW), apps/backend/ext/sample/routes.go (NEW), apps/backend/cmd/server/extensions.go, apps/backend/cmd/server/main.go | The sample route answers. A path the server serves is refused at startup. With no extension the route table is the one before. | 2, 3 | |
| 12 | The entry: the server starts from a function another module can call, given a list of extensions. | apps/backend/ext/server/run.go (NEW), apps/backend/cmd/server/main.go | A caller outside the package starts the server through the entry, stops it by its context. With no extension the startup lines are the ones before. | 11 | Which way does the server become callable: package clause changed in place, or files moved? |
| 13 | Every sample runs together through the entry. | apps/backend/ext/sample/all_test.go (NEW) | One server started through the entry holds every sample, each statement true there. With no extension it answers as before. | 4, 5, 6, 7, 8, 10, 12 | |
| 14 | A call that records listed migration names of this repository as applied, running none, refusing a name this version does not ship. | apps/backend/ext/server/adopt.go (NEW), apps/backend/cmd/migrate/main.go | A listed name is recorded, not run. An unknown name is refused, nothing written. With no caller nothing changes: no command here makes the call. | 12 | Is this call part of this plan? |
| 15 | W1 web: the package packages/web-core, holding the extension type, the slot component. | package-lock.json, packages/web-core/package.json (NEW), packages/web-core/src/extension.ts (NEW), packages/web-core/src/slot.tsx (NEW), packages/web-core/src/slot.test.tsx (NEW) | The sample satisfies the type. The slot renders nothing for no extension, the sample's component for one. The web application's build is the one before. | | |
| 16 | W1 web: the dashboard layout renders two named slots. | package-lock.json, apps/web/app/dashboard/layout.tsx, apps/web/app/dashboard/layout.test.tsx (NEW), apps/web/package.json, apps/web/package-lock.json | With no extension the rendered layout is the markup before. With the sample both slots show its component. | 15 | |

In the files column a name without a folder lies in the folder of the path before it; a file at the root of the repository stands first in its cell.

The split is one row for one pull request, and one row for one point where a point has one hook. The guard stands alone in row 1, because it changes no point and nothing needs it. Row 2 carries the rules of the `ext` tree with the smallest point, so the rules land with something to hold. The facade stands alone in row 3. Sign-in, the entry and the web point take two or three rows each, because each has more than one hook: a provider and a policy (9, 10), the entry with its proof and its one extra call (12, 13, 14), a package and the layout (15, 16). Every hook is built in the server's package first, on a list that is empty here, so only rows 12 to 14 need the entry and the other rows can land in any order their `needs` allow. Rows 7, 12 and 14 wait on a question of section 8 and no other row does. A point that turns out too large for one pull request is split by its row's task, which says so.
