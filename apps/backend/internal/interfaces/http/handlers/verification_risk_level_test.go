package handlers

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The risk level a verification records is the server's: the higher of the
// level detected from the capability and the level the request names. These
// tests read what the handler stores and answers for both body forms.

// riskLevelFixture is a verification handler whose agent holds no grant for
// what it asks and whose capability check allows it, so an action that is not
// low risk raises the alert for an action that ran without a grant. It keeps
// the audit entries, alerts and verification events the handler writes.
type riskLevelFixture struct {
	app    *fiber.App
	signer *statementSigner

	mu     sync.Mutex
	audits []*domain.AuditLog
	alerts []*domain.Alert
	events []*application.CreateVerificationEventRequest
}

func newRiskLevelFixture(t *testing.T) *riskLevelFixture {
	t.Helper()
	f := &riskLevelFixture{signer: newStatementSigner(t)}
	agent := &domain.Agent{
		ID:             f.signer.agentID,
		OrganizationID: uuid.New(),
		Name:           "risk-agent",
		DisplayName:    "Risk Agent",
		Status:         domain.AgentStatusVerified,
		PublicKey:      f.signer.registeredKey(),
		TrustScore:     0.8,
	}

	agentSvc := &MockAgentServiceForVerificationImpl{
		CreateSecurityAlertFunc: func(_ context.Context, alert *domain.Alert) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.alerts = append(f.alerts, alert)
			return nil
		},
	}
	agentSvc.GetAgentFunc = func(_ context.Context, id uuid.UUID) (*domain.Agent, error) {
		copied := *agent
		return &copied, nil
	}
	agentSvc.VerifyCapabilityFunc = func(context.Context, uuid.UUID, string, string, map[string]interface{}, string) (bool, string, uuid.UUID, error) {
		return true, "", uuid.New(), nil
	}
	agentSvc.HasCapabilityNoAlertFunc = func(context.Context, uuid.UUID, string, string) (bool, error) {
		return false, nil
	}

	handler := NewVerificationHandlerWithInterfaces(
		agentSvc,
		&MockAuditServiceForVerificationImpl{LogFunc: func(_ context.Context, entry *domain.AuditLog) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.audits = append(f.audits, entry)
			return nil
		}},
		&MockAlertServiceForVerificationImpl{},
		&MockVerificationEventServiceForVerificationImpl{
			CreateVerificationEventFunc: func(_ context.Context, _ domain.VerificationEventSource, req *application.CreateVerificationEventRequest) (*domain.VerificationEvent, error) {
				f.mu.Lock()
				defer f.mu.Unlock()
				f.events = append(f.events, req)
				return &domain.VerificationEvent{ID: uuid.New()}, nil
			},
		},
		&MockOrganizationRepositoryerImpl{GetByIDFunc: func(id uuid.UUID) (*domain.Organization, error) {
			return &domain.Organization{ID: id, EnforcementMode: domain.EnforcementModeStrict}, nil
		}},
	).WithActionRequestNonces(newMemoryAdmitter())

	f.app = fiber.New()
	f.app.Post(sdkVerificationsPath, handler.CreateVerification)
	return f
}

// statement is a signed action-request statement for capability; extra is
// appended to the signed payload's members.
func (f *riskLevelFixture) statement(t *testing.T, capability, extra string) []byte {
	t.Helper()
	payload := fmt.Sprintf(`{"action_type":"%s","agent_id":"%s","resource":"orders","timestamp":"%s","nonce":"%s"%s}`,
		capability, f.signer.agentID, time.Now().UTC().Format("2006-01-02T15:04:05.000000Z"), newTestNonce(t), extra)
	return f.signer.statement(payload)
}

// olderBody is the older body form for capability, signed over the five
// members that form signs. extra holds members added to the body outside the
// signed message.
func (f *riskLevelFixture) olderBody(t *testing.T, capability string, extra map[string]any) []byte {
	t.Helper()
	timestamp := time.Now().UTC().Format("2006-01-02T15:04:05.000000") + "Z"
	message := fmt.Sprintf(`{"action_type": "%s", "agent_id": "%s", "context": {}, "resource": null, "timestamp": "%s"}`,
		capability, f.signer.agentID, timestamp)
	members := map[string]any{
		"agentId":    f.signer.agentID.String(),
		"capability": capability,
		"resource":   nil,
		"context":    map[string]any{},
		"timestamp":  timestamp,
		"signature":  base64.StdEncoding.EncodeToString(ed25519.Sign(f.signer.priv, []byte(message))),
		"publicKey":  *f.signer.registeredKey(),
	}
	for k, v := range extra {
		members[k] = v
	}
	body, err := json.Marshal(members)
	require.NoError(t, err)
	return body
}

func (f *riskLevelFixture) post(t *testing.T, body []byte) (int, []byte) {
	t.Helper()
	req := httptest.NewRequest("POST", sdkVerificationsPath, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := f.app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, out
}

// recorded is what one accepted request left behind.
type recordedRiskLevel struct {
	answer VerificationResponse
	audit  *domain.AuditLog
	event  *application.CreateVerificationEventRequest
	alerts []*domain.Alert
}

// accept posts body, requires it to be approved and returns what it recorded.
func (f *riskLevelFixture) accept(t *testing.T, body []byte) recordedRiskLevel {
	t.Helper()
	f.mu.Lock()
	f.audits, f.alerts, f.events = nil, nil, nil
	f.mu.Unlock()

	status, out := f.post(t, body)
	require.Equal(t, fiber.StatusCreated, status, string(out))

	var rec recordedRiskLevel
	require.NoError(t, json.Unmarshal(out, &rec.answer))
	f.mu.Lock()
	defer f.mu.Unlock()
	require.Len(t, f.audits, 1)
	require.Len(t, f.events, 1)
	rec.audit, rec.event, rec.alerts = f.audits[0], f.events[0], f.alerts
	return rec
}

// requireStoredLevel checks the level in the answer, the audit entry and the
// verification event, and the flag that says where it came from.
func requireStoredLevel(t *testing.T, rec recordedRiskLevel, level string, autoDetected bool) {
	t.Helper()
	assert.Equal(t, level, rec.answer.RiskLevel, "the answer")
	assert.Equal(t, autoDetected, rec.answer.RiskAutoDetected, "the answer's riskAutoDetected")
	assert.Equal(t, level, rec.audit.Metadata["riskLevel"], "the audit entry")
	assert.Equal(t, autoDetected, rec.audit.Metadata["riskAutoDetected"], "the audit entry's riskAutoDetected")
	assert.Equal(t, level, rec.event.Metadata["riskLevel"], "the verification event")
	assert.Equal(t, autoDetected, rec.event.Metadata["riskAutoDetected"], "the verification event's riskAutoDetected")
}

// A signed statement that names a lower risk_level than the server detects
// for its capability is stored and answered with the detected level.
func TestCreateVerification_StatementNamingALowerLevelStoresTheDetectedLevel(t *testing.T) {
	f := newRiskLevelFixture(t)
	require.Equal(t, domain.RiskLevelCritical, domain.DetectRiskLevelWithoutOverride("payment:process"))

	for _, named := range []string{"low", "medium", "high", "LOW", " low "} {
		t.Run(named, func(t *testing.T) {
			extra, err := json.Marshal(named)
			require.NoError(t, err)
			rec := f.accept(t, f.statement(t, "payment:process", `,"risk_level":`+string(extra)))
			requireStoredLevel(t, rec, domain.RiskLevelCritical, true)
		})
	}
}

// On the older body form the top-level riskLevel is outside the signed
// message. Naming a lower level there changes nothing: the stored level is the
// detected one. So does naming none, an empty one or an unknown word.
func TestCreateVerification_OlderBodyNamingALowerLevelStoresTheDetectedLevel(t *testing.T) {
	f := newRiskLevelFixture(t)

	for name, extra := range map[string]map[string]any{
		"low":          {"riskLevel": "low"},
		"mixed case":   {"riskLevel": "Low"},
		"unknown word": {"riskLevel": "none"},
		"empty":        {"riskLevel": ""},
		"missing":      nil,
	} {
		t.Run(name, func(t *testing.T) {
			rec := f.accept(t, f.olderBody(t, "payment:process", extra))
			requireStoredLevel(t, rec, domain.RiskLevelCritical, true)
		})
	}

	// A riskLevel that is not a string is answered as any body the route
	// cannot bind, and records nothing.
	t.Run("wrong type", func(t *testing.T) {
		f.mu.Lock()
		f.audits, f.alerts, f.events = nil, nil, nil
		f.mu.Unlock()

		status, out := f.post(t, f.olderBody(t, "payment:process", map[string]any{"riskLevel": 1}))
		assert.Equal(t, fiber.StatusBadRequest, status)
		assert.JSONEq(t, `{"error":"Invalid request body"}`, string(out))
		f.mu.Lock()
		defer f.mu.Unlock()
		assert.Empty(t, f.audits)
		assert.Empty(t, f.events)
		assert.Empty(t, f.alerts)
	})
}

// A request that names a higher level than the detected one stores the higher
// level, in any letter case, on both body forms.
func TestCreateVerification_NamingAHigherLevelStoresTheHigherLevel(t *testing.T) {
	f := newRiskLevelFixture(t)
	require.Equal(t, domain.RiskLevelLow, domain.DetectRiskLevelWithoutOverride("weather:fetch"))

	t.Run("signed statement", func(t *testing.T) {
		rec := f.accept(t, f.statement(t, "weather:fetch", `,"risk_level":"Critical"`))
		requireStoredLevel(t, rec, domain.RiskLevelCritical, false)
	})
	t.Run("older body", func(t *testing.T) {
		rec := f.accept(t, f.olderBody(t, "weather:fetch", map[string]any{"riskLevel": "HIGH"}))
		requireStoredLevel(t, rec, domain.RiskLevelHigh, false)
	})
	t.Run("older body, lower case", func(t *testing.T) {
		rec := f.accept(t, f.olderBody(t, "weather:fetch", map[string]any{"riskLevel": "medium"}))
		requireStoredLevel(t, rec, domain.RiskLevelMedium, false)
	})
}

// An action that is not low risk, allowed without a grant, raises its alert
// whatever level the request names, and the alert's severity is the server's.
func TestCreateVerification_AlertForAnActionWithoutAGrantIsRaisedWhenTheRequestNamesLow(t *testing.T) {
	f := newRiskLevelFixture(t)

	check := func(t *testing.T, rec recordedRiskLevel) {
		t.Helper()
		require.Len(t, rec.alerts, 1, "the alert for an action that ran without a grant")
		alert := rec.alerts[0]
		assert.Equal(t, domain.AlertSecurityBreach, alert.AlertType)
		assert.Equal(t, domain.AlertSeverityCritical, alert.Severity)
		assert.Equal(t, domain.RiskLevelCritical, alert.Metadata["riskLevel"])
		assert.Equal(t, "approved", alert.Metadata["status"])
	}

	t.Run("signed statement", func(t *testing.T) {
		check(t, f.accept(t, f.statement(t, "payment:process", `,"risk_level":"low"`)))
	})
	t.Run("older body", func(t *testing.T) {
		check(t, f.accept(t, f.olderBody(t, "payment:process", map[string]any{"riskLevel": "low"})))
	})
	// A risk_level in the context is not the request's level and lowers nothing.
	t.Run("context names low", func(t *testing.T) {
		check(t, f.accept(t, f.statement(t, "payment:process", `,"context":{"risk_level":"low"},"risk_level":"low"`)))
	})
}

// The severity an action type's name gives is raised by a risk_level in the
// request's context and never lowered by it.
func TestVerificationHandler_determineAlertSeverity_ContextRaisesNeverLowers(t *testing.T) {
	handler := &VerificationHandler{}

	for _, tt := range []struct {
		name       string
		actionType string
		context    map[string]interface{}
		riskLevel  string
		expected   domain.AlertSeverity
	}{
		{"context low does not lower a critical action", "delete_data", map[string]interface{}{"risk_level": "low"}, "", domain.AlertSeverityCritical},
		{"context medium does not lower a high action", "write_database", map[string]interface{}{"risk_level": "medium"}, "", domain.AlertSeverityHigh},
		{"context info does not lower a warning action", "read_file", map[string]interface{}{"risk_level": "info"}, "", domain.AlertSeverityWarning},
		{"context high raises a warning action", "read_file", map[string]interface{}{"risk_level": "HIGH"}, "", domain.AlertSeverityHigh},
		{"context unknown word is ignored", "delete_data", map[string]interface{}{"risk_level": "none"}, "", domain.AlertSeverityCritical},
		{"context of another type is ignored", "delete_data", map[string]interface{}{"risk_level": 0}, "", domain.AlertSeverityCritical},
		{"the level passed in decides over the context", "read_file", map[string]interface{}{"risk_level": "low"}, "critical", domain.AlertSeverityCritical},
		{"an unknown level passed in falls to the action type", "delete_data", map[string]interface{}{"risk_level": "low"}, "none", domain.AlertSeverityCritical},
	} {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, handler.determineAlertSeverity(tt.actionType, tt.context, tt.riskLevel))
		})
	}
}

// The list of pending requests shows the level the server stored for each
// request, never one named in the request's context; an event that holds no
// stored level, or one that is not a known level, shows medium.
func TestListPendingVerifications_RiskLevelIsTheStoredServerLevel(t *testing.T) {
	orgID := uuid.New()
	agentID := uuid.New()
	agentName := "risk-agent"
	action := "payment:process"
	event := func(metadata map[string]interface{}) *domain.VerificationEvent {
		return &domain.VerificationEvent{
			ID:             uuid.New(),
			OrganizationID: orgID,
			AgentID:        &agentID,
			InitiatorName:  &agentName,
			Action:         &action,
			Status:         domain.VerificationEventStatusPending,
			CreatedAt:      time.Now(),
			Metadata:       metadata,
		}
	}
	events := []*domain.VerificationEvent{
		// The server stored critical; the request's context names low.
		event(map[string]interface{}{
			"riskLevel": "critical",
			"context":   map[string]interface{}{"risk_level": "low"},
		}),
		// No stored level: neither risk_level nor the context is read.
		event(map[string]interface{}{
			"risk_level": "low",
			"context":    map[string]interface{}{"risk_level": "critical"},
		}),
		// A stored value that is not one of the four levels.
		event(map[string]interface{}{"riskLevel": "tiny"}),
		event(map[string]interface{}{"riskLevel": 3}),
		// No metadata at all.
		event(nil),
		event(map[string]interface{}{"riskLevel": "low"}),
		event(map[string]interface{}{"riskLevel": "high"}),
	}

	handler := NewVerificationHandlerWithInterfaces(
		&MockAgentServiceForVerificationImpl{},
		&MockAuditServiceForVerificationImpl{},
		&MockAlertServiceForVerificationImpl{},
		&MockVerificationEventServiceForVerificationImpl{
			SearchVerificationsFunc: func(context.Context, uuid.UUID, domain.VerificationQueryParams) ([]*domain.VerificationEvent, int, *domain.VerificationStatusCounts, error) {
				return events, len(events), &domain.VerificationStatusCounts{Pending: len(events)}, nil
			},
		},
		&MockOrganizationRepositoryerImpl{},
	)
	app := fiber.New()
	app.Get("/admin/verifications/pending", func(c fiber.Ctx) error {
		c.Locals("organization_id", orgID)
		return handler.ListPendingVerifications(c)
	})

	resp, err := app.Test(httptest.NewRequest("GET", "/admin/verifications/pending", nil))
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, fiber.StatusOK, resp.StatusCode)
	var listed PendingVerificationListResponse
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&listed))

	require.Len(t, listed.Verifications, len(events))
	var levels []string
	for _, v := range listed.Verifications {
		levels = append(levels, v.RiskLevel)
	}
	assert.Equal(t, []string{"critical", "medium", "medium", "medium", "medium", "low", "high"}, levels)
}

// POST /agents/:id/verify-capability: a riskLevel lower than the level
// detected for the capability leaves the stored level, the answered level and
// the alert's severity at the detected one; a higher one raises all three.
func TestAgentHandler_VerifyCapability_NamedRiskLevelRaisesNeverLowers(t *testing.T) {
	require.Equal(t, domain.RiskLevelHigh, domain.DetectRiskLevelWithoutOverride("file:delete"))

	for _, tt := range []struct {
		name         string
		body         string
		level        string
		autoDetected bool
		severity     domain.AlertSeverity
	}{
		{"low", `{"capability":"file:delete","resource":"/etc/passwd","riskLevel":"low"}`, "high", true, domain.AlertSeverityHigh},
		{"medium in mixed case", `{"capability":"file:delete","resource":"/etc/passwd","riskLevel":"Medium"}`, "high", true, domain.AlertSeverityHigh},
		{"unknown word", `{"capability":"file:delete","resource":"/etc/passwd","riskLevel":"none"}`, "high", true, domain.AlertSeverityHigh},
		{"empty", `{"capability":"file:delete","resource":"/etc/passwd","riskLevel":""}`, "high", true, domain.AlertSeverityHigh},
		{"missing", `{"capability":"file:delete","resource":"/etc/passwd"}`, "high", true, domain.AlertSeverityHigh},
		{"null", `{"capability":"file:delete","resource":"/etc/passwd","riskLevel":null}`, "high", true, domain.AlertSeverityHigh},
		{"critical in mixed case", `{"capability":"file:delete","resource":"/etc/passwd","riskLevel":"CRITICAL"}`, "critical", false, domain.AlertSeverityCritical},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rec := verifyCapabilityRiskRecords(t, tt.body)
			require.Equal(t, fiber.StatusForbidden, rec.status, string(rec.answer))

			var answer map[string]interface{}
			require.NoError(t, json.Unmarshal(rec.answer, &answer))
			assert.Equal(t, tt.level, answer["riskLevel"], "the answer")
			assert.Equal(t, tt.autoDetected, answer["riskAutoDetected"], "the answer's riskAutoDetected")

			require.Len(t, rec.audits, 1)
			assert.Equal(t, tt.level, rec.audits[0].Metadata["riskLevel"], "the audit entry")
			assert.Equal(t, tt.autoDetected, rec.audits[0].Metadata["riskAutoDetected"])
			require.Len(t, rec.events, 1)
			assert.Equal(t, tt.level, rec.events[0]["riskLevel"], "the verification event")
			assert.Equal(t, tt.autoDetected, rec.events[0]["riskAutoDetected"])

			require.Len(t, rec.alerts, 1)
			assert.Equal(t, tt.severity, rec.alerts[0].Severity, "the alert's severity")
			assert.Contains(t, rec.alerts[0].Description, "(risk: "+tt.level+")")
		})
	}

	// A riskLevel that is not a string is answered as any body the route
	// cannot bind, and records nothing.
	t.Run("wrong type", func(t *testing.T) {
		rec := verifyCapabilityRiskRecords(t, `{"capability":"file:delete","resource":"/etc/passwd","riskLevel":1}`)
		assert.Equal(t, fiber.StatusBadRequest, rec.status)
		assert.JSONEq(t, `{"error":"Invalid request body"}`, string(rec.answer))
		assert.Empty(t, rec.audits)
		assert.Empty(t, rec.events)
		assert.Empty(t, rec.alerts)
	})
}

type verifyCapabilityRecords struct {
	status int
	answer []byte
	audits []*domain.AuditLog
	events []map[string]interface{}
	alerts []*domain.Alert
}

// verifyCapabilityRiskRecords posts body to verify-capability for an agent
// with no granted capabilities, which the capability check denies, and
// returns the answer and what the handler wrote.
func verifyCapabilityRiskRecords(t *testing.T, body string) verifyCapabilityRecords {
	t.Helper()
	orgID, userID, agentID := uuid.New(), uuid.New(), uuid.New()

	var rec verifyCapabilityRecords
	handler := NewAgentHandlerWithInterfaces(
		&MockAgentServiceImpl{
			GetAgentFunc: func(context.Context, uuid.UUID) (*domain.Agent, error) {
				return &domain.Agent{
					ID:             agentID,
					OrganizationID: orgID,
					Name:           "test-agent",
					DisplayName:    "Test Agent",
					Status:         domain.AgentStatusVerified,
				}, nil
			},
			VerifyCapabilityFunc: func(context.Context, uuid.UUID, string, string, map[string]interface{}, string) (bool, string, uuid.UUID, error) {
				return false, application.NoGrantedCapabilitiesDenialReason(domain.EnforcementModeStrict), uuid.New(), nil
			},
		},
		&MockMCPServiceImpl{},
		&MockAuditServiceImpl{
			LogVerificationFunc: func(_ context.Context, entry *domain.AuditLog) error {
				rec.audits = append(rec.audits, entry)
				return nil
			},
		},
		&MockAPIKeyServiceImpl{},
		nil,
		&MockAlertServiceImpl{
			CreateAlertFunc: func(_ context.Context, alert *domain.Alert) error {
				rec.alerts = append(rec.alerts, alert)
				return nil
			},
		},
		&MockVerificationEventServiceImpl{
			LogVerificationEventFunc: func(_ context.Context, _ domain.VerificationEventSource, _ uuid.UUID, _ uuid.UUID, _ domain.VerificationProtocol, _ domain.VerificationType, _ domain.VerificationEventStatus, _ int, _ domain.InitiatorType, _ *uuid.UUID, metadata map[string]interface{}) (*domain.VerificationEvent, error) {
				rec.events = append(rec.events, metadata)
				return &domain.VerificationEvent{ID: uuid.New()}, nil
			},
		},
		&MockCapabilityServiceImpl{},
		&MockTagServiceImpl{},
		&MockOrganizationRepository{},
		&MockMCPAttestationServiceImpl{},
	)

	app := createTestAppWithAuth(handler, orgID, userID)
	app.Post("/agents/:id/verify-capability", handler.VerifyCapability)

	req := httptest.NewRequest("POST", "/agents/"+agentID.String()+"/verify-capability", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	rec.status = resp.StatusCode
	rec.answer, err = io.ReadAll(resp.Body)
	require.NoError(t, err)
	return rec
}
