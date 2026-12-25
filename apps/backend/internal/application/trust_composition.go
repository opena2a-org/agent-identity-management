package application

import (
	"math"
	"sort"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// trustFactorInput is one factor as the AIP-SPEC §6.1 composition reads it.
type trustFactorInput struct {
	key string
	// weightPercent is the factor's weight in percent; the nine sum to 100.
	// The included weight is summed in whole percents so that the threshold
	// comparison is exact (0.25+0.15+0.10 is not 0.5 in floating point).
	weightPercent int
	// value is the factor's score, 0-1. Of a factor with no data it is the
	// neutral placeholder the anti-gaming ceiling counts it at.
	value float64
	// hasData is false for a factor with no data (confidence 0.0).
	hasData bool
}

// trustComposition is the outcome of the AIP-SPEC §6.1 composition, version 2.
type trustComposition struct {
	status string
	// score is the published composite: nil in the unscored state.
	score *float64
	// composite is the composition rule over the factors with data. In the
	// unscored state it is the mean of under half of the weight: it is not
	// published and it is not the number the score holds either (see
	// trustVersionOneComposite). 0 when no factor has data.
	composite      float64
	includedWeight float64
	unscoredReason string
	// excluded lists the keys of the factors with no data, sorted.
	excluded []string
}

// composeTrustScore applies AIP-SPEC §6.1 as amended by the unscored state
// (algorithm version 2). The factors with data are averaged by weight, which
// redistributes the weight of the others proportionally; the result is capped
// at the sum in which every factor with no data counts at its placeholder (the
// anti-gaming ceiling) and clamped to 0-1. When the factors with data carry
// less than domain.TrustUnscoredThresholdPercent of the weight there is no
// score: the agent is unscored.
func composeTrustScore(inputs []trustFactorInput) trustComposition {
	composite, includedPercent := trustComposite(inputs)

	out := trustComposition{
		composite:      composite,
		includedWeight: float64(includedPercent) / 100,
		excluded:       []string{},
	}
	for _, f := range inputs {
		if !f.hasData {
			out.excluded = append(out.excluded, f.key)
		}
	}
	sort.Strings(out.excluded)

	if includedPercent < domain.TrustUnscoredThresholdPercent {
		out.status = domain.TrustScoreStatusUnscored
		out.unscoredReason = domain.TrustUnscoredReasonInsufficientData
		return out
	}
	out.status = domain.TrustScoreStatusMeasured
	out.score = &composite
	return out
}

// trustComposite is the composition rule alone (algorithm version 1): the
// weighted mean over the factors with data, capped at the neutral-imputed sum
// and clamped to 0-1, and the weight those factors carry in percent. With no
// factor carrying data the composite is 0.
func trustComposite(inputs []trustFactorInput) (composite float64, includedPercent int) {
	var weightedSum, includedWeight, imputedSum float64
	for _, f := range inputs {
		w := float64(f.weightPercent) / 100
		// The neutral-imputed sum counts every factor at its value: for a
		// factor with no data that is its placeholder.
		imputedSum += f.value * w
		if !f.hasData {
			continue
		}
		weightedSum += f.value * w
		includedWeight += w
		includedPercent += f.weightPercent
	}
	if includedPercent == 0 {
		return 0, 0
	}

	composite = weightedSum / includedWeight

	// Anti-gaming ceiling: renormalization alone would hand an excluded
	// factor the agent's own included average, so an org could RAISE a good
	// agent's score by withholding compliance snapshots or never collecting
	// feedback (no-data would outscore a measured 0.9). Cap the composite at
	// the neutral-imputed sum — a factor with no data can never help more
	// than a neutral measurement would. Bad agents keep the honest
	// renormalized value (exclusion no longer props them up toward neutral).
	// With no exclusions both sums are identical and the cap is a no-op.
	composite = math.Min(composite, imputedSum)

	return math.Max(0.0, math.Min(1.0, composite)), includedPercent
}

// trustVersionOneComposite is the number a trust score holds (TrustScore.Score),
// which the agent record stores and capability thresholds, trust policies and
// credential issuance read: the composition as the calculator applied it
// before the unscored state existed. There verification, uptime and success
// rate always count: with no verification events they count at the
// status-based values their scoring functions fall back to. Every other factor
// counts as in composeTrustScore.
//
// Version 2 adds a state to what is published and takes nothing from this
// number. For a measured agent the three factors have data, so it is the
// published composite. For an unscored agent it is the number the agent held
// before the state existed, so reporting an agent as unscored moves no
// enforcement decision: the mean of the under-half of the weight that has
// data would have put a new verified agent at 0.68, under the 0.7 a
// critical-risk capability asks for, where it held 0.82.
func trustVersionOneComposite(inputs []trustFactorInput) float64 {
	versionOne := make([]trustFactorInput, len(inputs))
	copy(versionOne, inputs)
	for i := range versionOne {
		for _, key := range verificationEventFactors {
			if versionOne[i].key == key {
				versionOne[i].hasData = true
			}
		}
	}
	number, _ := trustComposite(versionOne)
	return number
}
