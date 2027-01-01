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

// GrantReport receives the kind of grant that matched one call. The caller of
// VerifyCapability makes one with WithGrantReport and reads it afterwards.
type GrantReport struct {
	mu   sync.Mutex
	kind GrantKind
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

type grantReportKey struct{}

// WithGrantReport returns a context under which VerifyCapability reports the
// kind of grant that matched the call, and the report it writes to.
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
