package curlbodydocs

// Gap is a curl body key the tree has today that the route's handler does not
// read. Mending one is a change to the document or to the handler, made in
// its own task; the entry is removed with it.
type Gap struct {
	File  string
	Route string // the registered route
	Key   string
	Note  string
}

// UnreadEntry is a group of curl commands of one file, to one route as the
// file writes it, that the scanner cannot compare, with the reason.
type UnreadEntry struct {
	File   string
	Route  string
	Reason string
	Count  int
}

// knownGaps are the mismatches the tree had when the test landed.
var knownGaps = []Gap{
	{File: "docs/guides/A2A.md", Route: "POST /api/v1/mcp-servers/", Key: "displayName",
		Note: "CreateMCPServerRequest has name and description, no displayName; the server drops the key"},
	{File: "docs/guides/A2A.md", Route: "POST /api/v1/mcp-servers/", Key: "tools",
		Note: "CreateMCPServerRequest takes capabilities, not tools; the server drops the key"},
	{File: "docs/guides/PQC.md", Route: "POST /api/v1/agents/", Key: "hybridModeEnabled",
		Note: "CreateAgentRequest has no such field; hybrid mode is set by POST /api/v1/agents/:id/hybrid-mode"},
	{File: "docs/guides/PQC.md", Route: "POST /api/v1/agents/", Key: "pqcKeyAlgorithm",
		Note: "CreateAgentRequest has no such field; a PQC key is registered by POST /api/v1/agents/:id/pqc-key"},
	{File: "docs/guides/PQC.md", Route: "POST /api/v1/agents/", Key: "pqcPublicKey",
		Note: "CreateAgentRequest has no such field; a PQC key is registered by POST /api/v1/agents/:id/pqc-key"},
	{File: "docs/guides/QUICK_START.md", Route: "POST /api/v1/agents/", Key: "type",
		Note: "the field is agentType; the server drops type"},
	{File: "docs/tutorials/api-quickstart.md", Route: "POST /api/v1/agents/:id/verify-capability", Key: "risk_level",
		Note: "the field is riskLevel, and this handler does not rewrite snake_case keys; the server drops risk_level"},
	{File: "docs/tutorials/mcp-registration.md", Route: "POST /api/v1/mcp-servers/:id/attest", Key: "attestation_data",
		Note: "AttestMCPRequest has attestation and signature; the server drops the key"},
	{File: "docs/tutorials/mcp-registration.md", Route: "POST /api/v1/mcp-servers/:id/attest", Key: "public_key",
		Note: "AttestMCPRequest has attestation and signature; the server drops the key"},
}

// knownUnread are the commands the scanner could not compare when the test
// landed. The first sends a body to a handler that reads none, so no type
// says which keys are right; the other two have bodies that are not JSON.
var knownUnread = []UnreadEntry{
	{File: "docs/guides/PQC.md", Route: "POST /api/v1/agents/{id}/verify", Reason: ReasonHandlerNoBody, Count: 1},
	{File: "docs/tutorials/api-quickstart.md", Route: "POST /api/v1/agents/$AGENT_ID/verify-capability", Reason: ReasonBodyShell, Count: 1},
	{File: "docs/use-cases/fleet-governance.md", Route: "POST /api/v1/oauth/token", Reason: ReasonBodyForm, Count: 1},
}
