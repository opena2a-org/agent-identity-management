package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/interfaces/http/handlers"
)

// issuerSectionHeading opens the issuer section of docs/DEPLOYMENT.md.
const issuerSectionHeading = "### Issuer Discovery Document and Signed Revocation List"

// issuerSection returns the issuer section of the deployment guide, from its
// heading to the next heading of the same or a higher level.
func issuerSection(t *testing.T, guide string) string {
	t.Helper()
	start := strings.Index(guide, issuerSectionHeading)
	require.GreaterOrEqual(t, start, 0, "docs/DEPLOYMENT.md has no issuer section")
	section := guide[start+len(issuerSectionHeading):]
	end := len(section)
	for _, next := range []string{"\n### ", "\n## "} {
		if at := strings.Index(section, next); at >= 0 && at < end {
			end = at
		}
	}
	return section[:end]
}

// The guide's issuer section says what the revocation list covers in the
// words the discovery document serves as revocationScope.statement.
func TestIssuerSectionStatesWhatTheListCovers(t *testing.T) {
	requirePublicRepositoryFiles(t)

	section := issuerSection(t, aim03ReadRepoFile(t, "docs/DEPLOYMENT.md"))
	assert.Contains(t, section, handlers.IssuerRevocationScopeStatement)
	assert.Contains(t, section, "`revocationScope`")
	assert.Contains(t, section, "`A2A_ATTESTATION_VALIDITY_HOURS`")
}
