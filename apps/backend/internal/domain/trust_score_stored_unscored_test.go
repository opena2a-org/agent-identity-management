package domain

import (
	"encoding/json"
	"testing"
)

// A trust_scores row does not store the version-2 fields. A row whose
// excluded factors leave less than half of the weight is an unscored score all
// the same: it publishes no composite, however it was read.
func TestTrustScore_StoredRowBelowThresholdIsUnscored(t *testing.T) {
	row := &TrustScore{
		Score:           0.5925,
		ExcludedFactors: []string{"compliance", "success_rate", "uptime", "user_feedback", "verification"},
	}
	if !row.IsUnscored() {
		t.Fatal("a row with 33% of the weight included is not reported unscored")
	}
	if row.PublishedScore() != nil {
		t.Fatalf("PublishedScore = %v, want nil", *row.PublishedScore())
	}
	raw, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if v, ok := got["score"]; !ok || v != nil {
		t.Errorf("score = %v (present %v), want null", v, ok)
	}
	if got["scoreStatus"] != "unscored" || got["unscoredReason"] != "insufficient_data" ||
		got["algorithmVersion"] != float64(2) || got["includedWeight"] != 0.33 {
		t.Errorf("version-2 fields of a stored unscored row = %v", got)
	}
}

// A row at or above the threshold stays the version-1 score it reads as.
func TestTrustScore_StoredRowAtThresholdKeepsItsNumber(t *testing.T) {
	for _, excluded := range [][]string{
		nil,
		{"compliance", "user_feedback"},
		// 25 + 15 + 10 = 50% excluded leaves exactly 50%: measured.
		{"verification", "uptime", "execution_isolation"},
	} {
		row := &TrustScore{Score: 0.7, ExcludedFactors: excluded}
		if row.IsUnscored() || row.PublishedScore() == nil || *row.PublishedScore() != 0.7 {
			t.Errorf("row excluding %v: unscored %v, published %v", excluded, row.IsUnscored(), row.PublishedScore())
		}
		if row.AlgorithmVersion != 0 || row.ScoreStatus != "" {
			t.Errorf("row excluding %v gained version-2 fields", excluded)
		}
	}
}
