package main

// The jobs point, ext/jobs: a job of an extension runs every interval on a
// goroutine of its own and ends when the server stops.
//
// No test here writes to the package's list. No goroutine of a runner is
// left when a test ends: each runner is stopped by its test, and a tick that
// waits on a channel is let go first.

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/ext/core"
	"github.com/opena2a-org/agent-identity-management/apps/backend/ext/health"
	"github.com/opena2a-org/agent-identity-management/apps/backend/ext/jobs"
	"github.com/opena2a-org/agent-identity-management/apps/backend/ext/sample"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
)

var _ jobs.Provider = (*sample.Extension)(nil)

// workingExtension is an extension with jobs. It keeps the facade each call
// of Jobs handed it.
type workingExtension struct {
	name string
	jobs []jobs.Job

	mu     sync.Mutex
	handed []core.Core
}

func (e *workingExtension) Name() string { return e.name }

func (e *workingExtension) Jobs(c core.Core) []jobs.Job {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.handed = append(e.handed, c)
	return e.jobs
}

// facades returns the facade of each call of Jobs.
func (e *workingExtension) facades() []core.Core {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]core.Core(nil), e.handed...)
}

// working is an extension called name with the jobs given.
func working(name string, given ...jobs.Job) *workingExtension {
	return &workingExtension{name: name, jobs: given}
}

func tickOK(context.Context) error { return nil }

// jobRunnerStacks returns, by goroutine id, the stack of each goroutine of
// this process that a runner of the jobs point started and that has not
// ended. It reads the line of each goroutine's stack that says who created
// it, which is there before the goroutine first runs.
func jobRunnerStacks() map[int64]string {
	stacks := make([]byte, 1<<20)
	for {
		n := runtime.Stack(stacks, true)
		if n < len(stacks) {
			stacks = stacks[:n]
			break
		}
		stacks = make([]byte, 2*len(stacks))
	}
	runners := map[int64]string{}
	for _, stack := range strings.Split(string(stacks), "\n\n") {
		var id int64
		if _, err := fmt.Sscanf(stack, "goroutine %d ", &id); err != nil {
			continue
		}
		for _, line := range strings.Split(stack, "\n") {
			if strings.HasPrefix(line, "created by ") && strings.Contains(line, ".startJobRunner ") {
				runners[id] = strings.TrimSpace(stack)
				break
			}
		}
	}
	return runners
}

// requireJobGoroutines waits until the process has want goroutines of a
// runner. A goroutine a stop has just ended may still be in the list for a
// moment; one that was started and not stopped stays. When the count is
// still wrong after the wait, the failure holds the stack of each.
func requireJobGoroutines(t *testing.T, want int, why string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		stacks := jobRunnerStacks()
		if len(stacks) == want {
			return
		}
		if time.Now().After(deadline) {
			var all strings.Builder
			for id, stack := range stacks {
				fmt.Fprintf(&all, "\n--- goroutine %d:\n%s\n", id, stack)
			}
			require.Failf(t, "Condition never satisfied", "%s: want %d goroutines of a runner, have %d:%s", why, want, len(stacks), all.String())
		}
		time.Sleep(time.Millisecond)
	}
}

// runJobs starts a runner for collected, at the intervals they hold. When
// the test ends, after the cleanups registered later, the runner is stopped
// and every goroutine of it has ended.
func runJobs(t *testing.T, collected ...extensionJob) *jobRunner {
	t.Helper()
	runner := startJobRunner(collected)
	t.Cleanup(func() {
		assert.Empty(t, runner.stop(5*time.Second), "the test returns with a job of its own still in a tick")
	})
	return runner
}

// jobsOf collects the jobs of list with the facades extensionCores builds
// for it; the list must keep the rules.
func jobsOf(t *testing.T, list ...extension) []extensionJob {
	t.Helper()
	require.NoError(t, checkExtensions(list))
	collected, err := extensionJobs(list, extensionCores(list, nil, nil, &logCapture{}))
	require.NoError(t, err)
	return collected
}

// awaitTick waits for a tick to say it began, and fails the test when it
// does not.
func awaitTick(t *testing.T, began <-chan struct{}) {
	t.Helper()
	select {
	case <-began:
	case <-time.After(5 * time.Second):
		t.Fatal("the tick did not begin")
	}
}

// The sample job counts its ticks. After the stop the count does not rise
// and the goroutine has ended. The job is collected at the sample's own
// interval; the runner is handed a shorter one, so the test waits for none.
func TestExtensionJobsTheSampleJobCountsItsTicksAndStopsWhenTold(t *testing.T) {
	logged := captureLog(t)
	counting := sample.New()
	collected := jobsOf(t, counting)
	require.Len(t, collected, 1)
	assert.Equal(t, "sample", collected[0].extension)
	assert.Equal(t, "tick-counter", collected[0].name)
	assert.GreaterOrEqual(t, collected[0].interval, extensionJobMinInterval)
	assert.Zero(t, counting.Ticks(), "collecting the job runs no tick")

	collected[0].interval = time.Millisecond
	runner := runJobs(t, collected...)
	requireJobGoroutines(t, 1, "one goroutine for the one job")
	require.Eventually(t, func() bool { return counting.Ticks() >= 3 }, 5*time.Second, time.Millisecond)

	assert.Empty(t, runner.stop(5*time.Second), "no tick is left running")
	requireJobGoroutines(t, 0, "the stop ends the goroutine")
	stopped := counting.Ticks()
	assert.Never(t, func() bool { return counting.Ticks() != stopped }, 50*time.Millisecond, 5*time.Millisecond,
		"after the stop the count does not rise")
	assert.Empty(t, runner.stop(time.Second), "a second stop does nothing")
	assert.Zero(t, logged.Len(), "a tick that returns nil logs nothing: %q", logged.String())

	t.Run("through the start main calls, at the sample's own interval", func(t *testing.T) {
		logged := captureLog(t)
		counting := sample.New()
		list := []extension{namedExtension("no-point"), counting}
		require.NoError(t, checkExtensions(list))
		stop, err := startExtensionJobs(list, extensionCores(list, nil, nil, &logCapture{}))
		require.NotNil(t, stop)
		t.Cleanup(stop)
		require.NoError(t, err)
		requireJobGoroutines(t, 1, "one goroutine for the one job")
		started := logged.lines("started")
		require.Len(t, started, 1)
		assert.Contains(t, started[0], `extension "sample": job "tick-counter"`)

		stop()
		requireJobGoroutines(t, 0, "the stop ends the goroutine")
		assert.NotPanics(t, stop, "a second stop does nothing")
		assert.Zero(t, counting.Ticks(), "no tick runs before the first interval has passed")
		assert.Empty(t, logged.lines("still running"))
	})
}

// With no job, the empty list and lists of extensions that have none, no
// goroutine is started, nothing is logged and the stop does nothing. No
// facade is built for the empty list and no statement runs.
func TestExtensionJobsWithNoJobStartsNothing(t *testing.T) {
	assert.Empty(t, extensions, "the list of this repository is empty")
	for _, cell := range []struct {
		name string
		list []extension
	}{
		{"a nil list", nil},
		{"an empty list", []extension{}},
		{"the list of this repository", extensions},
		{"extensions that implement no point", []extension{namedExtension("no-point"), namedExtension("no-point-2")}},
		{"an extension of another point only", []extension{&checkingExtension{name: "checking", checks: []health.Check{{Name: "upstream", Probe: probeOK}}}}},
		{"a provider with no job", []extension{working("idle")}},
	} {
		t.Run(cell.name, func(t *testing.T) {
			require.NoError(t, checkExtensions(cell.list))
			logged := captureLog(t)
			// The pool refuses every statement: none was told to it.
			db, mock := mockPool(t)
			before := runtime.NumGoroutine()
			cores := extensionCores(cell.list, db, repository.NewAgentRepository(db), &logCapture{})
			if len(cell.list) == 0 {
				assert.Nil(t, cores, "no facade is built for an empty list")
			}

			collected, err := extensionJobs(cell.list, cores)
			require.NoError(t, err)
			assert.Empty(t, collected)

			stop, err := startExtensionJobs(cell.list, cores)
			require.NoError(t, err)
			require.NotNil(t, stop)
			requireJobGoroutines(t, 0, "no goroutine is started")
			// A goroutine of another test may pass by meanwhile; one started
			// here would stay. The wait itself starts none.
			deadline := time.Now().Add(5 * time.Second)
			for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			assert.LessOrEqual(t, runtime.NumGoroutine(), before, "the process has no goroutine more than before")

			assert.NotPanics(t, stop)
			assert.NotPanics(t, stop)
			assert.Zero(t, logged.Len(), "nothing is logged: %q", logged.String())
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}

	t.Run("no facade is needed either", func(t *testing.T) {
		stop, err := startExtensionJobs(extensions, nil)
		require.NoError(t, err)
		require.NotNil(t, stop)
		assert.NotPanics(t, stop)
		requireJobGoroutines(t, 0, "no goroutine is started")
	})
}

// A job that breaks a rule is refused with an error that names the extension
// and the job, and the start returns the same error and starts no goroutine.
// The first cell is the planted fault: an interval just under one second.
func TestExtensionJobsRefusesByName(t *testing.T) {
	for _, cell := range []struct {
		name string
		list []extension
		want []string // each is in the error
	}{
		{"an interval just under one second",
			[]extension{sample.New(), working("first", jobs.Job{Name: "hasty", Interval: time.Second - time.Nanosecond, Run: tickOK})},
			[]string{`extension "first"`, `job "hasty"`, "the interval 999.999999ms is under 1s"}},
		{"an interval of zero",
			[]extension{working("first", jobs.Job{Name: "unset", Run: tickOK})},
			[]string{`extension "first"`, `job "unset"`, "is under 1s"}},
		{"an interval below zero",
			[]extension{working("first", jobs.Job{Name: "backwards", Interval: -time.Hour, Run: tickOK})},
			[]string{`extension "first"`, `job "backwards"`, "is under 1s"}},
		{"an empty name",
			[]extension{working("first", jobs.Job{Interval: time.Minute, Run: tickOK})},
			[]string{`extension "first"`, `job ""`, "the name is empty"}},
		{"a job with no Run",
			[]extension{working("first", jobs.Job{Name: "kept", Interval: time.Minute, Run: tickOK}), working("second", jobs.Job{Name: "idle", Interval: time.Minute})},
			[]string{`extension "second"`, `job "idle"`, "no Run"}},
		{"two jobs of one name in one extension",
			[]extension{working("first", jobs.Job{Name: "twin", Interval: time.Minute, Run: tickOK}, jobs.Job{Name: "twin", Interval: time.Hour, Run: tickOK})},
			[]string{`extension "first"`, `job "twin"`, "already has a job of this name"}},
		{"the second job of an extension",
			[]extension{working("first", jobs.Job{Name: "kept", Interval: time.Second, Run: tickOK}, jobs.Job{Name: "hasty", Interval: 500 * time.Millisecond, Run: tickOK})},
			[]string{`extension "first"`, `job "hasty"`, "the interval 500ms is under 1s"}},
	} {
		t.Run(cell.name, func(t *testing.T) {
			require.NoError(t, checkExtensions(cell.list), "the list itself keeps the rules")
			logged := captureLog(t)
			cores := extensionCores(cell.list, nil, nil, &logCapture{})

			collected, err := extensionJobs(cell.list, cores)
			require.Error(t, err)
			assert.Nil(t, collected)
			for _, want := range cell.want {
				assert.Contains(t, err.Error(), want)
			}

			stop, startErr := startExtensionJobs(cell.list, cores)
			require.Error(t, startErr)
			assert.Equal(t, err.Error(), startErr.Error(), "the startup error is the collector's")
			require.NotNil(t, stop)
			assert.NotPanics(t, stop)
			requireJobGoroutines(t, 0, "a refusal starts no goroutine")
			assert.Zero(t, logged.Len(), "a refusal logs nothing of its own: %q", logged.String())
		})
	}

	t.Run("the floor is the smallest interval taken, and one name may be in two extensions", func(t *testing.T) {
		assert.Equal(t, time.Second, extensionJobMinInterval)
		collected := jobsOf(t,
			working("first", jobs.Job{Name: "shared", Interval: extensionJobMinInterval, Run: tickOK}),
			working("second", jobs.Job{Name: "shared", Interval: time.Hour, Run: tickOK}))
		var got []string
		for _, job := range collected {
			got = append(got, job.String()+" every "+job.interval.String())
		}
		assert.Equal(t, []string{`extension "first": job "shared" every 1s`, `extension "second": job "shared" every 1h0m0s`}, got)
	})

	t.Run("a provider with no facade at its place is refused by name", func(t *testing.T) {
		list := []extension{namedExtension("no-point"), working("first", jobs.Job{Name: "kept", Interval: time.Minute, Run: tickOK})}
		for _, cores := range [][]core.Core{nil, extensionCores(list[:1], nil, nil, &logCapture{})} {
			collected, err := extensionJobs(list, cores)
			require.Error(t, err)
			assert.Nil(t, collected)
			assert.Contains(t, err.Error(), `extension "first"`)
			assert.Contains(t, err.Error(), "no facade")
		}
		assert.Empty(t, list[1].(*workingExtension).facades(), "it is not asked without its facade")
	})
}

// Each provider is asked for its jobs once, with the facade at its place, and
// the jobs come in the list's order and each extension's own. No tick asks
// again.
func TestExtensionJobsAsksEachProviderOnceWithItsOwnFacade(t *testing.T) {
	var ticks atomic.Int64
	count := func(context.Context) error { ticks.Add(1); return nil }
	first := working("first", jobs.Job{Name: "b", Interval: time.Hour, Run: count}, jobs.Job{Name: "a", Interval: time.Minute, Run: count})
	second := working("second", jobs.Job{Name: "c", Interval: time.Second, Run: count})
	list := []extension{first, namedExtension("no-point"), &checkingExtension{name: "checking"}, second}
	require.NoError(t, checkExtensions(list))
	cores := extensionCores(list, nil, nil, &logCapture{})
	require.Len(t, cores, len(list))

	collected, err := extensionJobs(list, cores)
	require.NoError(t, err)
	var got []string
	for _, job := range collected {
		got = append(got, job.extension+"/"+job.name+"/"+job.interval.String())
	}
	assert.Equal(t, []string{"first/b/1h0m0s", "first/a/1m0s", "second/c/1s"}, got)

	for i := range collected {
		collected[i].interval = time.Millisecond
	}
	runner := runJobs(t, collected...)
	requireJobGoroutines(t, 3, "one goroutine for each job")
	require.Eventually(t, func() bool { return ticks.Load() >= 9 }, 5*time.Second, time.Millisecond)
	assert.Empty(t, runner.stop(5*time.Second))
	requireJobGoroutines(t, 0, "the stop ends every goroutine")

	for place, ext := range map[int]*workingExtension{0: first, 3: second} {
		facades := ext.facades()
		require.Len(t, facades, 1, "%s is asked once, at startup, and by no tick", ext.name)
		assert.Same(t, cores[place], facades[0], "%s is handed the facade at its place", ext.name)
		built, ok := facades[0].(*extensionCore)
		require.True(t, ok)
		assert.Equal(t, ext.name, built.name, "the facade is bound to the extension's own name")
	}
}

// The planted fault is a tick that outlasts its interval. No two ticks of the
// job run at once: each begins after the one before returned. A job beside it
// is not held back: it goes on ticking while the test holds the slow job in
// its first tick.
func TestExtensionJobsATickThatOutlastsItsIntervalDelaysTheNext(t *testing.T) {
	const lasts = 10 * time.Millisecond
	var atOnce, most atomic.Int32
	var mu sync.Mutex
	var began, ended []time.Time
	held, release := make(chan struct{}), make(chan struct{})
	letGo := sync.OnceFunc(func() { close(release) })
	first := true
	slow := extensionJob{extension: "slow", name: "outlasting", interval: time.Millisecond, run: func(context.Context) error {
		now := atOnce.Add(1)
		for {
			seen := most.Load()
			if now <= seen || most.CompareAndSwap(seen, now) {
				break
			}
		}
		mu.Lock()
		began = append(began, time.Now())
		hold := first
		first = false
		mu.Unlock()
		if hold {
			close(held)
			<-release
		}
		time.Sleep(lasts)
		mu.Lock()
		ended = append(ended, time.Now())
		mu.Unlock()
		atOnce.Add(-1)
		return nil
	}}
	var beside atomic.Int64
	quick := extensionJob{extension: "other", name: "quick", interval: time.Millisecond, run: func(context.Context) error {
		beside.Add(1)
		return nil
	}}

	runner := runJobs(t, slow, quick)
	// On a path that fails early too, the tick is let go before the runner's
	// own cleanup waits for it.
	t.Cleanup(letGo)
	awaitTick(t, held)
	before := beside.Load()
	require.Eventually(t, func() bool { return beside.Load() >= before+5 }, 10*time.Second, time.Millisecond,
		"the slow job does not hold back the job beside it")
	letGo()

	finished := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(ended)
	}
	require.Eventually(t, func() bool { return finished() >= 5 }, 10*time.Second, time.Millisecond)
	assert.Empty(t, runner.stop(5*time.Second))

	assert.EqualValues(t, 1, most.Load(), "a count of the job's ticks running at once never passes one")
	require.GreaterOrEqual(t, len(began), 5)
	for i := 1; i < len(began); i++ {
		assert.False(t, began[i].Before(ended[i-1]), "tick %d began before tick %d returned", i+1, i)
	}
}

// A job whose ticks are short starts one interval after the tick before
// began, and never sooner: a tick that was delayed is not made up for.
func TestExtensionJobsNoJobStartsMoreOftenThanItsInterval(t *testing.T) {
	const interval = 40 * time.Millisecond
	var mu sync.Mutex
	var began []time.Time
	first := true
	paced := extensionJob{extension: "paced", name: "steady", interval: interval, run: func(context.Context) error {
		mu.Lock()
		began = append(began, time.Now())
		late := first
		first = false
		mu.Unlock()
		if late {
			// The first tick outlasts three intervals.
			time.Sleep(3 * interval)
		}
		return nil
	}}
	begun := time.Now()
	runner := runJobs(t, paced)
	count := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(began)
	}
	require.Eventually(t, func() bool { return count() >= 4 }, 10*time.Second, time.Millisecond)
	assert.Empty(t, runner.stop(5*time.Second))

	assert.GreaterOrEqual(t, began[0].Sub(begun), interval, "the first tick waits one interval")
	for i := 1; i < len(began); i++ {
		// The time is read inside the tick, a moment after the runner read
		// its own, so the measure allows for that moment.
		assert.GreaterOrEqual(t, began[i].Sub(began[i-1]), interval-interval/4, "tick %d began too soon after tick %d", i+1, i)
	}
}

// The stop ends the context of the tick in hand and waits for it. A tick
// that ends with its context does not use up the bound, and its error is not
// logged.
func TestExtensionJobsStopEndsTheContextOfTheTickInHand(t *testing.T) {
	logged := captureLog(t)
	began := make(chan struct{})
	ended := make(chan error, 1)
	var ticks atomic.Int64
	waiting := working("waiting", jobs.Job{Name: "listens", Interval: time.Second, Run: func(ctx context.Context) error {
		if ticks.Add(1) == 1 {
			close(began)
		}
		<-ctx.Done()
		ended <- ctx.Err()
		return ctx.Err()
	}})
	collected := jobsOf(t, waiting)
	collected[0].interval = time.Millisecond
	runner := runJobs(t, collected...)
	awaitTick(t, began)
	select {
	case <-ended:
		t.Fatal("the tick's context ended before the stop")
	case <-time.After(20 * time.Millisecond):
	}

	begun := time.Now()
	runner.stopAndLog(extensionJobStopTimeout)
	assert.Less(t, time.Since(begun), extensionJobStopTimeout, "the stop does not wait out its bound for a tick that ends with its context")
	select {
	case err := <-ended:
		assert.ErrorIs(t, err, context.Canceled)
	default:
		t.Fatal("the stop returned before the tick in hand")
	}
	requireJobGoroutines(t, 0, "the stop ends the goroutine")
	assert.EqualValues(t, 1, ticks.Load(), "no tick starts after the stop")
	assert.Zero(t, logged.Len(), "nothing is logged: %q", logged.String())
}

// The planted fault is a tick that ignores its context. The stop returns
// inside its bound, one line names the extension and the job, and no other
// tick of the job starts. The job beside it has ended.
func TestExtensionJobsATickThatIgnoresItsContextCannotHoldTheStop(t *testing.T) {
	// stuckJob is a job whose first tick says it began and then waits for
	// letGo, whatever its context does.
	stuckJob := func(interval time.Duration) (job jobs.Job, began chan struct{}, ticks *atomic.Int64, letGo func()) {
		began = make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		letGo = func() { once.Do(func() { close(release) }) }
		ticks = &atomic.Int64{}
		return jobs.Job{Name: "deaf", Interval: interval, Run: func(context.Context) error {
			if ticks.Add(1) == 1 {
				close(began)
			}
			<-release
			return nil
		}}, began, ticks, letGo
	}

	t.Run("a short bound", func(t *testing.T) {
		logged := captureLog(t)
		job, began, ticks, letGo := stuckJob(time.Second)
		var beside atomic.Int64
		collected := jobsOf(t, working("stuck", job), working("other", jobs.Job{Name: "quick", Interval: time.Second, Run: func(context.Context) error {
			beside.Add(1)
			return nil
		}}))
		for i := range collected {
			collected[i].interval = time.Millisecond
		}
		runner := runJobs(t, collected...)
		// On a path that fails early too, the tick is let go before the
		// runner's own cleanup waits for it.
		t.Cleanup(letGo)
		awaitTick(t, began)
		require.Eventually(t, func() bool { return beside.Load() >= 3 }, 5*time.Second, time.Millisecond,
			"a tick that does not return holds back no other job")

		const bound = 20 * time.Millisecond
		begun := time.Now()
		runner.stopAndLog(bound)
		waited := time.Since(begun)
		assert.GreaterOrEqual(t, waited, bound)
		assert.Less(t, waited, bound+3*time.Second, "the stop is bounded")
		lines := logged.lines("still running")
		require.Len(t, lines, 1, "one line says so: %q", logged.String())
		assert.Contains(t, lines[0], `extension "stuck": job "deaf"`)
		assert.NotContains(t, lines[0], "quick", "the job that ended is not named")
		requireJobGoroutines(t, 1, "the goroutine is still in the tick")

		letGo()
		assert.Empty(t, runner.stop(5*time.Second), "the goroutine ends once the tick returns")
		requireJobGoroutines(t, 0, "the goroutine ends once the tick returns")
		assert.EqualValues(t, 1, ticks.Load(), "after the stop no other tick of the job starts")
	})

	t.Run("the bound of the stop main defers", func(t *testing.T) {
		if testing.Short() {
			t.Skip("waits out the first interval and the stop's bound")
		}
		logged := captureLog(t)
		job, began, _, letGo := stuckJob(extensionJobMinInterval)
		list := []extension{working("stuck", job)}
		require.NoError(t, checkExtensions(list))
		stop, err := startExtensionJobs(list, extensionCores(list, nil, nil, &logCapture{}))
		require.NoError(t, err)
		t.Cleanup(func() {
			letGo()
			requireJobGoroutines(t, 0, "the goroutine ends once the tick returns")
		})
		awaitTick(t, began)

		begun := time.Now()
		stop()
		waited := time.Since(begun)
		assert.GreaterOrEqual(t, waited, extensionJobStopTimeout)
		assert.Less(t, waited, extensionJobStopTimeout+3*time.Second, "the stop is bounded")
		lines := logged.lines("still running")
		require.Len(t, lines, 1)
		assert.Contains(t, lines[0], `extension "stuck": job "deaf"`)

		begun = time.Now()
		assert.NotPanics(t, stop)
		assert.Less(t, time.Since(begun), extensionJobStopTimeout, "a second stop does not wait again")
		assert.Len(t, logged.lines("still running"), 1, "a second stop logs nothing")
	})
}

// The planted faults are a tick that returns an error and a tick that
// panics. Each is logged with the extension's name and the job's name, the
// next tick of each runs, and the job beside them and the process go on.
func TestExtensionJobsAnErrorAndAPanicAreLoggedAndTheNextTickRuns(t *testing.T) {
	logged := captureLog(t)
	var failures, panics, nilMaps, steady atomic.Int64
	collected := jobsOf(t,
		working("faulty",
			jobs.Job{Name: "failing", Interval: time.Second, Run: func(context.Context) error {
				failures.Add(1)
				return errors.New("no luck")
			}},
			jobs.Job{Name: "panicking", Interval: time.Second, Run: func(context.Context) error {
				panics.Add(1)
				panic("gave up")
			}},
			jobs.Job{Name: "writing", Interval: time.Second, Run: func(context.Context) error {
				nilMaps.Add(1)
				var unmade map[string]int
				unmade["n"]++
				return nil
			}}),
		working("other", jobs.Job{Name: "steady", Interval: time.Second, Run: func(context.Context) error {
			steady.Add(1)
			return nil
		}}))
	for i := range collected {
		collected[i].interval = time.Millisecond
	}
	runner := runJobs(t, collected...)
	require.Eventually(t, func() bool {
		return failures.Load() >= 3 && panics.Load() >= 3 && nilMaps.Load() >= 3 && steady.Load() >= 3
	}, 5*time.Second, time.Millisecond, "the next tick of each job runs")
	assert.Empty(t, runner.stop(5*time.Second), "every goroutine is still there to be stopped")
	requireJobGoroutines(t, 0, "the stop ends every goroutine")

	failed := logged.lines(`Extension jobs: extension "faulty": job "failing" failed: no luck`)
	assert.Len(t, failed, int(failures.Load()), "each error is one line")
	panicked := logged.lines(`Extension jobs: extension "faulty": job "panicking" panicked: gave up`)
	assert.Len(t, panicked, int(panics.Load()), "each panic is one line")
	wrote := logged.lines(`Extension jobs: extension "faulty": job "writing" panicked: assignment to entry in nil map`)
	assert.Len(t, wrote, int(nilMaps.Load()), "each panic of the runtime is one line")
	assert.Empty(t, logged.lines("steady"), "the job beside them logs nothing")
}

// serverJobStart matches the name of a function that starts a job of the
// server: start and a word after it, or the method Start.
var serverJobStart = regexp.MustCompile(`^(start[A-Z]\w*|Start)$`)

// main builds the facades once and hands that slice to the jobs point and to
// the events point, each with the list. Each start ends startup on its
// error. The jobs start after every start of the server's own and before the
// listener, and their stop is deferred. The stop of the events is called
// once, after the listener has stopped.
func TestMain_BuildsTheFacadesOnceAndJoinsTheJobsAndTheEvents(t *testing.T) {
	mainFunc := funcDecl(t, "main.go", "main")

	// assigned is the first name the statement of main that holds call
	// assigns, and next is the statement of main after it.
	statementOf := func(call *ast.CallExpr) (assigned string, next ast.Stmt) {
		for i, stmt := range mainFunc.Body.List {
			assign, ok := stmt.(*ast.AssignStmt)
			if !ok || len(assign.Rhs) != 1 || assign.Rhs[0] != ast.Expr(call) {
				continue
			}
			if i+1 < len(mainFunc.Body.List) {
				next = mainFunc.Body.List[i+1]
			}
			return identName(assign.Lhs[0]), next
		}
		return "", nil
	}
	endsStartup := func(stmt ast.Stmt) bool {
		end, ok := stmt.(*ast.IfStmt)
		return ok && end.Init == nil && types.ExprString(end.Cond) == "err != nil" && len(callsIn(end.Body, "Fatal")) == 1
	}

	builds := callsIn(mainFunc.Body, "extensionCores")
	require.Len(t, builds, 1, "main builds the facades once")
	require.Len(t, builds[0].Args, 4)
	assert.Equal(t, "extensions", identName(builds[0].Args[0]))
	assert.Equal(t, "db", identName(builds[0].Args[1]), "the facades read through the request pool")
	assert.Equal(t, "repos.Agent", types.ExprString(builds[0].Args[2]))
	facades, _ := statementOf(builds[0])
	require.NotEmpty(t, facades, "main keeps the facades extensionCores returns")

	jobStarts := callsIn(mainFunc.Body, "startExtensionJobs")
	require.Len(t, jobStarts, 1, "main starts the jobs once")
	require.Len(t, jobStarts[0].Args, 2)
	assert.Equal(t, "extensions", identName(jobStarts[0].Args[0]))
	assert.Equal(t, facades, identName(jobStarts[0].Args[1]), "the jobs are handed the facades main built")

	eventStarts := callsIn(mainFunc.Body, "startExtensionEvents")
	require.Len(t, eventStarts, 1, "main joins the events once")
	require.Len(t, eventStarts[0].Args, 3)
	assert.Equal(t, "extensions", identName(eventStarts[0].Args[0]))
	assert.Equal(t, facades, identName(eventStarts[0].Args[1]), "the events are handed the facades main built")
	assert.Equal(t, "services.Webhook", types.ExprString(eventStarts[0].Args[2]))

	assert.Less(t, builds[0].End(), jobStarts[0].Pos(), "the facades are built before the jobs start")
	assert.Less(t, builds[0].End(), eventStarts[0].Pos(), "the facades are built before the events are joined")

	// The names main gives the facades are not written again: no point is
	// handed a slice built somewhere else.
	for _, name := range []string{"extensionCore", "newExtensionCore"} {
		assert.Empty(t, callsIn(mainFunc.Body, name), "main builds no facade but through extensionCores")
	}

	listens := callsIn(mainFunc.Body, "Listen")
	require.Len(t, listens, 1)
	listenerStops := callsIn(mainFunc.Body, "shutdownGracefully")
	require.Len(t, listenerStops, 1)

	// The jobs: an error ends startup, the stop is deferred, and the start
	// stands after every start of the server's own and before the listener.
	stopJobs, afterJobs := statementOf(jobStarts[0])
	require.NotEmpty(t, stopJobs, "main keeps the stop of the jobs")
	require.True(t, endsStartup(afterJobs), "an error of startExtensionJobs ends startup")
	var deferred []*ast.DeferStmt
	var own []*ast.CallExpr
	ast.Inspect(mainFunc.Body, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.DeferStmt:
			if identName(node.Call.Fun) == stopJobs {
				deferred = append(deferred, node)
			}
		case *ast.CallExpr:
			var name string
			switch fn := node.Fun.(type) {
			case *ast.Ident:
				name = fn.Name
			case *ast.SelectorExpr:
				name = fn.Sel.Name
			}
			if serverJobStart.MatchString(name) && !strings.HasPrefix(name, "startExtension") {
				own = append(own, node)
			}
		}
		return true
	})
	require.Len(t, deferred, 1, "the stop of the jobs is deferred, once")
	assert.Less(t, afterJobs.End(), deferred[0].Pos())
	assert.Less(t, deferred[0].End(), listens[0].Pos(), "the stop is deferred before the server listens")
	assert.Len(t, callsIn(mainFunc.Body, stopJobs), 1, "the stop of the jobs is called nowhere else")

	require.GreaterOrEqual(t, len(own), 8, "main starts the server's own jobs with functions named start")
	var last token.Pos
	for _, start := range own {
		assert.Less(t, start.End(), jobStarts[0].Pos(), "%s stands after the start of the extensions' jobs", types.ExprString(start.Fun))
		last = max(last, start.End())
	}
	assert.Less(t, last, jobStarts[0].Pos(), "the jobs start after the last of the server's own job starts")
	assert.Less(t, jobStarts[0].End(), listens[0].Pos(), "the jobs start before the server listens")

	// The events: an error ends startup before the server listens, and the
	// stop is a statement of main after the listener's stop, not deferred.
	stopEvents, afterEvents := statementOf(eventStarts[0])
	require.NotEmpty(t, stopEvents, "main keeps the stop of the events")
	require.True(t, endsStartup(afterEvents), "an error of startExtensionEvents ends startup")
	assert.Less(t, afterEvents.End(), listens[0].Pos(), "the events are joined before the server listens")
	eventStops := callsIn(mainFunc.Body, stopEvents)
	require.Len(t, eventStops, 1, "the stop of the events is called once")
	var atTopLevel bool
	for _, stmt := range mainFunc.Body.List {
		if expr, ok := stmt.(*ast.ExprStmt); ok && expr.X == ast.Expr(eventStops[0]) {
			atTopLevel = true
		}
	}
	assert.True(t, atTopLevel, "the stop of the events is a statement of main, on every path of the shutdown")
	assert.Less(t, listenerStops[0].End(), eventStops[0].Pos(), "the events stop once the listener has stopped")
}
