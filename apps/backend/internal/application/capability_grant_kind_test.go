package application

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// The kind of the grants that matched a call: a person's when one of them
// names who gave it, automatic when there are some and none does.
func TestGrantKindOf(t *testing.T) {
	person := uuid.New()
	named := &domain.AgentCapability{CapabilityType: "db:*", GrantedBy: &person}
	unnamed := &domain.AgentCapability{CapabilityType: "db:read"}

	assert.Equal(t, GrantKindNone, grantKindOf(nil))
	assert.Equal(t, GrantKindNone, grantKindOf([]*domain.AgentCapability{nil}))
	assert.Equal(t, GrantKindAutomatic, grantKindOf([]*domain.AgentCapability{unnamed}))
	assert.Equal(t, GrantKindAutomatic, grantKindOf([]*domain.AgentCapability{unnamed, unnamed}))
	assert.Equal(t, GrantKindPerson, grantKindOf([]*domain.AgentCapability{named}))
	assert.Equal(t, GrantKindPerson, grantKindOf([]*domain.AgentCapability{unnamed, named}))
	assert.Equal(t, GrantKindPerson, grantKindOf([]*domain.AgentCapability{named, unnamed}))
}

// A report is written only under the context that carries it, and a context
// derived from that one writes to the same report.
func TestGrantReport(t *testing.T) {
	ReportGrantKind(context.Background(), GrantKindAutomatic) // no report: nothing to write

	var none *GrantReport
	assert.Equal(t, GrantKindNone, none.Kind())

	ctx, report := WithGrantReport(context.Background())
	assert.Equal(t, GrantKindNone, report.Kind())

	type key struct{}
	ReportGrantKind(context.WithValue(ctx, key{}, 1), GrantKindAutomatic)
	assert.Equal(t, GrantKindAutomatic, report.Kind())

	ReportGrantKind(ctx, GrantKindPerson)
	assert.Equal(t, GrantKindPerson, report.Kind())
}

// The execution mode of a call is the strictest one among the grants that match
// it. A mode that is not a known one, and grants that could not be read, are
// review and not readable.
func TestExecutionModeFor(t *testing.T) {
	grant := func(capability, mode string) *domain.AgentCapability {
		return &domain.AgentCapability{CapabilityType: capability, ExecutionMode: mode}
	}
	const auto, notify, review = domain.ExecutionModeAuto, domain.ExecutionModeNotify, domain.ExecutionModeReview
	for _, tc := range []struct {
		name     string
		grants   []*domain.AgentCapability
		err      error
		mode     string
		readable bool
	}{
		{"no grant", nil, nil, "", true},
		{"no grant that matches", []*domain.AgentCapability{nil, grant("db:write", review)}, nil, "", true},
		{"no mode", []*domain.AgentCapability{grant("db:read", "")}, nil, auto, true},
		{"auto", []*domain.AgentCapability{grant("db:read", auto)}, nil, auto, true},
		{"notify over auto", []*domain.AgentCapability{grant("db:*", notify), grant("db:read", auto)}, nil, notify, true},
		{"review over notify", []*domain.AgentCapability{grant("db:read", notify), grant("db:*", review)}, nil, review, true},
		{"unknown over notify", []*domain.AgentCapability{grant("db:read", "manual"), grant("db:*", notify), grant("db:*", auto)}, nil, review, false},
		{"review beside unknown", []*domain.AgentCapability{grant("db:read", "manual"), grant("db:*", review)}, nil, review, true},
		{"grants not read", nil, errors.New("no connection"), review, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mode, readable := (&AgentService{}).executionModeFor(tc.grants, tc.err, "db:read", "")
			assert.Equal(t, tc.mode, mode)
			assert.Equal(t, tc.readable, readable)
		})
	}
}

func TestGrantReport_ExecutionMode(t *testing.T) {
	ReportExecutionMode(context.Background(), domain.ExecutionModeReview, true) // no report: nothing to write

	var none *GrantReport
	ctx, report := WithGrantReport(context.Background())
	for _, r := range []*GrantReport{none, report} {
		mode, readable := r.ExecutionMode()
		assert.Empty(t, mode)
		assert.True(t, readable)
	}

	ReportExecutionMode(ctx, domain.ExecutionModeReview, false)
	mode, readable := report.ExecutionMode()
	assert.Equal(t, domain.ExecutionModeReview, mode)
	assert.False(t, readable)
}
