package sample

import (
	"context"
	"time"

	"github.com/opena2a-org/agent-identity-management/apps/backend/ext/core"
	"github.com/opena2a-org/agent-identity-management/apps/backend/ext/jobs"
)

// tickCounterName is the name of the sample's one job.
const tickCounterName = "tick-counter"

// tickCounterInterval is how often the sample's job runs.
const tickCounterInterval = time.Minute

// Jobs is the sample's part in the jobs point: one job, named tick-counter,
// whose tick counts itself and returns nil. It does not use the facade.
func (e *Extension) Jobs(core.Core) []jobs.Job {
	return []jobs.Job{{
		Name:     tickCounterName,
		Interval: tickCounterInterval,
		Run: func(context.Context) error {
			e.ticks.Add(1)
			return nil
		},
	}}
}

// Ticks is how many ticks the sample's job has run. It may be read while a
// tick runs.
func (e *Extension) Ticks() int64 {
	return e.ticks.Load()
}
