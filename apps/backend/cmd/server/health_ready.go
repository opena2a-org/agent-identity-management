package main

import (
	"context"
	"errors"
	"log"
	"regexp"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	infraatc "github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/atc"
)

// buildCommit is the commit the binary was built from, set by the linker:
// -ldflags "-X main.buildCommit=<40-hex git commit>". The Dockerfile of the
// published image (infrastructure/docker/Dockerfile.backend at the repository
// root) takes it as the COMMIT build argument; the quickstart Dockerfile under
// apps/backend takes it as GIT_COMMIT. A build that sets nothing, or anything
// other than a full lowercase 40-hex sha, reports "commit": null in the
// readiness body: the contract's value for a commit that is not known.
var buildCommit string

// buildVersion may be stamped the same way (-X main.buildVersion=<value>);
// the Dockerfile takes it as the VERSION build argument, which the publish
// workflow sets to the git ref name: the release tag, or the commit sha for a
// build that is not a tag. GET /health/ready and GET /api/v1/status report it
// through reportedVersion, so a release tag such as platform-v1.1.0 is
// reported as the bare semver 1.1.0, the version the image tag carries.
// Empty serialises as JSON null.
var buildVersion string

// buildSyncedFrom is set by -X main.buildSyncedFrom=<40-hex> and names the
// agent-identity-management commit the latest merged sync on the deploying
// branch was pulled from; protected paths may lag it, and the sync pull
// request's "Not carried" report is the record of what a sync did not carry.
// A build that sets nothing, or anything other than a full lowercase 40-hex
// sha, leaves "syncedFrom" out of the readiness body.
var buildSyncedFrom string

// servingRevision is the name of the Azure Container Apps revision the process
// runs in, "" where CONTAINER_APP_REVISION is unset or empty: config.Load
// reads that variable into Server.Revision, and main sets servingRevision from
// it before it registers GET /health/ready. A revision that changes only a
// secret binding serves the same commit as the revision it replaces; its name
// tells the two apart.
var servingRevision string

const (
	healthReadyService = "agent-identity-management"

	// healthReadyDBTimeout bounds the database ping; the base handler used an
	// unbounded db.Ping().
	healthReadyDBTimeout = 2 * time.Second
	// healthReadyRedisTimeout preserves the pre-existing 2 s bounded Redis ping.
	healthReadyRedisTimeout = 2 * time.Second
	// healthReadyDeadline is the handler's own overall deadline.
	healthReadyDeadline = 5 * time.Second
)

// Dependency statuses per apps/backend/contracts/health-ready.schema.json.
const (
	depStatusOK            = "ok"
	depStatusUnavailable   = "unavailable"
	depStatusNotConfigured = "notConfigured"
)

// reason is always one of these fixed strings, for revocationState one of the
// fixed words CRLRefresher.State returns, or for issuerRevocationList one of
// the fixed words IssuerRevocationList.State returns; driver error text (hosts,
// ports, dial errors) must never reach the response body.
const (
	reasonCheckFailed   = "dependency check failed"
	reasonCheckTimedOut = "dependency check timed out"
)

var buildCommitPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

type healthReadyDependency struct {
	Status    string `json:"status"`
	Required  bool   `json:"required"`
	LatencyMs *int64 `json:"latencyMs,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

type healthReadyBody struct {
	Ready        bool                             `json:"ready"`
	Service      string                           `json:"service"`
	Commit       *string                          `json:"commit"`
	Version      *string                          `json:"version"`
	Revision     string                           `json:"revision"`
	SyncedFrom   *string                          `json:"syncedFrom,omitempty"`
	CheckedAt    string                           `json:"checkedAt"`
	Degraded     bool                             `json:"degraded"`
	Dependencies map[string]healthReadyDependency `json:"dependencies"`
}

// runBoundedCheck runs check under a timeout and returns even when check
// ignores its context and never returns (the goroutine is abandoned; the
// select on ctx.Done() keeps the handler inside its deadline).
func runBoundedCheck(parent context.Context, timeout time.Duration, check func(context.Context) error) (status string, latencyMs int64, reason string) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	start := time.Now()
	done := make(chan error, 1)
	go func() { done <- check(ctx) }()

	select {
	case err := <-done:
		if err != nil {
			return depStatusUnavailable, time.Since(start).Milliseconds(), reasonCheckFailed
		}
		return depStatusOK, time.Since(start).Milliseconds(), ""
	case <-ctx.Done():
		return depStatusUnavailable, time.Since(start).Milliseconds(), reasonCheckTimedOut
	}
}

// errRedisStartupFailed is what the readiness check reports for a configured
// Redis whose startup connection failed: the service runs without it until a
// restart, so it stays unavailable even if Redis comes back.
var errRedisStartupFailed = errors.New("redis: configured but the startup connection failed")

// redisReadyCheck returns the readiness check for Redis. A nil result means
// no Redis is configured (notConfigured). A configured Redis whose startup
// connection failed (client nil) always fails the check, so it reads
// unavailable and degraded rather than notConfigured.
func redisReadyCheck(configured bool, client *redis.Client) func(context.Context) error {
	if client != nil {
		return func(ctx context.Context) error {
			return client.Ping(ctx).Err()
		}
	}
	if configured {
		return func(context.Context) error { return errRedisStartupFailed }
	}
	return nil
}

// revocationReadyCheck returns the readiness check of the revocation list. A
// nil result means no list is read (notConfigured): the server starts no
// refresher without REGISTRY_URL. The check is the refresher's State: whether
// the list held is fit to answer from and, when it is not, one reason word.
// It reads no address.
func revocationReadyCheck(refresher *infraatc.CRLRefresher) func() (bool, string) {
	if refresher == nil {
		return nil
	}
	return refresher.State
}

// issuerRevocationListReadyCheck returns the readiness check of the revocation
// list this server's own issuer signs: the list's State, which is ok or one
// fixed word, noList or overReaderBound. A nil result means the server builds
// no such list (notConfigured).
func issuerRevocationListReadyCheck(list *application.IssuerRevocationList) func() (bool, string) {
	if list == nil {
		return nil
	}
	return list.State
}

// newHealthReadyHandler builds GET /health/ready. checkDB is the required
// database ping; a nil checkRedis means Redis is not configured (it is
// optional; see redisReadyCheck), and a nil checkRevocation means no
// revocation list is read (it is optional; see revocationReadyCheck). The
// response is 200 iff every required dependency is ok; an unavailable
// optional dependency only sets degraded. checkRevocation reads state and is
// not timed, so its entry carries no latencyMs.
//
// checkIssuerRevocationList is the check of the dependency
// issuerRevocationList, the list this server's own issuer signs (see
// issuerRevocationListReadyCheck). It is optional and read the same way: not
// ok sets degraded and leaves ready alone. A call that passes none, or nil,
// reports it notConfigured.
//
// The route is served without authentication, so the body reports only the
// dependencies the service needs to answer requests. SIEM forwarding is not
// one of them: its delivery state is read on /metrics, as the gauge
// aim_siem_forwarding_failing, which requires METRICS_AUTH_TOKEN off loopback.
func newHealthReadyHandler(checkDB, checkRedis func(context.Context) error, checkRevocation func() (bool, string), checkIssuerRevocationList ...func() (bool, string)) fiber.Handler {
	return newHealthReadyHandlerWith(nil, checkDB, checkRedis, checkRevocation, checkIssuerRevocationList...)
}

// healthReadyExtensionChecks is the extensions' readiness checks, as
// readinessChecks collects them at startup.
type healthReadyExtensionChecks []extensionCheck

// newHealthReadyHandler is newHealthReadyHandlerWith with these checks. main
// builds the route through it, so the one call in main keeps the name and the
// four arguments, each in its place, that the tests of main read.
func (checks healthReadyExtensionChecks) newHealthReadyHandler(checkDB, checkRedis func(context.Context) error, checkRevocation func() (bool, string), checkIssuerRevocationList ...func() (bool, string)) fiber.Handler {
	return newHealthReadyHandlerWith(checks, checkDB, checkRedis, checkRevocation, checkIssuerRevocationList...)
}

// newHealthReadyHandlerWith is newHealthReadyHandler with the readiness
// checks of the extensions (see readinessChecks). With none the handler is
// the one newHealthReadyHandler builds.
//
// Each check gives one entry under its name. It is never required: a failed
// one sets degraded and leaves ready and the status code alone. Its reason is
// one of the two fixed ones; the probe's error goes to the log, when the
// check first fails and once when it is ok again, since the route is polled.
//
// The checks start when the handler starts, beside the fixed checks, each
// under its own bound, and are collected after them. A check that never
// answers holds the response for its bound at most, counted from the start.
func newHealthReadyHandlerWith(extensionChecks []extensionCheck, checkDB, checkRedis func(context.Context) error, checkRevocation func() (bool, string), checkIssuerRevocationList ...func() (bool, string)) fiber.Handler {
	var checkIssuerList func() (bool, string)
	if len(checkIssuerRevocationList) > 0 {
		checkIssuerList = checkIssuerRevocationList[0]
	}
	extensionChecks = append([]extensionCheck(nil), extensionChecks...)
	// failing[i] is whether extensionChecks[i] failed when last collected.
	var failingMu sync.Mutex
	failing := make([]bool, len(extensionChecks))
	type extensionResult struct {
		entry healthReadyDependency
		err   error
	}
	return func(c fiber.Ctx) error {
		ctx, cancel := context.WithTimeout(context.Background(), healthReadyDeadline)
		defer cancel()

		deps := make(map[string]healthReadyDependency, 4+len(extensionChecks))

		results := make([]chan extensionResult, len(extensionChecks))
		for i, check := range extensionChecks {
			results[i] = make(chan extensionResult, 1)
			go func() {
				entry, err := check.run(ctx)
				results[i] <- extensionResult{entry: entry, err: err}
			}()
		}

		dbStatus, dbLatency, dbReason := runBoundedCheck(ctx, healthReadyDBTimeout, checkDB)
		deps["database"] = healthReadyDependency{
			Status:    dbStatus,
			Required:  true,
			LatencyMs: &dbLatency,
			Reason:    dbReason,
		}

		degraded := false
		if checkRedis == nil {
			deps["redis"] = healthReadyDependency{Status: depStatusNotConfigured, Required: false}
		} else {
			redisStatus, redisLatency, redisReason := runBoundedCheck(ctx, healthReadyRedisTimeout, checkRedis)
			deps["redis"] = healthReadyDependency{
				Status:    redisStatus,
				Required:  false,
				LatencyMs: &redisLatency,
				Reason:    redisReason,
			}
			degraded = redisStatus == depStatusUnavailable
		}

		if checkRevocation == nil {
			deps["revocationState"] = healthReadyDependency{Status: depStatusNotConfigured, Required: false}
		} else if ok, reason := checkRevocation(); ok {
			deps["revocationState"] = healthReadyDependency{Status: depStatusOK, Required: false}
		} else {
			deps["revocationState"] = healthReadyDependency{Status: depStatusUnavailable, Required: false, Reason: reason}
			degraded = true
		}

		if checkIssuerList == nil {
			deps["issuerRevocationList"] = healthReadyDependency{Status: depStatusNotConfigured, Required: false}
		} else if ok, reason := checkIssuerList(); ok {
			deps["issuerRevocationList"] = healthReadyDependency{Status: depStatusOK, Required: false}
		} else {
			deps["issuerRevocationList"] = healthReadyDependency{Status: depStatusUnavailable, Required: false, Reason: reason}
			degraded = true
		}

		for i, check := range extensionChecks {
			result := <-results[i]
			deps[check.name] = result.entry
			if result.err != nil {
				degraded = true
			}
			failingMu.Lock()
			was := failing[i]
			failing[i] = result.err != nil
			failingMu.Unlock()
			logf := check.logf
			if logf == nil {
				logf = log.Printf
			}
			switch {
			case result.err != nil && !was:
				logf("Readiness: extension %q: check %q failed: %v", check.extension, check.name, result.err)
			case result.err == nil && was:
				logf("Readiness: extension %q: check %q is ok again", check.extension, check.name)
			}
		}

		ready := dbStatus == depStatusOK
		status := fiber.StatusOK
		if !ready {
			status = fiber.StatusServiceUnavailable
		}

		c.Set(fiber.HeaderCacheControl, "no-store")
		return c.Status(status).JSON(healthReadyBody{
			Ready:        ready,
			Service:      healthReadyService,
			Commit:       stampedCommit(),
			Version:      stampedVersion(),
			Revision:     servingRevision,
			SyncedFrom:   stampedSyncedFrom(),
			CheckedAt:    time.Now().UTC().Format(time.RFC3339),
			Degraded:     degraded,
			Dependencies: deps,
		})
	}
}

// stampedCommit returns the build-time commit when it is a full 40-hex SHA,
// nil (JSON null) otherwise.
func stampedCommit() *string {
	if !buildCommitPattern.MatchString(buildCommit) {
		return nil
	}
	commit := buildCommit
	return &commit
}

// stampedSyncedFrom returns the build-time sync source when it is a full
// 40-hex SHA, nil otherwise; the field's omitempty then leaves the key out of
// the body rather than serialising null or an empty string.
func stampedSyncedFrom() *string {
	if !buildCommitPattern.MatchString(buildSyncedFrom) {
		return nil
	}
	syncedFrom := buildSyncedFrom
	return &syncedFrom
}

// releaseTagPattern matches a platform release tag (platform-v1.1.0, with an
// optional pre-release or build suffix) and the legacy bare v1.1.0 form, and
// captures the semver after the prefix. SDK tags (sdk-ts-v2.0.0) carry another
// prefix and do not match: they never build the platform images.
var releaseTagPattern = regexp.MustCompile(`^(?:platform-)?v([0-9]+\.[0-9]+\.[0-9]+(?:[-+][0-9A-Za-z.+-]*)?)$`)

// reportedVersion is the version both routes report for a stamped
// buildVersion: the bare semver when the stamp is a release tag, the stamp as
// it is otherwise (a commit sha, the Dockerfile's "dev" default), nil (JSON
// null) for an unstamped build.
func reportedVersion(stamped string) *string {
	if stamped == "" {
		return nil
	}
	version := stamped
	if m := releaseTagPattern.FindStringSubmatch(stamped); m != nil {
		version = m[1]
	}
	return &version
}

func stampedVersion() *string {
	return reportedVersion(buildVersion)
}
