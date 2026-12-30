package handlers

import (
	"bytes"
	"crypto/ed25519"
	"database/sql/driver"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// plantedPurpose is a declared purpose holding markup, format verbs, a
// template expression and a statement terminator. It is kept byte for byte and
// never interpreted.
const plantedPurpose = `<script>alert("p")</script> %s %n %x {0} ${jndi:x} '; DROP TABLE access_attestations;--`

// The attestation statement: today's six columns, then the three of the
// declared purpose, each a bound parameter.
const attestationInsert = `INSERT INTO access_attestations \(agent_id, capability, resource_path, attributes_accessed, fga_outcome, fga_steps_triggered, declared_purpose, declared_purpose_ref, declared_purpose_source\)\s+VALUES \(\$1, \$2, \$3, \$4, \$5, \$6, \$7, \$8, \$9\)\s+RETURNING id$`

// expectAttestation expects the decision row of an allowed db:read of
// customers, holding the given purpose, reference and source; nil is NULL.
func expectAttestation(purpose, ref, source driver.Value) func(sqlmock.Sqlmock) {
	return func(mock sqlmock.Sqlmock) {
		mock.ExpectQuery(attestationInsert).
			WithArgs(sqlmock.AnyArg(), "db:read", "customers", "{}", "ALLOW", sqlmock.AnyArg(), purpose, ref, source).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(uuid.NewString()))
	}
}

// expectAttestationWithoutPurpose expects the row of a decision that keeps no
// purpose: the three columns are NULL.
func expectAttestationWithoutPurpose(mock sqlmock.Sqlmock) {
	expectAttestation(nil, nil, nil)(mock)
}

// signedVerificationBody is the body of a verification of db:read on
// customers, signed as the SDK signs it, with extra members added outside the
// signed message.
func signedVerificationBody(t *testing.T, agentID uuid.UUID, pub ed25519.PublicKey, priv ed25519.PrivateKey, extra map[string]interface{}) []byte {
	t.Helper()
	req := VerificationRequest{
		AgentID:    agentID.String(),
		Capability: "db:read",
		Resource:   "customers",
		Context:    map[string]interface{}{},
		Timestamp:  strconv.FormatInt(time.Now().Unix(), 10),
		PublicKey:  base64.StdEncoding.EncodeToString(pub),
	}
	message, err := verificationSigningMessage(req)
	require.NoError(t, err)
	req.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(priv, message))
	raw, err := json.Marshal(req)
	require.NoError(t, err)
	var body map[string]interface{}
	require.NoError(t, json.Unmarshal(raw, &body))
	for k, v := range extra {
		body[k] = v
	}
	raw, err = json.Marshal(body)
	require.NoError(t, err)
	return raw
}

// postVerification posts a signedVerificationBody and returns the status and
// the raw answer.
func (fa *fgaVerificationApp) postVerification(t *testing.T, agent *domain.Agent, pub ed25519.PublicKey, priv ed25519.PrivateKey, extra map[string]interface{}) (int, []byte) {
	t.Helper()
	raw := signedVerificationBody(t, agent.ID, pub, priv, extra)
	httpReq := httptest.NewRequest("POST", "/api/v1/sdk-api/verifications", bytes.NewReader(raw))
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := fa.app.Test(httpReq)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	answer, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, answer
}

// answerMembers decodes an approved verification's answer and takes out the
// values of the two members that differ from call to call: the verification's
// id and the time its approval ends.
func answerMembers(t *testing.T, raw []byte) map[string]interface{} {
	t.Helper()
	var decoded map[string]interface{}
	require.NoError(t, json.Unmarshal(raw, &decoded), string(raw))
	for _, perCall := range []string{"id", "expiresAt"} {
		require.Contains(t, decoded, perCall)
		decoded[perCall] = "per call"
	}
	return decoded
}

func purposeVerificationCase(store bool, expect func(sqlmock.Sqlmock)) fgaVerificationCase {
	return fgaVerificationCase{
		mode: domain.EnforcementModeStrict, allowed: true, reason: fgaAllowReason,
		storePurpose: store, expect: expect,
	}
}

func TestCreateVerification_WithTheSettingOnADeclaredPurposeIsStoredUnchanged(t *testing.T) {
	pub, priv := mustKeypair(t)
	agent := refusalAgent(domain.AgentStatusVerified, pub)
	// The decision's row keeps the text, the reference and the source.
	fa := newFGAVerificationApp(t, agent, purposeVerificationCase(true,
		expectAttestation(plantedPurpose, "task-42", domain.AccessPurposeSourceRequest)))

	code, raw := fa.postVerification(t, agent, pub, priv, map[string]interface{}{
		"declaredPurpose": plantedPurpose,
		"purposeRef":      "task-42",
	})
	require.Equal(t, fiber.StatusCreated, code, string(raw))
	assert.NotContains(t, string(raw), "alert(", "the answer carries nothing of the purpose")
	assert.NotContains(t, string(raw), "declaredPurpose")
	without := newFGAVerificationApp(t, agent, purposeVerificationCase(true, expectAttestationWithoutPurpose))
	_, rawWithout := without.postVerification(t, agent, pub, priv, nil)
	assert.Equal(t, answerMembers(t, rawWithout), answerMembers(t, raw), "the answer is the one a request without a purpose gets")

	// The audit entry and the verification event keep it, byte for byte, so the
	// audit export and the agent's timeline carry it.
	entry := fa.decisionAudit(t)
	assert.Equal(t, plantedPurpose, entry.Metadata[domain.AccessPurposeMetadataKey], "kept byte for byte")
	assert.Equal(t, "task-42", entry.Metadata[domain.AccessPurposeRefMetadataKey])
	assert.Equal(t, domain.AccessPurposeSourceRequest, entry.Metadata[domain.AccessPurposeSourceMetadataKey])
	require.Len(t, fa.events, 1)
	assert.Equal(t, plantedPurpose, fa.events[0].Metadata[domain.AccessPurposeMetadataKey])

	// No span carries it.
	for _, s := range fa.recorder.Ended() {
		for _, kv := range s.Attributes() {
			assert.NotContains(t, kv.Value.Emit(), "alert(", "span %s attribute %s", s.Name(), kv.Key)
		}
	}
}

func TestCreateVerification_WithTheSettingAtItsDefaultADeclaredPurposeIsDropped(t *testing.T) {
	pub, priv := mustKeypair(t)
	agent := refusalAgent(domain.AgentStatusVerified, pub)

	without := newFGAVerificationApp(t, agent, purposeVerificationCase(false, expectAttestationWithoutPurpose))
	codeWithout, rawWithout := without.postVerification(t, agent, pub, priv, nil)
	require.Equal(t, fiber.StatusCreated, codeWithout, string(rawWithout))

	with := newFGAVerificationApp(t, agent, purposeVerificationCase(false, expectAttestationWithoutPurpose))
	codeWith, rawWith := with.postVerification(t, agent, pub, priv, map[string]interface{}{
		"declaredPurpose": plantedPurpose,
		"purposeRef":      "task-42",
	})
	require.Equal(t, fiber.StatusCreated, codeWith, string(rawWith))

	assert.Equal(t, answerMembers(t, rawWithout), answerMembers(t, rawWith), "the answer is the one a request without a purpose gets")
	for _, key := range domain.AccessPurposeMetadataKeys {
		assert.NotContains(t, with.decisionAudit(t).Metadata, key)
		require.Len(t, with.events, 1)
		assert.NotContains(t, with.events[0].Metadata, key)
	}
	assert.Equal(t, metadataKeys(without.decisionAudit(t).Metadata), metadataKeys(with.decisionAudit(t).Metadata),
		"the audit entry has the members it has without a purpose")
}

func TestCreateVerification_WithoutAPurposeTheRowAndTheAnswerAreTodaysWithTheSettingOn(t *testing.T) {
	pub, priv := mustKeypair(t)
	agent := refusalAgent(domain.AgentStatusVerified, pub)

	off := newFGAVerificationApp(t, agent, purposeVerificationCase(false, expectAttestationWithoutPurpose))
	codeOff, rawOff := off.postVerification(t, agent, pub, priv, nil)
	on := newFGAVerificationApp(t, agent, purposeVerificationCase(true, expectAttestationWithoutPurpose))
	codeOn, rawOn := on.postVerification(t, agent, pub, priv, nil)

	require.Equal(t, fiber.StatusCreated, codeOff, string(rawOff))
	require.Equal(t, codeOff, codeOn)
	assert.Equal(t, answerMembers(t, rawOff), answerMembers(t, rawOn))
	assert.Equal(t, metadataKeys(off.decisionAudit(t).Metadata), metadataKeys(on.decisionAudit(t).Metadata))
	for _, key := range domain.AccessPurposeMetadataKeys {
		assert.NotContains(t, on.decisionAudit(t).Metadata, key)
	}
}

func metadataKeys(metadata map[string]interface{}) map[string]bool {
	keys := make(map[string]bool, len(metadata))
	for k := range metadata {
		keys[k] = true
	}
	return keys
}

func atxWithStatement(statement string) map[string]interface{} {
	return map[string]interface{}{
		"version":         "1.1",
		"declaredPurpose": map[string]interface{}{"category": "data-analysis", "statement": statement},
	}
}

func TestCreateVerification_RefusesADeclaredPurposeItCannotKeep(t *testing.T) {
	for _, tc := range []struct {
		name  string
		extra map[string]interface{}
		want  string
	}{
		{
			name:  "over the bound",
			extra: map[string]interface{}{"declaredPurpose": strings.Repeat("a", domain.MaxAccessPurposeLength+1)},
			want:  "Invalid declared purpose: declaredPurpose is longer than 280 characters",
		},
		{
			name:  "empty",
			extra: map[string]interface{}{"declaredPurpose": "   "},
			want:  "Invalid declared purpose: declaredPurpose is empty",
		},
		{
			name:  "a reference over its bound",
			extra: map[string]interface{}{"declaredPurpose": "summarise the ticket", "purposeRef": strings.Repeat("r", domain.MaxAccessPurposeRefLength+1)},
			want:  "Invalid declared purpose: purposeRef is longer than 128 characters",
		},
		{
			name:  "an ATX that is not an object",
			extra: map[string]interface{}{"declaredPurpose": "summarise the ticket", "atx": "eyJ"},
			want:  "Invalid declared purpose: atx is not an ATX credential object",
		},
		{
			name:  "an ATX whose statement disagrees",
			extra: map[string]interface{}{"declaredPurpose": "wire the funds " + plantedPurpose, "atx": atxWithStatement("summarise the ticket")},
			want:  "Invalid declared purpose: declaredPurpose differs from the declaredPurpose statement of the presented ATX",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pub, priv := mustKeypair(t)
			agent := refusalAgent(domain.AgentStatusVerified, pub)
			// The setting does not change a refusal.
			for _, store := range []bool{false, true} {
				fa := newFGAVerificationApp(t, agent, purposeVerificationCase(store, nil))
				code, raw := fa.postVerification(t, agent, pub, priv, tc.extra)
				require.Equal(t, fiber.StatusBadRequest, code, string(raw))
				var decoded map[string]interface{}
				require.NoError(t, json.Unmarshal(raw, &decoded))
				assert.Equal(t, tc.want, decoded["error"])
				assert.NotContains(t, string(raw), "alert(", "the reason never quotes the purpose")
				assert.Zero(t, fa.verified, "refused before any decision")
				assert.Empty(t, fa.audits)
			}
		})
	}
}

func TestCreateVerification_ReadsThePurposeFromAPresentedATX(t *testing.T) {
	for _, tc := range []struct {
		name  string
		extra map[string]interface{}
	}{
		{name: "the ATX alone", extra: map[string]interface{}{"atx": atxWithStatement("summarise the ticket")}},
		{name: "the ATX and the same purpose in the request", extra: map[string]interface{}{"atx": atxWithStatement("summarise the ticket"), "declaredPurpose": "summarise the ticket"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pub, priv := mustKeypair(t)
			agent := refusalAgent(domain.AgentStatusVerified, pub)
			fa := newFGAVerificationApp(t, agent, purposeVerificationCase(true,
				expectAttestation("summarise the ticket", nil, domain.AccessPurposeSourceCredential)))
			code, raw := fa.postVerification(t, agent, pub, priv, tc.extra)
			require.Equal(t, fiber.StatusCreated, code, string(raw))
			entry := fa.decisionAudit(t)
			assert.Equal(t, "summarise the ticket", entry.Metadata[domain.AccessPurposeMetadataKey])
			assert.Equal(t, domain.AccessPurposeSourceCredential, entry.Metadata[domain.AccessPurposeSourceMetadataKey])
			assert.NotContains(t, entry.Metadata, domain.AccessPurposeRefMetadataKey)
		})
	}
}

// A suspended agent's request is refused before the engine decides, so no
// decision row is written; its audit entry keeps the purpose when the setting
// is on, so the export has it for every request that writes an entry.
func TestCreateVerification_AStatusRefusalsAuditEntryKeepsTheDeclaredPurpose(t *testing.T) {
	pub, priv := mustKeypair(t)
	agent := refusalAgent(domain.AgentStatusSuspended, pub)
	extra := map[string]interface{}{"declaredPurpose": plantedPurpose, "purposeRef": "task-42"}

	off := newFGAVerificationApp(t, agent, purposeVerificationCase(false, nil))
	codeOff, rawOff := off.postVerification(t, agent, pub, priv, extra)
	require.Equal(t, fiber.StatusForbidden, codeOff, string(rawOff))
	for _, key := range domain.AccessPurposeMetadataKeys {
		assert.NotContains(t, off.decisionAudit(t).Metadata, key)
	}

	on := newFGAVerificationApp(t, agent, purposeVerificationCase(true, nil))
	codeOn, rawOn := on.postVerification(t, agent, pub, priv, extra)
	require.Equal(t, codeOff, codeOn)
	assert.Equal(t, string(rawOff), string(rawOn), "byte for byte the answer with the setting off")
	entry := on.decisionAudit(t)
	assert.Equal(t, domain.AuditActionVerificationRefused, entry.Action)
	assert.Equal(t, plantedPurpose, entry.Metadata[domain.AccessPurposeMetadataKey])
	assert.Equal(t, "task-42", entry.Metadata[domain.AccessPurposeRefMetadataKey])
	assert.Equal(t, domain.AccessPurposeSourceRequest, entry.Metadata[domain.AccessPurposeSourceMetadataKey])
	assert.Zero(t, on.verified, "refused before any decision")
}

// The authorize route hands the engine the validated purpose and answers as it
// does without one.
func TestAuthorize_ADeclaredPurposeReachesTheEngineAndNotTheAnswer(t *testing.T) {
	result := &application.FGAResult{Allowed: true, Outcome: "ALLOW", StepsTriggered: []string{"capability_check"}, LatencyMs: 3}
	orgID, agentID := uuid.New(), uuid.New()
	post := func(body map[string]interface{}) (int, string, *application.FGARequest) {
		fake := &fakeAuthorizer{result: result}
		app := newAuthorizeTestApp(NewAuthorizeHandlerWithInterface(fake, &permissiveAuthorizeAgentRepo{orgID: orgID}), orgID)
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		req := httptest.NewRequest("POST", "/api/v1/agents/"+agentID.String()+"/authorize", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		answer, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return resp.StatusCode, string(answer), fake.gotRequest
	}

	codeWithout, answerWithout, reqWithout := post(map[string]interface{}{"capability": "file:read"})
	require.Equal(t, fiber.StatusOK, codeWithout)
	require.NotNil(t, reqWithout)
	assert.Nil(t, reqWithout.Purpose)

	codeWith, answerWith, reqWith := post(map[string]interface{}{"capability": "file:read", "declaredPurpose": plantedPurpose, "purposeRef": "task-42"})
	require.Equal(t, fiber.StatusOK, codeWith)
	assert.Equal(t, answerWithout, answerWith, "byte for byte the answer without a purpose")
	require.NotNil(t, reqWith)
	assert.Equal(t, &domain.AccessPurpose{Text: plantedPurpose, Ref: "task-42", Source: domain.AccessPurposeSourceRequest}, reqWith.Purpose)

	code, answer, got := post(map[string]interface{}{"capability": "file:read", "declaredPurpose": strings.Repeat("é", domain.MaxAccessPurposeLength+1)})
	assert.Equal(t, fiber.StatusBadRequest, code)
	assert.Contains(t, answer, "declaredPurpose is longer than 280 characters")
	assert.Nil(t, got, "refused before the engine is asked")

	code, answer, got = post(map[string]interface{}{"capability": "file:read", "declaredPurpose": "wire the funds", "atx": atxWithStatement("summarise the ticket")})
	assert.Equal(t, fiber.StatusBadRequest, code)
	assert.Contains(t, answer, "differs from the declaredPurpose statement of the presented ATX")
	assert.Nil(t, got)

	// The bound is in characters, not bytes: 280 two-byte characters pass.
	code, _, got = post(map[string]interface{}{"capability": "file:read", "declaredPurpose": strings.Repeat("é", domain.MaxAccessPurposeLength)})
	assert.Equal(t, fiber.StatusOK, code)
	require.NotNil(t, got)
	require.NotNil(t, got.Purpose)
}

// The audit export carries a stored purpose as the entry holds it, in both
// formats, so the exported rows can be judged offline.
func TestExportAuditLogs_IncludesAStoredDeclaredPurpose(t *testing.T) {
	orgID, agentID := uuid.New(), uuid.New()
	rows := []*domain.AuditLog{{
		ID: uuid.New(), OrganizationID: orgID, AgentID: &agentID, Action: domain.AuditAction("db:read"),
		ResourceType: "agent_action", ResourceID: agentID,
		Timestamp: time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC),
		Metadata: map[string]interface{}{
			"resource":                            "customers",
			domain.AccessPurposeMetadataKey:       plantedPurpose,
			domain.AccessPurposeRefMetadataKey:    "task-42",
			domain.AccessPurposeSourceMetadataKey: domain.AccessPurposeSourceRequest,
		},
	}}
	admin := NewAdminHandlerWithInterfaces(nil, nil, nil, nil, auditRouteMock(rows), nil, nil, nil, nil)
	app := auditRouteApp(orgID, string(domain.RoleAdmin), func(app *fiber.App, scoped func(fiber.Handler) fiber.Handler) {
		app.Get("/admin/audit-logs/export", scoped(admin.ExportAuditLogs))
	})

	status, body := auditRouteGet(t, app, "/admin/audit-logs/export?format=json")
	require.Equal(t, fiber.StatusOK, status, string(body))
	var exported []struct {
		Metadata map[string]interface{} `json:"metadata"`
	}
	require.NoError(t, json.Unmarshal(body, &exported))
	require.Len(t, exported, 1)
	assert.Equal(t, plantedPurpose, exported[0].Metadata[domain.AccessPurposeMetadataKey], "unchanged in the export")
	assert.Equal(t, "task-42", exported[0].Metadata[domain.AccessPurposeRefMetadataKey])

	status, body = auditRouteGet(t, app, "/admin/audit-logs/export?format=csv")
	require.Equal(t, fiber.StatusOK, status, string(body))
	assert.Contains(t, string(body), "declaredPurpose")
	assert.Contains(t, string(body), "task-42")
}
