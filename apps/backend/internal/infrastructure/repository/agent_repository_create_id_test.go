package repository

import (
	"database/sql/driver"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// agentInsertArgs expects the agent ID as the first INSERT argument, accepts
// any value for the next 37, verified_at last of them, and expects the three
// columns of an outside identity to be NULL: these agents have none.
func agentInsertArgs(id driver.Value) []driver.Value {
	return agentInsertArgsWithIdentity(id, nil, nil, nil)
}

// agentInsertArgsWithIdentity is agentInsertArgs with the three values the
// columns external_issuer, external_subject and enrollment_rule_id take.
func agentInsertArgsWithIdentity(id, issuer, subject, ruleID driver.Value) []driver.Value {
	args := []driver.Value{id}
	for i := 0; i < 37; i++ {
		args = append(args, sqlmock.AnyArg())
	}
	return append(args, issuer, subject, ruleID)
}

// A server-generated private key is encrypted bound to the agent's ID before
// the row is inserted, so Create must store the ID the caller assigned.
func TestAgentRepository_Create_KeepsCallerAssignedID(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	repo := NewAgentRepository(db)

	assigned := uuid.New()
	mock.ExpectExec("INSERT INTO agents").WithArgs(agentInsertArgs(assigned)...).
		WillReturnResult(sqlmock.NewResult(0, 1))

	agent := &domain.Agent{ID: assigned, OrganizationID: uuid.New(), Name: "kept-id", AgentType: domain.AgentTypeAI}
	require.NoError(t, repo.Create(agent))
	require.NoError(t, mock.ExpectationsWereMet())
	assert.Equal(t, assigned, agent.ID)
}

func TestAgentRepository_Create_AssignsIDWhenUnset(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	repo := NewAgentRepository(db)

	mock.ExpectExec("INSERT INTO agents").WithArgs(agentInsertArgs(sqlmock.AnyArg())...).
		WillReturnResult(sqlmock.NewResult(0, 1))

	agent := &domain.Agent{OrganizationID: uuid.New(), Name: "new-id", AgentType: domain.AgentTypeAI}
	require.NoError(t, repo.Create(agent))
	require.NoError(t, mock.ExpectationsWereMet())
	assert.NotEqual(t, uuid.Nil, agent.ID)
}

// An agent with an outside identity is inserted with the issuer, the subject
// and the rule's id as the last three arguments.
func TestAgentRepository_Create_StoresTheExternalIdentity(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	repo := NewAgentRepository(db)

	ruleID := uuid.New()
	mock.ExpectExec(`INSERT INTO agents \((?s:.*)external_issuer, external_subject, enrollment_rule_id\)`).
		WithArgs(agentInsertArgsWithIdentity(sqlmock.AnyArg(), "https://tokens.example.test", "job:pipeline-41:run-7", ruleID.String())...).
		WillReturnResult(sqlmock.NewResult(0, 1))

	agent := &domain.Agent{
		OrganizationID: uuid.New(), Name: "enrolled", AgentType: domain.AgentTypeCustom,
		ExternalIdentity: &domain.AgentExternalIdentity{
			Issuer: "https://tokens.example.test", Subject: "job:pipeline-41:run-7", EnrollmentRuleID: &ruleID,
		},
	}
	require.NoError(t, repo.Create(agent))
	require.NoError(t, mock.ExpectationsWereMet())
}

// Update names the columns it writes, and the three of an outside identity
// are not among them: they keep the values the enrolment stored.
func TestAgentRepository_Update_DoesNotWriteTheExternalIdentity(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	repo := NewAgentRepository(db)

	mock.ExpectExec(`^\s*UPDATE agents\s+SET (?s:.*)WHERE id = \$30\s*$`).WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, repo.Update(&domain.Agent{ID: uuid.New(), Name: "enrolled", AgentType: domain.AgentTypeCustom}))
	require.NoError(t, mock.ExpectationsWereMet())

	for _, column := range []string{"external_issuer", "external_subject", "enrollment_rule_id"} {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		mock.ExpectExec(`UPDATE agents(?s:.*)` + column).WillReturnResult(sqlmock.NewResult(0, 1))
		assert.Error(t, NewAgentRepository(db).Update(&domain.Agent{ID: uuid.New()}), "Update writes %s", column)
		_ = db.Close()
	}
}
