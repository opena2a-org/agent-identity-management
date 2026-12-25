package domain

import (
	"encoding/json"
	"testing"
)

func marshalTrustScore(t *testing.T, s any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return got
}

// An unscored score writes "score": null whatever its Score field holds, by
// value and by pointer, and carries the version-2 fields.
func TestTrustScore_JSON_UnscoredWritesNullScore(t *testing.T) {
	s := TrustScore{
		AlgorithmVersion: TrustAlgorithmVersion,
		ScoreStatus:      TrustScoreStatusUnscored,
		UnscoredReason:   TrustUnscoredReasonInsufficientData,
		IncludedWeight:   0.3,
		Score:            0.575,
	}
	if s.PublishedScore() != nil {
		t.Fatalf("PublishedScore of an unscored score = %v, want nil", *s.PublishedScore())
	}
	for name, v := range map[string]any{"value": s, "pointer": &s} {
		got := marshalTrustScore(t, v)
		score, present := got["score"]
		if !present || score != nil {
			t.Errorf("%s: score = %v (present %v), want null", name, score, present)
		}
		if got["algorithmVersion"] != float64(2) || got["scoreStatus"] != "unscored" ||
			got["unscoredReason"] != "insufficient_data" || got["includedWeight"] != 0.3 {
			t.Errorf("%s: version-2 fields = %v", name, got)
		}
	}
}

// A measured score writes its composite and includedWeight, and no
// unscoredReason.
func TestTrustScore_JSON_MeasuredWritesScore(t *testing.T) {
	s := &TrustScore{
		AlgorithmVersion: TrustAlgorithmVersion,
		ScoreStatus:      TrustScoreStatusMeasured,
		IncludedWeight:   0.85,
		Score:            0.81,
	}
	got := marshalTrustScore(t, s)
	if got["score"] != 0.81 || got["includedWeight"] != 0.85 || got["scoreStatus"] != "measured" {
		t.Errorf("measured score = %v", got)
	}
	if _, present := got["unscoredReason"]; present {
		t.Errorf("unscoredReason written for a measured score: %v", got)
	}
	if s.PublishedScore() == nil || *s.PublishedScore() != 0.81 {
		t.Errorf("PublishedScore = %v, want 0.81", s.PublishedScore())
	}
}

// A score with no algorithm version (one read back from storage) is a
// version-1 score: it writes its number and none of the version-2 fields.
func TestTrustScore_JSON_VersionlessScoreIsVersion1(t *testing.T) {
	got := marshalTrustScore(t, &TrustScore{Score: 0.42, ExcludedFactors: []string{"compliance"}})
	if got["score"] != 0.42 {
		t.Errorf("score = %v, want 0.42", got["score"])
	}
	for _, field := range []string{"algorithmVersion", "scoreStatus", "includedWeight", "unscoredReason"} {
		if _, present := got[field]; present {
			t.Errorf("%s written for a score with no algorithm version: %v", field, got)
		}
	}
	if got["excludedFactors"] == nil || got["factors"] == nil || got["confidence"] == nil {
		t.Errorf("the other fields are no longer written: %v", got)
	}
}
