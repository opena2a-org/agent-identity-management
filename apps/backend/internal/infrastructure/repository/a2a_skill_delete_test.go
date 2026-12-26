package repository

import (
	"context"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// The owner of a skill is read with the skill's agent's organization, from
// the agents row, in one statement keyed by the skill's row id.
func TestA2ASkillGetOwnerReadsTheAgentAndItsOrganization(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := NewA2ASkillRepository(db)
	skill, agent, org := uuid.New(), uuid.New(), uuid.New()

	const read = `SELECT s\.id, s\.agent_id, a\.organization_id\s+FROM a2a_skills s\s+JOIN agents a ON a\.id = s\.agent_id\s+WHERE s\.id = \$1`
	mock.ExpectQuery(read).WithArgs(skill).
		WillReturnRows(sqlmock.NewRows([]string{"id", "agent_id", "organization_id"}).AddRow(skill.String(), agent.String(), org.String()))
	owner, err := repo.GetOwner(context.Background(), skill)
	require.NoError(t, err)
	assert.Equal(t, &domain.A2ASkillOwner{ID: skill, AgentID: agent, OrganizationID: org}, owner)

	mock.ExpectQuery(read).WithArgs(skill).
		WillReturnRows(sqlmock.NewRows([]string{"id", "agent_id", "organization_id"}))
	owner, err = repo.GetOwner(context.Background(), skill)
	require.NoError(t, err, "no such skill is not an error")
	assert.Nil(t, owner)

	mock.ExpectQuery(read).WithArgs(skill).WillReturnError(errors.New("connection reset"))
	owner, err = repo.GetOwner(context.Background(), skill)
	require.Error(t, err)
	assert.Nil(t, owner)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// The delete names the skill's row and the agent that holds it, and says
// whether a row went.
func TestA2ASkillDeleteForAgentDeletesTheOneRowOfThatAgent(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := NewA2ASkillRepository(db)
	skill, agent := uuid.New(), uuid.New()

	const del = `DELETE FROM a2a_skills WHERE id = \$1 AND agent_id = \$2`
	mock.ExpectExec(del).WithArgs(skill, agent).WillReturnResult(sqlmock.NewResult(0, 1))
	deleted, err := repo.DeleteForAgent(context.Background(), skill, agent)
	require.NoError(t, err)
	assert.True(t, deleted)

	mock.ExpectExec(del).WithArgs(skill, agent).WillReturnResult(sqlmock.NewResult(0, 0))
	deleted, err = repo.DeleteForAgent(context.Background(), skill, agent)
	require.NoError(t, err)
	assert.False(t, deleted, "no row of that agent under that id")

	mock.ExpectExec(del).WithArgs(skill, agent).WillReturnError(errors.New("connection reset"))
	deleted, err = repo.DeleteForAgent(context.Background(), skill, agent)
	require.Error(t, err)
	assert.False(t, deleted)
	assert.NoError(t, mock.ExpectationsWereMet())
}
