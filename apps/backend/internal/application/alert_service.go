package application

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// ErrAlertNotFound is returned by AlertService write paths
// (AcknowledgeAlert / ResolveAlert) when the alert does not exist OR
// exists in another organization. The two cases are deliberately
// collapsed to preserve existence-secrecy across tenant boundaries —
// without this collapse, the response distinguishes "wrong UUID" from
// "right UUID, wrong org" and becomes a cross-tenant existence oracle
// for alert IDs (also enabling the historical system-wide ack/resolve
// IDOR closed here). Handler maps this sentinel to 404 with a fixed
// body; see tenant_scope.go:respondResourceNotFound for the matching
// shape on the path-id helper side.
var ErrAlertNotFound = errors.New("alert not found")

// AlertCoalesceWindow is how long an unacknowledged alert absorbs repeats that
// carry its dedupe key, measured from the alert's creation. Within the window a
// repeat increments the alert's occurrence count and fires no webhook, so a
// producer that sets a dedupe key creates at most one alert, and one
// alert.created delivery, per key per window per organization.
const AlertCoalesceWindow = 10 * time.Minute

// CapabilityViolationDedupeKey identifies repeats of one capability violation:
// the same agent attempting the same capability on the same resource. The
// capability and resource are caller-supplied and unbounded, so they enter the
// key as a fixed-length digest; the length prefix keeps ("a:b", "c") and
// ("a", "b:c") distinct.
func CapabilityViolationDedupeKey(agentID uuid.UUID, capability, resource string) string {
	return capabilityAlertDedupeKey("capability_violation", agentID, capability, resource)
}

// UnregisteredCapabilityDedupeKey identifies repeats of one action that the
// capability check allows in monitoring mode for an agent with no granted
// capabilities: the same agent, capability and resource. It differs from
// CapabilityViolationDedupeKey, so once the agent is granted a capability, a
// violation is not counted on an alert that says it has none.
func UnregisteredCapabilityDedupeKey(agentID uuid.UUID, capability, resource string) string {
	return capabilityAlertDedupeKey("unregistered_capability", agentID, capability, resource)
}

// noGrantedCapabilitiesAlertKind begins the dedupe key of the alert raised for
// a denial because the agent has no granted capabilities.
const noGrantedCapabilitiesAlertKind = "no_granted_capabilities"

// NoGrantedCapabilitiesDedupeKey identifies repeats of one action that the
// capability check denies in strict mode because the agent has no granted
// capabilities: the same agent, capability and resource. It differs from
// CapabilityViolationDedupeKey, so once the agent is granted a capability, a
// violation raises its own High alert instead of being counted on an alert
// that says the agent has none.
func NoGrantedCapabilitiesDedupeKey(agentID uuid.UUID, capability, resource string) string {
	return capabilityAlertDedupeKey(noGrantedCapabilitiesAlertKind, agentID, capability, resource)
}

// IsNoGrantedCapabilitiesAlert reports whether alert is the one raised for a
// denial because the agent has no granted capabilities.
func IsNoGrantedCapabilitiesAlert(alert *domain.Alert) bool {
	return strings.HasPrefix(alert.DedupeKey, noGrantedCapabilitiesAlertKind+":")
}

// NotifyModeDedupeKey identifies repeats of one action run through a grant in
// notify mode: the same agent, capability and resource.
func NotifyModeDedupeKey(agentID uuid.UUID, capability, resource string) string {
	return capabilityAlertDedupeKey("notify_mode", agentID, capability, resource)
}

func capabilityAlertDedupeKey(kind string, agentID uuid.UUID, capability, resource string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d:%s%s", len(capability), capability, resource)))
	return kind + ":" + agentID.String() + ":" + hex.EncodeToString(sum[:])
}

// coalesceAlert stores an alert that carries a dedupe key: it counts the alert
// on the newest unacknowledged alert in its organization with the same key
// created within AlertCoalesceWindow of now, or inserts it when there is none,
// and reports whether it inserted.
func coalesceAlert(repo domain.AlertRepository, alert *domain.Alert, now time.Time) (bool, error) {
	if alert.CreatedAt.IsZero() {
		alert.CreatedAt = now
	}
	return repo.CreateCoalesced(alert, now.Add(-AlertCoalesceWindow), now)
}

// AlertService handles alert management
type AlertService struct {
	alertRepo      domain.AlertRepository
	agentRepo      domain.AgentRepository
	db             *sql.DB // For anomaly detection queries
	webhookService webhookEventDispatcher
	now            func() time.Time
}

// NewAlertService creates a new alert service
func NewAlertService(
	alertRepo domain.AlertRepository,
	agentRepo domain.AgentRepository,
	db *sql.DB,
) *AlertService {
	log.Printf("Alert coalescing window: %s", AlertCoalesceWindow)
	return &AlertService{
		alertRepo: alertRepo,
		agentRepo: agentRepo,
		db:        db,
		now:       time.Now,
	}
}

// SetWebhookService sets the webhook service for triggering webhooks
func (s *AlertService) SetWebhookService(webhookService *WebhookService) {
	s.webhookService = asWebhookEventDispatcher(webhookService)
}

// alertInsertObservable is an alert repository that gives each alert it
// inserts to the observers added with OnCreate, as
// *repository.AlertRepository does.
type alertInsertObservable interface {
	OnCreate(fn func(*domain.Alert))
}

// OnAlertCreated adds fn to the observers of the service's alert repository,
// which gives fn each alert it inserts, whether this service or another
// holder of the same repository wrote it, and not a repeat counted on an open
// alert. It reports false, and adds nothing, when the repository does not
// give out the alerts it inserts. Call it at startup, before the repository
// is shared.
func (s *AlertService) OnAlertCreated(fn func(*domain.Alert)) bool {
	repo, ok := s.alertRepo.(alertInsertObservable)
	if !ok {
		return false
	}
	repo.OnCreate(fn)
	return true
}

// CreateAlert creates a new alert and triggers webhooks.
//
// An alert with a DedupeKey is coalesced: when an unacknowledged alert in the
// same organization with the same key was created within AlertCoalesceWindow,
// the repeat is counted on that alert and no alert is created and no webhook
// fires. The lookup and the insert are one step in the repository, so
// concurrent first occurrences of a key create one alert.
func (s *AlertService) CreateAlert(ctx context.Context, alert *domain.Alert) error {
	if alert.DedupeKey != "" {
		created, err := coalesceAlert(s.alertRepo, alert, s.now())
		if err != nil {
			return err
		}
		if !created {
			return nil
		}
	} else if err := s.alertRepo.Create(alert); err != nil {
		return err
	}

	// Trigger webhook for alert.created
	if s.webhookService != nil {
		s.triggerAlertWebhook(ctx, alert, domain.WebhookEventAlertCreated)
	}

	return nil
}

// triggerAlertWebhook sends webhook notification for alert events
func (s *AlertService) triggerAlertWebhook(ctx context.Context, alert *domain.Alert, event domain.WebhookEvent) {
	data := map[string]interface{}{
		"alertId":      alert.ID.String(),
		"alertType":    string(alert.AlertType),
		"severity":     string(alert.Severity),
		"title":        alert.Title,
		"description":  alert.Description,
		"resourceType": alert.ResourceType,
		"resourceId":   alert.ResourceID.String(),
		"acknowledged": alert.IsAcknowledged,
		"createdAt":    alert.CreatedAt,
	}

	if alert.AgentName != "" {
		data["agentName"] = alert.AgentName
	}

	// Delivery runs after the request that created the alert has returned, so
	// it must not use that request's context: a deadline or cancellation set
	// on the request would end the delivery with it.
	go func() {
		if err := s.webhookService.TriggerEvent(context.Background(), alert.OrganizationID, event, data); err != nil {
			fmt.Printf("Failed to trigger %s webhook: %v\n", event, err)
		}
	}()
}

// GetUnacknowledgedAlerts retrieves unacknowledged alerts
func (s *AlertService) GetUnacknowledgedAlerts(ctx context.Context, orgID uuid.UUID) ([]*domain.Alert, error) {
	return s.alertRepo.GetUnacknowledged(orgID)
}

// CountUnacknowledged returns counts for all alerts, acknowledged alerts, and unacknowledged alerts for an organization
func (s *AlertService) CountUnacknowledged(ctx context.Context, orgID uuid.UUID) (allCount, acknowledgedCount, unacknowledgedCount int, err error) {
	// Get total count of all alerts
	allCount, err = s.alertRepo.CountByOrganization(orgID)
	if err != nil {
		return 0, 0, 0, err
	}

	// Get unacknowledged alerts
	unacknowledgedAlerts, err := s.alertRepo.GetUnacknowledged(orgID)
	if err != nil {
		return 0, 0, 0, err
	}
	unacknowledgedCount = len(unacknowledgedAlerts)

	// Calculate acknowledged count
	acknowledgedCount = allCount - unacknowledgedCount

	return allCount, acknowledgedCount, unacknowledgedCount, nil
}

// CountBySeverity returns counts of alerts grouped by severity level
func (s *AlertService) CountBySeverity(ctx context.Context, orgID uuid.UUID, status string) (critical, high, warning, info int, err error) {
	return s.alertRepo.CountBySeverity(orgID, status)
}

// CheckAPIKeyExpiry checks for expiring API keys and creates alerts
// NOTE: This method is not currently used but kept for future expansion
// when API key expiry tracking is added to the system
func (s *AlertService) CheckAPIKeyExpiry(ctx context.Context, orgID uuid.UUID) error {
	// TODO: Implement when API key repository is added to AlertService
	// For now, this is a no-op
	return nil
}

// CheckTrustScores checks for low trust scores and creates alerts
func (s *AlertService) CheckTrustScores(ctx context.Context, orgID uuid.UUID) error {
	agents, err := s.agentRepo.GetByOrganization(orgID)
	if err != nil {
		return err
	}

	lowScoreThreshold := 0.4

	for _, agent := range agents {
		if agent.TrustScore < lowScoreThreshold && agent.Status == domain.AgentStatusVerified {
			alert := &domain.Alert{
				OrganizationID: orgID,
				AlertType:      domain.AlertTrustScoreLow,
				Severity:       domain.SeverityCritical,
				Title:          fmt.Sprintf("Low Trust Score for '%s'", agent.DisplayName),
				Description:    fmt.Sprintf("Agent trust score is %.1f%%, below the recommended threshold", agent.TrustScore*100),
				ResourceType:   "agent",
				ResourceID:     agent.ID,
			}

			// Check if alert already exists
			existing, _ := s.alertRepo.GetUnacknowledged(orgID)
			exists := false
			for _, a := range existing {
				if a.ResourceID == agent.ID && a.AlertType == domain.AlertTrustScoreLow {
					exists = true
					break
				}
			}

			if !exists {
				s.alertRepo.Create(alert)
			}
		}
	}

	return nil
}

// RunProactiveChecks runs all proactive alert checks
func (s *AlertService) RunProactiveChecks(ctx context.Context, orgID uuid.UUID) error {
	if err := s.CheckAPIKeyExpiry(ctx, orgID); err != nil {
		return fmt.Errorf("API key expiry check failed: %w", err)
	}

	if err := s.CheckTrustScores(ctx, orgID); err != nil {
		return fmt.Errorf("trust score check failed: %w", err)
	}

	return nil
}

// GetAlerts retrieves alerts with filtering
func (s *AlertService) GetAlerts(
	ctx context.Context,
	orgID uuid.UUID,
	severity string,
	status string,
	limit int,
	offset int,

) ([]*domain.Alert, int, error) {
	// Use filtered repository methods if status is provided
	alerts, err := s.alertRepo.GetByOrganizationFiltered(orgID, status, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	total, err := s.alertRepo.CountByOrganizationFiltered(orgID, status)
	if err != nil {
		return alerts, 0, fmt.Errorf("failed to get total alerts: %w", err)
	}
	return alerts, total, nil
}

// AcknowledgeAlert acknowledges an alert.
//
// SECURITY (A3d-v R7 follow-up): before the prior fix, orgID was
// accepted in the signature but never used — the repo call ran
// `WHERE id = $1` system-wide, so any authenticated caller could
// acknowledge any tenant's alert by guessing the UUID. The lint
// extension shipped in PR #189 flagged this as class #3
// (accepted-but-unused). The fix loads the alert via GetByID, compares
// alert.OrganizationID to the caller's orgID, and collapses
// not-found + cross-tenant + uuid.Nil mismatch to ErrAlertNotFound so
// the handler returns a fixed 404 with no existence-oracle side
// channel. Phase 4.5 defense-in-depth: the gate also rejects uuid.Nil
// on either side (production rows are NOT NULL but defends against
// future repo bugs returning zero-valued structs).
func (s *AlertService) AcknowledgeAlert(
	ctx context.Context,
	alertID uuid.UUID,
	orgID uuid.UUID,
	userID uuid.UUID,
) error {
	alert, err := s.alertRepo.GetByID(alertID)
	if err != nil || alert == nil {
		return ErrAlertNotFound
	}
	if orgID == uuid.Nil || alert.OrganizationID == uuid.Nil || alert.OrganizationID != orgID {
		return ErrAlertNotFound
	}

	if err := s.alertRepo.Acknowledge(alertID, userID); err != nil {
		return err
	}

	// Trigger webhook for alert.acknowledged
	if s.webhookService != nil {
		alert.IsAcknowledged = true
		alert.AcknowledgedBy = &userID
		s.triggerAlertWebhook(ctx, alert, domain.WebhookEventAlertAcknowledged)
	}

	return nil
}

// BulkAcknowledgeAlerts acknowledges multiple alerts in one request
func (s *AlertService) BulkAcknowledgeAlerts(
	ctx context.Context,
	orgID uuid.UUID,
	userID uuid.UUID,
) (int, error) {
	return s.alertRepo.BulkAcknowledge(orgID, userID)
}

// ResolveAlert marks an alert as resolved.
//
// SECURITY (A3d-v R7 follow-up): same orgID-accepted-but-unused IDOR
// as AcknowledgeAlert above. Same Load → org-check → ErrAlertNotFound
// collapse pattern. See AcknowledgeAlert comment for the rationale.
//
// Implementation note: the underlying ResolveAlert call still maps to
// alertRepo.Acknowledge until the domain model gains a resolved
// status (preserves pre-existing TODO behavior; not in scope of the
// security fix).
func (s *AlertService) ResolveAlert(
	ctx context.Context,
	alertID uuid.UUID,
	orgID uuid.UUID,
	userID uuid.UUID,
	resolution string,
) error {
	alert, err := s.alertRepo.GetByID(alertID)
	if err != nil || alert == nil {
		return ErrAlertNotFound
	}
	if orgID == uuid.Nil || alert.OrganizationID == uuid.Nil || alert.OrganizationID != orgID {
		return ErrAlertNotFound
	}
	return s.alertRepo.Acknowledge(alertID, userID)
}

// ============================================================================
// UNUSUAL ACCESS PATTERN DETECTION
// ============================================================================

// UnusualAccessPatternConfig defines thresholds for anomaly detection
type UnusualAccessPatternConfig struct {
	HighVolumeThreshold   int           // Number of requests that triggers high volume alert
	TimeWindowMinutes     int           // Time window for rate limiting checks
	OffHoursStart         int           // Hour when off-hours begin (e.g., 22 = 10 PM)
	OffHoursEnd           int           // Hour when off-hours end (e.g., 6 = 6 AM)
	NewResourceAlertDelay time.Duration // Don't alert on new resources within this period
}

// DefaultUnusualAccessConfig returns default configuration
func DefaultUnusualAccessConfig() UnusualAccessPatternConfig {
	return UnusualAccessPatternConfig{
		HighVolumeThreshold:   100,            // 100+ requests in window
		TimeWindowMinutes:     5,              // 5-minute window
		OffHoursStart:         0,              // Midnight UTC (disabled - 0 to 0 means never off-hours)
		OffHoursEnd:           0,              // Midnight UTC (disabled - use org timezone settings when available)
		NewResourceAlertDelay: 24 * time.Hour, // Don't alert for 24h on new resources
	}
}

// DetectUnusualAccessPatterns checks for anomalous agent behavior
func (s *AlertService) DetectUnusualAccessPatterns(ctx context.Context, orgID uuid.UUID, agentID uuid.UUID) ([]*domain.Alert, error) {
	if s.db == nil {
		fmt.Printf("[ANOMALY-DETECTION] Skipped: DB not configured (orgID=%s, agentID=%s)\n", orgID, agentID)
		return nil, nil // DB not configured, skip detection
	}

	config := DefaultUnusualAccessConfig()
	alerts := make([]*domain.Alert, 0)

	fmt.Printf("[ANOMALY-DETECTION] Starting checks for agent %s in org %s (config: volume=%d/%dmin, offHours=%d:00-%d:00)\n",
		agentID, orgID, config.HighVolumeThreshold, config.TimeWindowMinutes, config.OffHoursStart, config.OffHoursEnd)

	// 1. Check for high volume of requests
	highVolumeAlert, err := s.checkHighVolumeAccess(ctx, orgID, agentID, config)
	if err != nil {
		fmt.Printf("[ANOMALY-DETECTION] High volume check failed: %v\n", err)
	} else if highVolumeAlert != nil {
		fmt.Printf("[ANOMALY-DETECTION] HIGH VOLUME DETECTED: Agent %s made excessive requests (severity: %s)\n",
			agentID, highVolumeAlert.Severity)
		alerts = append(alerts, highVolumeAlert)
	}

	// 2. Check for off-hours access
	offHoursAlert, err := s.checkOffHoursAccess(ctx, orgID, agentID, config)
	if err != nil {
		fmt.Printf("[ANOMALY-DETECTION] Off-hours check failed: %v\n", err)
	} else if offHoursAlert != nil {
		fmt.Printf("[ANOMALY-DETECTION] OFF-HOURS ACCESS: Agent %s active during unusual hours (severity: %s)\n",
			agentID, offHoursAlert.Severity)
		alerts = append(alerts, offHoursAlert)
	}

	// 3. Check for unusual resource access
	resourceAlerts, err := s.checkUnusualResourceAccess(ctx, orgID, agentID, config)
	if err != nil {
		fmt.Printf("[ANOMALY-DETECTION] Resource access check failed: %v\n", err)
	} else if len(resourceAlerts) > 0 {
		fmt.Printf("[ANOMALY-DETECTION] UNUSUAL RESOURCES: Agent %s accessed %d new resources (severity: info)\n",
			agentID, len(resourceAlerts))
		alerts = append(alerts, resourceAlerts...)
	}

	// 4. Check for failed verification spike
	failedAlert, err := s.checkFailedVerificationSpike(ctx, orgID, agentID, config)
	if err != nil {
		fmt.Printf("[ANOMALY-DETECTION] Failed verification check failed: %v\n", err)
	} else if failedAlert != nil {
		fmt.Printf("[ANOMALY-DETECTION] FAILED VERIFICATION SPIKE: Agent %s has high failure rate (severity: %s)\n",
			agentID, failedAlert.Severity)
		alerts = append(alerts, failedAlert)
	}

	// Create all detected alerts
	alertsCreated := 0
	alertsSkipped := 0
	for _, alert := range alerts {
		// Check if similar alert already exists
		existing, _ := s.alertRepo.GetUnacknowledged(orgID)
		exists := false
		for _, a := range existing {
			if a.ResourceID == alert.ResourceID && a.AlertType == alert.AlertType {
				exists = true
				break
			}
		}
		if !exists {
			if err := s.alertRepo.Create(alert); err != nil {
				fmt.Printf("[ANOMALY-DETECTION] Failed to create alert: %v\n", err)
			} else {
				alertsCreated++
				fmt.Printf("[ANOMALY-DETECTION] Alert created: type=%s, severity=%s, title='%s'\n",
					alert.AlertType, alert.Severity, alert.Title)
			}
		} else {
			alertsSkipped++
		}
	}

	fmt.Printf("[ANOMALY-DETECTION] Completed for agent %s: %d anomalies detected, %d alerts created, %d skipped (duplicate)\n",
		agentID, len(alerts), alertsCreated, alertsSkipped)

	return alerts, nil
}

// checkHighVolumeAccess detects unusually high request volumes
func (s *AlertService) checkHighVolumeAccess(ctx context.Context, orgID, agentID uuid.UUID, config UnusualAccessPatternConfig) (*domain.Alert, error) {
	var count int
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM verification_events
		WHERE agent_id = $1
		AND created_at >= NOW() - INTERVAL '1 minute' * $2
	`, agentID, config.TimeWindowMinutes).Scan(&count)

	if err != nil {
		return nil, err
	}

	if count >= config.HighVolumeThreshold {
		agent, _ := s.agentRepo.GetByID(agentID)
		agentName := "Unknown Agent"
		if agent != nil {
			agentName = agent.DisplayName
		}

		return &domain.Alert{
			OrganizationID: orgID,
			AlertType:      domain.AlertUnusualActivity,
			Severity:       domain.AlertSeverityWarning,
			Title:          fmt.Sprintf("High Volume Access Pattern Detected for '%s'", agentName),
			Description:    fmt.Sprintf("Agent made %d verification requests in %d minutes (threshold: %d). This may indicate automated abuse or misconfiguration.", count, config.TimeWindowMinutes, config.HighVolumeThreshold),
			ResourceType:   "agent",
			ResourceID:     agentID,
			AgentName:      agentName,
		}, nil
	}

	return nil, nil
}

// checkOffHoursAccess detects access during unusual hours
func (s *AlertService) checkOffHoursAccess(ctx context.Context, orgID, agentID uuid.UUID, config UnusualAccessPatternConfig) (*domain.Alert, error) {
	// Skip if off-hours detection is disabled (start == end means disabled)
	if config.OffHoursStart == config.OffHoursEnd {
		return nil, nil
	}

	currentHour := time.Now().Hour()
	isOffHours := currentHour >= config.OffHoursStart || currentHour < config.OffHoursEnd

	if !isOffHours {
		return nil, nil
	}

	// Check if agent has activity in the last 5 minutes during off-hours
	var count int
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM verification_events
		WHERE agent_id = $1
		AND created_at >= NOW() - INTERVAL '5 minutes'
	`, agentID).Scan(&count)

	if err != nil {
		return nil, err
	}

	if count > 0 {
		agent, _ := s.agentRepo.GetByID(agentID)
		agentName := "Unknown Agent"
		if agent != nil {
			agentName = agent.DisplayName
		}

		return &domain.Alert{
			OrganizationID: orgID,
			AlertType:      domain.AlertUnusualActivity,
			Severity:       domain.AlertSeverityWarning,
			Title:          fmt.Sprintf("Off-Hours Activity Detected for '%s'", agentName),
			Description:    fmt.Sprintf("Agent is active during off-hours (%02d:00-%02d:00). Verify this is expected behavior.", config.OffHoursStart, config.OffHoursEnd),
			ResourceType:   "agent",
			ResourceID:     agentID,
			AgentName:      agentName,
		}, nil
	}

	return nil, nil
}

// checkUnusualResourceAccess detects access to resources the agent hasn't used before
func (s *AlertService) checkUnusualResourceAccess(ctx context.Context, orgID, agentID uuid.UUID, config UnusualAccessPatternConfig) ([]*domain.Alert, error) {
	// Find resources accessed in the last hour that weren't accessed in the previous 7 days
	rows, err := s.db.QueryContext(ctx, `
		SELECT DISTINCT resource_type, resource_id
		FROM verification_events
		WHERE agent_id = $1
		AND created_at >= NOW() - INTERVAL '1 hour'
		AND resource_type IS NOT NULL
		AND resource_type != ''
		AND (resource_type, resource_id) NOT IN (
			SELECT DISTINCT resource_type, resource_id
			FROM verification_events
			WHERE agent_id = $1
			AND created_at >= NOW() - INTERVAL '7 days'
			AND created_at < NOW() - INTERVAL '1 hour'
			AND resource_type IS NOT NULL
			AND resource_type != ''
		)
	`, agentID)

	if err != nil {
		return nil, err
	}
	defer rows.Close()

	alerts := make([]*domain.Alert, 0)
	agent, _ := s.agentRepo.GetByID(agentID)
	agentName := "Unknown Agent"
	if agent != nil {
		agentName = agent.DisplayName
	}

	for rows.Next() {
		var resourceType, resourceID sql.NullString
		if err := rows.Scan(&resourceType, &resourceID); err != nil {
			continue
		}

		if resourceType.Valid && resourceType.String != "" {
			alerts = append(alerts, &domain.Alert{
				OrganizationID: orgID,
				AlertType:      domain.AlertUnusualActivity,
				Severity:       domain.AlertSeverityInfo,
				Title:          fmt.Sprintf("New Resource Access Pattern for '%s'", agentName),
				Description:    firstTimeResourceAccessDescription(resourceType.String, "Agent accessed ", " for the first time in 7 days. Review if this access is authorized."),
				ResourceType:   "agent",
				ResourceID:     agentID,
				AgentName:      agentName,
			})
		}
	}

	return alerts, nil
}

// checkFailedVerificationSpike detects sudden increase in failed verifications
func (s *AlertService) checkFailedVerificationSpike(ctx context.Context, orgID, agentID uuid.UUID, config UnusualAccessPatternConfig) (*domain.Alert, error) {
	var recentFailed, totalRecent int

	// Count failed and total verifications in last 5 minutes
	err := s.db.QueryRowContext(ctx, `
		SELECT
			COUNT(*) FILTER (WHERE status = 'failed') as failed_count,
			COUNT(*) as total_count
		FROM verification_events
		WHERE agent_id = $1
		AND created_at >= NOW() - INTERVAL '5 minutes'
	`, agentID).Scan(&recentFailed, &totalRecent)

	if err != nil {
		return nil, err
	}

	// Alert if more than 50% failures with at least 5 attempts
	if totalRecent >= 5 && float64(recentFailed)/float64(totalRecent) > 0.5 {
		agent, _ := s.agentRepo.GetByID(agentID)
		agentName := "Unknown Agent"
		if agent != nil {
			agentName = agent.DisplayName
		}

		return &domain.Alert{
			OrganizationID: orgID,
			AlertType:      domain.AlertSecurityBreach,
			Severity:       domain.AlertSeverityCritical,
			Title:          fmt.Sprintf("High Failure Rate Detected for '%s'", agentName),
			Description:    fmt.Sprintf("Agent has %d failed verifications out of %d attempts (%.0f%% failure rate) in the last 5 minutes. This may indicate credential compromise or misconfiguration.", recentFailed, totalRecent, float64(recentFailed)/float64(totalRecent)*100),
			ResourceType:   "agent",
			ResourceID:     agentID,
			AgentName:      agentName,
		}, nil
	}

	return nil, nil
}

// ============================================================================
// TRUST SCORE DROP DETECTION
// ============================================================================

// TrustScoreDropConfig defines thresholds for trust score drop detection
type TrustScoreDropConfig struct {
	SignificantDropThreshold float64 // Percentage drop to trigger warning (e.g., 0.1 = 10%)
	CriticalDropThreshold    float64 // Percentage drop to trigger critical alert (e.g., 0.2 = 20%)
	LowScoreThreshold        float64 // Absolute score below which any drop is concerning
}

// DefaultTrustScoreDropConfig returns default configuration
func DefaultTrustScoreDropConfig() TrustScoreDropConfig {
	return TrustScoreDropConfig{
		SignificantDropThreshold: 0.1, // 10% drop
		CriticalDropThreshold:    0.2, // 20% drop
		LowScoreThreshold:        0.5, // 50% trust score
	}
}

// CheckTrustScoreDrop creates an alert if trust score dropped significantly
// previousScore: the agent's trust score before the change
// currentScore: the agent's trust score after the change
func (s *AlertService) CheckTrustScoreDrop(ctx context.Context, orgID uuid.UUID, agentID uuid.UUID, agentName string, previousScore, currentScore float64) error {
	config := DefaultTrustScoreDropConfig()

	// Calculate the drop percentage relative to previous score
	if previousScore <= 0 {
		return nil // No meaningful comparison possible
	}

	drop := previousScore - currentScore
	dropPercentage := drop / previousScore

	// Determine if alert is needed and its severity
	var alert *domain.Alert

	// Critical drop (>20% drop OR new score below 50%)
	if dropPercentage >= config.CriticalDropThreshold || (drop > 0 && currentScore < config.LowScoreThreshold) {
		alert = &domain.Alert{
			OrganizationID: orgID,
			AlertType:      domain.AlertTrustScoreDrop,
			Severity:       domain.AlertSeverityCritical,
			Title:          fmt.Sprintf("Critical Trust Score Drop for '%s'", agentName),
			Description:    fmt.Sprintf("Agent trust score dropped from %.1f%% to %.1f%% (%.1f%% decrease). This may indicate a security issue or policy violation.", previousScore*100, currentScore*100, drop*100),
			ResourceType:   "agent",
			ResourceID:     agentID,
			AgentName:      agentName,
		}
	} else if dropPercentage >= config.SignificantDropThreshold {
		// Significant drop (>10% drop)
		alert = &domain.Alert{
			OrganizationID: orgID,
			AlertType:      domain.AlertTrustScoreDrop,
			Severity:       domain.AlertSeverityWarning,
			Title:          fmt.Sprintf("Trust Score Drop Detected for '%s'", agentName),
			Description:    fmt.Sprintf("Agent trust score dropped from %.1f%% to %.1f%% (%.1f%% decrease). Monitor this agent's behavior.", previousScore*100, currentScore*100, drop*100),
			ResourceType:   "agent",
			ResourceID:     agentID,
			AgentName:      agentName,
		}
	}

	if alert == nil {
		return nil // No significant drop
	}

	// Check if similar alert already exists (avoid duplicates)
	existing, _ := s.alertRepo.GetUnacknowledged(orgID)
	for _, a := range existing {
		if a.ResourceID == agentID && a.AlertType == domain.AlertTrustScoreDrop {
			// Alert already exists, don't create duplicate
			return nil
		}
	}

	return s.alertRepo.Create(alert)
}

// GetAlertsByAgent retrieves alerts for a specific agent (by resourceId)
func (s *AlertService) GetAlertsByAgent(ctx context.Context, agentID uuid.UUID, limit, offset int) ([]*domain.Alert, error) {
	return s.alertRepo.GetByResourceID(agentID, limit, offset)
}
