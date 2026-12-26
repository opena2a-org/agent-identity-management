package main

import (
	"database/sql/driver"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// The statement the background expiry runs. A pending event is stored with
// status 'pending' and no result, so the statement matches it by those two
// columns and by its age; an approved one is matched by its result and its age.
const wantExpireVerificationsSQL = `
	UPDATE verification_events
	SET
		result = 'expired',
		status = CASE
			WHEN result IS NULL THEN 'timeout'
			ELSE status
		END,
		reason = CASE
			WHEN result IS NULL OR result = 'pending' THEN 'Pending verification expired after 1 hour (automatic)'
			WHEN result = 'verified' THEN 'Approved access expired after 24 hours (automatic)'
			ELSE 'Access expired automatically'
		END,
		metadata = (CASE WHEN jsonb_typeof(metadata) = 'object' THEN metadata ELSE '{}'::jsonb END) || jsonb_build_object(
			'expiredAt', $1::text,
			'originalResult', COALESCE(result, 'pending'),
			'expirationReason', 'automatic_background_cleanup'
		),
		updated_at = NOW()
	WHERE
		(status = 'pending' AND result IS NULL AND created_at < $2)
		OR
		(result = 'pending' AND created_at < $2)
		OR
		(result = 'verified' AND created_at < $3)
	RETURNING id
`

// capturedTime matches a statement argument that is a time, and keeps it.
type capturedTime struct{ at *time.Time }

func (c capturedTime) Match(v driver.Value) bool {
	at, ok := v.(time.Time)
	if ok {
		*c.at = at
	}
	return ok
}

// The background expiry sends that statement with the pending bound one
// pending window before now and the approved bound 24 hours before now.
func TestExpireOldVerifications_ExpiresAPendingEventByStatusAndWindow(t *testing.T) {
	db, mock := newSeedMock(t)
	logs := captureLog(t)

	var pendingBound, approvedBound time.Time
	mock.ExpectQuery(`^`+regexp.QuoteMeta(strings.TrimSpace(wantExpireVerificationsSQL))+`$`).
		WithArgs(sqlmock.AnyArg(), capturedTime{&pendingBound}, capturedTime{&approvedBound}).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("one").AddRow("two"))

	before := time.Now()
	if err := expireOldVerifications(db); err != nil {
		t.Fatalf("expireOldVerifications: %v", err)
	}
	after := time.Now()

	if domain.PendingVerificationWindow != time.Hour {
		t.Fatalf("the pending window is %s, and the statement's reason text says 1 hour", domain.PendingVerificationWindow)
	}
	for name, bound := range map[string]struct {
		got time.Time
		age time.Duration
	}{
		"pending":  {pendingBound, domain.PendingVerificationWindow},
		"approved": {approvedBound, 24 * time.Hour},
	} {
		if bound.got.Before(before.Add(-bound.age)) || bound.got.After(after.Add(-bound.age)) {
			t.Errorf("the %s bound is %s, want %s before the time of the run", name, bound.got, bound.age)
		}
	}
	if !strings.Contains(logs.String(), "Expired 2 verification(s)") {
		t.Errorf("log does not report the expired count:\n%s", logs.String())
	}
}
