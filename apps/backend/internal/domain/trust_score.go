package domain

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// TrustScoreFactors contains the individual factors contributing to trust score
// Based on 9-factor trust scoring algorithm (see documentation)
type TrustScoreFactors struct {
	// Factor 1: Verification Status (25% weight) - Ed25519 signature verification
	VerificationStatus float64 `json:"verificationStatus"` // 0-1

	// Factor 2: Uptime & Availability (15% weight) - Health check responsiveness
	Uptime float64 `json:"uptime"` // 0-1

	// Factor 3: Action Success Rate (15% weight) - Successful vs failed actions
	SuccessRate float64 `json:"successRate"` // 0-1

	// Factor 4: Security Alerts (15% weight) - Active security alerts by severity
	SecurityAlerts float64 `json:"securityAlerts"` // 0-1

	// Factor 5: Compliance Score (10% weight) - SOC 2, HIPAA, GDPR adherence
	Compliance float64 `json:"compliance"` // 0-1

	// Factor 6: Age & History (5% weight) - How long agent has been operating
	Age float64 `json:"age"` // 0-1

	// Factor 7: Drift Detection (3% weight) - Behavioral pattern changes
	DriftDetection float64 `json:"driftDetection"` // 0-1

	// Factor 8: User Feedback (2% weight) - Explicit user ratings
	UserFeedback float64 `json:"userFeedback"` // 0-1

	// Factor 9: Execution Isolation (10% weight) - Runtime isolation posture
	ExecutionIsolation float64 `json:"executionIsolation"` // 0-1
}

// AIP-SPEC §6.1 "Unscored state and algorithm version".
const (
	// TrustAlgorithmVersion is the version of the composition this calculator
	// implements: version 2, the composition rule with the unscored state.
	TrustAlgorithmVersion = 2

	// TrustScoreMeasured and TrustScoreUnscored are the two states of a score,
	// on the wire as scoreStatus.
	TrustScoreMeasured = "measured"
	TrustScoreUnscored = "unscored"

	// TrustUnscoredInsufficientData is the one unscoredReason: the factors
	// that have data weigh less than TrustScoredMinIncludedWeight.
	TrustUnscoredInsufficientData = "insufficient_data"

	// TrustScoredMinIncludedWeight is the included weight below which an agent
	// is unscored. The threshold is strict: 0.50 is measured.
	TrustScoredMinIncludedWeight = 0.50
)

// TrustScore represents a calculated trust score for an agent
type TrustScore struct {
	ID      uuid.UUID `json:"id"`
	AgentID uuid.UUID `json:"agentId"`

	// Score is the composite, 0-1. While ScoreStatus is unscored no composite
	// is published: MarshalJSON writes "score": null, and the handlers that
	// build their own response do the same. The field is then not a
	// measurement and is never sent as the score. From the calculator it
	// holds the number the composition gave before the unscored state existed
	// (the three verification-event factors at their status-based baselines),
	// which the agent record's trust_score is still set from; in a row the
	// re-evaluation job recorded it holds the agent record's trust_score at
	// the time (TrustScoreRepository.CreateKeepingAgentScore).
	Score   float64           `json:"score"`
	Factors TrustScoreFactors `json:"factors"`

	// AlgorithmVersion is the AIP-SPEC §6.1 algorithm version the score is
	// published under. ScoreStatus is measured or unscored; UnscoredReason is
	// set only while unscored. IncludedWeight is the summed weight of the
	// factors that have data (those not in ExcludedFactors), 0-1, reported in
	// both states. None of the four is stored: a trust_scores row records the
	// excluded factors, and RestoreState reads the four back from them.
	AlgorithmVersion int     `json:"algorithmVersion"`
	ScoreStatus      string  `json:"scoreStatus"`
	UnscoredReason   string  `json:"unscoredReason,omitempty"`
	IncludedWeight   float64 `json:"includedWeight"`

	// ExcludedFactors lists the factors with no data (no data recorded, an
	// un-wired source or a failed read). The AIP-SPEC §6.1 composition rule
	// leaves them out of the weighted mean and redistributes their weights
	// proportionally across the measured factors; Score is that mean capped
	// at the sum over all nine factors in which each listed factor counts at
	// its placeholder, so when the cap applies the listed factors count in
	// Score at their placeholders. The corresponding Factors fields carry
	// those neutral display placeholders, not measurements. Sorted. Persisted
	// in trust_scores.excluded_factors (migration 103) so a stored capped or
	// renormalized composite is reproducible from its row; rows predating the
	// migration read back as empty (all factors treated as measured).
	ExcludedFactors []string `json:"excludedFactors,omitempty"`

	Confidence     float64   `json:"confidence"` // 0-1
	LastCalculated time.Time `json:"lastCalculated"`
	CreatedAt      time.Time `json:"createdAt"`
}

// trustFactorWeightPercent is the weight of each of the nine factors in whole
// percent, by the key ExcludedFactors names it with. The calculator's weights
// are these divided by 100.
var trustFactorWeightPercent = map[string]int{
	"verification":        25,
	"uptime":              15,
	"success_rate":        15,
	"security_alerts":     15,
	"compliance":          10,
	"age":                 5,
	"drift_detection":     3,
	"user_feedback":       2,
	"execution_isolation": 10,
}

// TrustFactorWeightPercent returns the weight of a factor in whole percent,
// and whether key names one of the nine factors.
func TrustFactorWeightPercent(key string) (int, bool) {
	percent, ok := trustFactorWeightPercent[key]
	return percent, ok
}

// TrustIncludedWeight is the summed weight, 0-1, of the factors not named in
// excludedFactors. It is summed in whole percent, so factors weighing 25, 15
// and 10 give exactly 0.50. A name that is not a factor is ignored.
func TrustIncludedWeight(excludedFactors []string) float64 {
	percent := 100
	seen := make(map[string]bool, len(excludedFactors))
	for _, name := range excludedFactors {
		if w, ok := trustFactorWeightPercent[name]; ok && !seen[name] {
			seen[name] = true
			percent -= w
		}
	}
	return float64(percent) / 100
}

// RestoreState sets IncludedWeight, ScoreStatus, UnscoredReason and
// AlgorithmVersion from ExcludedFactors: the score is unscored when the
// factors left weigh less than TrustScoredMinIncludedWeight. It is how a
// stored row is read back, and it reads a row written before the unscored
// state existed as measured, because such a row never lists the three
// verification-event factors. Whether the agent is unscored now is decided
// from its events when the row is answered (TrustCalculator.GetLatestTrustScore).
func (s *TrustScore) RestoreState() {
	s.AlgorithmVersion = TrustAlgorithmVersion
	s.IncludedWeight = TrustIncludedWeight(s.ExcludedFactors)
	s.ScoreStatus = TrustScoreMeasured
	s.UnscoredReason = ""
	if s.IncludedWeight < TrustScoredMinIncludedWeight {
		s.ScoreStatus = TrustScoreUnscored
		s.UnscoredReason = TrustUnscoredInsufficientData
	}
}

// IsUnscored reports whether the score is in the unscored state, in which no
// composite is published.
func (s *TrustScore) IsUnscored() bool {
	return s != nil && s.ScoreStatus == TrustScoreUnscored
}

// PublishedScore is the composite as it is sent: nil while unscored.
func (s *TrustScore) PublishedScore() *float64 {
	if s == nil || s.IsUnscored() {
		return nil
	}
	v := s.Score
	return &v
}

// MarshalJSON writes "score": null for an unscored score, so the number the
// Score field holds in that state is never sent as a score.
func (s TrustScore) MarshalJSON() ([]byte, error) {
	type plain TrustScore
	return json.Marshal(struct {
		plain
		Score *float64 `json:"score"`
	}{plain: plain(s), Score: s.PublishedScore()})
}

// TrustScoreRepository defines the interface for trust score persistence
type TrustScoreRepository interface {
	Create(score *TrustScore) error
	GetByAgent(agentID uuid.UUID) (*TrustScore, error)
	GetLatest(agentID uuid.UUID) (*TrustScore, error)
	GetHistory(agentID uuid.UUID, limit int) ([]*TrustScore, error)
	GetHistoryAuditTrail(agentID uuid.UUID, limit int) ([]*TrustScoreHistoryEntry, error)
	UpdateScore(agentID uuid.UUID, newScore float64) error // Update just the score without recalculating factors
}

// TrustScoreHistoryEntry represents an audit trail entry for trust score changes
// Maps to trust_score_history table in database
type TrustScoreHistoryEntry struct {
	ID             uuid.UUID  `json:"id"`
	AgentID        uuid.UUID  `json:"agentId"`
	OrganizationID uuid.UUID  `json:"organizationId"`
	TrustScore     float64    `json:"trustScore"`              // 0-1
	PreviousScore  *float64   `json:"previousScore,omitempty"` // 0-1, nullable
	ChangeReason   string     `json:"reason"`                  // Frontend expects "reason"
	ChangedBy      *uuid.UUID `json:"changedBy,omitempty"`     // NULL for automated changes
	RecordedAt     time.Time  `json:"timestamp"`               // Frontend expects "timestamp"
	CreatedAt      time.Time  `json:"createdAt"`
}

// TrustScoreCalculator defines the interface for trust score calculation
type TrustScoreCalculator interface {
	Calculate(agent *Agent) (*TrustScore, error)
	CalculateFactors(agent *Agent) (*TrustScoreFactors, error)
}
