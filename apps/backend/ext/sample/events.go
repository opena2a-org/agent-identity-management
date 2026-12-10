package sample

import (
	"context"

	"github.com/opena2a-org/agent-identity-management/apps/backend/ext/core"
	"github.com/opena2a-org/agent-identity-management/apps/backend/ext/events"
)

// agentCreated is the one kind the sample listens to.
const agentCreated events.Kind = "agent.created"

// Subscriptions is the sample's part in the events point: one subscription,
// to agent.created, whose handler counts the event and returns nil. It does
// not use the facade.
func (e *Extension) Subscriptions(core.Core) []events.Subscription {
	return []events.Subscription{{
		Kind: agentCreated,
		Handle: func(context.Context, events.Event) error {
			e.agentsCreated.Add(1)
			return nil
		},
	}}
}

// AgentsCreated is how many agent.created events the sample has heard. It
// may be read while a handler runs.
func (e *Extension) AgentsCreated() int64 {
	return e.agentsCreated.Load()
}
