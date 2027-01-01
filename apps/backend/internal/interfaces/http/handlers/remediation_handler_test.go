package handlers

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// storedFinding is a remediation store that holds one record, or none. The
// methods RecordFinding does not call are the nil interface's.
type storedFinding struct {
	domain.RemediationRepository
	record  *domain.RemediationRecord
	created []*domain.RemediationRecord
}

func (s *storedFinding) GetByFindingAndAgent(string, string) (*domain.RemediationRecord, error) {
	if s.record == nil {
		return nil, sql.ErrNoRows
	}
	return s.record, nil
}

func (s *storedFinding) Create(record *domain.RemediationRecord) error {
	s.created = append(s.created, record)
	return nil
}

// trackFinding posts one report and returns the answer's raw text and its
// members.
func trackFinding(t *testing.T, store *storedFinding) (string, map[string]interface{}) {
	t.Helper()
	app := fiber.New()
	app.Post("/track", NewRemediationHandler(application.NewRemediationService(store)).RecordFinding)
	req := httptest.NewRequest(fiber.MethodPost, "/track", strings.NewReader(
		`{"findingId":"PI-001","source":"second-source","agentIdentifier":"agent-a","initialScore":12,"initialSeverity":"low","metadata":{"note":"second"}}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, fiber.StatusCreated, resp.StatusCode, "body: %s", raw)
	var members map[string]interface{}
	require.NoError(t, json.Unmarshal(raw, &members))
	return string(raw), members
}

// POST /track for a finding that has a record already answers that record's
// id, finding id and status, and nothing else the earlier report stored.
func TestTrackAnswersAnOpenFindingWithItsIDAndStatusOnly(t *testing.T) {
	for _, status := range []domain.RemediationStatus{
		domain.RemediationStatusOpen, domain.RemediationStatusInProgress, domain.RemediationStatusWontFix,
	} {
		t.Run(string(status), func(t *testing.T) {
			score := 37
			stored := &domain.RemediationRecord{
				ID: uuid.New(), FindingID: "PI-001", Source: "first-source", SourceEventID: "first-event",
				AgentIdentifier: "agent-a", InitialScore: &score, InitialSeverity: "critical", Status: status,
				Metadata: map[string]interface{}{"note": "first"},
			}
			store := &storedFinding{record: stored}

			raw, members := trackFinding(t, store)
			assert.Equal(t, map[string]interface{}{
				"id": stored.ID.String(), "findingId": "PI-001", "status": string(status),
			}, members, "body: %s", raw)
			assert.Empty(t, store.created, "a second record was created")
		})
	}
}

// A newly created record is answered in full.
func TestTrackAnswersANewRecordInFull(t *testing.T) {
	store := &storedFinding{}
	raw, members := trackFinding(t, store)
	require.Len(t, store.created, 1)
	want, err := json.Marshal(store.created[0])
	require.NoError(t, err)
	assert.JSONEq(t, string(want), raw)
	assert.Equal(t, "second-source", members["source"])
	assert.Equal(t, float64(12), members["initialScore"])
	assert.Equal(t, map[string]interface{}{"note": "second"}, members["metadata"])
}
