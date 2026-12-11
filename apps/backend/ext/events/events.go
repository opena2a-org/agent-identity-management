// Package events is the events point. An extension that implements
// Subscriber has a function called when something happens to a record.
//
// What a subscriber can rely on:
//
//   - It is told after the write. The server raises an event from the one
//     function that raises a webhook event, which the code that wrote calls
//     once its write is done. A write that raises no webhook event is not
//     heard. An organisation with no webhook is heard all the same.
//   - It is told at most once, in this process only. An event is lost when
//     the process stops first, and no other process is told.
//   - It is called off the caller's goroutine. One goroutine calls every
//     handler, so the events arrive in the order they were raised, and for
//     one event the handlers run in the order of the server's extension list
//     and, for one extension, the order of its subscriptions. A slow handler
//     holds back the handlers after it and slows no request.
//   - The events wait in a bounded queue. When the queue is full the event is
//     dropped and a line is logged. An event of a kind nobody subscribed to
//     is not queued.
//   - Its error is logged and changes nothing, and so is its panic. Neither
//     fails a request, undoes a write, stops a webhook or stops the next
//     handler or the next event.
//   - Data is a copy, and each handler has its own. The maps and lists in
//     it, map[string]any and []any, are copied at every depth, so nothing a
//     handler does to them changes what a webhook is sent or what another
//     handler reads. Data is nil when the event carries none.
//   - The context a handler is handed ends when the server stops. The server
//     then waits a short time for the handler in hand and calls no other.
//
// The server asks each extension for its subscriptions once, at startup. A
// kind that is not a webhook kind and a nil Handle are refused there: the
// server names the extension and the kind, and does not start.
//
// The names here are the ones of section 3.8 of
// docs/design/extension-points.md. None differs.
package events

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/opena2a-org/agent-identity-management/apps/backend/ext/core"
)

// Kind is one of the webhook kinds, for example "agent.created".
type Kind string

// Event is one thing that happened, told after its write.
type Event struct {
	Kind           Kind
	OrganizationID uuid.UUID
	// At is the time the event was raised, in UTC.
	At time.Time
	// Data is a copy of what the webhook payload carries.
	Data map[string]any
}

// Subscription names a kind and the function called for it.
type Subscription struct {
	Kind   Kind
	Handle func(ctx context.Context, e Event) error
}

// Subscriber is implemented by an extension that listens. The server calls
// Subscriptions once, at startup, with the extension's own facade: an
// extension cannot add or drop a subscription while the server runs.
type Subscriber interface {
	Subscriptions(c core.Core) []Subscription
}
