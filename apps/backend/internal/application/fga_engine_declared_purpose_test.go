package application

import (
	"database/sql/driver"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// The decision row keeps a request's declared purpose, as bound parameters,
// only when the deployment stores declared purposes; otherwise the three
// columns are NULL. An allow and a denial are recorded alike, and the decision
// is the same in every case.
func TestRecordAttestation_KeepsTheDeclaredPurposeOnlyWhenTheSettingIsOn(t *testing.T) {
	const text = `<b>%s</b> '; DROP TABLE access_attestations;--`
	purpose := &domain.AccessPurpose{Text: text, Ref: "task-42", Source: domain.AccessPurposeSourceRequest}
	noRef := &domain.AccessPurpose{Text: text, Source: domain.AccessPurposeSourceCredential}
	for _, tc := range []struct {
		name    string
		store   bool
		purpose *domain.AccessPurpose
		want    [3]driver.Value
	}{
		{name: "off, a purpose", purpose: purpose},
		{name: "off, no purpose"},
		{name: "on, no purpose", store: true},
		{name: "on, a purpose", store: true, purpose: purpose, want: [3]driver.Value{text, "task-42", "request"}},
		{name: "on, a purpose without a reference", store: true, purpose: noRef, want: [3]driver.Value{text, nil, "credential"}},
	} {
		for _, outcome := range []string{"ALLOW", "DENY"} {
			t.Run(tc.name+", "+outcome, func(t *testing.T) {
				engine, req, mock, logs := intentResultEngine(t, unreachableDaemon, "LOW")
				engine.SetStoreDeclaredPurpose(tc.store)
				req.Purpose = tc.purpose
				if outcome == "DENY" {
					engine.agentSvc.capabilityRepo.(*aim08CapabilityRepo).capability = "other:capability"
				}
				mock.ExpectQuery("INSERT INTO access_attestations .*declared_purpose, declared_purpose_ref, declared_purpose_source\\).* RETURNING id").
					WithArgs(req.AgentID, req.Capability, req.Resource, sqlmock.AnyArg(), outcome, sqlmock.AnyArg(),
						tc.want[0], tc.want[1], tc.want[2]).
					WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(uuid.NewString()))

				result := authorizeAndDrain(t, engine, req)

				assert.Equal(t, outcome, result.Outcome)
				require.NoError(t, mock.ExpectationsWereMet())
				assert.Zero(t, logs.count("failed to record access attestation"))
			})
		}
	}
}
