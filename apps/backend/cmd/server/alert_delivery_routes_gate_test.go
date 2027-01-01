package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/interfaces/http/handlers"
)

// The routes of /webhooks and /alert-channels that change where an
// organization's events and alerts are sent, or send a message out through a
// destination, need manager or admin. The four routes that read stay open to
// every user of the organization.

// alertDeliveryWriteRegistrations are the starts of the nine registrations in
// setupRoutes that carry the manager gate.
var alertDeliveryWriteRegistrations = []string{
	`webhooks.Post("/", `,
	`webhooks.Put("/:id", `,
	`webhooks.Delete("/:id", `,
	`webhooks.Post("/:id/rotate-secret", `,
	`webhooks.Post("/:id/test", `,
	`alertChannels.Post("/", `,
	`alertChannels.Put("/:id", `,
	`alertChannels.Delete("/:id", `,
	`alertChannels.Post("/:id/test", `,
}

// alertDeliveryReadRegistrations are the four registrations that carry no
// role gate.
var alertDeliveryReadRegistrations = []string{
	`webhooks.Get("/", h.Webhook.ListWebhooks)`,
	`webhooks.Get("/:id", h.Webhook.GetWebhook)`,
	`alertChannels.Get("/", h.AlertChannel.ListAlertChannels)`,
	`alertChannels.Get("/:id", h.AlertChannel.GetAlertChannel)`,
}

// TestAlertChannelAndWebhookWritesAreManagerGated reads main.go, as
// TestSensitiveAgentRoutesAreMemberGated does: each of the nine registrations
// is there once, carries middleware.ManagerMiddleware() and does not carry
// MemberMiddleware().
func TestAlertChannelAndWebhookWritesAreManagerGated(t *testing.T) {
	lines := strings.Split(stripComments(aim03ReadRepoFile(t, "apps/backend/cmd/server/main.go")), "\n")
	registered := func(start string) []string {
		var found []string
		for _, line := range lines {
			if strings.HasPrefix(strings.TrimSpace(line), start) {
				found = append(found, strings.TrimSpace(line))
			}
		}
		return found
	}

	for _, start := range alertDeliveryWriteRegistrations {
		found := registered(start)
		if !assert.Len(t, found, 1, "main.go registers %s... once", start) {
			continue
		}
		assert.True(t, strings.HasPrefix(found[0], start+"middleware.ManagerMiddleware(), h."),
			"%s must carry middleware.ManagerMiddleware() before its handler", found[0])
		assert.NotContains(t, found[0], "MemberMiddleware()", "%s admits a member", found[0])
	}
	for _, registration := range alertDeliveryReadRegistrations {
		assert.Len(t, registered(registration), 1, "main.go registers %s with no role gate", registration)
	}
}

// memoryWebhooks stands in for the webhook service: it keeps the webhooks it
// is given and counts the test payloads it is asked to send.
type memoryWebhooks struct {
	hooks map[uuid.UUID]*domain.Webhook
	tests int
}

func (m *memoryWebhooks) CreateWebhook(_ context.Context, req *application.CreateWebhookRequest, orgID, userID uuid.UUID) (*domain.Webhook, error) {
	hook := &domain.Webhook{ID: uuid.New(), OrganizationID: orgID, Name: req.Name, URL: req.URL, Events: req.Events,
		Secret: strings.Repeat("a", 64), IsActive: true, CreatedBy: userID}
	m.hooks[hook.ID] = hook
	return hook, nil
}

func (m *memoryWebhooks) ListWebhooks(_ context.Context, orgID uuid.UUID) ([]*domain.Webhook, error) {
	var out []*domain.Webhook
	for _, hook := range m.hooks {
		if hook.OrganizationID == orgID {
			out = append(out, hook)
		}
	}
	return out, nil
}

func (m *memoryWebhooks) GetWebhook(_ context.Context, id uuid.UUID) (*domain.Webhook, error) {
	hook, ok := m.hooks[id]
	if !ok {
		return nil, sql.ErrNoRows
	}
	return hook, nil
}

func (m *memoryWebhooks) DeleteWebhook(_ context.Context, id uuid.UUID) error {
	delete(m.hooks, id)
	return nil
}

func (m *memoryWebhooks) UpdateWebhook(ctx context.Context, id uuid.UUID, req *application.CreateWebhookRequest) (*domain.Webhook, error) {
	hook, err := m.GetWebhook(ctx, id)
	if err != nil {
		return nil, err
	}
	hook.Name, hook.URL, hook.Events = req.Name, req.URL, req.Events
	return hook, nil
}

func (m *memoryWebhooks) RotateWebhookSecret(ctx context.Context, id, _ uuid.UUID) (string, error) {
	hook, err := m.GetWebhook(ctx, id)
	if err != nil {
		return "", err
	}
	hook.Secret = strings.Repeat("b", 64)
	return hook.Secret, nil
}

func (m *memoryWebhooks) TestWebhook(context.Context, uuid.UUID) (*application.WebhookTestResult, error) {
	m.tests++
	return &application.WebhookTestResult{Success: true, StatusCode: fiber.StatusNoContent}, nil
}

// memoryAlertChannels stands in for the alert channel service in the same
// way.
type memoryAlertChannels struct {
	channels map[uuid.UUID]*domain.AlertChannel
	tests    int
}

func (m *memoryAlertChannels) CreateAlertChannel(_ context.Context, orgID, _ uuid.UUID, req *application.AlertChannelRequest) (*domain.AlertChannel, error) {
	channel := &domain.AlertChannel{ID: uuid.New(), OrganizationID: orgID, Name: *req.Name, Kind: domain.AlertChannelKind(*req.Kind),
		MinSeverity: domain.AlertSeverity(*req.MinSeverity), IsActive: true, Config: map[string]string{}}
	if err := json.Unmarshal(req.Config, &channel.Config); err != nil {
		return nil, err
	}
	m.channels[channel.ID] = channel
	return channel, nil
}

func (m *memoryAlertChannels) GetAlertChannel(_ context.Context, orgID, id uuid.UUID) (*domain.AlertChannel, error) {
	channel, ok := m.channels[id]
	if !ok || channel.OrganizationID != orgID {
		return nil, domain.ErrAlertChannelNotFound
	}
	return channel, nil
}

func (m *memoryAlertChannels) ListAlertChannels(_ context.Context, orgID uuid.UUID) ([]*domain.AlertChannel, error) {
	var out []*domain.AlertChannel
	for _, channel := range m.channels {
		if channel.OrganizationID == orgID {
			out = append(out, channel)
		}
	}
	return out, nil
}

func (m *memoryAlertChannels) UpdateAlertChannel(ctx context.Context, orgID, id uuid.UUID, req *application.AlertChannelRequest) (*domain.AlertChannel, error) {
	channel, err := m.GetAlertChannel(ctx, orgID, id)
	if err != nil {
		return nil, err
	}
	if req.MinSeverity != nil {
		channel.MinSeverity = domain.AlertSeverity(*req.MinSeverity)
	}
	return channel, nil
}

func (m *memoryAlertChannels) DeleteAlertChannel(_ context.Context, _, id uuid.UUID) error {
	delete(m.channels, id)
	return nil
}

func (m *memoryAlertChannels) SendTestMessage(context.Context, uuid.UUID, uuid.UUID) (*application.AlertChannelTestResult, error) {
	m.tests++
	code := fiber.StatusOK
	return &application.AlertChannelTestResult{Delivered: true, StatusCode: &code}, nil
}

// alertDeliveryAuditRow is one audit row a handler wrote through LogAction.
type alertDeliveryAuditRow struct {
	user         uuid.UUID
	action       domain.AuditAction
	resourceType string
	resourceID   uuid.UUID
}

// alertDeliveryAudit keeps the rows the handlers write through LogAction.
type alertDeliveryAudit struct {
	handlers.AuditServicer
	rows []alertDeliveryAuditRow
}

func (a *alertDeliveryAudit) LogAction(_ context.Context, _, userID uuid.UUID, action domain.AuditAction, resourceType string, resourceID uuid.UUID, _, _ string, _ map[string]interface{}) error {
	a.rows = append(a.rows, alertDeliveryAuditRow{userID, action, resourceType, resourceID})
	return nil
}

// alertDeliveryFixture is the server's route table over the webhook and alert
// channel handlers, which hold the in-memory services above.
type alertDeliveryFixture struct {
	*roleGateFixture
	hooks    *memoryWebhooks
	channels *memoryAlertChannels
	audit    *alertDeliveryAudit
}

func newAlertDeliveryFixture(t *testing.T) *alertDeliveryFixture {
	t.Helper()
	f := &alertDeliveryFixture{
		hooks:    &memoryWebhooks{hooks: map[uuid.UUID]*domain.Webhook{}},
		channels: &memoryAlertChannels{channels: map[uuid.UUID]*domain.AlertChannel{}},
		audit:    &alertDeliveryAudit{},
	}
	f.roleGateFixture = newRoleGateFixture(t, &Handlers{
		Webhook:      handlers.NewWebhookHandlerWithInterfaces(f.hooks, f.audit),
		AlertChannel: handlers.NewAlertChannelHandler(f.channels, f.audit, nil),
	})
	return f
}

// as returns a sender of requests that carry an access token of user with
// role in the fixture's organization.
func (f *alertDeliveryFixture) as(t *testing.T, user uuid.UUID, role domain.UserRole) func(method, target, body string) (int, string) {
	t.Helper()
	token, err := f.jwt.GenerateAccessToken(user.String(), f.org.String(), string(role)+"@example.com", string(role))
	require.NoError(t, err)
	return func(method, target, body string) (int, string) {
		t.Helper()
		return f.do(t, method, target, body, map[string]string{"Authorization": "Bearer " + token})
	}
}

const (
	alertDeliveryWebhookBody = `{"name":"receiver","url":"https://hooks.example.com/aim","events":["agent.created"]}`
	alertDeliveryChannelBody = `{"name":"on-call","kind":"slack","config":{"webhookUrl":"https://hooks.slack.com/services/T000/B000/not-a-destination"},"minSeverity":"warning"}`
)

// alertDeliveryWrite is one of the nine routes, with the request sent to it
// and the status its handler answers the manager.
type alertDeliveryWrite struct {
	method, route, body string
	admitted            int
}

// alertDeliveryWrites are the nine routes in an order a caller can run them
// in against webhook hookID and channel channelID: the deletes come last.
func alertDeliveryWrites(hookID, channelID uuid.UUID) []alertDeliveryWrite {
	hook := "/api/v1/webhooks/" + hookID.String()
	channel := "/api/v1/alert-channels/" + channelID.String()
	return []alertDeliveryWrite{
		{fiber.MethodPost, "/api/v1/webhooks", alertDeliveryWebhookBody, fiber.StatusCreated},
		{fiber.MethodPut, hook, alertDeliveryWebhookBody, fiber.StatusOK},
		{fiber.MethodPost, hook + "/rotate-secret", "", fiber.StatusOK},
		{fiber.MethodPost, hook + "/test", "", fiber.StatusOK},
		{fiber.MethodDelete, hook, "", fiber.StatusNoContent},
		{fiber.MethodPost, "/api/v1/alert-channels", alertDeliveryChannelBody, fiber.StatusCreated},
		{fiber.MethodPut, channel, `{"minSeverity":"critical"}`, fiber.StatusOK},
		{fiber.MethodPost, channel + "/test", "", fiber.StatusOK},
		{fiber.MethodDelete, channel, "", fiber.StatusNoContent},
	}
}

// seed creates one webhook and one alert channel through the routes as send's
// caller and returns their ids.
func (f *alertDeliveryFixture) seed(t *testing.T, send func(method, target, body string) (int, string)) (uuid.UUID, uuid.UUID) {
	t.Helper()
	var created struct {
		ID uuid.UUID `json:"id"`
	}
	status, body := send(fiber.MethodPost, "/api/v1/webhooks", alertDeliveryWebhookBody)
	require.Equal(t, fiber.StatusCreated, status, body)
	require.NoError(t, json.Unmarshal([]byte(body), &created), body)
	hookID := created.ID

	status, body = send(fiber.MethodPost, "/api/v1/alert-channels", alertDeliveryChannelBody)
	require.Equal(t, fiber.StatusCreated, status, body)
	require.NoError(t, json.Unmarshal([]byte(body), &created), body)
	return hookID, created.ID
}

// A member's token, and a viewer's, is answered 403 by the role middleware on
// each of the nine routes, and nothing is changed, sent or audited.
func TestAlertChannelAndWebhookWritesRefuseAMember(t *testing.T) {
	f := newAlertDeliveryFixture(t)
	hookID, channelID := f.seed(t, f.as(t, uuid.New(), domain.RoleManager))
	hookBefore, channelBefore := *f.hooks.hooks[hookID], *f.channels.channels[channelID]
	auditedBefore := len(f.audit.rows)

	for _, role := range []domain.UserRole{domain.RoleMember, domain.RoleViewer} {
		send := f.as(t, uuid.New(), role)
		for _, write := range alertDeliveryWrites(hookID, channelID) {
			t.Run(string(role)+" "+write.method+" "+write.route, func(t *testing.T) {
				status, body := send(write.method, write.route, write.body)
				assert.Equal(t, fiber.StatusForbidden, status, "body: %s", body)
				assert.Contains(t, body, managerRefusal, "the role middleware refused it, not the handler")
			})
		}
	}

	require.Len(t, f.hooks.hooks, 1, "no webhook was created or deleted")
	require.Len(t, f.channels.channels, 1, "no alert channel was created or deleted")
	assert.Equal(t, hookBefore.Secret, f.hooks.hooks[hookID].Secret, "the webhook's secret was not rotated")
	assert.Equal(t, channelBefore.MinSeverity, f.channels.channels[channelID].MinSeverity, "the channel was not updated")
	assert.Zero(t, f.hooks.tests+f.channels.tests, "no test message was sent")
	assert.Len(t, f.audit.rows, auditedBefore, "a refused write leaves no audit row")
}

// A member, like a viewer, still reads both lists and one webhook or channel.
func TestAlertChannelAndWebhookReadsAnswerAMember(t *testing.T) {
	f := newAlertDeliveryFixture(t)
	hookID, channelID := f.seed(t, f.as(t, uuid.New(), domain.RoleManager))

	for _, role := range []domain.UserRole{domain.RoleMember, domain.RoleViewer} {
		send := f.as(t, uuid.New(), role)
		for _, target := range []string{
			"/api/v1/webhooks",
			"/api/v1/webhooks/" + hookID.String(),
			"/api/v1/alert-channels",
			"/api/v1/alert-channels/" + channelID.String(),
		} {
			status, body := send(fiber.MethodGet, target, "")
			assert.Equal(t, fiber.StatusOK, status, "GET %s as %s: %s", target, role, body)
		}
	}
}

// A manager and an admin reach the handler on each of the nine routes, and
// every audit row of what they wrote carries their own user id: among them
// the update and the delete of the webhook and of the alert channel.
func TestAlertChannelAndWebhookWritesAdmitAManagerAndAuditTheCaller(t *testing.T) {
	for _, role := range []domain.UserRole{domain.RoleManager, domain.RoleAdmin} {
		t.Run(string(role), func(t *testing.T) {
			f := newAlertDeliveryFixture(t)
			caller := uuid.New()
			send := f.as(t, caller, role)
			hookID, channelID := f.seed(t, send)
			f.audit.rows = nil

			for _, write := range alertDeliveryWrites(hookID, channelID) {
				status, body := send(write.method, write.route, write.body)
				assert.Equal(t, write.admitted, status, "%s %s: %s", write.method, write.route, body)
				assert.NotContains(t, body, managerRefusal)
			}
			assert.Equal(t, 1, f.hooks.tests, "the webhook test was sent")
			assert.Equal(t, 1, f.channels.tests, "the alert channel test was sent")

			type written struct {
				action       domain.AuditAction
				resourceType string
				resourceID   uuid.UUID
			}
			var rows []written
			for _, row := range f.audit.rows {
				assert.Equal(t, caller, row.user, "the %s of %s %s is audited as the caller", row.action, row.resourceType, row.resourceID)
				rows = append(rows, written{row.action, row.resourceType, row.resourceID})
			}
			for _, want := range []written{
				{domain.AuditActionUpdate, "webhook", hookID},
				{domain.AuditActionDelete, "webhook", hookID},
				{domain.AuditActionUpdate, "alert_channel", channelID},
				{domain.AuditActionDelete, "alert_channel", channelID},
			} {
				assert.Contains(t, rows, want)
			}
		})
	}
}
