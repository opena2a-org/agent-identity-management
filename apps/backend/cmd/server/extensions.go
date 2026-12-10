package main

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/opena2a-org/agent-identity-management/apps/backend/ext/health"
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
