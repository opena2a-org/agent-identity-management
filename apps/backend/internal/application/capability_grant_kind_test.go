package application

import (
	"context"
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
