package handlers

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/telemetry"
)

// The execution mode of the grant that allows a call, on the verification
// route.
//
// In strict mode a grant in review mode, or one whose mode is not a known one,
// gives a pending request an admin decides. In monitoring mode the call runs
// and the audit entry names the mode. A grant in notify mode runs the call and
// makes one info alert. A grant in auto mode, or with no mode, is approved as
// before. The mode never turns a denial into anything else.
//
// The decision in these tests is AgentService.VerifyCapability's, over the
// test's own store.

// grantWithMode adds a grant of capability, given by a person, in mode.
func (s *grantStore) grantWithMode(capability, mode string) {
	person := uuid.New()
	s.grant(capability, &person)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.grants[len(s.grants)-1].ExecutionMode = mode
}

// eachGrantDecision runs test for both deciders and both body forms, with a
// fresh fixture whose organization is in the given enforcement mode.
func eachGrantDecision(t *testing.T, mode domain.EnforcementMode, test func(t *testing.T, f *jitFixture, store *grantStore, ask func(contextJSON string) jitAnswer)) {
	t.Helper()
	for _, decider := range grantDeciders {
		for _, form := range jitForms {
			t.Run(decider.name+"/"+form.name, func(t *testing.T) {
				f, store, service := newGrantFixtureWithService(t, mode)
				decider.attach(t, f, service)
				test(t, f, store, func(contextJSON string) jitAnswer {
					return f.ask(t, form.body(t, f, contextJSON))
				})
			})
		}
	}
}

// Strict mode, a grant in review mode: pending with its reason, with or
// without the just-in-time flag, and no violation, alert or trust change.
func TestExecutionMode_ReviewInStrictModeIsPending(t *testing.T) {
	eachGrantDecision(t, domain.EnforcementModeStrict, func(t *testing.T, _ *jitFixture, store *grantStore, ask func(string) jitAnswer) {
		store.grantWithMode("db:read", domain.ExecutionModeReview)
		before := store.counts()

		for _, contextJSON := range []string{jitNoFlag, jitFlagSet} {
			a := ask(contextJSON)
			requirePending(t, a, reviewModeReason)
			assert.Equal(t, domain.ExecutionModeReview, a.audit.Metadata[executionModeKey])
			assert.Equal(t, domain.ExecutionModeReview, a.event.Metadata[executionModeKey])
			assert.NotContains(t, a.audit.Metadata, executionModeUnreadableKey)
		}
		assert.Equal(t, before, store.counts())
	})
}

// The pending request of a grant in review mode is the one the approval route
// decides: the agent reads pending until an admin approves it, then approved.
func TestExecutionMode_ReviewIsApprovedOnlyWhenAPersonApprovesIt(t *testing.T) {
	f, store := newGrantFixture(t, domain.EnforcementModeStrict)
	store.grantWithMode("db:read", domain.ExecutionModeReview)

	// The event store: what CreateVerification writes is what the agent's read
	// and the admin's approval see.
	var stored *domain.VerificationEvent
	get := func(_ context.Context, id uuid.UUID) (*domain.VerificationEvent, error) {
		if stored == nil || stored.ID != id {
			return nil, errors.New("not found")
		}
		copied := *stored
		return &copied, nil
	}
	f.handler.verificationEventServicer = &MockVerificationEventServiceForVerificationImpl{
		CreateVerificationEventFunc: func(_ context.Context, _ domain.VerificationEventSource, req *application.CreateVerificationEventRequest) (*domain.VerificationEvent, error) {
			stored = &domain.VerificationEvent{
				ID: uuid.New(), OrganizationID: req.OrganizationID, AgentID: &req.AgentID,
				Status: req.Status, Result: req.Result, Metadata: req.Metadata, CreatedAt: time.Now(),
			}
			return stored, nil
		},
		GetVerificationEventFunc: get,
		DecideVerificationFunc: func(_ context.Context, id uuid.UUID, orgID uuid.UUID, result domain.VerificationResult, _ *string, _ map[string]interface{}) error {
			if stored == nil || stored.ID != id || stored.OrganizationID != orgID || stored.Status != domain.VerificationEventStatusPending {
				return errors.New("not a pending request")
			}
			stored.Status, stored.Result = domain.VerificationEventStatusSuccess, &result
			return nil
		},
	}
	f.app.Get(sdkVerificationsPath+"/:id", f.handler.GetVerificationSDK)
	f.app.Post("/admin/verifications/:id/approve", func(c fiber.Ctx) error {
		c.Locals("organization_id", f.agent.OrganizationID)
		c.Locals("user_id", uuid.New())
		return f.handler.ApproveVerification(c)
	})

	create := httptest.NewRequest("POST", sdkVerificationsPath, bytes.NewReader(jitForms[0].body(t, f, jitNoFlag)))
	create.Header.Set("Content-Type", "application/json")
	created := answerOf(t, f.app, create, fiber.StatusCreated)
	require.Equal(t, "pending", created.Status)
	require.NotNil(t, stored)
	require.Equal(t, stored.ID.String(), created.ID)

	readStatus := func() string {
		ts := strconv.FormatInt(time.Now().Unix(), 10)
		path := sdkVerificationsPath + "/" + created.ID
		message := fmt.Sprintf("GET\n/api/v1/sdk-api/verifications/%s\n%s\n%s", created.ID, f.agent.ID, ts)
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("X-AIM-Agent-ID", f.agent.ID.String())
		req.Header.Set("X-AIM-Timestamp", ts)
		req.Header.Set("X-AIM-Signature", base64.StdEncoding.EncodeToString(ed25519.Sign(f.signer.priv, []byte(message))))
		return answerOf(t, f.app, req, fiber.StatusOK).Status
	}
	assert.Equal(t, "pending", readStatus(), "nobody has decided it")

	approve := httptest.NewRequest("POST", "/admin/verifications/"+created.ID+"/approve", nil)
	assert.Equal(t, "approved", answerOf(t, f.app, approve, fiber.StatusOK).Status)
	assert.Equal(t, "approved", readStatus())
}

// Monitoring mode, a grant in review mode: the call runs, and the audit entry
// and the event name the mode.
func TestExecutionMode_ReviewInMonitoringModeRunsAndIsRecorded(t *testing.T) {
	eachGrantDecision(t, domain.EnforcementModeMonitoring, func(t *testing.T, _ *jitFixture, store *grantStore, ask func(string) jitAnswer) {
		store.grantWithMode("db:read", domain.ExecutionModeReview)

		for _, contextJSON := range []string{jitNoFlag, jitFlagSet} {
			a := ask(contextJSON)
			requireApprovedAs(t, a, "auto-approved", "monitoring-mode")
			assert.Equal(t, domain.ExecutionModeReview, a.audit.Metadata[executionModeKey])
			assert.Equal(t, domain.ExecutionModeReview, a.event.Metadata[executionModeKey])
		}
		assert.Zero(t, store.counts().alerts)
	})
}

// A pending agent's call runs in monitoring mode before its grants are
// decided on; the audit entry names the mode there too.
func TestExecutionMode_ReviewOfAPendingAgentInMonitoringModeIsRecorded(t *testing.T) {
	f, store := newGrantFixture(t, domain.EnforcementModeMonitoring)
	store.grantWithMode("db:read", domain.ExecutionModeReview)
	store.agent.Status = domain.AgentStatusPending

	a := f.ask(t, jitForms[0].body(t, f, jitNoFlag))
	requireApprovedAs(t, a, "auto-approved", "monitoring-mode")
	assert.Equal(t, domain.ExecutionModeReview, a.audit.Metadata[executionModeKey])
}

// A mode that is not a known one counts as review: pending in strict mode, run
// and recorded in monitoring mode.
func TestExecutionMode_UnreadableModeCountsAsReview(t *testing.T) {
	for _, mode := range []string{"manual", "REVIEW", " ", "auto "} {
		t.Run(fmt.Sprintf("%q", mode), func(t *testing.T) {
			eachGrantDecision(t, domain.EnforcementModeStrict, func(t *testing.T, _ *jitFixture, store *grantStore, ask func(string) jitAnswer) {
				store.grantWithMode("db:read", mode)
				a := ask(jitNoFlag)
				requirePending(t, a, unreadableModeReason)
				assert.Equal(t, domain.ExecutionModeReview, a.audit.Metadata[executionModeKey])
				assert.Equal(t, true, a.audit.Metadata[executionModeUnreadableKey])
			})
			eachGrantDecision(t, domain.EnforcementModeMonitoring, func(t *testing.T, _ *jitFixture, store *grantStore, ask func(string) jitAnswer) {
				store.grantWithMode("db:read", mode)
				a := ask(jitNoFlag)
				requireApprovedAs(t, a, "auto-approved", "monitoring-mode")
				assert.Equal(t, true, a.audit.Metadata[executionModeUnreadableKey])
			})
		})
	}
}

// An enforcement mode the route cannot read is strict, so review waits.
func TestExecutionMode_ReviewIsPendingWhenTheEnforcementModeIsUnreadable(t *testing.T) {
	f, store := newGrantFixture(t, domain.EnforcementModeMonitoring)
	store.grantWithMode("db:read", domain.ExecutionModeReview)
	f.handler.orgRepoInterface = jitOrganization("", errors.New("no connection"))

	requirePending(t, f.ask(t, jitForms[0].body(t, f, jitNoFlag)), reviewModeReason)
}

// A grant in notify mode runs the call, in both enforcement modes, and makes
// one info alert linked to the audit entry.
func TestExecutionMode_NotifyRunsAndMakesOneInfoAlert(t *testing.T) {
	for _, tc := range []struct {
		enforcement        domain.EnforcementMode
		status, approvedBy string
	}{
		{domain.EnforcementModeStrict, "approved", "system"},
		{domain.EnforcementModeMonitoring, "auto-approved", "monitoring-mode"},
	} {
		t.Run(string(tc.enforcement), func(t *testing.T) {
			eachGrantDecision(t, tc.enforcement, func(t *testing.T, f *jitFixture, store *grantStore, ask func(string) jitAnswer) {
				store.grantWithMode("db:read", domain.ExecutionModeNotify)

				a := ask(jitNoFlag)
				requireApprovedAs(t, a, tc.status, tc.approvedBy)

				require.Len(t, store.stored, 1, "one alert")
				alert := store.stored[0]
				assert.Equal(t, domain.AlertSeverityInfo, alert.Severity)
				assert.Equal(t, domain.AlertUnusualActivity, alert.AlertType)
				assert.Equal(t, f.agent.ID, alert.ResourceID)
				assert.Equal(t, f.agent.OrganizationID, alert.OrganizationID)
				assert.Contains(t, alert.Title, "db:read")
				require.NotNil(t, alert.AuditID)
				assert.Equal(t, a.audit.ID, *alert.AuditID)
				assert.Equal(t, application.NotifyModeDedupeKey(f.agent.ID, "db:read", "orders"), alert.DedupeKey,
					"repeats of one call are counted on one open alert")
			})
		})
	}
}

// A grant in auto mode, or with no mode, is approved as before: no alert, and
// nothing about a mode in the audit entry or the event.
func TestExecutionMode_AutoAndNoModeAreUnchanged(t *testing.T) {
	for _, mode := range []string{domain.ExecutionModeAuto, ""} {
		t.Run(fmt.Sprintf("%q", mode), func(t *testing.T) {
			for enforcement, want := range map[domain.EnforcementMode][2]string{
				domain.EnforcementModeStrict:     {"approved", "system"},
				domain.EnforcementModeMonitoring: {"auto-approved", "monitoring-mode"},
			} {
				eachGrantDecision(t, enforcement, func(t *testing.T, _ *jitFixture, store *grantStore, ask func(string) jitAnswer) {
					store.grantWithMode("db:read", mode)
					a := ask(jitNoFlag)
					requireApprovedAs(t, a, want[0], want[1])
					assert.NotContains(t, a.audit.Metadata, executionModeKey)
					assert.NotContains(t, a.event.Metadata, executionModeKey)
					assert.Zero(t, store.counts().alerts)
				})
			}
		})
	}
}

// When several grants match a call, the strictest mode among them holds,
// whatever their order.
func TestExecutionMode_StrictestOfTheMatchingGrantsHolds(t *testing.T) {
	type grant struct{ capability, mode string }
	review := grant{"db:read", domain.ExecutionModeReview}
	wildcardReview := grant{"db:*", domain.ExecutionModeReview}
	auto := grant{"db:read", domain.ExecutionModeAuto}
	wildcardAuto := grant{"db:*", domain.ExecutionModeAuto}
	notify := grant{"db:read", domain.ExecutionModeNotify}
	for _, grants := range [][]grant{
		{wildcardReview},
		{review, wildcardAuto}, {wildcardAuto, review},
		{wildcardReview, auto}, {auto, wildcardReview},
		{wildcardReview, notify}, {notify, wildcardReview},
	} {
		t.Run(fmt.Sprint(grants), func(t *testing.T) {
			f, store := newGrantFixture(t, domain.EnforcementModeStrict)
			for _, g := range grants {
				store.grantWithMode(g.capability, g.mode)
			}
			requirePending(t, f.ask(t, jitForms[0].body(t, f, jitNoFlag)), reviewModeReason)
			assert.Zero(t, store.counts().alerts)
		})
	}

	t.Run("a grant in review mode for another capability holds nothing", func(t *testing.T) {
		f, store := newGrantFixture(t, domain.EnforcementModeStrict)
		store.grantWithMode("db:delete", domain.ExecutionModeReview)
		store.grantWithMode("db:read", domain.ExecutionModeAuto)
		requireApprovedAs(t, f.ask(t, jitForms[0].body(t, f, jitNoFlag)), "approved", "system")
	})
}

// A call that is denied stays denied whatever the mode of the grant, and makes
// no notify alert.
func TestExecutionMode_DenialStaysDenied(t *testing.T) {
	for _, mode := range []string{domain.ExecutionModeReview, domain.ExecutionModeNotify, "manual"} {
		for _, enforcement := range []domain.EnforcementMode{domain.EnforcementModeStrict, domain.EnforcementModeMonitoring} {
			t.Run(mode+"/"+string(enforcement), func(t *testing.T) {
				eachGrantDecision(t, enforcement, func(t *testing.T, _ *jitFixture, store *grantStore, ask func(string) jitAnswer) {
					store.grantWithMode("db:read", mode)
					store.agent.IsCompromised = true
					requireDenied(t, ask(jitNoFlag), jitCompromisedReason)
					assert.Zero(t, store.counts().alerts)
				})
			})
		}
	}
}

func answerOf(t *testing.T, app *fiber.App, req *http.Request, status int) VerificationResponse {
	t.Helper()
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, status, resp.StatusCode)
	var answer VerificationResponse
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&answer))
	return answer
}

// The tool call decision event names the execution mode as the rule: pending
// in strict mode, monitored in monitoring mode.
func TestExecutionMode_ReviewIsTheRuleOfTheToolCallDecision(t *testing.T) {
	names := telemetry.ToolCallDecisionNames
	for mode, decision := range map[domain.EnforcementMode]telemetry.ToolCallDecisionName{
		domain.EnforcementModeStrict:     names.Pending,
		domain.EnforcementModeMonitoring: names.Monitored,
	} {
		t.Run(string(mode), func(t *testing.T) {
			f, store := newGrantFixture(t, mode)
			store.grantWithMode("db:read", domain.ExecutionModeReview)
			events := recordToolCallEvents(t, true)
			f.ask(t, jitForms[0].body(t, f, jitNoFlag))
			assert.Equal(t, decision.Name, events.only(t)[names.Decision.Name])
			assert.Equal(t, telemetry.RuleCapabilityExecutionMode, events.only(t)[names.Rule.Name])
		})
	}
}
