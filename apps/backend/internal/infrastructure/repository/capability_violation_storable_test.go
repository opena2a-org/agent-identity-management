package repository

import (
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// storableArg matches an insert argument PostgreSQL accepts as text or JSONB:
// valid UTF-8 with no NUL byte and no escape of one. It keeps what it saw.
type storableArg struct{ seen *string }

func (a storableArg) Match(v driver.Value) bool {
	var text string
	switch value := v.(type) {
	case string:
		text = value
	case []byte:
		text = string(value)
	default:
		return false
	}
	*a.seen = text
	// An escaped backslash before u0000 is text, not the escape of a NUL byte.
	withoutEscapedBackslashes := strings.ReplaceAll(text, `\\`, "")
	return utf8.ValidString(text) && !strings.Contains(text, "\x00") && !strings.Contains(withoutEscapedBackslashes, `\u0000`)
}

// A request cannot leave its violation unrecorded by naming something the
// insert refuses: a NUL byte or bytes that are not UTF-8 in the capability,
// the metadata or the cause, or a capability wider than its column.
func TestCapabilityRepository_CreateViolation_WritesWhatTheColumnsCanHold(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	repo := NewCapabilityRepository(sqlx.NewDb(db, "postgres"))
	agentID := uuid.New()

	var capability, metadata, sourceIP, causeRef string
	mock.ExpectExec(`INSERT INTO capability_violations`).
		WithArgs(sqlmock.AnyArg(), agentID, storableArg{&capability}, sqlmock.AnyArg(), "high", -10, true,
			storableArg{&sourceIP}, storableArg{&metadata}, sqlmock.AnyArg(),
			"tool_result", storableArg{&causeRef}, "unproven", 0.0).
		WillReturnResult(sqlmock.NewResult(0, 1))

	ip := "10.0.0.7\x00"
	violation := &domain.CapabilityViolation{
		AgentID:             agentID,
		AttemptedCapability: "db:write\x00" + strings.Repeat("é", 200) + "\xff",
		Severity:            "high",
		TrustScoreImpact:    -10,
		IsBlocked:           true,
		SourceIP:            &ip,
		RequestMetadata: map[string]interface{}{
			"note\x00":  "first\x00second",
			"nested":    map[string]interface{}{"list": []interface{}{"a\x00", 7, true, nil, "\xffz"}},
			`literal`:   `a backslash-u text \u0000 stays`,
			"untouched": "tool call 3 — résumé",
		},
		Cause: domain.ViolationCause{Kind: domain.ViolationCauseToolResult, Ref: "tool\x00call", Standing: domain.ViolationCauseUnproven},
	}
	require.NoError(t, repo.CreateViolation(violation))
	require.NoError(t, mock.ExpectationsWereMet())

	assert.Equal(t, attemptedCapabilityColumnWidth, utf8.RuneCountInString(capability))
	assert.True(t, strings.HasPrefix(capability, "db:write\uFFFDé"))
	assert.Equal(t, "10.0.0.7\uFFFD", sourceIP)
	assert.Equal(t, "tool\uFFFDcall", causeRef)

	var stored map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(metadata), &stored))
	assert.Equal(t, "first\uFFFDsecond", stored["note\uFFFD"])
	assert.Equal(t, []interface{}{"a\uFFFD", float64(7), true, nil, "\uFFFDz"}, stored["nested"].(map[string]interface{})["list"])
	assert.Equal(t, "tool call 3 — résumé", stored["untouched"])
	// The six characters backslash, u, 0, 0, 0, 0 are text, not a NUL byte.
	assert.Regexp(t, regexp.MustCompile(`^a backslash-u text .u0000 stays$`), stored["literal"])

	// The record in hand is as the request made it: only what is written changes.
	assert.Equal(t, "tool\x00call", violation.Cause.Ref)
}

// What PostgreSQL can hold is written as it is.
func TestStorableViolationText_LeavesStorableTextAlone(t *testing.T) {
	for _, text := range []string{"", "db:write", "tool call 3 — résumé", "日本語", `C:\share\file`, "line one\nline two"} {
		assert.Equal(t, text, storableViolationText(text))
	}
	assert.Nil(t, storableViolationValue(nil))
	assert.Equal(t, map[string]interface{}(nil), storableViolationValue(map[string]interface{}(nil)))
}

// The score write reports the stored score before it and after it, read in
// the statement that wrote it under a lock on the agent's row.
func TestAgentRepository_UpdateTrustScoreReturningChange(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	repo := NewAgentRepository(db)
	agentID := uuid.New()

	mock.ExpectQuery(`(?s)UPDATE agents\s+SET trust_score = \$1, updated_at = \$2\s+FROM \(SELECT id, trust_score FROM agents WHERE id = \$3 FOR UPDATE\) held.*RETURNING`).
		WithArgs(0.72, sqlmock.AnyArg(), agentID).
		WillReturnRows(sqlmock.NewRows([]string{"before", "after"}).AddRow("0.7200", "0.7200"))
	before, after, err := repo.UpdateTrustScoreReturningChange(agentID, 0.72)
	require.NoError(t, err)
	assert.Equal(t, 0.72, before, "another request had already written 0.72")
	assert.Equal(t, 0.72, after)
	assert.Equal(t, 0.0, domain.AppliedPenaltyBetween(before, after))

	mock.ExpectQuery(`UPDATE agents`).WithArgs(0.72, sqlmock.AnyArg(), agentID).
		WillReturnRows(sqlmock.NewRows([]string{"before", "after"}))
	_, _, err = repo.UpdateTrustScoreReturningChange(agentID, 0.72)
	assert.ErrorIs(t, err, sql.ErrNoRows, "an agent that does not exist stores nothing")

	require.NoError(t, mock.ExpectationsWereMet())
}
