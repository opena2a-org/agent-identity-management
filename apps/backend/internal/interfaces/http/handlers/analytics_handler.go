package handlers

import (
	"database/sql"
	"fmt"
	"log"
	"sort"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

type AnalyticsHandler struct {
	// Concrete service pointers (used by existing code)
	agentService             *application.AgentService
	auditService             *application.AuditService
	mcpService               *application.MCPService
	verificationEventService *application.VerificationEventService
	authService              *application.AuthService     // ✅ For fetching user counts
	alertService             *application.AlertService    // ✅ For fetching alert counts
	securityService          *application.SecurityService // ✅ For fetching incident counts
	db                       *sql.DB                      // Database connection for real analytics queries

	// Interface fields for testability (used when set)
	agentServicer             AgentServicer
	mcpServicer               MCPServicer
	verificationEventServicer VerificationEventServicerExtended
	authServicer              AuthServicer
	alertServicer             AlertServicerExtended
	securityServicer          SecurityServicerForAnalytics
}

func NewAnalyticsHandler(
	agentService *application.AgentService,
	auditService *application.AuditService,
	mcpService *application.MCPService,
	verificationEventService *application.VerificationEventService,
	authService *application.AuthService,
	alertService *application.AlertService,
	securityService *application.SecurityService,
	db *sql.DB,
) *AnalyticsHandler {
	return &AnalyticsHandler{
		agentService:             agentService,
		auditService:             auditService,
		mcpService:               mcpService,
		verificationEventService: verificationEventService,
		authService:              authService,
		alertService:             alertService,
		securityService:          securityService,
		db:                       db,
	}
}

// NewAnalyticsHandlerWithInterfaces creates a handler with interfaces for testing
func NewAnalyticsHandlerWithInterfaces(
	agentService AgentServicer,
	mcpService MCPServicer,
	verificationEventService VerificationEventServicerExtended,
	authService AuthServicer,
	alertService AlertServicerExtended,
	securityService SecurityServicerForAnalytics,
	db *sql.DB,
) *AnalyticsHandler {
	return &AnalyticsHandler{
		agentServicer:             agentService,
		mcpServicer:               mcpService,
		verificationEventServicer: verificationEventService,
		authServicer:              authService,
		alertServicer:             alertService,
		securityServicer:          securityService,
		db:                        db,
	}
}

// Helper methods for selecting interface vs concrete service

func (h *AnalyticsHandler) getAgentService() AgentServicer {
	if h.agentServicer != nil {
		return h.agentServicer
	}
	return h.agentService
}

func (h *AnalyticsHandler) getMCPService() MCPServicer {
	if h.mcpServicer != nil {
		return h.mcpServicer
	}
	return h.mcpService
}

func (h *AnalyticsHandler) getVerificationEventService() VerificationEventServicerExtended {
	if h.verificationEventServicer != nil {
		return h.verificationEventServicer
	}
	return h.verificationEventService
}

func (h *AnalyticsHandler) getAuthService() AuthServicer {
	if h.authServicer != nil {
		return h.authServicer
	}
	return h.authService
}

func (h *AnalyticsHandler) getAlertService() AlertServicerExtended {
	if h.alertServicer != nil {
		return h.alertServicer
	}
	return h.alertService
}

func (h *AnalyticsHandler) getSecurityService() SecurityServicerForAnalytics {
	if h.securityServicer != nil {
		return h.securityServicer
	}
	return h.securityService
}

// GetUsageStatistics retrieves usage statistics
// @Summary Get usage statistics
// @Description Get usage statistics for the organization
// @Tags analytics
// @Produce json
// @Param days query int false "Number of days" default(30)
// @Param period query string false "Period (day, week, month, year)" default(month)
// @Success 200 {object} map[string]interface{}
// @Router /api/v1/analytics/usage [get]
func (h *AnalyticsHandler) GetUsageStatistics(c fiber.Ctx) error {
	orgID, ok := c.Locals("organization_id").(uuid.UUID)
	if !ok {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"error": "Unauthorized",
		})
	}

	// Support both 'days' and 'period' parameters
	daysStr := c.Query("days", "")
	period := c.Query("period", "month")

	agents, err := h.getAgentService().ListAgents(c.Context(), orgID)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to fetch usage statistics",
		})
	}

	// Calculate usage metrics
	totalAgents := len(agents)
	activeAgents := 0
	for _, agent := range agents {
		if agent.Status == "verified" {
			activeAgents++
		}
	}

	// Get REAL API call stats from database
	var apiCalls int64
	var dataVolumeMB float64

	// Calculate time range based on 'days' parameter or 'period'
	var startTime time.Time
	var periodLabel string

	if daysStr != "" {
		// SECURITY: Validate days parameter to prevent DoS (max 365 days)
		days := ParseDays(c, "days", 30, 365)
		startTime = time.Now().AddDate(0, 0, -days)
		periodLabel = fmt.Sprintf("Last %d days", days)
	} else {
		// Use period parameter
		switch period {
		case "day":
			startTime = time.Now().AddDate(0, 0, -1)
			periodLabel = "Last 24 hours"
		case "week":
			startTime = time.Now().AddDate(0, 0, -7)
			periodLabel = "Last 7 days"
		case "year":
			startTime = time.Now().AddDate(-1, 0, 0)
			periodLabel = "Last year"
		default: // month
			startTime = time.Now().AddDate(0, -1, 0)
			periodLabel = "Last 30 days"
		}
	}

	// Query real API calls
	if h.db != nil {
		err = h.db.QueryRow(`
			SELECT
				COUNT(*) as api_calls,
				COALESCE(SUM(request_size_bytes + response_size_bytes) / 1024.0 / 1024.0, 0) as data_volume_mb
			FROM api_calls
			WHERE organization_id = $1
				AND called_at >= $2
		`, orgID, startTime).Scan(&apiCalls, &dataVolumeMB)

		if err != nil {
			// If table doesn't exist yet (migration not run), use defaults
			apiCalls = 0
			dataVolumeMB = 0
		}
	}

	// ✅ Calculate REAL uptime from verification events
	// Uptime = (successful_verifications / total_verifications) * 100
	var totalVerifications int64
	var successfulVerifications int64
	var uptime float64

	if h.db != nil {
		err = h.db.QueryRow(`
			SELECT
				COUNT(*) as total,
				COUNT(CASE WHEN status = 'success' THEN 1 END) as successful
			FROM verification_events
			WHERE organization_id = $1
				AND started_at >= $2
		`, orgID, startTime).Scan(&totalVerifications, &successfulVerifications)
	}

	if err != nil || totalVerifications == 0 || h.db == nil {
		// Default to 100% if no verification events yet or no DB
		uptime = 100.0
	} else {
		uptime = (float64(successfulVerifications) / float64(totalVerifications)) * 100.0
	}

	stats := map[string]interface{}{
		"period":       periodLabel, // Human-readable period label
		"totalAgents":  totalAgents,
		"activeAgents": activeAgents,
		"apiCalls":     apiCalls,     // ✅ REAL DATA from database
		"dataVolume":   dataVolumeMB, // ✅ REAL DATA in MB
		"uptime":       uptime,       // ✅ REAL DATA - calculated from verification events
		"generatedAt":  time.Now().UTC(),
	}

	return c.JSON(stats)
}

// GetTrustScoreTrends retrieves trust score trends
// @Summary Get trust score trends
// @Description Get trust score trends over time
// @Tags analytics
// @Produce json
// @Param weeks query int false "Number of weeks" default(4)
// @Param period query string false "Period type (weeks, days)" default(weeks)
// @Success 200 {object} map[string]interface{}
// @Router /api/v1/analytics/trends [get]
func (h *AnalyticsHandler) GetTrustScoreTrends(c fiber.Ctx) error {
	// 🔍 Safe type assertion with error checking
	orgIDValue := c.Locals("organization_id")
	if orgIDValue == nil {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"error": "Organization ID not found in context",
		})
	}

	orgID, ok := orgIDValue.(uuid.UUID)
	if !ok {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Invalid organization ID type in context",
		})
	}

	// Support both days and weeks parameters for backward compatibility
	// SECURITY: Validate time range parameters to prevent DoS
	period := c.Query("period", "weeks")
	var weeks, days int

	if period == "weeks" {
		weeks = ParseWeeks(c, "weeks", 4, 52)
		days = weeks * 7
	} else {
		days = ParseDays(c, "days", 30, 365)
		weeks = days / 7
		if weeks == 0 {
			weeks = 1
		}
	}

	// Get REAL trust score trends from database
	trends := []map[string]interface{}{}

	if period == "weeks" {
		// Query weekly aggregated trust scores WITH score ranges
		query := `
			WITH weekly_scores AS (
				SELECT
					DATE_TRUNC('week', recorded_at) as week_start,
					AVG(trust_score) as avg_score,
					COUNT(DISTINCT agent_id) as agent_count,
					COUNT(DISTINCT CASE WHEN trust_score >= 0.90 THEN agent_id END) as excellent,
					COUNT(DISTINCT CASE WHEN trust_score >= 0.70 AND trust_score < 0.90 THEN agent_id END) as good,
					COUNT(DISTINCT CASE WHEN trust_score >= 0.50 AND trust_score < 0.70 THEN agent_id END) as fair,
					COUNT(DISTINCT CASE WHEN trust_score < 0.50 THEN agent_id END) as poor
				FROM trust_score_history
				WHERE organization_id = $1
					AND recorded_at >= NOW() - INTERVAL '1 week' * $2
				GROUP BY DATE_TRUNC('week', recorded_at)
				ORDER BY week_start DESC
			)
			SELECT week_start, avg_score, agent_count, excellent, good, fair, poor
			FROM weekly_scores
			ORDER BY week_start ASC
		`

		var rows *sql.Rows
		var err error
		if h.db != nil {
			rows, err = h.db.Query(query, orgID, weeks)
		}
		if h.db == nil || err != nil {
			// Fallback: Generate trend data based on agent creation dates (weekly)
			agents, _ := h.getAgentService().ListAgents(c.Context(), orgID)

			// Group agents by week and calculate average trust score
			weekScores := make(map[string][]float64)
			for _, agent := range agents {
				// Get start of week (Monday)
				weekStart := agent.CreatedAt.AddDate(0, 0, -int(agent.CreatedAt.Weekday()-time.Monday))
				weekKey := weekStart.Format("2006-01-02")
				weekScores[weekKey] = append(weekScores[weekKey], agent.TrustScore)
			}

			// Convert to sorted trends array
			type weekTrend struct {
				date     time.Time
				avgScore float64
				count    int
			}
			sortedTrends := make([]weekTrend, 0)
			for weekKey, scores := range weekScores {
				t, _ := time.Parse("2006-01-02", weekKey)
				total := 0.0
				for _, score := range scores {
					total += score
				}
				avg := total / float64(len(scores))
				sortedTrends = append(sortedTrends, weekTrend{
					date:     t,
					avgScore: avg,
					count:    len(scores),
				})
			}

			// Sort by date
			sort.Slice(sortedTrends, func(i, j int) bool {
				return sortedTrends[i].date.Before(sortedTrends[j].date)
			})

			// Build trends response
			trendsData := []map[string]interface{}{}
			for _, trend := range sortedTrends {
				trendsData = append(trendsData, map[string]interface{}{
					"date":       trend.date.Format("2006-01-02"),
					"weekStart":  trend.date.Format("2006-01-02"),
					"avgScore":   trend.avgScore,
					"agentCount": trend.count,
				})
			}

			// Calculate overall average
			totalScore := 0.0
			for _, agent := range agents {
				totalScore += agent.TrustScore
			}
			avgScore := 0.0
			if len(agents) > 0 {
				avgScore = totalScore / float64(len(agents))
			}

			return c.JSON(fiber.Map{
				"period":         fmt.Sprintf("Last %d weeks", weeks),
				"trends":         trendsData,
				"currentAverage": avgScore,
				"dataType":       "weekly",
			})
		}
		defer rows.Close()

		for rows.Next() {
			var weekStart time.Time
			var avgScore float64
			var agentCount, excellent, good, fair, poor int

			if err := rows.Scan(&weekStart, &avgScore, &agentCount, &excellent, &good, &fair, &poor); err != nil {
				continue
			}

			trends = append(trends, map[string]interface{}{
				"date":       weekStart.Format("2006-01-02"),
				"weekStart":  weekStart.Format("2006-01-02"),
				"avgScore":   avgScore,
				"agentCount": agentCount,
				"scoresByRange": map[string]interface{}{
					"excellent": excellent,
					"good":      good,
					"fair":      fair,
					"poor":      poor,
				},
			})
		}

		// Get current average for comparison
		agents, _ := h.getAgentService().ListAgents(c.Context(), orgID)
		totalScore := 0.0
		for _, agent := range agents {
			totalScore += agent.TrustScore
		}
		currentAvg := 0.0
		if len(agents) > 0 {
			currentAvg = totalScore / float64(len(agents))
		}

		// Calculate trend direction and change percentage
		trendDirection := "stable"
		changePercentage := 0.0

		if len(trends) >= 2 {
			// Compare first and last data points
			firstScore := trends[0]["avgScore"].(float64)
			lastScore := trends[len(trends)-1]["avgScore"].(float64)

			if lastScore > firstScore {
				changePercentage = ((lastScore - firstScore) / firstScore) * 100
				if changePercentage > 1.0 { // More than 1% increase
					trendDirection = "up"
				}
			} else if lastScore < firstScore {
				changePercentage = ((firstScore - lastScore) / firstScore) * 100
				if changePercentage > 1.0 { // More than 1% decrease
					trendDirection = "down"
				}
			}
		}

		return c.JSON(fiber.Map{
			"period":   fmt.Sprintf("Last %d weeks", weeks),
			"trends":   trends,
			"dataType": "weekly",
			"summary": fiber.Map{
				"overallAvg":       currentAvg,
				"trendDirection":   trendDirection,
				"changePercentage": changePercentage,
			},
		})
	} else {
		// Query daily aggregated trust scores WITH score ranges
		query := `
			WITH daily_scores AS (
				SELECT
					DATE(recorded_at) as date,
					AVG(trust_score) as avg_score,
					COUNT(DISTINCT agent_id) as agent_count,
					COUNT(DISTINCT CASE WHEN trust_score >= 0.90 THEN agent_id END) as excellent,
					COUNT(DISTINCT CASE WHEN trust_score >= 0.70 AND trust_score < 0.90 THEN agent_id END) as good,
					COUNT(DISTINCT CASE WHEN trust_score >= 0.50 AND trust_score < 0.70 THEN agent_id END) as fair,
					COUNT(DISTINCT CASE WHEN trust_score < 0.50 THEN agent_id END) as poor
				FROM trust_score_history
				WHERE organization_id = $1
					AND recorded_at >= NOW() - INTERVAL '1 day' * $2
				GROUP BY DATE(recorded_at)
				ORDER BY date DESC
			)
			SELECT date, avg_score, agent_count, excellent, good, fair, poor
			FROM daily_scores
			ORDER BY date ASC
		`

		var rows *sql.Rows
		var err error
		if h.db != nil {
			rows, err = h.db.Query(query, orgID, days)
		}
		if h.db == nil || err != nil {
			// Fallback: Generate trend data based on agent creation dates
			agents, _ := h.getAgentService().ListAgents(c.Context(), orgID)

			// Group agents by creation date and calculate average trust score
			dateScores := make(map[string][]float64)
			for _, agent := range agents {
				dateKey := agent.CreatedAt.Format("2006-01-02")
				dateScores[dateKey] = append(dateScores[dateKey], agent.TrustScore)
			}

			// Convert to sorted trends array
			type dateTrend struct {
				date     time.Time
				avgScore float64
				count    int
			}
			sortedTrends := make([]dateTrend, 0)
			for dateKey, scores := range dateScores {
				t, _ := time.Parse("2006-01-02", dateKey)
				total := 0.0
				for _, score := range scores {
					total += score
				}
				avg := total / float64(len(scores))
				sortedTrends = append(sortedTrends, dateTrend{
					date:     t,
					avgScore: avg,
					count:    len(scores),
				})
			}

			// Sort by date
			sort.Slice(sortedTrends, func(i, j int) bool {
				return sortedTrends[i].date.Before(sortedTrends[j].date)
			})

			// Build trends response
			trendsData := []map[string]interface{}{}
			for _, trend := range sortedTrends {
				trendsData = append(trendsData, map[string]interface{}{
					"date":       trend.date.Format("2006-01-02"),
					"avgScore":   trend.avgScore,
					"agentCount": trend.count,
				})
			}

			// Calculate overall average
			totalScore := 0.0
			for _, agent := range agents {
				totalScore += agent.TrustScore
			}
			avgScore := 0.0
			if len(agents) > 0 {
				avgScore = totalScore / float64(len(agents))
			}

			return c.JSON(fiber.Map{
				"period":         fmt.Sprintf("Last %d days", days),
				"trends":         trendsData,
				"currentAverage": avgScore,
				"dataType":       "daily",
			})
		}
		defer rows.Close()

		for rows.Next() {
			var date time.Time
			var avgScore float64
			var agentCount, excellent, good, fair, poor int

			if err := rows.Scan(&date, &avgScore, &agentCount, &excellent, &good, &fair, &poor); err != nil {
				continue
			}

			trends = append(trends, map[string]interface{}{
				"date":       date.Format("2006-01-02"),
				"avgScore":   avgScore,
				"agentCount": agentCount,
				"scoresByRange": map[string]interface{}{
					"excellent": excellent,
					"good":      good,
					"fair":      fair,
					"poor":      poor,
				},
			})
		}

		// Get current average
		agents, _ := h.getAgentService().ListAgents(c.Context(), orgID)
		totalScore := 0.0
		for _, agent := range agents {
			totalScore += agent.TrustScore
		}
		currentAvg := 0.0
		if len(agents) > 0 {
			currentAvg = totalScore / float64(len(agents))
		}

		// Calculate trend direction and change percentage
		trendDirection := "stable"
		changePercentage := 0.0

		if len(trends) >= 2 {
			// Compare first and last data points
			firstScore := trends[0]["avgScore"].(float64)
			lastScore := trends[len(trends)-1]["avgScore"].(float64)

			if lastScore > firstScore {
				changePercentage = ((lastScore - firstScore) / firstScore) * 100
				if changePercentage > 1.0 { // More than 1% increase
					trendDirection = "up"
				}
			} else if lastScore < firstScore {
				changePercentage = ((firstScore - lastScore) / firstScore) * 100
				if changePercentage > 1.0 { // More than 1% decrease
					trendDirection = "down"
				}
			}
		}

		return c.JSON(fiber.Map{
			"period":   fmt.Sprintf("Last %d days", days),
			"trends":   trends,
			"dataType": "daily",
			"summary": fiber.Map{
				"overallAvg":       currentAvg,
				"trendDirection":   trendDirection,
				"changePercentage": changePercentage,
			},
		})
	}
}

// GetVerificationActivity retrieves monthly verification activity trends
// @Summary Get verification activity trends
// @Description Get monthly verification activity showing verified vs pending agents
// @Tags analytics
// @Produce json
// @Param months query int false "Number of months" default(6)
// @Success 200 {object} map[string]interface{}
// @Router /api/v1/analytics/verification-activity [get]
func (h *AnalyticsHandler) GetVerificationActivity(c fiber.Ctx) error {
	// 🔍 Safe type assertion with error checking
	orgIDValue := c.Locals("organization_id")
	if orgIDValue == nil {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"error": "Organization ID not found in context",
		})
	}

	orgID, ok := orgIDValue.(uuid.UUID)
	if !ok {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Invalid organization ID type in context",
		})
	}

	// SECURITY: Validate months parameter to prevent DoS (max 24 months)
	months := ParseMonths(c, "months", 6, 24)

	// Fetch agents
	agents, err := h.getAgentService().ListAgents(c.Context(), orgID)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to fetch verification activity",
		})
	}

	// Fetch MCP servers
	mcpServers, err := h.getMCPService().ListMCPServers(c.Context(), orgID)
	if err != nil {
		// Continue without MCP servers if fetch fails
		mcpServers = []*domain.MCPServer{}
	}

	// Calculate current verified and pending counts for AGENTS
	agentVerifiedCount := 0
	agentPendingCount := 0
	for _, agent := range agents {
		switch agent.Status {
		case "verified":
			agentVerifiedCount++
		case "pending":
			agentPendingCount++
		}
	}

	// Calculate current verified and pending counts for MCP SERVERS
	mcpVerifiedCount := 0
	mcpPendingCount := 0
	for _, mcp := range mcpServers {
		switch mcp.Status {
		case "verified":
			mcpVerifiedCount++
		case "pending":
			mcpPendingCount++
		}
	}

	// Combined totals
	totalVerified := agentVerifiedCount + mcpVerifiedCount
	totalPending := agentPendingCount + mcpPendingCount

	activity := []map[string]interface{}{}

	// Query to get monthly verification activity for BOTH agents AND MCP servers
	query := `
		WITH agent_activity AS (
			SELECT
				DATE_TRUNC('month', created_at) as month_start,
				COUNT(*) FILTER (WHERE status = 'verified') as verified,
				COUNT(*) FILTER (WHERE status = 'pending') as pending,
				'agent' as entity_type
			FROM agents
			WHERE organization_id = $1
				AND created_at >= NOW() - INTERVAL '1 month' * $2
			GROUP BY DATE_TRUNC('month', created_at)
		),
		mcp_activity AS (
			SELECT
				DATE_TRUNC('month', created_at) as month_start,
				COUNT(*) FILTER (WHERE status = 'verified') as verified,
				COUNT(*) FILTER (WHERE status = 'pending') as pending,
				'mcp' as entity_type
			FROM mcp_servers
			WHERE organization_id = $1
				AND created_at >= NOW() - INTERVAL '1 month' * $2
			GROUP BY DATE_TRUNC('month', created_at)
		),
		combined AS (
			SELECT * FROM agent_activity
			UNION ALL
			SELECT * FROM mcp_activity
		),
		monthly_totals AS (
			SELECT
				month_start,
				SUM(verified) as verified,
				SUM(pending) as pending,
				SUM(CASE WHEN entity_type = 'agent' THEN verified ELSE 0 END) as agents_verified,
				SUM(CASE WHEN entity_type = 'agent' THEN pending ELSE 0 END) as agents_pending,
				SUM(CASE WHEN entity_type = 'mcp' THEN verified ELSE 0 END) as mcp_verified,
				SUM(CASE WHEN entity_type = 'mcp' THEN pending ELSE 0 END) as mcp_pending
			FROM combined
			GROUP BY month_start
			ORDER BY month_start ASC
		)
		SELECT month_start, verified, pending, agents_verified, agents_pending, mcp_verified, mcp_pending
		FROM monthly_totals
	`

	var rows *sql.Rows
	if h.db != nil {
		rows, err = h.db.Query(query, orgID, months)
	}
	if h.db == nil || err != nil {
		// Fallback: if query fails, generate activity based on current data
		monthlyData := make(map[string]map[string]int)
		now := time.Now()
		startDate := now.AddDate(0, -months, 0)

		// Process agents
		for _, agent := range agents {
			if agent.CreatedAt.After(startDate) {
				monthKey := agent.CreatedAt.Format("2006-01")
				if monthlyData[monthKey] == nil {
					monthlyData[monthKey] = map[string]int{
						"verified": 0, "pending": 0,
						"agentsVerified": 0, "agentsPending": 0,
						"mcpVerified": 0, "mcpPending": 0,
					}
				}
				switch agent.Status {
				case "verified":
					monthlyData[monthKey]["verified"]++
					monthlyData[monthKey]["agentsVerified"]++
				case "pending":
					monthlyData[monthKey]["pending"]++
					monthlyData[monthKey]["agentsPending"]++
				}
			}
		}

		// Process MCP servers
		for _, mcp := range mcpServers {
			if mcp.CreatedAt.After(startDate) {
				monthKey := mcp.CreatedAt.Format("2006-01")
				if monthlyData[monthKey] == nil {
					monthlyData[monthKey] = map[string]int{
						"verified": 0, "pending": 0,
						"agentsVerified": 0, "agentsPending": 0,
						"mcpVerified": 0, "mcpPending": 0,
					}
				}
				switch mcp.Status {
				case "verified":
					monthlyData[monthKey]["verified"]++
					monthlyData[monthKey]["mcpVerified"]++
				case "pending":
					monthlyData[monthKey]["pending"]++
					monthlyData[monthKey]["mcpPending"]++
				}
			}
		}

		// Convert map to sorted array
		type monthData struct {
			date           time.Time
			verified       int
			pending        int
			agentsVerified int
			agentsPending  int
			mcpVerified    int
			mcpPending     int
		}
		sortedMonths := make([]monthData, 0)
		for monthKey, counts := range monthlyData {
			t, _ := time.Parse("2006-01", monthKey)
			sortedMonths = append(sortedMonths, monthData{
				date:           t,
				verified:       counts["verified"],
				pending:        counts["pending"],
				agentsVerified: counts["agentsVerified"],
				agentsPending:  counts["agentsPending"],
				mcpVerified:    counts["mcpVerified"],
				mcpPending:     counts["mcpPending"],
			})
		}
		sort.Slice(sortedMonths, func(i, j int) bool {
			return sortedMonths[i].date.Before(sortedMonths[j].date)
		})

		for _, data := range sortedMonths {
			activity = append(activity, map[string]interface{}{
				"month":          data.date.Format("Jan"),
				"verified":       data.verified,
				"pending":        data.pending,
				"agentsVerified": data.agentsVerified,
				"agentsPending":  data.agentsPending,
				"mcpVerified":    data.mcpVerified,
				"mcpPending":     data.mcpPending,
				"monthYear":      data.date.Format("2006-01"),
			})
		}

		// If no activity data, add current month
		if len(activity) == 0 {
			activity = append(activity, map[string]interface{}{
				"month":          now.Format("Jan"),
				"verified":       totalVerified,
				"pending":        totalPending,
				"agentsVerified": agentVerifiedCount,
				"agentsPending":  agentPendingCount,
				"mcpVerified":    mcpVerifiedCount,
				"mcpPending":     mcpPendingCount,
				"monthYear":      now.Format("2006-01"),
			})
		}

		return c.JSON(fiber.Map{
			"period":   fmt.Sprintf("Last %d months", months),
			"activity": activity,
			"currentStats": map[string]interface{}{
				"totalVerified":  totalVerified,
				"totalPending":   totalPending,
				"totalAgents":    len(agents),
				"totalMCP":       len(mcpServers),
				"agentsVerified": agentVerifiedCount,
				"agentsPending":  agentPendingCount,
				"mcpVerified":    mcpVerifiedCount,
				"mcpPending":     mcpPendingCount,
			},
		})
	}
	defer rows.Close()

	for rows.Next() {
		var monthStart time.Time
		var verified, pending, agentsVerified, agentsPending, mcpVerified, mcpPending int

		if err := rows.Scan(&monthStart, &verified, &pending, &agentsVerified, &agentsPending, &mcpVerified, &mcpPending); err != nil {
			continue
		}

		activity = append(activity, map[string]interface{}{
			"month":          monthStart.Format("Jan"),
			"verified":       verified,
			"pending":        pending,
			"agentsVerified": agentsVerified,
			"agentsPending":  agentsPending,
			"mcpVerified":    mcpVerified,
			"mcpPending":     mcpPending,
			"monthYear":      monthStart.Format("2006-01"),
		})
	}

	// If no activity from database, generate from current data
	if len(activity) == 0 {
		monthlyData := make(map[string]map[string]int)
		now := time.Now()
		startDate := now.AddDate(0, -months, 0)

		// Process agents
		for _, agent := range agents {
			if agent.CreatedAt.After(startDate) {
				monthKey := agent.CreatedAt.Format("2006-01")
				if monthlyData[monthKey] == nil {
					monthlyData[monthKey] = map[string]int{
						"verified": 0, "pending": 0,
						"agentsVerified": 0, "agentsPending": 0,
						"mcpVerified": 0, "mcpPending": 0,
					}
				}
				switch agent.Status {
				case "verified":
					monthlyData[monthKey]["verified"]++
					monthlyData[monthKey]["agentsVerified"]++
				case "pending":
					monthlyData[monthKey]["pending"]++
					monthlyData[monthKey]["agentsPending"]++
				}
			}
		}

		// Process MCP servers
		for _, mcp := range mcpServers {
			if mcp.CreatedAt.After(startDate) {
				monthKey := mcp.CreatedAt.Format("2006-01")
				if monthlyData[monthKey] == nil {
					monthlyData[monthKey] = map[string]int{
						"verified": 0, "pending": 0,
						"agentsVerified": 0, "agentsPending": 0,
						"mcpVerified": 0, "mcpPending": 0,
					}
				}
				switch mcp.Status {
				case "verified":
					monthlyData[monthKey]["verified"]++
					monthlyData[monthKey]["mcpVerified"]++
				case "pending":
					monthlyData[monthKey]["pending"]++
					monthlyData[monthKey]["mcpPending"]++
				}
			}
		}

		// Convert map to sorted array
		type monthData struct {
			date           time.Time
			verified       int
			pending        int
			agentsVerified int
			agentsPending  int
			mcpVerified    int
			mcpPending     int
		}
		sortedMonths := make([]monthData, 0)
		for monthKey, counts := range monthlyData {
			t, _ := time.Parse("2006-01", monthKey)
			sortedMonths = append(sortedMonths, monthData{
				date:           t,
				verified:       counts["verified"],
				pending:        counts["pending"],
				agentsVerified: counts["agentsVerified"],
				agentsPending:  counts["agentsPending"],
				mcpVerified:    counts["mcpVerified"],
				mcpPending:     counts["mcpPending"],
			})
		}
		sort.Slice(sortedMonths, func(i, j int) bool {
			return sortedMonths[i].date.Before(sortedMonths[j].date)
		})

		for _, data := range sortedMonths {
			activity = append(activity, map[string]interface{}{
				"month":          data.date.Format("Jan"),
				"verified":       data.verified,
				"pending":        data.pending,
				"agentsVerified": data.agentsVerified,
				"agentsPending":  data.agentsPending,
				"mcpVerified":    data.mcpVerified,
				"mcpPending":     data.mcpPending,
				"monthYear":      data.date.Format("2006-01"),
			})
		}

		// If still no activity, add current month
		if len(activity) == 0 {
			now := time.Now()
			activity = append(activity, map[string]interface{}{
				"month":          now.Format("Jan"),
				"verified":       totalVerified,
				"pending":        totalPending,
				"agentsVerified": agentVerifiedCount,
				"agentsPending":  agentPendingCount,
				"mcpVerified":    mcpVerifiedCount,
				"mcpPending":     mcpPendingCount,
				"monthYear":      now.Format("2006-01"),
			})
		}
	}

	return c.JSON(fiber.Map{
		"period":   fmt.Sprintf("Last %d months", months),
		"activity": activity,
		"currentStats": map[string]interface{}{
			"totalVerified":  totalVerified,
			"totalPending":   totalPending,
			"totalAgents":    len(agents),
			"totalMCP":       len(mcpServers),
			"agentsVerified": agentVerifiedCount,
			"agentsPending":  agentPendingCount,
			"mcpVerified":    mcpVerifiedCount,
			"mcpPending":     mcpPendingCount,
		},
	})
}

// GetAgentActivity retrieves real agent activity events (verifications, violations, etc.)
// @Summary Get agent activity events
// @Description Get real activity events for all agents including verifications, violations, and status changes
// @Tags analytics
// @Produce json
// @Param limit query int false "Limit" default(50)
// @Param offset query int false "Offset" default(0)
// @Success 200 {object} map[string]interface{}
// @Router /api/v1/analytics/agents/activity [get]
func (h *AnalyticsHandler) GetAgentActivity(c fiber.Ctx) error {
	orgID, ok := c.Locals("organization_id").(uuid.UUID)
	if !ok {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"error": "Unauthorized",
		})
	}

	// SECURITY: Validate pagination to prevent DoS
	p := ParsePagination(c)

	// Query real activity events from multiple sources using UNION ALL
	// This combines verification events (for agents and MCP servers), capability violations, and agent status changes
	query := `
		WITH unified_activities AS (
			-- Agent verification events (success/failure)
			SELECT
				ve.id::text as id,
				ve.agent_id,
				COALESCE(ve.agent_name, a.name, 'Unknown Agent') as agent_name,
				CASE
					WHEN ve.status = 'success' AND ve.metadata ->> 'allowedWithWarning' = 'true' THEN 'Allowed with a warning'
					WHEN ve.status = 'success' OR ve.status = 'approved' THEN 'Verification passed'
					WHEN ve.status = 'failed' OR ve.status = 'denied' THEN 'Verification failed'
					ELSE 'Verification ' || ve.status
				END as action,
				CASE
					WHEN ve.status = 'success' AND ve.metadata ->> 'allowedWithWarning' = 'true' THEN 'warning'
					WHEN ve.status = 'success' OR ve.status = 'approved' THEN 'success'
					WHEN ve.status = 'failed' OR ve.status = 'denied' THEN 'failure'
					ELSE 'pending'
				END as status,
				ve.created_at as timestamp,
				COALESCE(ve.verification_type || ' verification', 'Verification') ||
					CASE WHEN ve.status = 'failed' OR ve.status = 'denied' THEN ': ' || COALESCE(ve.error_reason, 'Access denied') ELSE '' END ||
					CASE WHEN ve.metadata ->> 'allowedWithWarning' = 'true' THEN COALESCE(': ' || (ve.metadata ->> 'warningReason'), ': ' || (ve.metadata ->> 'reason'), '') ELSE '' END as details,
				COALESCE(ve.trust_score, 0) as trust_score,
				COALESCE(ve.metadata ->> 'enforcementMode', '') as enforcement_mode
			FROM verification_events ve
			LEFT JOIN agents a ON ve.agent_id = a.id
			WHERE ve.organization_id = $1 AND ve.agent_id IS NOT NULL

			UNION ALL

			-- MCP server verification events
			SELECT
				ve.id::text as id,
				ve.mcp_server_id as agent_id,
				COALESCE(ve.mcp_server_name, m.name, 'Unknown MCP Server') as agent_name,
				CASE
					WHEN ve.status = 'success' AND ve.metadata ->> 'allowedWithWarning' = 'true' THEN 'Allowed with a warning'
					WHEN ve.status = 'success' OR ve.status = 'approved' THEN 'MCP Verification passed'
					WHEN ve.status = 'failed' OR ve.status = 'denied' THEN 'MCP Verification failed'
					ELSE 'MCP Verification ' || ve.status
				END as action,
				CASE
					WHEN ve.status = 'success' AND ve.metadata ->> 'allowedWithWarning' = 'true' THEN 'warning'
					WHEN ve.status = 'success' OR ve.status = 'approved' THEN 'success'
					WHEN ve.status = 'failed' OR ve.status = 'denied' THEN 'failure'
					ELSE 'pending'
				END as status,
				ve.created_at as timestamp,
				COALESCE(ve.verification_type || ' verification', 'Verification') ||
					CASE WHEN ve.status = 'failed' OR ve.status = 'denied' THEN ': ' || COALESCE(ve.error_reason, 'Access denied') ELSE '' END ||
					CASE WHEN ve.metadata ->> 'allowedWithWarning' = 'true' THEN COALESCE(': ' || (ve.metadata ->> 'warningReason'), ': ' || (ve.metadata ->> 'reason'), '') ELSE '' END as details,
				COALESCE(ve.trust_score, 0) as trust_score,
				COALESCE(ve.metadata ->> 'enforcementMode', '') as enforcement_mode
			FROM verification_events ve
			LEFT JOIN mcp_servers m ON ve.mcp_server_id = m.id
			WHERE ve.organization_id = $1 AND ve.mcp_server_id IS NOT NULL

			UNION ALL

			-- Capability violations
			SELECT
				cv.id::text as id,
				cv.agent_id,
				a.name as agent_name,
				'Capability violation detected' as action,
				'failure' as status,
				cv.created_at as timestamp,
				'Attempted: ' || cv.attempted_capability || ' (severity: ' || cv.severity || ')' as details,
				COALESCE(a.trust_score, 0) as trust_score,
				'' as enforcement_mode
			FROM capability_violations cv
			JOIN agents a ON cv.agent_id = a.id
			WHERE a.organization_id = $1

			UNION ALL

			-- Agent registrations (from agents table)
			SELECT
				a.id::text || '-created' as id,
				a.id as agent_id,
				a.name as agent_name,
				'Agent registered' as action,
				'success' as status,
				a.created_at as timestamp,
				'New agent registered with status: ' || a.status as details,
				COALESCE(a.trust_score, 0) as trust_score,
				'' as enforcement_mode
			FROM agents a
			WHERE a.organization_id = $1
			AND a.created_at > NOW() - INTERVAL '7 days'

			UNION ALL

			-- Agent verifications (when verified_at is set)
			SELECT
				a.id::text || '-verified' as id,
				a.id as agent_id,
				a.name as agent_name,
				'Agent verified' as action,
				'success' as status,
				a.verified_at as timestamp,
				'Agent status changed to verified' as details,
				COALESCE(a.trust_score, 0) as trust_score,
				'' as enforcement_mode
			FROM agents a
			WHERE a.organization_id = $1
			AND a.verified_at IS NOT NULL
			AND a.verified_at > NOW() - INTERVAL '7 days'
		)
		SELECT id, agent_id, agent_name, action, status, timestamp, details, trust_score, enforcement_mode
		FROM unified_activities
		ORDER BY timestamp DESC
		LIMIT $2 OFFSET $3
	`

	var rows *sql.Rows
	var err error
	if h.db != nil {
		rows, err = h.db.Query(query, orgID, p.Limit, p.Offset)
	}
	if h.db == nil || err != nil {
		// Fallback: return empty activities if tables don't exist or no DB.
		// The error's text stays in the server log; the body carries a fixed
		// sentence.
		note := "Activity data unavailable: no database connection"
		if err != nil {
			log.Printf("agent activity query failed for org %s: %v", orgID.String(), err)
			note = "Activity data unavailable: the activity query failed"
		}
		return c.JSON(fiber.Map{
			"activities": []map[string]interface{}{},
			"summary": fiber.Map{
				"totalActivities": 0,
				"successCount":    0,
				"warningCount":    0,
				"failureCount":    0,
				"successRate":     0.0,
			},
			"total":  0,
			"limit":  p.Limit,
			"offset": p.Offset,
			"note":   note,
		})
	}
	defer rows.Close()

	// Build activity data from REAL activity events
	activities := []map[string]interface{}{}
	for rows.Next() {
		var id string
		var agentID uuid.UUID
		var agentName, action, status string
		var timestamp time.Time
		var details string
		var trustScore float64
		var enforcementMode string

		if err := rows.Scan(&id, &agentID, &agentName, &action, &status, &timestamp, &details, &trustScore, &enforcementMode); err != nil {
			continue
		}

		activities = append(activities, map[string]interface{}{
			"id":         id,
			"agentId":    agentID.String(),
			"agentName":  agentName,
			"action":     action,
			"status":     status,
			"timestamp":  timestamp,
			"details":    details,
			"trustScore": trustScore,

			"enforcementMode": enforcementMode,
		})
	}

	// Get total count for pagination
	var total int
	countQuery := `
		SELECT COUNT(*) FROM (
			SELECT ve.id FROM verification_events ve WHERE ve.organization_id = $1 AND ve.agent_id IS NOT NULL
			UNION ALL
			SELECT ve.id FROM verification_events ve WHERE ve.organization_id = $1 AND ve.mcp_server_id IS NOT NULL
			UNION ALL
			SELECT cv.id FROM capability_violations cv
			JOIN agents a ON cv.agent_id = a.id WHERE a.organization_id = $1
			UNION ALL
			SELECT a.id FROM agents a WHERE a.organization_id = $1 AND a.created_at > NOW() - INTERVAL '7 days'
			UNION ALL
			SELECT a.id FROM agents a WHERE a.organization_id = $1 AND a.verified_at IS NOT NULL AND a.verified_at > NOW() - INTERVAL '7 days'
		) combined
	`
	if h.db != nil {
		h.db.QueryRow(countQuery, orgID).Scan(&total)
	}

	// Calculate summary statistics for the activity timeline
	totalActivities := len(activities)
	successCount := 0
	// Actions let through with a violation. The verification event is counted;
	// the capability violation recorded for the same action is not, so each
	// action counts once.
	warningCount := 0
	failureCount := 0

	for _, activity := range activities {
		status, ok := activity["status"].(string)
		if !ok {
			continue
		}
		switch status {
		case "success":
			successCount++
		case "warning":
			warningCount++
		case "failure", "failed", "pending":
			failureCount++
		}
	}

	successRate := 0.0
	if totalActivities > 0 {
		// An action allowed with a warning was allowed, so the rate includes it.
		successRate = (float64(successCount+warningCount) / float64(totalActivities)) * 100
	}

	return c.JSON(fiber.Map{
		"activities": activities,
		"summary": fiber.Map{
			"totalActivities": totalActivities,
			"successCount":    successCount,
			"warningCount":    warningCount,
			"failureCount":    failureCount,
			"successRate":     successRate,
		},
		"total":  total,
		"limit":  p.Limit,
		"offset": p.Offset,
	})
}

// GetDashboardStats retrieves dashboard statistics (viewer-accessible)
// @Summary Get dashboard statistics
// @Description Get dashboard statistics accessible to all authenticated users
// @Tags analytics
// @Produce json
// @Success 200 {object} map[string]interface{}
// @Router /api/v1/analytics/dashboard [get]
func (h *AnalyticsHandler) GetDashboardStats(c fiber.Ctx) error {
	// 🔍 Safe type assertion with error checking
	orgIDValue := c.Locals("organization_id")
	if orgIDValue == nil {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"error": "Organization ID not found in context",
		})
	}

	orgID, ok := orgIDValue.(uuid.UUID)
	if !ok {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Invalid organization ID type in context",
		})
	}

	// Fetch agents
	agents, err := h.getAgentService().ListAgents(c.Context(), orgID)
	if err != nil {
		// 🔍 LOG DETAILED ERROR for debugging
		log.Printf("Failed to fetch agents for org %s: %v", orgID.String(), err)
		return respondServerError(c, fiber.StatusInternalServerError, err)
	}

	// Fetch MCP servers
	// SECURITY: No error logging to prevent information leakage
	mcpServers, err := h.getMCPService().ListMCPServers(c.Context(), orgID)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to fetch MCP servers",
		})
	}

	// Calculate agent metrics
	totalAgents := len(agents)
	verifiedAgents := 0
	pendingAgents := 0
	totalTrustScore := 0.0

	for _, agent := range agents {
		switch agent.Status {
		case "verified":
			verifiedAgents++
		case "pending":
			pendingAgents++
		}
		totalTrustScore += agent.TrustScore
	}

	avgTrustScore := 0.0
	if totalAgents > 0 {
		avgTrustScore = totalTrustScore / float64(totalAgents)
	}

	verificationRate := 0.0
	if totalAgents > 0 {
		verificationRate = float64(verifiedAgents) / float64(totalAgents) * 100
	}

	// Calculate MCP server metrics
	totalMCPServers := len(mcpServers)
	activeMCPServers := 0
	for _, mcp := range mcpServers {
		if mcp.Status == "verified" {
			activeMCPServers++
		}
	}

	// Fetch verification event statistics (last 24 hours)
	stats, err := h.getVerificationEventService().GetLast24HoursStatistics(c.Context(), orgID)
	if err != nil {
		// If verification stats fail, use defaults
		stats = &domain.VerificationStatistics{
			TotalVerifications: 0,
			SuccessCount:       0,
			FailedCount:        0,
			PendingCount:       0,
			AvgDurationMs:      0,
		}
	}

	// ✅ Fetch REAL user count from database
	users, err := h.getAuthService().GetUsersByOrganization(c.Context(), orgID)
	totalUsers := 0
	activeUsers := 0
	if err == nil {
		totalUsers = len(users)
		// Count active users (those with status "active")
		for _, user := range users {
			if user.Status == domain.UserStatusActive {
				activeUsers++
			}
		}
	}

	// ✅ Fetch REAL security metrics from database
	activeAlerts := 0
	criticalAlerts := 0
	securityIncidents := 0
	alerts, _, err := h.getAlertService().GetAlerts(c.Context(), orgID, "", "open", 1000, 0)
	if err == nil {
		activeAlerts = len(alerts)
		// Count critical severity alerts
		for _, alert := range alerts {
			if alert.Severity == domain.AlertSeverityCritical {
				criticalAlerts++
			}
		}
	}
	// Get open security incidents count
	incidents, err := h.getSecurityService().GetIncidents(c.Context(), orgID, domain.IncidentStatusOpen, 100, 0)
	if err == nil {
		securityIncidents = len(incidents)
	}

	return c.JSON(fiber.Map{
		// Agent metrics
		"totalAgents":      totalAgents,
		"verifiedAgents":   verifiedAgents,
		"pendingAgents":    pendingAgents,
		"verificationRate": verificationRate,
		"avgTrustScore":    avgTrustScore,

		// MCP Server metrics
		"totalMcpServers":  totalMCPServers,
		"activeMcpServers": activeMCPServers,

		// User metrics ✅ REAL DATA
		"totalUsers":  totalUsers,
		"activeUsers": activeUsers,

		// Security metrics ✅ REAL DATA
		"activeAlerts":      activeAlerts,
		"criticalAlerts":    criticalAlerts,
		"securityIncidents": securityIncidents,

		// Verification metrics (last 24 hours)
		"totalVerifications":      stats.TotalVerifications,
		"successfulVerifications": stats.SuccessCount,
		"allowedWithWarning":      stats.AllowedWithWarningCount,
		"failedVerifications":     stats.FailedCount,
		"avgResponseTime":         stats.AvgDurationMs,

		// Organization
		"organizationId": orgID.String(),
	})
}

// Helper functions
func countByStatus(agents []*domain.Agent, status string) int {
	count := 0
	for _, agent := range agents {
		if string(agent.Status) == status {
			count++
		}
	}
	return count
}

func calculateAverageTrustScore(agents []*domain.Agent) float64 {
	if len(agents) == 0 {
		return 0.0
	}
	total := 0.0
	for _, agent := range agents {
		total += agent.TrustScore
	}
	return total / float64(len(agents))
}

// GetActivitySummary retrieves comprehensive activity summary
// @Summary Get activity summary
// @Description Get comprehensive activity summary including verifications, attestations, and recent activity
// @Tags analytics
// @Produce json
// @Param days query int false "Number of days to include" default(7)
// @Success 200 {object} map[string]interface{}
// @Failure 500 {object} map[string]interface{}
// @Router /api/v1/analytics/activity [get]
func (h *AnalyticsHandler) GetActivitySummary(c fiber.Ctx) error {
	orgID, ok := c.Locals("organization_id").(uuid.UUID)
	if !ok {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"error": "Unauthorized",
		})
	}

	// SECURITY: Validate days parameter to prevent DoS (max 365 days)
	days := ParseDays(c, "days", 7, 365)

	startTime := time.Now().AddDate(0, 0, -days)

	// Get verification events count for the period
	var verificationCount int64
	verificationQuery := `
		SELECT COUNT(*)
		FROM verification_events
		WHERE organization_id = $1 AND created_at >= $2
	`
	if h.db != nil {
		if err := h.db.QueryRow(verificationQuery, orgID, startTime).Scan(&verificationCount); err != nil {
			log.Printf("Error fetching verification count: %v", err)
			verificationCount = 0
		}
	}

	// Get attestation count for the period
	var attestationCount int64
	attestationQuery := `
		SELECT COUNT(*)
		FROM mcp_attestations ma
		JOIN mcp_servers ms ON ma.mcp_server_id = ms.id
		WHERE ms.organization_id = $1 AND ma.created_at >= $2
	`
	if h.db != nil {
		if err := h.db.QueryRow(attestationQuery, orgID, startTime).Scan(&attestationCount); err != nil {
			log.Printf("Error fetching attestation count: %v", err)
			attestationCount = 0
		}
	}

	// Get activity by day with date grouping
	type DailyActivity struct {
		Date  string `json:"date"`
		Count int    `json:"count"`
	}
	activityByDay := make([]DailyActivity, 0)

	activityByDayQuery := `
		SELECT
			DATE(created_at) as date,
			COUNT(*) as count
		FROM verification_events
		WHERE organization_id = $1 AND created_at >= $2
		GROUP BY DATE(created_at)
		ORDER BY date
	`

	if h.db != nil {
		rows, err := h.db.Query(activityByDayQuery, orgID, startTime)
		if err != nil {
			log.Printf("Error fetching activity by day: %v", err)
			activityByDay = []DailyActivity{}
		} else {
			defer rows.Close()
			for rows.Next() {
				var activity DailyActivity
				if err := rows.Scan(&activity.Date, &activity.Count); err != nil {
					log.Printf("Error scanning activity row: %v", err)
					continue
				}
				activityByDay = append(activityByDay, activity)
			}
		}
	} else {
		activityByDay = []DailyActivity{}
	}

	// Get recent activity events (last 20)
	type RecentActivity struct {
		ID         string    `json:"id"`
		AgentID    string    `json:"agentId"`
		AgentName  string    `json:"agentName"`
		ActionType string    `json:"actionType"`
		Status     string    `json:"status"`
		CreatedAt  time.Time `json:"createdAt"`
		DurationMs int       `json:"durationMs,omitempty"`
	}
	recentActivity := make([]RecentActivity, 0)

	recentActivityQuery := `
		SELECT
			ve.id,
			ve.agent_id,
			COALESCE(a.name, 'Unknown Agent') as agent_name,
			ve.action_type,
			ve.status,
			ve.created_at,
			COALESCE(ve.duration_ms, 0) as duration_ms
		FROM verification_events ve
		LEFT JOIN agents a ON ve.agent_id = a.id
		WHERE ve.organization_id = $1 AND ve.created_at >= $2
		ORDER BY ve.created_at DESC
		LIMIT 20
	`

	if h.db != nil {
		activityRows, err := h.db.Query(recentActivityQuery, orgID, startTime)
		if err != nil {
			log.Printf("Error fetching recent activity: %v", err)
			recentActivity = []RecentActivity{}
		} else {
			defer activityRows.Close()
			for activityRows.Next() {
				var activity RecentActivity
				if err := activityRows.Scan(
					&activity.ID,
					&activity.AgentID,
					&activity.AgentName,
					&activity.ActionType,
					&activity.Status,
					&activity.CreatedAt,
					&activity.DurationMs,
				); err != nil {
					log.Printf("Error scanning recent activity row: %v", err)
					continue
				}
				recentActivity = append(recentActivity, activity)
			}
		}
	} else {
		recentActivity = []RecentActivity{}
	}

	// Get agent and MCP server counts
	agents, err := h.getAgentService().ListAgents(c.Context(), orgID)
	if err != nil {
		log.Printf("Error fetching agents: %v", err)
		agents = []*domain.Agent{}
	}

	mcpServers, err := h.getMCPService().ListMCPServers(c.Context(), orgID)
	if err != nil {
		log.Printf("Error fetching MCP servers: %v", err)
		mcpServers = []*domain.MCPServer{}
	}

	return c.JSON(fiber.Map{
		"period": fiber.Map{
			"startDate": startTime.Format("2006-01-02"),
			"endDate":   time.Now().Format("2006-01-02"),
			"days":      days,
		},
		"summary": fiber.Map{
			"totalAgents":         len(agents),
			"totalMcpServers":     len(mcpServers),
			"verificationCount":   verificationCount,
			"attestationCount":    attestationCount,
			"totalActivityEvents": verificationCount + attestationCount,
		},
		"activityByDay":  activityByDay,
		"recentActivity": recentActivity,
		"generatedAt":    time.Now().UTC(),
	})
}
