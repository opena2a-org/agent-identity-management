package repository

import (
	"database/sql/driver"
	"encoding/json"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// capturedMetadata accepts any metadata argument and keeps it.
type capturedMetadata struct{ value map[string]interface{} }

func (c *capturedMetadata) Match(v driver.Value) bool {
	raw, ok := v.([]byte)
	return ok && json.Unmarshal(raw, &c.value) == nil
}

// Create stores the flag from the event, never from its metadata, which may
// repeat what an agent sent.
func TestVerificationEventCreate_StoresTheFlagFromTheEventOnly(t *testing.T) {
	for _, warned := range []bool{true, false} {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		stored := &capturedMetadata{}
		args := make([]driver.Value, 30)
		for i := range args {
			args[i] = sqlmock.AnyArg()
		}
		args[27], args[29] = stored, "strict"
		mock.ExpectQuery(`INSERT INTO verification_events`).WithArgs(args...).
			WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(uuid.New().String(), time.Now()))

		require.NoError(t, NewVerificationEventRepository(db).Create(&domain.VerificationEvent{
			OrganizationID:     uuid.New(),
			Source:             domain.VerificationEventSourceService,
			AllowedWithWarning: warned,
			EnforcementMode:    domain.EnforcementModeStrict,
			Metadata:           map[string]interface{}{"allowedWithWarning": !warned, "enforcementMode": "monitoring", "resource": "trip"},
		}))
		want := map[string]interface{}{"resource": "trip"}
		if warned {
			want["allowedWithWarning"] = true
		}
		assert.Equal(t, want, stored.value)
	}
}

func TestReadRecordedOutcome(t *testing.T) {
	event := &domain.VerificationEvent{Metadata: map[string]interface{}{"allowedWithWarning": true, "enforcementMode": "monitoring"}}
	readRecordedOutcome(event)
	assert.True(t, event.AllowedWithWarning)
	assert.Equal(t, domain.EnforcementModeMonitoring, event.EnforcementMode)

	raw, err := json.Marshal(event)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"allowedWithWarning":true`)
	assert.Contains(t, string(raw), `"enforcementMode":"monitoring"`)

	event = &domain.VerificationEvent{}
	readRecordedOutcome(event)
	assert.False(t, event.AllowedWithWarning)
	assert.Empty(t, event.EnforcementMode)
}
