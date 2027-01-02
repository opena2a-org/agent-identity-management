package application

// The listener of the webhook service: one function that is told every event
// TriggerEvent raises, before the organisation's webhooks are read. Each
// test has a mock pool of its own and calls no outside service: an endpoint
// is a local test server.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/ext/events"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// listenerWebhookColumns are the columns the read of an organisation's
// webhooks selects, in its order.
var listenerWebhookColumns = []string{
	"id", "organization_id", "name", "url", "events", "secret", "is_active",
	"timeout_seconds", "max_retries", "retry_delay_seconds",
	"last_triggered", "success_count", "failure_count", "created_by", "created_at", "updated_at",
}

// heardByListener collects the events a listener is told.
type heardByListener struct {
	mu     sync.Mutex
	events []events.Event
}

func (h *heardByListener) listen(e events.Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = append(h.events, e)
}

func (h *heardByListener) all() []events.Event {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]events.Event(nil), h.events...)
}

// ofKind returns the events heard of one kind.
func (h *heardByListener) ofKind(kind domain.WebhookEvent) []events.Event {
	var of []events.Event
	for _, e := range h.all() {
		if e.Kind == events.Kind(kind) {
			of = append(of, e)
		}
	}
	return of
}

// listenerWebhookService is a real WebhookService over a mock pool.
func listenerWebhookService(t *testing.T) (*WebhookService, sqlmock.Sqlmock) {
	t.Helper()
	db, sqlMock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return NewWebhookService(repository.NewWebhookRepository(db)), sqlMock
}

// nestedEventData is event data with a map and a list in it, and a map in
// the list.
func nestedEventData() map[string]interface{} {
	return map[string]interface{}{
		"agentId": "3f0c1d6e-58a1-4f0e-9d53-0d3b0f3f2a11",
		"name":    "billing-agent",
		"score":   0.75,
		"labels":  map[string]interface{}{"team": "billing", "limits": map[string]interface{}{"daily": 10}},
		"steps":   []interface{}{"made", map[string]interface{}{"by": "registration"}, []interface{}{"inner"}},
	}
}

// An agent made through the real webhook service with a listener: the create
// returns no error, and the listener hears agent.created exactly once, with
// the organisation's id and the data of agentEventData.
func TestWebhookEventListener_HearsOneAgentMadeOnce(t *testing.T) {
	t.Parallel()
	s, agents, _ := registeringAgentService(t)
	agents.On("Update", mock.AnythingOfType("*domain.Agent")).Return(nil)

	webhookService, sqlMock := listenerWebhookService(t)
	heard := &heardByListener{}
	webhookService.SetEventListener(heard.listen)
	s.SetWebhookService(webhookService)

	// The create raises agent.created, agent.verified and trust_score.changed,
	// each on a goroutine of its own. The organisation has no webhook.
	orgID := uuid.New()
	sqlMock.MatchExpectationsInOrder(false)
	for range 3 {
		sqlMock.ExpectQuery(`FROM webhooks`).WithArgs(orgID).WillReturnRows(sqlmock.NewRows(listenerWebhookColumns))
	}

	before := time.Now().UTC()
	agent, err := s.CreateAgent(context.Background(), registrationRequest(), orgID, uuid.New(), nil, nil, "")
	require.NoError(t, err)
	require.NotNil(t, agent)

	require.Eventually(t, func() bool { return len(heard.all()) == 3 && sqlMock.ExpectationsWereMet() == nil },
		10*time.Second, 5*time.Millisecond, "the three events of the create are heard and go on to the read of the webhooks")
	after := time.Now().UTC()
	assert.Never(t, func() bool { return len(heard.all()) != 3 }, 200*time.Millisecond, 10*time.Millisecond,
		"no event is told twice")

	created := heard.ofKind(domain.WebhookEventAgentCreated)
	require.Len(t, created, 1, "agent.created is heard exactly once")
	assert.Equal(t, orgID, created[0].OrganizationID)
	assert.Equal(t, agentEventData(agent), created[0].Data)
	assert.Equal(t, agent.ID.String(), created[0].Data["agentId"])
	assert.Equal(t, "billing-agent", created[0].Data["name"])
	assert.Equal(t, time.UTC, created[0].At.Location())
	assert.False(t, created[0].At.Before(before) || created[0].At.After(after), "the time is the time of the call: %s", created[0].At)

	assert.Len(t, heard.ofKind(domain.WebhookEventAgentVerified), 1)
	assert.Len(t, heard.ofKind(domain.WebhookEventTrustScoreChanged), 1)
	for _, e := range heard.all() {
		assert.Equal(t, orgID, e.OrganizationID)
	}
}

// deliveredEventData raises agent.created with nestedEventData for an
// organisation with one subscribed endpoint, through a webhook service with
// the listener given, nil for none. It returns the data of the body the
// endpoint received, as it was sent, and the data the caller handed over as
// it stands after the call.
func deliveredEventData(t *testing.T, listener func(events.Event)) (sent json.RawMessage, callers map[string]interface{}) {
	t.Helper()
	posts := make(chan []byte, 4)
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		posts <- body
		w.WriteHeader(http.StatusOK)
	}))
	defer endpoint.Close()

	webhookService, sqlMock := listenerWebhookService(t)
	// The endpoint is an httptest server on loopback, which the egress client refuses.
	webhookService.newHTTPClient = loopbackAdmittingClient
	if listener != nil {
		webhookService.SetEventListener(listener)
	}

	orgID, webhookID := uuid.New(), uuid.New()
	now := time.Now().UTC()
	sqlMock.ExpectQuery(`FROM webhooks`).WithArgs(orgID).WillReturnRows(
		sqlmock.NewRows(listenerWebhookColumns).AddRow(
			webhookID.String(), orgID.String(), "agents", endpoint.URL,
			[]byte("{agent.created}"), "test-webhook-secret", true,
			5, 1, 1,
			nil, 0, 0, uuid.New().String(), now, now,
		))
	sqlMock.ExpectExec(`INSERT INTO webhook_deliveries`).WillReturnResult(sqlmock.NewResult(0, 1))
	sqlMock.ExpectExec(`UPDATE webhooks`).WillReturnResult(sqlmock.NewResult(0, 1))

	callers = nestedEventData()
	require.NoError(t, webhookService.TriggerEvent(context.Background(), orgID, domain.WebhookEventAgentCreated, callers))

	var body []byte
	select {
	case body = <-posts:
	case <-time.After(10 * time.Second):
		t.Fatal("the subscribed endpoint received no agent.created POST")
	}
	assert.Eventually(t, func() bool { return sqlMock.ExpectationsWereMet() == nil }, 5*time.Second, 10*time.Millisecond,
		"the delivery must be recorded as delivered")
	select {
	case <-posts:
		t.Fatal("expected exactly one POST")
	case <-time.After(100 * time.Millisecond):
	}

	var payload struct {
		Event          string          `json:"event"`
		OrganizationID string          `json:"organizationId"`
		Data           json.RawMessage `json:"data"`
	}
	require.NoError(t, json.Unmarshal(body, &payload), "%s", body)
	assert.Equal(t, "agent.created", payload.Event)
	assert.Equal(t, orgID.String(), payload.OrganizationID)
	require.NotEmpty(t, payload.Data, "the body carries the data: %s", body)
	return payload.Data, callers
}

// A listener that changes its Data, nested values too, changes nothing a
// webhook is sent: the data of the delivered body is what it is with no
// listener, and the caller's data is left as it was.
func TestWebhookEventListener_ChangingItsDataLeavesTheDeliveredBody(t *testing.T) {
	t.Parallel()
	withNone, _ := deliveredEventData(t, nil)

	var told []events.Event
	changing := func(e events.Event) {
		told = append(told, events.Event{Kind: e.Kind, OrganizationID: e.OrganizationID, At: e.At, Data: CopyEventData(e.Data)})
		e.Data["name"] = "changed"
		e.Data["added"] = true
		delete(e.Data, "agentId")
		labels := e.Data["labels"].(map[string]interface{})
		labels["team"] = "changed"
		labels["limits"].(map[string]interface{})["daily"] = -1
		steps := e.Data["steps"].([]interface{})
		steps[0] = "changed"
		steps[1].(map[string]interface{})["by"] = "changed"
		steps[2].([]interface{})[0] = "changed"
	}
	withChanging, callers := deliveredEventData(t, changing)

	require.Len(t, told, 1, "the listener is told once")
	assert.Equal(t, nestedEventData(), told[0].Data, "the listener is handed the data of the event")
	assert.JSONEq(t, string(withNone), string(withChanging), "the delivered data is the data delivered with no listener")
	assert.Equal(t, string(withNone), string(withChanging), "byte for byte")
	assert.Equal(t, nestedEventData(), callers, "the caller's data is left as it was")

	var sent map[string]interface{}
	require.NoError(t, json.Unmarshal(withChanging, &sent))
	assert.Equal(t, "billing-agent", sent["name"])
	assert.NotContains(t, sent, "added")
	assert.Equal(t, "billing", sent["labels"].(map[string]interface{})["team"])
	assert.Equal(t, "made", sent["steps"].([]interface{})[0])
}

// The listener is heard when the organisation has no webhook and when the
// read of the webhooks fails, and TriggerEvent's result is the one it gives
// with no listener. A listener that panics changes neither.
func TestWebhookEventListener_IsHeardWhateverTheReadOfTheWebhooksGives(t *testing.T) {
	failure := errors.New("the pool is closed")
	for _, cell := range []struct {
		name string
		read func(sqlMock sqlmock.Sqlmock, orgID uuid.UUID)
		want error
	}{
		{"the read returns no webhook", func(sqlMock sqlmock.Sqlmock, orgID uuid.UUID) {
			sqlMock.ExpectQuery(`FROM webhooks`).WithArgs(orgID).WillReturnRows(sqlmock.NewRows(listenerWebhookColumns))
		}, nil},
		{"the read returns a webhook of another kind", func(sqlMock sqlmock.Sqlmock, orgID uuid.UUID) {
			now := time.Now().UTC()
			sqlMock.ExpectQuery(`FROM webhooks`).WithArgs(orgID).WillReturnRows(
				sqlmock.NewRows(listenerWebhookColumns).AddRow(
					uuid.NewString(), orgID.String(), "alerts", "https://hooks.example.com/alerts",
					[]byte("{alert.created}"), "test-webhook-secret", true,
					5, 1, 1,
					nil, 0, 0, uuid.NewString(), now, now,
				))
		}, nil},
		{"the read fails", func(sqlMock sqlmock.Sqlmock, orgID uuid.UUID) {
			sqlMock.ExpectQuery(`FROM webhooks`).WithArgs(orgID).WillReturnError(failure)
		}, failure},
	} {
		t.Run(cell.name, func(t *testing.T) {
			// trigger raises one agent.created through a service of its own
			// with the listener given and returns TriggerEvent's result.
			trigger := func(t *testing.T, listener func(events.Event)) (uuid.UUID, error) {
				t.Helper()
				webhookService, sqlMock := listenerWebhookService(t)
				if listener != nil {
					webhookService.SetEventListener(listener)
				}
				orgID := uuid.New()
				cell.read(sqlMock, orgID)
				err := webhookService.TriggerEvent(context.Background(), orgID, domain.WebhookEventAgentCreated, nestedEventData())
				require.NoError(t, sqlMock.ExpectationsWereMet(), "the read of the webhooks ran")
				return orgID, err
			}

			_, withNone := trigger(t, nil)
			if cell.want == nil {
				require.NoError(t, withNone)
			} else {
				require.ErrorIs(t, withNone, cell.want)
			}

			heard := &heardByListener{}
			orgID, withListener := trigger(t, heard.listen)
			assert.Equal(t, withNone, withListener, "the result is the one with no listener")
			told := heard.all()
			require.Len(t, told, 1, "the listener is heard once")
			assert.Equal(t, events.Kind("agent.created"), told[0].Kind)
			assert.Equal(t, orgID, told[0].OrganizationID)
			assert.Equal(t, nestedEventData(), told[0].Data)

			_, withPanic := trigger(t, func(events.Event) { panic("the listener's own panic") })
			assert.Equal(t, withNone, withPanic, "a listener that panics changes no result and stops no read")
		})
	}

	t.Run("an event with no data is heard with none", func(t *testing.T) {
		webhookService, sqlMock := listenerWebhookService(t)
		heard := &heardByListener{}
		webhookService.SetEventListener(heard.listen)
		orgID := uuid.New()
		sqlMock.ExpectQuery(`FROM webhooks`).WithArgs(orgID).WillReturnRows(sqlmock.NewRows(listenerWebhookColumns))
		require.NoError(t, webhookService.TriggerEvent(context.Background(), orgID, domain.WebhookEventAgentDeleted, nil))
		told := heard.all()
		require.Len(t, told, 1)
		assert.Nil(t, told[0].Data)
	})

	t.Run("a listener set to nil is no listener", func(t *testing.T) {
		webhookService, sqlMock := listenerWebhookService(t)
		assert.Nil(t, webhookService.eventListener, "the zero value has no listener")
		heard := &heardByListener{}
		webhookService.SetEventListener(heard.listen)
		webhookService.SetEventListener(nil)
		assert.Nil(t, webhookService.eventListener)
		orgID := uuid.New()
		sqlMock.ExpectQuery(`FROM webhooks`).WithArgs(orgID).WillReturnRows(sqlmock.NewRows(listenerWebhookColumns))
		require.NoError(t, webhookService.TriggerEvent(context.Background(), orgID, domain.WebhookEventAgentCreated, nestedEventData()))
		assert.Empty(t, heard.all())
		require.NoError(t, sqlMock.ExpectationsWereMet())
	})
}

// The copy a listener is handed shares no map and no list with the data it
// was made from, at any depth, and holds the same values.
func TestWebhookEventListener_DataIsCopiedAtEveryDepth(t *testing.T) {
	assert.Nil(t, CopyEventData(nil), "the copy of no data is no data")

	empty := CopyEventData(map[string]interface{}{})
	assert.NotNil(t, empty)
	assert.Empty(t, empty)

	at := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	original := nestedEventData()
	original["at"] = at
	original["none"] = nil
	original["noList"] = []interface{}(nil)
	copied := CopyEventData(original)
	assert.Equal(t, original, copied)
	assert.Equal(t, at, copied["at"], "a value of another type is carried over")

	copied["name"] = "changed"
	copied["labels"].(map[string]interface{})["team"] = "changed"
	copied["labels"].(map[string]interface{})["limits"].(map[string]interface{})["daily"] = -1
	copied["steps"].([]interface{})[0] = "changed"
	copied["steps"].([]interface{})[1].(map[string]interface{})["by"] = "changed"
	copied["steps"].([]interface{})[2].([]interface{})[0] = "changed"
	delete(original, "at")
	delete(original, "none")
	delete(original, "noList")
	assert.Equal(t, nestedEventData(), original, "nothing done to the copy reaches the data it was made from")
}
