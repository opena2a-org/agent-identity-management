// Package health is the readiness point. An extension that implements
// Checker has its named checks shown in the body of GET /health/ready, each
// under its name in the body's dependencies.
//
// A check of an extension is never required. Its entry says required false.
// When it fails the body says degraded, and ready and the status code stay
// what the server's own database check decides. The body carries no text of
// the extension: a failed check reports one of the server's two fixed
// reasons, and the probe's error goes to the server's log.
package health

import "context"

// Check is one named readiness check.
//
// Name has the form of an extension's name, lower-case letters, digits and
// hyphens, and is at most 64 characters. A name the server uses, or one
// another check uses, is refused at startup, and so is a nil Probe.
//
// Probe is handed a context that ends after two seconds. A probe that has not
// answered by then reads as failed.
type Check struct {
	Name  string                          // the key in the body's dependencies
	Probe func(ctx context.Context) error // a nil error reads as ok
}

// Checker is implemented by an extension that has readiness checks. The
// server calls ReadinessChecks once, at startup: an extension cannot add or
// drop a check while the server runs.
type Checker interface {
	ReadinessChecks() []Check
}
