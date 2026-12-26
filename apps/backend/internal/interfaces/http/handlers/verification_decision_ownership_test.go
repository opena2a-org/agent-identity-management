package handlers

import (
	"context"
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

// An administrator approves or denies a verification event only of their own
// organization, and only while the event is pending and inside its pending
// window.
//
// These tests run the two admin routes, the admin list and the read route over
// the real VerificationEventService and a store that keeps rows in memory. The
// store answers the way the repository's statements do: DecidePending writes
// only a pending row of the organization it is given, created less than
// domain.PendingVerificationWindow ago, and merges the metadata;
// UpdateResult, the write of the automatic expiry, writes by id and replaces the
// metadata. The statements themselves are held by the repository's own tests.

// decisionEventStore is the in-memory verification event store.
type decisionEventStore struct {
	domain.VerificationEventRepository // every method the routes below do not reach

	mu       sync.Mutex
	rows     map[uuid.UUID]*domain.VerificationEvent
	decides  int
	expiries int
}

func newDecisionEventStore(events ...*domain.VerificationEvent) *decisionEventStore {
	s := &decisionEventStore{rows: map[uuid.UUID]*domain.VerificationEvent{}}
	for _, e := range events {
		s.rows[e.ID] = e
	}
	return s
}

func copyEvent(e *domain.VerificationEvent) *domain.VerificationEvent {
	c := *e
	if e.Result != nil {
		r := *e.Result
		c.Result = &r
	}
	if e.ErrorReason != nil {
		r := *e.ErrorReason
		c.ErrorReason = &r
	}
	if e.Metadata != nil {
		c.Metadata = make(map[string]interface{}, len(e.Metadata))
		for k, v := range e.Metadata {
			c.Metadata[k] = v
		}
	}
	return &c
}

func (s *decisionEventStore) GetByID(id uuid.UUID) (*domain.VerificationEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.rows[id]
	if !ok {
		return nil, fmt.Errorf("sql: no rows in result set")
	}
	return copyEvent(e), nil
}

// stored returns the row as it is stored now.
func (s *decisionEventStore) stored(t *testing.T, id uuid.UUID) *domain.VerificationEvent {
	t.Helper()
	e, err := s.GetByID(id)
	require.NoError(t, err)
	return e
}

func (s *decisionEventStore) DecidePending(id, orgID uuid.UUID, result domain.VerificationResult, reason *string, metadata map[string]interface{}) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.decides++
	e, ok := s.rows[id]
	if !ok || orgID == uuid.Nil || e.OrganizationID != orgID {
		return domain.ErrVerificationEventNotFound
	}
	if e.Status != domain.VerificationEventStatusPending || e.Result != nil {
		return domain.ErrVerificationEventNotPending
	}
	if !e.CreatedAt.After(time.Now().Add(-domain.PendingVerificationWindow)) {
		return domain.ErrVerificationEventExpired
	}
	e.Result = &result
	e.Status = domain.VerificationEventStatusFailed
	if result == domain.VerificationResultVerified {
		e.Status = domain.VerificationEventStatusSuccess
	}
	if reason != nil {
		r := *reason
		e.ErrorReason = &r
	}
	if e.Metadata == nil {
		e.Metadata = map[string]interface{}{}
	}
	for k, v := range metadata {
		e.Metadata[k] = v
	}
	return nil
}

func (s *decisionEventStore) UpdateResult(id uuid.UUID, result domain.VerificationResult, reason *string, metadata map[string]interface{}) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.rows[id]
	if !ok {
		return fmt.Errorf("verification event not found")
	}
	s.expiries++
	e.Result = &result
	e.Status = domain.VerificationEventStatusFailed
	if result == domain.VerificationResultVerified {
		e.Status = domain.VerificationEventStatusSuccess
	}
	if reason != nil {
		r := *reason
		e.ErrorReason = &r
	}
	e.Metadata = metadata
	return nil
}

func (s *decisionEventStore) SearchAdminVerifications(orgID uuid.UUID, params domain.VerificationQueryParams) ([]*domain.VerificationEvent, int, *domain.VerificationStatusCounts, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*domain.VerificationEvent
	for _, e := range s.rows {
		if e.OrganizationID == orgID {
			out = append(out, copyEvent(e))
		}
	}
	return out, len(out), &domain.VerificationStatusCounts{}, nil
}

func (s *decisionEventStore) counts() (decides, expiries int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.decides, s.expiries
}

// decisionAuditLog records the audit rows the handlers write.
type decisionAuditLog struct {
	MockAuditServiceForVerificationImpl
	mu      sync.Mutex
	entries []*domain.AuditLog
}

func (a *decisionAuditLog) Log(ctx context.Context, entry *domain.AuditLog) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.entries = append(a.entries, entry)
	return nil
}

func (a *decisionAuditLog) rows() []*domain.AuditLog {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]*domain.AuditLog(nil), a.entries...)
}

var (
	decisionOrgA = uuid.MustParse("a0000000-0000-0000-0000-00000000000a")
	decisionOrgB = uuid.MustParse("b0000000-0000-0000-0000-00000000000b")
)

// pendingEventAsCreated is a pending event with the metadata CreateVerification
// stores on it, displayStatus "pending" among them.
func pendingEventAsCreated(orgID uuid.UUID) *domain.VerificationEvent {
	id := uuid.New()
	agentID := uuid.New()
	action := "delete_data"
	return &domain.VerificationEvent{
		ID:             id,
		OrganizationID: orgID,
		AgentID:        &agentID,
		Status:         domain.VerificationEventStatusPending,
		Action:         &action,
		TrustScore:     0.8,
		CreatedAt:      time.Now(),
		Metadata: map[string]interface{}{
			"verificationId":   id.String(),
			"actionType":       "delete_data",
			"resource":         "customers",
			"context":          map[string]interface{}{"risk_level": "high"},
			"trustScore":       0.8,
			"autoApproved":     false,
			"displayStatus":    "pending",
			"monitoringMode":   false,
			"riskLevel":        "high",
			"riskAutoDetected": true,
		},
	}
}

// decisionApp mounts the routes as cmd/server does, with the organization and
// the user the admin group's middleware would have set.
func decisionApp(store *decisionEventStore, audit *decisionAuditLog, callerOrg uuid.UUID) *fiber.App {
	handler := NewVerificationHandlerWithInterfaces(
		&MockAgentServiceForVerificationImpl{},
		audit,
		&MockAlertServiceForVerificationImpl{},
		application.NewVerificationEventService(store, nil, nil),
		&MockOrganizationRepositoryerImpl{},
	)
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		c.Locals("organization_id", callerOrg)
		c.Locals("user_id", uuid.MustParse("22222222-2222-2222-2222-222222222222"))
		c.Locals("user_name", "admin-of-"+callerOrg.String()[:1])
		return c.Next()
	})
	app.Get("/api/v1/admin/verifications/pending", handler.ListPendingVerifications)
	app.Post("/api/v1/admin/verifications/:id/approve", handler.ApproveVerification)
	app.Post("/api/v1/admin/verifications/:id/deny", handler.DenyVerification)
	app.Get("/api/v1/verifications/:id", handler.GetVerification)
	return app
}

// decide sends an approval or a denial and returns the status and the body.
func decide(t *testing.T, app *fiber.App, id uuid.UUID, decision string) (int, string) {
	t.Helper()
	body := `{"reason":"reviewed"}`
	req := httptest.NewRequest("POST", "/api/v1/admin/verifications/"+id.String()+"/"+decision, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(raw)
}

func TestVerificationDecision_AnAdminOfAnotherOrganizationGetsTheAnswerOfAMissingEvent(t *testing.T) {
	for _, decision := range []string{"approve", "deny"} {
		t.Run(decision, func(t *testing.T) {
			event := pendingEventAsCreated(decisionOrgA)
			store := newDecisionEventStore(event)
			audit := &decisionAuditLog{}
			before := store.stored(t, event.ID)

			appB := decisionApp(store, audit, decisionOrgB)
			status, body := decide(t, appB, event.ID, decision)
			missingStatus, missingBody := decide(t, appB, uuid.New(), decision)

			assert.Equal(t, fiber.StatusNotFound, status)
			assert.Equal(t, missingStatus, status, "an event of another organization and a missing event get one status")
			assert.Equal(t, missingBody, body, "an event of another organization and a missing event get one body")

			assert.Equal(t, before, store.stored(t, event.ID), "the event of organization A is unchanged")
			decides, _ := store.counts()
			assert.Zero(t, decides, "no decision reached the store")
			assert.Empty(t, audit.rows(), "a refused decision writes no audit row")
		})
	}
}

func TestVerificationDecision_AnAdminWithNoOrganizationGetsTheAnswerOfAMissingEvent(t *testing.T) {
	for _, decision := range []string{"approve", "deny"} {
		t.Run(decision, func(t *testing.T) {
			event := pendingEventAsCreated(decisionOrgA)
			store := newDecisionEventStore(event)
			before := store.stored(t, event.ID)

			status, _ := decide(t, decisionApp(store, &decisionAuditLog{}, uuid.Nil), event.ID, decision)

			assert.Equal(t, fiber.StatusNotFound, status)
			assert.Equal(t, before, store.stored(t, event.ID))
		})
	}
}

func TestVerificationDecision_TheOwningOrganizationApprovesAPendingEventOnce(t *testing.T) {
	event := pendingEventAsCreated(decisionOrgA)
	store := newDecisionEventStore(event)
	audit := &decisionAuditLog{}
	created := store.stored(t, event.ID)
	appA := decisionApp(store, audit, decisionOrgA)

	status, body := decide(t, appA, event.ID, "approve")
	require.Equal(t, fiber.StatusOK, status, body)

	approved := store.stored(t, event.ID)
	require.NotNil(t, approved.Result)
	assert.Equal(t, domain.VerificationResultVerified, *approved.Result)
	assert.Equal(t, domain.VerificationEventStatusSuccess, approved.Status)

	// The approver's fields are merged; every key the event had is still there.
	for key, value := range created.Metadata {
		if key == "displayStatus" {
			continue
		}
		assert.Equal(t, value, approved.Metadata[key], "metadata key %q survives the approval", key)
	}
	assert.Equal(t, "admin-of-a", approved.Metadata["approvedBy"])
	assert.Equal(t, true, approved.Metadata["manualApproval"])
	assert.Equal(t, "reviewed", approved.Metadata["approvalReason"])
	assert.Equal(t, "approved", approved.Metadata["displayStatus"], "the stored display status follows the decision")

	// The audit row is written for the organization that owns the event.
	rows := audit.rows()
	require.Len(t, rows, 1)
	assert.Equal(t, event.OrganizationID, rows[0].OrganizationID)
	assert.Equal(t, event.ID, rows[0].ResourceID)

	// A second decision, either way, is refused and changes nothing.
	for _, second := range []string{"deny", "approve"} {
		status, body := decide(t, appA, event.ID, second)
		assert.Equal(t, fiber.StatusConflict, status, "a second %s", second)
		assert.Contains(t, body, "already decided")
		assert.Contains(t, body, verificationAlreadyDecidedCode)
		assert.Equal(t, approved, store.stored(t, event.ID), "the stored decision is unchanged after a second %s", second)
	}
	assert.Len(t, audit.rows(), 1, "a refused decision writes no audit row")
}

func TestVerificationDecision_TheOwningOrganizationDeniesAPendingEventOnce(t *testing.T) {
	event := pendingEventAsCreated(decisionOrgA)
	store := newDecisionEventStore(event)
	audit := &decisionAuditLog{}
	created := store.stored(t, event.ID)
	appA := decisionApp(store, audit, decisionOrgA)

	status, body := decide(t, appA, event.ID, "deny")
	require.Equal(t, fiber.StatusOK, status, body)

	denied := store.stored(t, event.ID)
	require.NotNil(t, denied.Result)
	assert.Equal(t, domain.VerificationResultDenied, *denied.Result)
	assert.Equal(t, domain.VerificationEventStatusFailed, denied.Status)
	require.NotNil(t, denied.ErrorReason)
	assert.Equal(t, "reviewed", *denied.ErrorReason)
	for key, value := range created.Metadata {
		if key == "displayStatus" {
			continue
		}
		assert.Equal(t, value, denied.Metadata[key], "metadata key %q survives the denial", key)
	}
	assert.Equal(t, "admin-of-a", denied.Metadata["deniedBy"])
	assert.Equal(t, "denied", denied.Metadata["displayStatus"], "the stored display status follows the decision")

	rows := audit.rows()
	require.Len(t, rows, 1)
	assert.Equal(t, event.OrganizationID, rows[0].OrganizationID)

	status, body = decide(t, appA, event.ID, "approve")
	assert.Equal(t, fiber.StatusConflict, status)
	assert.Contains(t, body, "already decided")
	assert.Equal(t, denied, store.stored(t, event.ID), "a denied event is not approved afterwards")
}

// The admin list prefers the display status stored in the metadata to the
// status column. A decision merges into the metadata, so it has to move that
// value too, or the list goes on showing a decided event as pending.
func TestVerificationDecision_TheAdminListShowsTheDecisionNotPending(t *testing.T) {
	for decision, want := range map[string]string{"approve": "approved", "deny": "denied"} {
		t.Run(decision, func(t *testing.T) {
			event := pendingEventAsCreated(decisionOrgA)
			store := newDecisionEventStore(event)
			appA := decisionApp(store, &decisionAuditLog{}, decisionOrgA)

			assert.Equal(t, "pending", listedStatus(t, appA, event.ID))

			status, body := decide(t, appA, event.ID, decision)
			require.Equal(t, fiber.StatusOK, status, body)

			assert.Equal(t, want, listedStatus(t, appA, event.ID))
		})
	}
}

// listedStatus reads the status the admin list reports for one event.
func listedStatus(t *testing.T, app *fiber.App, id uuid.UUID) string {
	t.Helper()
	resp, err := app.Test(httptest.NewRequest("GET", "/api/v1/admin/verifications/pending?status=all", nil))
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, fiber.StatusOK, resp.StatusCode)
	var list PendingVerificationListResponse
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&list))
	for _, item := range list.Verifications {
		if item.ID == id.String() {
			return item.Status
		}
	}
	t.Fatalf("event %s is not in the admin list", id)
	return ""
}

func TestVerificationDecision_AnEventThatIsNotPendingIsNotChanged(t *testing.T) {
	verified, denied, expired := domain.VerificationResultVerified, domain.VerificationResultDenied, domain.VerificationResultExpired
	cases := map[string]struct {
		status domain.VerificationEventStatus
		result *domain.VerificationResult
	}{
		"approved":  {domain.VerificationEventStatusSuccess, &verified},
		"denied":    {domain.VerificationEventStatusFailed, &denied},
		"expired":   {domain.VerificationEventStatusFailed, &expired},
		"completed": {domain.VerificationEventStatusSuccess, nil},
		"timed out": {domain.VerificationEventStatusTimeout, nil},
	}
	for name, tc := range cases {
		for _, decision := range []string{"approve", "deny"} {
			t.Run(name+"/"+decision, func(t *testing.T) {
				event := pendingEventAsCreated(decisionOrgA)
				event.Status = tc.status
				event.Result = tc.result
				store := newDecisionEventStore(event)
				audit := &decisionAuditLog{}
				before := store.stored(t, event.ID)

				status, body := decide(t, decisionApp(store, audit, decisionOrgA), event.ID, decision)

				assert.Equal(t, fiber.StatusConflict, status)
				assert.Contains(t, body, "already decided")
				assert.Equal(t, before, store.stored(t, event.ID))
				assert.Empty(t, audit.rows())
			})
		}
	}
}

// The automatic expiry writes through UpdateVerificationResult, by id, on an
// event the read route has loaded and held to its owner. It still expires an
// approved event past its window, one approved through the admin route too.
func TestVerificationDecision_AutomaticExpiryStillExpiresAnApprovedEvent(t *testing.T) {
	event := pendingEventAsCreated(decisionOrgA)
	store := newDecisionEventStore(event)
	appA := decisionApp(store, &decisionAuditLog{}, decisionOrgA)

	status, body := decide(t, appA, event.ID, "approve")
	require.Equal(t, fiber.StatusOK, status, body)

	// The approval is older than the 24 hours an approved event lasts.
	store.mu.Lock()
	store.rows[event.ID].CreatedAt = time.Now().Add(-25 * time.Hour)
	store.mu.Unlock()

	resp, err := appA.Test(httptest.NewRequest("GET", "/api/v1/verifications/"+event.ID.String(), nil))
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, fiber.StatusOK, resp.StatusCode)
	var read VerificationResponse
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&read))
	assert.Equal(t, "expired", read.Status)

	// The write is made after the answer, on its own goroutine.
	require.Eventually(t, func() bool {
		_, expiries := store.counts()
		return expiries == 1
	}, 2*time.Second, 5*time.Millisecond, "the automatic expiry wrote the event")

	expired := store.stored(t, event.ID)
	require.NotNil(t, expired.Result)
	assert.Equal(t, domain.VerificationResultExpired, *expired.Result)
	assert.Equal(t, "verified", expired.Metadata["originalResult"])
	assert.Equal(t, "automatic_time_limit", expired.Metadata["expirationReason"])
}

// A pending event past its hour reads as expired and is not written: the
// expiry writes only an event that carries a result.
func TestVerificationDecision_AutomaticExpiryLeavesAPendingEventUnwritten(t *testing.T) {
	event := pendingEventAsCreated(decisionOrgA)
	event.CreatedAt = time.Now().Add(-2 * time.Hour)
	store := newDecisionEventStore(event)
	before := store.stored(t, event.ID)

	resp, err := decisionApp(store, &decisionAuditLog{}, decisionOrgA).Test(
		httptest.NewRequest("GET", "/api/v1/verifications/"+event.ID.String(), nil))
	require.NoError(t, err)
	defer resp.Body.Close()
	var read VerificationResponse
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&read))
	assert.Equal(t, "expired", read.Status)

	time.Sleep(50 * time.Millisecond)
	_, expiries := store.counts()
	assert.Zero(t, expiries)
	assert.Equal(t, before, store.stored(t, event.ID))
}

// A pending event is decided only inside its window. Past it the event is
// still stored as pending, and a decision is refused with a code of its own.
func TestVerificationDecision_APendingEventPastItsWindowIsNotDecided(t *testing.T) {
	for _, age := range []time.Duration{domain.PendingVerificationWindow + time.Second, 2 * time.Hour, 72 * time.Hour} {
		for _, decision := range []string{"approve", "deny"} {
			t.Run(age.String()+"/"+decision, func(t *testing.T) {
				event := pendingEventAsCreated(decisionOrgA)
				event.CreatedAt = time.Now().Add(-age)
				store := newDecisionEventStore(event)
				audit := &decisionAuditLog{}
				before := store.stored(t, event.ID)

				status, body := decide(t, decisionApp(store, audit, decisionOrgA), event.ID, decision)

				assert.Equal(t, fiber.StatusConflict, status, body)
				var answer map[string]interface{}
				require.NoError(t, json.Unmarshal([]byte(body), &answer))
				assert.Equal(t, "verification_expired", answer["code"])
				assert.Equal(t, "verification_expired", answer["reasonCode"])
				assert.Contains(t, answer["error"], "expired")
				assert.Contains(t, answer["error"], "the agent must ask again")
				assert.NotContains(t, body, verificationAlreadyDecidedCode)

				assert.Equal(t, before, store.stored(t, event.ID), "the event is unchanged")
				assert.Empty(t, audit.rows(), "a refused decision writes no audit row")
			})
		}
	}
}

// Near the end of its window a pending event is still approved or denied.
func TestVerificationDecision_APendingEventInsideItsWindowIsDecided(t *testing.T) {
	for decision, want := range map[string]domain.VerificationResult{
		"approve": domain.VerificationResultVerified,
		"deny":    domain.VerificationResultDenied,
	} {
		t.Run(decision, func(t *testing.T) {
			event := pendingEventAsCreated(decisionOrgA)
			event.CreatedAt = time.Now().Add(-domain.PendingVerificationWindow + time.Minute)
			store := newDecisionEventStore(event)
			audit := &decisionAuditLog{}

			status, body := decide(t, decisionApp(store, audit, decisionOrgA), event.ID, decision)

			require.Equal(t, fiber.StatusOK, status, body)
			decided := store.stored(t, event.ID)
			require.NotNil(t, decided.Result)
			assert.Equal(t, want, *decided.Result)
			assert.Len(t, audit.rows(), 1)
		})
	}
}

// Of the decisions sent at once on one pending event exactly one is written:
// one caller gets 200, every other gets the 409 of an event already decided,
// and there is one audit row. This runs against the in-memory store, which
// decides under one lock; the repository's statement is held to the same by
// the integration-tagged test against a real database.
func TestVerificationDecision_OfDecisionsSentAtOnceExactlyOneIsWritten(t *testing.T) {
	event := pendingEventAsCreated(decisionOrgA)
	store := newDecisionEventStore(event)
	audit := &decisionAuditLog{}

	decisions := []string{"approve", "deny", "approve", "deny", "approve", "deny"}
	statuses := make([]int, len(decisions))
	bodies := make([]string, len(decisions))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i, decision := range decisions {
		// Each sender has an app of its own over the one store.
		app := decisionApp(store, audit, decisionOrgA)
		wg.Add(1)
		go func(i int, decision string) {
			defer wg.Done()
			req := httptest.NewRequest("POST", "/api/v1/admin/verifications/"+event.ID.String()+"/"+decision,
				strings.NewReader(`{"reason":"reviewed"}`))
			req.Header.Set("Content-Type", "application/json")
			<-start
			resp, err := app.Test(req)
			if err != nil {
				return
			}
			defer resp.Body.Close()
			raw, _ := io.ReadAll(resp.Body)
			statuses[i], bodies[i] = resp.StatusCode, string(raw)
		}(i, decision)
	}
	close(start)
	wg.Wait()

	written := -1
	for i, status := range statuses {
		switch status {
		case fiber.StatusOK:
			require.Equal(t, -1, written, "senders %d and %d were both answered 200", written, i)
			written = i
		case fiber.StatusConflict:
			assert.Contains(t, bodies[i], verificationAlreadyDecidedCode, "sender %d", i)
		default:
			t.Fatalf("sender %d was answered %d: %s", i, status, bodies[i])
		}
	}
	require.NotEqual(t, -1, written, "no decision was written")

	stored := store.stored(t, event.ID)
	require.NotNil(t, stored.Result)
	wantResult, wantDisplay := domain.VerificationResultVerified, "approved"
	if decisions[written] == "deny" {
		wantResult, wantDisplay = domain.VerificationResultDenied, "denied"
	}
	assert.Equal(t, wantResult, *stored.Result, "the stored result is the one decision that was answered 200")
	assert.Equal(t, wantDisplay, stored.Metadata["displayStatus"])
	assert.Len(t, audit.rows(), 1, "one decision, one audit row")
}

// The admin list reports a pending event past its window, and an event stored
// as expired, as "expired", whatever display status its metadata still holds.
// The page offers Approve and Deny on a "pending" row only, so the list has to
// say what a decision on the row would be told.
func TestVerificationDecision_TheAdminListShowsAnEventPastItsWindowAsExpired(t *testing.T) {
	inside := pendingEventAsCreated(decisionOrgA)
	inside.CreatedAt = time.Now().Add(-domain.PendingVerificationWindow + time.Minute)

	pastWindow := pendingEventAsCreated(decisionOrgA)
	pastWindow.CreatedAt = time.Now().Add(-domain.PendingVerificationWindow - time.Second)

	// As the background expiry stores a pending event: the metadata it had is
	// kept, displayStatus "pending" with it.
	expiredResult := domain.VerificationResultExpired
	sweptPending := pendingEventAsCreated(decisionOrgA)
	sweptPending.CreatedAt = time.Now().Add(-3 * time.Hour)
	sweptPending.Status = domain.VerificationEventStatusTimeout
	sweptPending.Result = &expiredResult

	// As the background expiry stores an approved event.
	sweptApproved := pendingEventAsCreated(decisionOrgA)
	sweptApproved.CreatedAt = time.Now().Add(-30 * time.Hour)
	sweptApproved.Status = domain.VerificationEventStatusSuccess
	sweptApproved.Result = &expiredResult
	sweptApproved.Metadata["displayStatus"] = "approved"

	store := newDecisionEventStore(inside, pastWindow, sweptPending, sweptApproved)
	appA := decisionApp(store, &decisionAuditLog{}, decisionOrgA)

	assert.Equal(t, "pending", listedStatus(t, appA, inside.ID))
	assert.Equal(t, "expired", listedStatus(t, appA, pastWindow.ID))
	assert.Equal(t, "expired", listedStatus(t, appA, sweptPending.ID))
	assert.Equal(t, "expired", listedStatus(t, appA, sweptApproved.ID))

	// The list read only: the event past its window is still stored as pending.
	assert.Equal(t, domain.VerificationEventStatusPending, store.stored(t, pastWindow.ID).Status)
	assert.Nil(t, store.stored(t, pastWindow.ID).Result)
}
