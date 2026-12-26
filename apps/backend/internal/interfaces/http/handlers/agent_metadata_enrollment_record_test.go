package handlers

// POST /api/v1/agents and PUT /api/v1/agents/:id through the server's own
// handler and agent service. The member `workloadEnrollment` of an agent's
// metadata is the record of which workload enrolment rule and subject made
// the agent. The create route stores none, and the update route neither sets,
// changes nor removes the one a stored agent holds. Neither route answers an
// error for a request that carries the member.

import (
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

// enrollmentRecordMember is the metadata member, spelled out here so the test
// does not follow a change of the service's constant.
const enrollmentRecordMember = "workloadEnrollment"

func TestCreateAgent_StoresNoWorkloadEnrollmentRecordFromTheRequest(t *testing.T) {
	record := `{"ruleId":"0b6f2a1e-3c55-4d0a-9d0e-8a5f1c2b3d4e","issuer":"https://tokens.example.test","subject":"job:pipeline-41:run-7"}`
	cases := []struct {
		name     string
		metadata string
		// members are further members of the request body, each with its comma.
		members string
		want    map[string]interface{}
	}{
		{
			name:     "the member beside another member",
			metadata: `{"workloadEnrollment":` + record + `,"department":"reports"}`,
			want:     map[string]interface{}{"department": "reports"},
		},
		{
			name:     "the snake_case spelling of the member",
			metadata: `{"workload_enrollment":` + strings.ReplaceAll(record, "ruleId", "rule_id") + `,"department":"reports"}`,
			want:     map[string]interface{}{"department": "reports"},
		},
		{
			// The request has no member that asks for the record to be kept.
			name:     "the member beside body members named after the service's option",
			metadata: `{"workloadEnrollment":` + record + `,"department":"reports"}`,
			members:  `"keepWorkloadEnrollmentRecord":true,"keep_workload_enrollment_record":true,`,
			want:     map[string]interface{}{"department": "reports"},
		},
		{
			name:     "the member alone",
			metadata: `{"workloadEnrollment":` + record + `}`,
			want:     map[string]interface{}{},
		},
		{
			name:     "metadata without the member",
			metadata: `{"department":"reports","model":"m-1"}`,
			want:     map[string]interface{}{"department": "reports", "model": "m-1"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := &registeringAgentRepo{}
			body := `{"name":"report-runner","displayName":"Report Runner","agentType":"ai_agent",` + tc.members + `"metadata":` + tc.metadata + `}`

			status, answer := postCreateAgent(t, repo, body)

			require.Equal(t, fiber.StatusCreated, status, "a registration that carries the member is not refused: %v", answer)
			require.Len(t, repo.inserted, 1)
			assert.NotContains(t, repo.inserted[0].Metadata, enrollmentRecordMember)
			assert.Equal(t, tc.want, repo.inserted[0].Metadata)
		})
	}
}

// updatedAgentRepo stands in for the agents table with one stored agent. An
// update replaces the row, as the whole-row update does.
type updatedAgentRepo struct {
	domain.AgentRepository
	stored  *domain.Agent
	updates int
}

func (r *updatedAgentRepo) GetByID(id uuid.UUID) (*domain.Agent, error) {
	copied := *r.stored
	return &copied, nil
}

func (r *updatedAgentRepo) Update(agent *domain.Agent) error {
	copied := *agent
	r.stored = &copied
	r.updates++
	return nil
}

// putUpdateAgent puts body to UpdateAgent as a signed-in user of the stored
// agent's organization, with the server's agent service over repo.
func putUpdateAgent(t *testing.T, repo *updatedAgentRepo, body string) int {
	t.Helper()
	agentService := application.NewAgentService(repo, failingTrustCalculator{}, nil, nil, nil, nil, nil, nil, nil, nil, &MockOrganizationRepository{}, nil)
	handler := NewAgentHandlerWithInterfaces(
		agentService,
		&MockMCPServiceImpl{},
		&MockAuditServiceImpl{},
		&MockAPIKeyServiceImpl{},
		nil,
		&MockAlertServiceImpl{},
		&MockVerificationEventServiceImpl{},
		&MockCapabilityServiceImpl{},
		&MockTagServiceImpl{},
		&MockOrganizationRepository{},
		&MockMCPAttestationServiceImpl{},
	)
	app := createTestAppWithAuth(handler, repo.stored.OrganizationID, uuid.New())
	app.Put("/api/v1/agents/:id", handler.UpdateAgent)

	req := httptest.NewRequest("PUT", "/api/v1/agents/"+repo.stored.ID.String(), strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	_, err = io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode
}

func storedAgentWithMetadata(metadata map[string]interface{}) *updatedAgentRepo {
	return &updatedAgentRepo{stored: &domain.Agent{
		ID:             uuid.New(),
		OrganizationID: uuid.New(),
		Name:           "report-runner",
		DisplayName:    "Report Runner",
		AgentType:      domain.AgentTypeAI,
		Status:         domain.AgentStatusPending,
		Metadata:       metadata,
	}}
}

func TestUpdateAgent_SetsNoWorkloadEnrollmentRecordFromTheRequest(t *testing.T) {
	record := `{"ruleId":"0b6f2a1e-3c55-4d0a-9d0e-8a5f1c2b3d4e","issuer":"https://tokens.example.test","subject":"job:pipeline-41:run-7"}`
	for name, metadata := range map[string]string{
		"camelCase":  `{"workloadEnrollment":` + record + `,"department":"reports"}`,
		"snake_case": `{"workload_enrollment":` + record + `,"department":"reports"}`,
	} {
		t.Run(name, func(t *testing.T) {
			repo := storedAgentWithMetadata(map[string]interface{}{"department": "billing"})

			status := putUpdateAgent(t, repo, `{"metadata":`+metadata+`}`)

			require.Equal(t, fiber.StatusOK, status, "an update that carries the member is not refused")
			require.Equal(t, 1, repo.updates)
			assert.Equal(t, map[string]interface{}{"department": "reports"}, repo.stored.Metadata)
		})
	}

	t.Run("an agent with no metadata", func(t *testing.T) {
		repo := storedAgentWithMetadata(nil)

		status := putUpdateAgent(t, repo, `{"metadata":{"workloadEnrollment":`+record+`}}`)

		require.Equal(t, fiber.StatusOK, status)
		assert.Equal(t, map[string]interface{}{}, repo.stored.Metadata)
	})
}

func TestUpdateAgent_KeepsTheWorkloadEnrollmentRecordTheAgentHolds(t *testing.T) {
	// The record as the agents table answers it: decoded from JSON.
	storedRecord := func(t *testing.T) (interface{}, []byte) {
		t.Helper()
		raw := []byte(`{"issuer":"https://tokens.example.test","ruleId":"0b6f2a1e-3c55-4d0a-9d0e-8a5f1c2b3d4e","subject":"job:pipeline-41:run-7"}`)
		var record interface{}
		require.NoError(t, json.Unmarshal(raw, &record))
		return record, raw
	}
	recordBytes := func(t *testing.T, repo *updatedAgentRepo) []byte {
		t.Helper()
		require.Contains(t, repo.stored.Metadata, enrollmentRecordMember, "the update removed the record")
		raw, err := json.Marshal(repo.stored.Metadata[enrollmentRecordMember])
		require.NoError(t, err)
		return raw
	}

	cases := []struct {
		name string
		body string
		// others are the stored members beside the record.
		others map[string]interface{}
	}{
		{
			name:   "new metadata without the member",
			body:   `{"metadata":{"department":"reports","model":"m-2"}}`,
			others: map[string]interface{}{"department": "reports", "model": "m-2"},
		},
		{
			name:   "new metadata with another record",
			body:   `{"metadata":{"workloadEnrollment":{"ruleId":"11111111-2222-4333-8444-555555555555","issuer":"https://elsewhere.example.test","subject":"job:other"},"department":"reports"}}`,
			others: map[string]interface{}{"department": "reports"},
		},
		{
			name:   "new metadata whose member is null",
			body:   `{"metadata":{"workload_enrollment":null,"department":"reports"}}`,
			others: map[string]interface{}{"department": "reports"},
		},
		{
			name:   "an empty metadata object",
			body:   `{"metadata":{}}`,
			others: map[string]interface{}{},
		},
		{
			name:   "no metadata",
			body:   `{"description":"Runs the nightly reports"}`,
			others: map[string]interface{}{"department": "billing"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			record, raw := storedRecord(t)
			repo := storedAgentWithMetadata(map[string]interface{}{enrollmentRecordMember: record, "department": "billing"})

			status := putUpdateAgent(t, repo, tc.body)

			require.Equal(t, fiber.StatusOK, status)
			require.Equal(t, 1, repo.updates)
			assert.Equal(t, string(raw), string(recordBytes(t, repo)), "the stored record changed")
			others := map[string]interface{}{}
			for member, value := range repo.stored.Metadata {
				if member != enrollmentRecordMember {
					others[member] = value
				}
			}
			assert.Equal(t, tc.others, others)
		})
	}
}
