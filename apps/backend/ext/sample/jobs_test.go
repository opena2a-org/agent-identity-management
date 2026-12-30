package sample

import (
	"context"
	"testing"
	"time"

	"github.com/opena2a-org/agent-identity-management/apps/backend/ext/jobs"
)

var _ jobs.Provider = (*Extension)(nil)

// The sample has one job, tick-counter, at an interval the server takes. A
// tick counts itself and returns nil, with any context and with no facade.
// The server's own runner is tested with the sample in the server's package.
func TestTheSampleJobCountsItsTicks(t *testing.T) {
	counting := New()
	given := counting.Jobs(nil)
	if len(given) != 1 {
		t.Fatalf("the sample has %d jobs, want one", len(given))
	}
	job := given[0]
	if job.Name != "tick-counter" {
		t.Errorf("the job is named %q, want tick-counter", job.Name)
	}
	if job.Interval < time.Second {
		t.Errorf("the interval is %s; the server refuses one under a second", job.Interval)
	}
	if job.Run == nil {
		t.Fatal("the job has no Run")
	}
	if counting.Ticks() != 0 {
		t.Fatalf("the count is %d before a tick", counting.Ticks())
	}
	heard, batch := counting.AgentsCreated(), counting.BatchSize()

	ended, cancel := context.WithCancel(context.Background())
	cancel()
	for i, ctx := range []context.Context{context.Background(), context.Background(), ended} {
		if err := job.Run(ctx); err != nil {
			t.Fatalf("tick %d: %v", i+1, err)
		}
		if got := counting.Ticks(); got != int64(i+1) {
			t.Fatalf("the count is %d after tick %d", got, i+1)
		}
	}

	// The count is the extension's own, and a tick changes nothing else of
	// the sample.
	if other := New(); other.Ticks() != 0 {
		t.Errorf("a new sample has %d ticks", other.Ticks())
	}
	if counting.AgentsCreated() != heard || counting.BatchSize() != batch {
		t.Errorf("a tick changed the events' count from %d to %d or the batch size from %d to %d",
			heard, counting.AgentsCreated(), batch, counting.BatchSize())
	}
}
