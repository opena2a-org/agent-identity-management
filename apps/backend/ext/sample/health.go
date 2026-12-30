// Package sample is the sample extension: one type that takes part in each
// extension point with fixed values. It is what the tests of the points are
// written against, and a pattern to read. It names no deployment and calls no
// outside service.
package sample

import (
	"context"
	"sync/atomic"

	"github.com/opena2a-org/agent-identity-management/apps/backend/ext/health"
)

// Extension is the sample extension. Each point it takes part in adds its
// methods in a file of that point's name. Its zero value is ready to use.
type Extension struct {
	// agentsCreated counts the agent.created events heard, for the events
	// point.
	agentsCreated atomic.Int64
	// ticks counts the ticks of the sample's job, for the jobs point.
	ticks atomic.Int64
	// batchSize is the batch size the configuration point loaded; zero
	// before a load.
	batchSize atomic.Int64
}

// New returns the sample extension.
func New() *Extension {
	return &Extension{}
}

// Name is the extension's name.
func (*Extension) Name() string {
	return "sample"
}

// ReadinessChecks is the sample's part in the readiness point: one check
// named sample that is always ok.
func (*Extension) ReadinessChecks() []health.Check {
	return []health.Check{{
		Name:  "sample",
		Probe: func(context.Context) error { return nil },
	}}
}
