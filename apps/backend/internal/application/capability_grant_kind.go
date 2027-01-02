package application

import (
	"context"
	"sync"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// GrantKind is the kind of grant that matched a call VerifyCapability decided.
type GrantKind string

const (
	// GrantKindNone: no grant of the agent matched the call, or the decision
	// ended before the grants were read.
	GrantKindNone GrantKind = ""
	// GrantKindPerson: a grant that matched names who gave it
	// (AgentCapability.GrantedBy is set), whichever path set it.
	GrantKindPerson GrantKind = "person"
	// GrantKindAutomatic: every grant that matched names no one, which is how
	// a capability an agent registers for itself is granted in monitoring mode.
	GrantKindAutomatic GrantKind = "automatic"
)

// GrantReport receives the kind of grant that matched one call and the
// execution mode those grants give it. The caller of VerifyCapability makes one
// with WithGrantReport and reads it afterwards.
type GrantReport struct {
	mu             sync.Mutex
	kind           GrantKind
	executionMode  string
	modeUnreadable bool
}

// Kind is the kind reported, GrantKindNone when nothing was. A nil report
// holds GrantKindNone.
func (r *GrantReport) Kind() GrantKind {
	if r == nil {
		return GrantKindNone
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.kind
}

// ExecutionMode is the execution mode of the grants that matched the call, and
// whether it could be read. A mode that could not be read is review. The mode
// is empty, and readable, when no grant matched or nothing was reported. A nil
// report holds the same.
func (r *GrantReport) ExecutionMode() (mode string, readable bool) {
	if r == nil {
		return "", true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.executionMode, !r.modeUnreadable
}

type grantReportKey struct{}

// WithGrantReport returns a context under which VerifyCapability reports the
// kind of grant that matched the call and its execution mode, and the report it
// writes to.
func WithGrantReport(ctx context.Context) (context.Context, *GrantReport) {
	report := &GrantReport{}
	return context.WithValue(ctx, grantReportKey{}, report), report
}

// ReportGrantKind writes kind to the report ctx carries. It does nothing when
// ctx carries none.
func ReportGrantKind(ctx context.Context, kind GrantKind) {
	report, _ := ctx.Value(grantReportKey{}).(*GrantReport)
	if report == nil {
		return
	}
	report.mu.Lock()
	defer report.mu.Unlock()
	report.kind = kind
}

// ReportExecutionMode writes the execution mode of the grants that matched a
// call to the report ctx carries. It does nothing when ctx carries none.
func ReportExecutionMode(ctx context.Context, mode string, readable bool) {
	report, _ := ctx.Value(grantReportKey{}).(*GrantReport)
	if report == nil {
		return
	}
	report.mu.Lock()
	defer report.mu.Unlock()
	report.executionMode = mode
	report.modeUnreadable = !readable
}

// executionModeFor is the execution mode the agent's grants give a call, and
// whether it could be read: the strictest mode among the grants that match the
// call (review, then notify, then auto), or empty when none matches. A grant
// with no mode is in auto mode. A mode that is not a known one, and grants that
// could not be read (readErr), are review and not readable.
func (s *AgentService) executionModeFor(grants []*domain.AgentCapability, readErr error, capability, resource string) (mode string, readable bool) {
	if readErr != nil {
		return domain.ExecutionModeReview, false
	}
	readable = true
	for _, grant := range grants {
		if grant == nil || !s.matchesCapability(capability, resource, grant.CapabilityType) {
			continue
		}
		switch grant.ExecutionMode {
		case domain.ExecutionModeReview:
			return domain.ExecutionModeReview, true
		case domain.ExecutionModeNotify:
			if mode != domain.ExecutionModeReview {
				mode = domain.ExecutionModeNotify
			}
		case domain.ExecutionModeAuto, "":
			if mode == "" {
				mode = domain.ExecutionModeAuto
			}
		default:
			mode, readable = domain.ExecutionModeReview, false
		}
	}
	return mode, readable
}

// grantKindOf is the kind of the grants that matched a call: GrantKindPerson
// when one of them names who gave it, GrantKindAutomatic when there are some
// and none does, GrantKindNone when there are none.
func grantKindOf(matched []*domain.AgentCapability) GrantKind {
	kind := GrantKindNone
	for _, grant := range matched {
		if grant == nil {
			continue
		}
		if grant.GrantedBy != nil {
			return GrantKindPerson
		}
		kind = GrantKindAutomatic
	}
	return kind
}
