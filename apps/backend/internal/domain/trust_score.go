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

// TrustAlgorithmVersion is the AIP-SPEC §6.1 algorithm version the trust
// calculator composes under. Version 1 is the composition rule (exclusion,
// redistribution, anti-gaming ceiling) alone; version 2 adds the unscored
// state. A score with no version (AlgorithmVersion 0, left out of the JSON) is
// read as version 1. The trust_scores table does not store the version, so a
// row reads back with none, except a row whose excluded factors leave less
// than the threshold: that one is unscored (see TrustScore.RestoreState).
const TrustAlgorithmVersion = 2

// trustFactorWeightPercent is the weight, in percent, of each of the nine
// factors under the key TrustScore.ExcludedFactors lists it by. They total 100.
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

// TrustFactorWeightPercent returns the weight of a factor in percent, by its
// ExcludedFactors key.
func TrustFactorWeightPercent(key string) (int, bool) {
	w, ok := trustFactorWeightPercent[key]
	return w, ok
}

// TrustIncludedWeightPercent is the weight, in percent, the factors with data
// carry when the factors in excluded have none. A key that names no factor, or
// names one twice, takes nothing off.
func TrustIncludedWeightPercent(excluded []string) int {
	included := 100
	seen := make(map[string]bool, len(excluded))
	for _, key := range excluded {
		if seen[key] {
			continue
		}
		seen[key] = true
		included -= trustFactorWeightPercent[key]
	}
	return included
}

// TrustUnscoredThresholdPercent is the included weight, in percent, below
// which an agent is unscored (AIP-SPEC §6.1). The bound is strict: an included
// weight of exactly 50 is measured.
const TrustUnscoredThresholdPercent = 50

// States of a version-2 trust score (TrustScore.ScoreStatus).
const (
	TrustScoreStatusMeasured = "measured"
	TrustScoreStatusUnscored = "unscored"
)

// TrustUnscoredReasonInsufficientData is the one reason the calculator gives
// for the unscored state: the factors with data carry less than
// TrustUnscoredThresholdPercent of the weight.
const TrustUnscoredReasonInsufficientData = "insufficient_data"

// TrustScore represents a calculated trust score for an agent
type TrustScore struct {
	ID      uuid.UUID `json:"id"`
	AgentID uuid.UUID `json:"agentId"`

	// AlgorithmVersion, ScoreStatus, IncludedWeight and UnscoredReason are the
	// AIP-SPEC §6.1 version-2 fields. The calculator sets them on every score
	// it computes. They are not stored: a score read back from trust_scores
	// has none of them and is a version-1 score, unless its excluded factors
	// say it is unscored (RestoreState).
	//
	// IncludedWeight is the weight of the factors that have data, 0-1, before
	// redistribution. Below 0.50 ScoreStatus is "unscored", UnscoredReason is
	// set and no composite is published: PublishedScore returns nil and the
	// JSON form writes "score": null.
	AlgorithmVersion int     `json:"algorithmVersion,omitempty"`
	ScoreStatus      string  `json:"scoreStatus,omitempty"`
	IncludedWeight   float64 `json:"includedWeight"`
	UnscoredReason   string  `json:"unscoredReason,omitempty"`

	// Score is the number the agent record stores and enforcement reads, 0-1.
	// Of a measured score it is the composite: the composition rule applied
	// to Factors and ExcludedFactors (see there). Of an unscored score it is
	// NOT a published composite: it is the number the calculator gave the
	// agent before the unscored state existed (algorithm version 1), in
	// which verification, uptime and success rate count at the status-based
	// values Factors carries for them although ExcludedFactors lists them.
	// The callers that write agents.trust_score and trust_scores.score store
	// it, because neither column can hold the absence of a score yet, and
	// capability thresholds and trust policies compare it; reporting an
	// agent as unscored therefore changes no enforcement decision. Read
	// PublishedScore wherever a score is shown.
	Score   float64           `json:"score"` // 0-1; null in JSON when unscored
	Factors TrustScoreFactors `json:"factors"`

	// ExcludedFactors lists the factors with no data (no data recorded, an
	// un-wired source or a failed read). The AIP-SPEC §6.1 composition rule
	// leaves them out of the weighted mean and redistributes their weights
	// proportionally across the measured factors; the composite is that mean
	// capped at the sum over all nine factors in which each listed factor
	// counts at its placeholder, so when the cap applies the listed factors
	// count in it at their placeholders. The corresponding Factors fields
	// carry those neutral display placeholders, not measurements. Sorted.
	// Persisted in trust_scores.excluded_factors (migration 103) so a stored
	// capped or renormalized composite is reproducible from its row; rows
	// predating the migration read back as empty (all factors treated as
	// measured). The list also carries the unscored state through storage:
	// the factors it names leave less than TrustUnscoredThresholdPercent of
	// the weight exactly when the score is unscored. The Score of an
	// unscored row is reproducible from the row too: it is the same rule
	// with verification, uptime and success rate taken off the list.
	ExcludedFactors []string `json:"excludedFactors,omitempty"`

	Confidence     float64   `json:"confidence"` // 0-1
	LastCalculated time.Time `json:"lastCalculated"`
	CreatedAt      time.Time `json:"createdAt"`
}

// withRestoredState returns s with the version-2 fields of the unscored state
// set when s has no algorithm version and its excluded factors leave less than
// TrustUnscoredThresholdPercent of the weight; otherwise s as it is.
//
// Only a version-2 calculation excludes that much: before the unscored state
// existed verification, uptime, success rate, security alerts and age (75% of
// the weight) were never excluded. A versionless score at or above the
// threshold is left versionless, because nothing in it tells a version-2
// measured score from a version-1 one (they hold the same number).
func (s TrustScore) withRestoredState() TrustScore {
	if s.AlgorithmVersion != 0 {
		return s
	}
	included := TrustIncludedWeightPercent(s.ExcludedFactors)
	if included >= TrustUnscoredThresholdPercent {
		return s
	}
	s.AlgorithmVersion = TrustAlgorithmVersion
	s.ScoreStatus = TrustScoreStatusUnscored
	s.UnscoredReason = TrustUnscoredReasonInsufficientData
	s.IncludedWeight = float64(included) / 100
	return s
}

// RestoreState sets the version-2 fields on a score read back from
// trust_scores, which stores none of them, when its excluded factors say the
// score is unscored. The repository calls it on every row it reads. The
// methods below and the JSON form do not depend on the call: they derive the
// state the same way from a score that never had it restored.
func (s *TrustScore) RestoreState() {
	if s != nil {
		*s = s.withRestoredState()
	}
}

// IsUnscored reports whether the score is in the AIP-SPEC §6.1 unscored
// state: one calculated unscored, or one read back from storage whose excluded
// factors leave less than the threshold.
func (s *TrustScore) IsUnscored() bool {
	return s != nil && s.withRestoredState().ScoreStatus == TrustScoreStatusUnscored
}

// PublishedScore is the composite as AIP-SPEC §6.1 publishes it: nil for an
// unscored score, the composite otherwise.
func (s *TrustScore) PublishedScore() *float64 {
	if s == nil || s.IsUnscored() {
		return nil
	}
	v := s.Score
	return &v
}

// MarshalJSON writes "score": null for an unscored score and leaves
// includedWeight out of a score that has no algorithm version (a version-1
// score never computed one, and 0 would read as a measurement).
func (s TrustScore) MarshalJSON() ([]byte, error) {
	s = s.withRestoredState()
	type plain TrustScore
	out := struct {
		plain
		Score          *float64 `json:"score"`
		IncludedWeight *float64 `json:"includedWeight,omitempty"`
	}{plain: plain(s), Score: s.PublishedScore()}
	if s.AlgorithmVersion != 0 {
		w := s.IncludedWeight
		out.IncludedWeight = &w
	}
	return json.Marshal(out)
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
	TrustScore     float64    `json:"trustScore"` // 0-1
	PreviousScore  *float64   `json:"previousScore,omitempty"` // 0-1, nullable
	ChangeReason   string     `json:"reason"` // Frontend expects "reason"
	ChangedBy      *uuid.UUID `json:"changedBy,omitempty"` // NULL for automated changes
	RecordedAt     time.Time  `json:"timestamp"` // Frontend expects "timestamp"
	CreatedAt      time.Time  `json:"createdAt"`
}

// TrustScoreCalculator defines the interface for trust score calculation
type TrustScoreCalculator interface {
	Calculate(agent *Agent) (*TrustScore, error)
	CalculateFactors(agent *Agent) (*TrustScoreFactors, error)
}
