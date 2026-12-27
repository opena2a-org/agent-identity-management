package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	extconfig "github.com/opena2a-org/agent-identity-management/apps/backend/ext/config"
	"github.com/opena2a-org/agent-identity-management/apps/backend/ext/core"
	"github.com/opena2a-org/agent-identity-management/apps/backend/ext/events"
	"github.com/opena2a-org/agent-identity-management/apps/backend/ext/health"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/config"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
)

// extension is what the server asks of every extension: a name. The server's
// package declares the interface itself, since it can never import the
// entry's package, which imports this one.
//
// An extension takes part in a point by implementing that point's interface,
// which the point's package under ext declares. At each hook the server asks
// every extension of the list, in order, whether it implements the point. One
// that implements nothing adds nothing.
type extension interface {
	Name() string
}

// extensions is the list of this build's extensions. It is empty in this
// repository, so every point does what the server did before the point.
var extensions []extension

// extensionNamePattern is the form of an extension's name and of a name an
// extension gives: lower-case letters, digits and hyphens.
var extensionNamePattern = regexp.MustCompile(`^[a-z0-9-]+$`)

// extensionCheckNameMax is the longest name a readiness check may have.
const extensionCheckNameMax = 64

// healthReadyExtensionTimeout bounds each readiness check of an extension.
const healthReadyExtensionTimeout = 2 * time.Second

// serverReadinessNames are the dependencies the readiness body reports for
// the server itself. No check of an extension may take one.
var serverReadinessNames = map[string]bool{
	"database":             true,
	"redis":                true,
	"revocationState":      true,
	"issuerRevocationList": true,
}

// checkExtensions holds the rules of the list: every extension has a name of
// the form extensionNamePattern, and no two share one. The error names the
// extension, by its place in the list where it has no name to give.
func checkExtensions(list []extension) error {
	seen := make(map[string]bool, len(list))
	for i, ext := range list {
		if ext == nil {
			return fmt.Errorf("extension at place %d of the list is nil", i+1)
		}
		name := ext.Name()
		if name == "" {
			return fmt.Errorf("extension at place %d of the list has an empty name", i+1)
		}
		if !extensionNamePattern.MatchString(name) {
			return fmt.Errorf("extension %q: its name must be lower-case letters, digits and hyphens", name)
		}
		if seen[name] {
			return fmt.Errorf("extension %q: two extensions have this name", name)
		}
		seen[name] = true
	}
	return nil
}

// extensionCheck is one readiness check of an extension, as the readiness
// handler runs it.
type extensionCheck struct {
	extension string // the extension's name, for the log
	name      string // the key in the body's dependencies
	probe     func(context.Context) error
	// timeout bounds the probe; zero is healthReadyExtensionTimeout.
	timeout time.Duration
	// logf takes the lines about this check; nil is the server's log.
	logf func(format string, args ...any)
}

// readinessChecks returns the checks of every extension of list that
// implements health.Checker, in the list's order and each extension's own. It
// asks each extension once. It refuses, naming the extension and the check: a
// name the server uses, a name used twice, a name of another form or longer
// than extensionCheckNameMax, and a check with no probe.
func readinessChecks(list []extension) ([]extensionCheck, error) {
	var checks []extensionCheck
	owner := make(map[string]string)
	for _, ext := range list {
		checker, ok := ext.(health.Checker)
		if !ok {
			continue
		}
		for _, check := range checker.ReadinessChecks() {
			refuse := func(reason string) error {
				return fmt.Errorf("extension %q: readiness check %q: %s", ext.Name(), check.Name, reason)
			}
			switch {
			case serverReadinessNames[check.Name]:
				return nil, refuse("the server uses this name")
			case check.Name == "":
				return nil, refuse("the name is empty")
			case !extensionNamePattern.MatchString(check.Name):
				return nil, refuse("the name must be lower-case letters, digits and hyphens")
			case len(check.Name) > extensionCheckNameMax:
				return nil, refuse(fmt.Sprintf("the name is longer than %d characters", extensionCheckNameMax))
			case check.Probe == nil:
				return nil, refuse("the check has no probe")
			}
			if first, taken := owner[check.Name]; taken {
				return nil, refuse(fmt.Sprintf("extension %q already has a check of this name", first))
			}
			owner[check.Name] = ext.Name()
			checks = append(checks, extensionCheck{extension: ext.Name(), name: check.Name, probe: check.Probe})
		}
	}
	return checks, nil
}

// errExtensionCheckTimedOut is what the log holds for a probe that did not
// answer inside its bound.
var errExtensionCheckTimedOut = errors.New("the probe did not answer in time")

// run runs the probe under the bounded runner and returns the entry the body
// reports, with the error to log: nil when the check is ok. A probe that
// panics is recovered and reads as failed; the bounded runner calls the probe
// in a goroutine of its own, where a panic would end the process.
func (c extensionCheck) run(parent context.Context) (healthReadyDependency, error) {
	timeout := c.timeout
	if timeout <= 0 {
		timeout = healthReadyExtensionTimeout
	}
	failure := make(chan error, 1)
	status, latency, reason := runBoundedCheck(parent, timeout, func(ctx context.Context) (err error) {
		defer func() {
			if recovered := recover(); recovered != nil {
				err = fmt.Errorf("the probe panicked: %v", recovered)
			}
			if err != nil {
				failure <- err
			}
		}()
		return c.probe(ctx)
	})
	entry := healthReadyDependency{Status: status, Required: false, LatencyMs: &latency, Reason: reason}
	switch reason {
	case "":
		return entry, nil
	case reasonCheckFailed:
		// The probe sent its error before it returned it.
		return entry, <-failure
	default:
		return entry, errExtensionCheckTimedOut
	}
}

// extensionLogKey is the key under which every line of an extension's logger
// carries the extension's name.
const extensionLogKey = "extension"

// serverLogWriter writes where the standard log package writes at the time
// of each line: the server writes its own lines with that package.
type serverLogWriter struct{}

func (serverLogWriter) Write(line []byte) (int, error) {
	return log.Writer().Write(line)
}

// extensionLogHandler formats the lines of the extensions' loggers and
// writes them to logTo; nil is the server's log. The loggers of one build
// share one handler, so two extensions never write into each other's line.
func extensionLogHandler(logTo io.Writer) slog.Handler {
	if logTo == nil {
		logTo = serverLogWriter{}
	}
	return slog.NewTextHandler(logTo, nil)
}

// extensionQueries is the query handle of the facade: the request pool with
// the three methods of core.Queries and no other. It is not the pool itself,
// so an extension that asserts the handle's type finds no transaction, no
// close and no pool setting. It passes the context, the statement and the
// arguments through unchanged. "Its own tables" is a rule it does not check.
type extensionQueries struct {
	pool *sql.DB
}

func (q extensionQueries) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return q.pool.ExecContext(ctx, query, args...)
}

// QueryContext hands the rows to the caller, who closes them.
func (q extensionQueries) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return q.pool.QueryContext(ctx, query, args...)
}

func (q extensionQueries) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return q.pool.QueryRowContext(ctx, query, args...)
}

// extensionCore is the facade of one extension: core.Core over the request
// pool and the agent repository the server already holds.
type extensionCore struct {
	name    string
	logger  *slog.Logger
	queries extensionQueries
	agents  *repository.AgentRepository
}

var _ core.Core = (*extensionCore)(nil)

// newExtensionCore builds the facade of the extension called name. Its
// logger writes through logs with the name on every line. Building it runs
// no statement.
func newExtensionCore(name string, pool *sql.DB, agents *repository.AgentRepository, logs slog.Handler) *extensionCore {
	return &extensionCore{
		name:    name,
		logger:  slog.New(logs).With(extensionLogKey, name),
		queries: extensionQueries{pool: pool},
		agents:  agents,
	}
}

func (c *extensionCore) Logger() *slog.Logger { return c.logger }

func (c *extensionCore) DB() core.Queries { return c.queries }

// Agent reads one agent of the organisation. The statement itself holds the
// organisation's id, so a row of another organisation is never loaded. An
// agent that is missing, an agent of another organisation and a nil
// organisation id all give core.ErrNotFound with the zero agent, and the nil
// organisation id runs no statement. Any other failure names the extension
// and is not core.ErrNotFound.
func (c *extensionCore) Agent(ctx context.Context, organizationID, agentID uuid.UUID) (core.Agent, error) {
	if organizationID == uuid.Nil {
		return core.Agent{}, core.ErrNotFound
	}
	found, err := c.agents.GetByIDs(ctx, organizationID, []uuid.UUID{agentID})
	if err != nil {
		return core.Agent{}, fmt.Errorf("extension %q: read of an agent: %w", c.name, err)
	}
	if len(found) == 0 || found[0] == nil {
		return core.Agent{}, core.ErrNotFound
	}
	agent := found[0]
	return core.Agent{
		ID:             agent.ID,
		OrganizationID: agent.OrganizationID,
		Name:           agent.Name,
		DisplayName:    agent.DisplayName,
		AgentType:      string(agent.AgentType),
		Status:         string(agent.Status),
		CreatedAt:      agent.CreatedAt,
	}, nil
}

// extensionCores builds one facade for each extension of list, in the list's
// order: the facade at a place is bound to the name of the extension at that
// place. The list must have passed checkExtensions. The loggers write to
// logTo; nil is the server's log. With an empty list it builds nothing and
// returns nil. It runs no statement: only a call of Agent or of the handle
// does.
func extensionCores(list []extension, pool *sql.DB, agents *repository.AgentRepository, logTo io.Writer) []core.Core {
	if len(list) == 0 {
		return nil
	}
	logs := extensionLogHandler(logTo)
	cores := make([]core.Core, 0, len(list))
	for _, ext := range list {
		cores = append(cores, newExtensionCore(ext.Name(), pool, agents, logs))
	}
	return cores
}

// The events point, ext/events: a function of an extension subscribed to a
// webhook kind is called after the write that raised the event.

// extensionEventQueueLength is the most events that wait for the handlers at
// once. An event raised when that many wait is dropped and logged.
const extensionEventQueueLength = 256

// extensionEventStopTimeout bounds the wait of the stop for the handler in
// hand.
const extensionEventStopTimeout = 2 * time.Second

// eventSubscription is one subscription of an extension, as the dispatcher
// calls it.
type eventSubscription struct {
	extension string // the extension's name, for the log
	kind      events.Kind
	handle    func(context.Context, events.Event) error
}

// eventSubscriptions returns the subscriptions of every extension of list
// that implements events.Subscriber, in the list's order and each
// extension's own. It asks each extension once and hands it the facade at
// its place in cores, the slice extensionCores returns for the list. It
// refuses, naming the extension and the kind: a kind that is not a webhook
// kind and a subscription with no handler. It refuses a subscriber that has
// no facade at its place, naming the extension.
func eventSubscriptions(list []extension, cores []core.Core) ([]eventSubscription, error) {
	var subscriptions []eventSubscription
	for i, ext := range list {
		subscriber, ok := ext.(events.Subscriber)
		if !ok {
			continue
		}
		if i >= len(cores) || cores[i] == nil {
			return nil, fmt.Errorf("extension %q: subscriptions: there is no facade at its place in the list", ext.Name())
		}
		for _, subscription := range subscriber.Subscriptions(cores[i]) {
			refuse := func(reason string) error {
				return fmt.Errorf("extension %q: subscription to %q: %s", ext.Name(), subscription.Kind, reason)
			}
			switch {
			case !domain.IsKnownWebhookEvent(domain.WebhookEvent(subscription.Kind)):
				return nil, refuse("the kind is not a webhook kind")
			case subscription.Handle == nil:
				return nil, refuse("the subscription has no handler")
			}
			subscriptions = append(subscriptions, eventSubscription{
				extension: ext.Name(),
				kind:      subscription.Kind,
				handle:    subscription.Handle,
			})
		}
	}
	return subscriptions, nil
}

// eventDispatcher calls the handlers of the extensions: a bounded queue and
// one goroutine. The goroutine takes the events in the order they were
// raised and calls, for each, the handlers subscribed to its kind in the
// collected order. It is the only goroutine that calls a handler, so no two
// handlers run at once.
type eventDispatcher struct {
	handlers map[events.Kind][]eventSubscription
	queue    chan events.Event
	// ctx is the context every handler is handed. It ends when the
	// dispatcher is stopped.
	ctx    context.Context
	cancel context.CancelFunc
	// done is closed when the goroutine has ended.
	done     chan struct{}
	stopOnce sync.Once
}

// startEventDispatcher starts the goroutine for subscriptions, which must
// have passed eventSubscriptions.
func startEventDispatcher(subscriptions []eventSubscription) *eventDispatcher {
	ctx, cancel := context.WithCancel(context.Background())
	d := &eventDispatcher{
		handlers: make(map[events.Kind][]eventSubscription),
		queue:    make(chan events.Event, extensionEventQueueLength),
		ctx:      ctx,
		cancel:   cancel,
		done:     make(chan struct{}),
	}
	for _, subscription := range subscriptions {
		d.handlers[subscription.kind] = append(d.handlers[subscription.kind], subscription)
	}
	go d.run()
	return d
}

// raise hands the dispatcher one event and never blocks. An event of a kind
// nobody subscribed to is not queued. When the queue is full the event is
// dropped and a line is logged. After the stop an event is dropped with no
// line: no goroutine is left to take it.
func (d *eventDispatcher) raise(e events.Event) {
	if len(d.handlers[e.Kind]) == 0 || d.ctx.Err() != nil {
		return
	}
	select {
	case d.queue <- e:
	default:
		log.Printf("Extension events: the queue of %d is full: %s of organisation %s is dropped",
			cap(d.queue), e.Kind, e.OrganizationID)
	}
}

// run is the dispatcher's goroutine. It ends when the dispatcher is stopped;
// the events still in the queue then are not told.
func (d *eventDispatcher) run() {
	defer close(d.done)
	for {
		select {
		case <-d.ctx.Done():
			return
		case e := <-d.queue:
			for _, subscription := range d.handlers[e.Kind] {
				// The stop may have come while the handler before ran.
				if d.ctx.Err() != nil {
					return
				}
				d.call(subscription, e)
			}
		}
	}
}

// call calls one handler with a copy of the event's data of its own. The
// handler's error and its panic are logged with the extension's name and the
// kind, and reach nothing else.
func (d *eventDispatcher) call(subscription eventSubscription, e events.Event) {
	defer func() {
		if recovered := recover(); recovered != nil {
			log.Printf("Extension events: extension %q: handler of %q panicked: %v", subscription.extension, subscription.kind, recovered)
		}
	}()
	e.Data = application.CopyEventData(e.Data)
	if err := subscription.handle(d.ctx, e); err != nil {
		log.Printf("Extension events: extension %q: handler of %q failed: %v", subscription.extension, subscription.kind, err)
	}
}

// stop ends the context of the handlers and the goroutine, and waits up to
// timeout for the handler in hand. It returns whether the goroutine ended in
// that time; it may be called more than once.
func (d *eventDispatcher) stop(timeout time.Duration) bool {
	d.stopOnce.Do(d.cancel)
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-d.done:
		return true
	case <-timer.C:
		return false
	}
}

// startExtensionEvents joins the events point for list: it collects the
// subscriptions with cores, the facades extensionCores built for the list,
// starts the dispatcher and sets it as the listener of webhooks. It returns
// the stop, which waits up to extensionEventStopTimeout for the handler in
// hand, and the startup error, which names the extension. With no
// subscription it sets no listener, starts no goroutine and returns a stop
// that does nothing; so it does on an error.
func startExtensionEvents(list []extension, cores []core.Core, webhooks *application.WebhookService) (stop func(), err error) {
	nothing := func() {}
	subscriptions, err := eventSubscriptions(list, cores)
	if err != nil {
		return nothing, err
	}
	if len(subscriptions) == 0 {
		return nothing, nil
	}
	if webhooks == nil {
		return nothing, errors.New("extension events: there is no webhook service to listen to")
	}
	dispatcher := startEventDispatcher(subscriptions)
	webhooks.SetEventListener(dispatcher.raise)
	return func() {
		if !dispatcher.stop(extensionEventStopTimeout) {
			log.Printf("Extension events: a handler was still running %s after the stop", extensionEventStopTimeout)
		}
	}, nil
}

// The configuration point, ext/config: an extension's section loads through
// the server's own reader of the environment and is checked before anything
// starts.

// configSection is one section of an extension, as the server loads it.
type configSection struct {
	extension string // the extension's name
	prefix    string
	reader    *config.SectionReader
	load      func(extconfig.Reader) error
}

// configSections returns the section of every extension of list that
// implements extconfig.Section, in the list's order, each with a reader bound
// to its prefix. It asks each extension for its prefix once and loads
// nothing. It refuses, naming the extension and the prefix: a prefix of
// another form, a prefix whose first word begins a variable the server
// reads, and a prefix that is, or lies under, or holds the prefix of an
// extension before it in the list, which it names too.
func configSections(list []extension) ([]configSection, error) {
	var sections []configSection
	for _, ext := range list {
		section, ok := ext.(extconfig.Section)
		if !ok {
			continue
		}
		prefix := section.ConfigPrefix()
		refuse := func(reason string) error {
			return fmt.Errorf("extension %q: configuration prefix %q: %s", ext.Name(), prefix, reason)
		}
		reader, err := config.NewSectionReader(prefix)
		if err != nil {
			return nil, refuse(err.Error())
		}
		for _, earlier := range sections {
			switch {
			case earlier.prefix == prefix:
				return nil, refuse(fmt.Sprintf("extension %q already has this prefix", earlier.extension))
			case strings.HasPrefix(prefix, earlier.prefix), strings.HasPrefix(earlier.prefix, prefix):
				return nil, refuse(fmt.Sprintf("extension %q already has the prefix %q, and one prefix may not lie under another", earlier.extension, earlier.prefix))
			}
		}
		sections = append(sections, configSection{extension: ext.Name(), prefix: prefix, reader: reader, load: section.LoadConfig})
	}
	return sections, nil
}

// loadExtensionSections loads the configuration section of every extension
// of list, which must have passed checkExtensions. Every prefix is checked
// before any section is loaded, so a refused prefix loads none. Each section
// is then loaded once, in the list's order, and its reader is closed. The
// first failure is returned and no later section is loaded: a read the
// reader refused, then the section's own error. The error is one line that
// names the extension, the section's prefix and, where the section or the
// reader named one, the variable. With no section it reads nothing and
// returns nil.
func loadExtensionSections(list []extension) error {
	sections, err := configSections(list)
	if err != nil {
		return err
	}
	for _, section := range sections {
		loadErr := section.load(section.reader)
		section.reader.Close()
		if err := section.reader.Err(); err != nil {
			return fmt.Errorf("extension %q: configuration section %q: %w", section.extension, section.prefix, err)
		}
		if loadErr != nil {
			return fmt.Errorf("extension %q: configuration section %q: %w", section.extension, section.prefix, loadErr)
		}
	}
	return nil
}
