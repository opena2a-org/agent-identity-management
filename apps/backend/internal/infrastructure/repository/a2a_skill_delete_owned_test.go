package repository

// A2ASkillRepository.DeleteOwned is the one statement behind
// DELETE /api/v1/a2a/skills/:id. a2a_skills has no organization column, so the
// statement reaches the organization through the skill's agent, and takes the
// calling agent as a third condition. What it deletes in a database is
// asserted in the handlers' a2a_delete_skill_integration_test.go.

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The statement names every condition of the ownership: a change that drops
// one of them fails here.
func TestDeleteOwnedSkillStatementCarriesTheOwnership(t *testing.T) {
	statement := strings.Join(strings.Fields(deleteOwnedSkillSQL), " ")
	assert.Equal(t,
		"DELETE FROM a2a_skills s USING agents a WHERE s.id = $1 AND a.id = s.agent_id AND a.organization_id = $2 AND ($3::uuid IS NULL OR s.agent_id = $3::uuid)",
		statement)
}

func TestA2ASkillDeleteOwned(t *testing.T) {
	skill, org, agent := uuid.New(), uuid.New(), uuid.New()
	statement := regexp.QuoteMeta(deleteOwnedSkillSQL)

	t.Run("a user's delete binds NULL for the agent", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.ExpectExec(statement).WithArgs(skill, org, nil).WillReturnResult(sqlmock.NewResult(0, 1))

		deleted, err := NewA2ASkillRepository(db).DeleteOwned(context.Background(), skill, org, uuid.Nil)

		require.NoError(t, err)
		assert.True(t, deleted)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("an agent's delete binds the agent", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.ExpectExec(statement).WithArgs(skill, org, agent).WillReturnResult(sqlmock.NewResult(0, 1))

		deleted, err := NewA2ASkillRepository(db).DeleteOwned(context.Background(), skill, org, agent)

		require.NoError(t, err)
		assert.True(t, deleted)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("no row deleted is reported, not an error", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.ExpectExec(statement).WithArgs(skill, org, nil).WillReturnResult(sqlmock.NewResult(0, 0))

		deleted, err := NewA2ASkillRepository(db).DeleteOwned(context.Background(), skill, org, uuid.Nil)

		require.NoError(t, err)
		assert.False(t, deleted)
	})

	t.Run("a caller with no organization issues no statement", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		deleted, err := NewA2ASkillRepository(db).DeleteOwned(context.Background(), skill, uuid.Nil, agent)

		require.NoError(t, err)
		assert.False(t, deleted)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a store failure is an error", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.ExpectExec(statement).WillReturnError(errors.New("connection reset by peer"))

		deleted, err := NewA2ASkillRepository(db).DeleteOwned(context.Background(), skill, org, uuid.Nil)

		require.Error(t, err)
		assert.False(t, deleted)
	})
}
