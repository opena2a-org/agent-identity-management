package application

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// compositeFromRow recomputes the number a score holds from what its
// trust_scores row holds: the nine factor values and the excluded factors. It
// is the AIP-SPEC §6.1 composition rule written out again, not a call to the
// calculator's. The number of an unscored row is the version-1 one, which the
// agent record stores and enforcement reads: verification, uptime and success
// rate count in it at the status-based values the row carries for them, as
// they did before the unscored state existed.
func compositeFromRow(score *domain.TrustScore) float64 {
	excluded := map[string]bool{}
	for _, key := range score.ExcludedFactors {
		excluded[key] = true
	}
	if score.IsUnscored() {
		for _, key := range []string{"verification", "uptime", "success_rate"} {
			delete(excluded, key)
		}
	}
	f := score.Factors
	var sum, weight, imputed float64
	for _, factor := range []struct {
		key    string
		weight float64
		value  float64
	}{
		{"verification", 0.25, f.VerificationStatus},
		{"uptime", 0.15, f.Uptime},
		{"success_rate", 0.15, f.SuccessRate},
		{"security_alerts", 0.15, f.SecurityAlerts},
		{"compliance", 0.10, f.Compliance},
		{"age", 0.05, f.Age},
		{"drift_detection", 0.03, f.DriftDetection},
		{"user_feedback", 0.02, f.UserFeedback},
		{"execution_isolation", 0.10, f.ExecutionIsolation},
	} {
		imputed += factor.value * factor.weight
		if excluded[factor.key] {
			continue
		}
		sum += factor.value * factor.weight
		weight += factor.weight
	}
	if weight == 0 {
		return 0
	}
	return math.Max(0, math.Min(1, math.Min(sum/weight, imputed)))
}

// The number a score holds can be recomputed from its own factors and excluded
// factors, in the unscored state as in the measured one. A measured score
// never counts as a measurement a factor the list names.
func TestTrustCalculator_Calculate_ScoreIsReproducibleFromItsRow(t *testing.T) {
	recent := &domain.AgentVerificationStatistics{
		TotalVerifications: 4, SuccessCount: 4, SuccessRate: 1.0, LastVerification: time.Now().Add(-time.Hour),
	}
	for name, tc := range map[string]struct {
		stats    *domain.AgentVerificationStatistics
		status   domain.AgentStatus
		unscored bool
	}{
		"no events, verified":   {&domain.AgentVerificationStatistics{}, domain.AgentStatusVerified, true},
		"no events, pending":    {&domain.AgentVerificationStatistics{}, domain.AgentStatusPending, true},
		"no events, suspended":  {&domain.AgentVerificationStatistics{}, domain.AgentStatusSuspended, true},
		"no events, revoked":    {&domain.AgentVerificationStatistics{}, domain.AgentStatusRevoked, true},
		"no event repository":   {nil, domain.AgentStatusVerified, true},
		"with events, verified": {recent, domain.AgentStatusVerified, false},
		"with events, pending":  {recent, domain.AgentStatusPending, false},
	} {
		t.Run(name, func(t *testing.T) {
			calculator, agent := neverAllowedCalculator(t, tc.stats)
			agent.Status = tc.status

			score, err := calculator.Calculate(agent)
			require.NoError(t, err)
			require.Equal(t, tc.unscored, score.IsUnscored())
			if tc.unscored {
				for _, key := range []string{"verification", "uptime", "success_rate"} {
					require.Contains(t, score.ExcludedFactors, key)
				}
			}
			assert.InDelta(t, compositeFromRow(score), score.Score, 1e-9,
				"Score is not the composition of the row's factors and excluded factors")
		})
	}
}
