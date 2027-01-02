package docresponsekeys

// knownGaps lists the keys the response examples show today that the
// backend's source cannot emit. Mend the page or the server, then delete the
// entry: the test fails for an entry that is no longer a gap, and for a gap
// that is not listed here.
//
// All three stand in the answer docs/api/direct-api-usage.md shows for
// POST /api/v1/agents/{id}/verify-capability. The handler answers allowed,
// reason, auditId, riskLevel and riskAutoDetected beside capability and
// resource; the other members of that example (approved, agent_id,
// confidence, timestamp) are names the backend has elsewhere, which this
// check of names cannot tell from the answer's own.
var knownGaps = []Gap{
	{File: "docs/api/direct-api-usage.md", Line: 456, Key: "risk_assessment",
		Note: "the answer has no nested assessment; the risk is the top-level member riskLevel"},
	{File: "docs/api/direct-api-usage.md", Line: 457, Key: "risk_level",
		Note: "the member is riskLevel, at the top of the answer"},
	{File: "docs/api/direct-api-usage.md", Line: 460, Key: "verification_id",
		Note: "the answer names its audit entry auditId; no verification_id is sent"},
}
