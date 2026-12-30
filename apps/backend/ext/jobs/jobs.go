// Package jobs is the jobs point. An extension that implements Provider has
// work of its own run on an interval.
//
// What a job can rely on:
//
//   - It runs on a goroutine of its own. One job has one goroutine, so no two
//     ticks of one job run at once. Two jobs may run at once.
//   - The first tick runs one interval after the server starts the jobs, which
//     is before it listens. Each later tick starts one interval after the tick
//     before began. A tick that outlasts the interval delays the next, which
//     then starts when it returns. A tick that was delayed is not made up for:
//     no job starts more often than once an interval.
//   - Its error is logged with the extension's name and the job's name, and so
//     is its panic. Neither stops the server, another job or the next tick.
//   - The context a tick is handed ends when the server stops. The server then
//     waits a short time for the ticks in hand and starts no other. A tick
//     that does not return in that time is named in one line of the log, and
//     the server goes on stopping without it.
//
// The server asks each extension for its jobs once, at startup, with the
// extension's own facade. It refuses, naming the extension and the job, and
// does not start: an Interval under one second, an empty Name, a nil Run and
// two jobs of one Name in one extension. Two extensions may each have a job
// of one name.
//
// The names here are the ones of section 3.5 of
// docs/design/extension-points.md. None differs.
package jobs

import (
	"context"
	"time"

	"github.com/opena2a-org/agent-identity-management/apps/backend/ext/core"
)

// Job is one piece of work run every Interval.
type Job struct {
	// Name says which job a line of the log is about.
	Name string
	// Interval is the time from the start of one tick to the start of the
	// next. It is one second or longer.
	Interval time.Duration
	// Run is one tick. It returns when ctx ends.
	Run func(ctx context.Context) error
}

// Provider is implemented by an extension that has jobs. The server calls
// Jobs once, at startup, with the extension's own facade: an extension cannot
// add or drop a job while the server runs.
type Provider interface {
	Jobs(c core.Core) []Job
}
