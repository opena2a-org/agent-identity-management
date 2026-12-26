package domain

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestValidateMCPServerPackage(t *testing.T) {
	longest := strings.Repeat("é", MCPServerPackageNameMaxLength)

	accepted := []struct{ ecosystem, name string }{
		{"", ""},
		{"npm", "@modelcontextprotocol/server-filesystem"},
		{"pypi", "mcp-server-fetch"},
		{"npm", ""},
		{"", "a-name-without-an-ecosystem"},
		{"pypi", longest},
	}
	for _, tc := range accepted {
		assert.NoError(t, ValidateMCPServerPackage(tc.ecosystem, tc.name), "%q %q", tc.ecosystem, tc.name)
	}

	for _, ecosystem := range []string{"foo", "NPM", "PyPI", " npm", "npm ", "cargo", "npm,pypi"} {
		assert.ErrorIs(t, ValidateMCPServerPackage(ecosystem, "a"), ErrMCPServerPackageEcosystem, "%q", ecosystem)
	}

	for name, value := range map[string]string{
		"one character too long": longest + "é",
		"a NUL":                  "a\x00b",
		"a line break":           "a\nb",
		"not UTF-8":              "a\xffb",
	} {
		assert.ErrorIs(t, ValidateMCPServerPackage("npm", value), ErrMCPServerPackageName, name)
	}

	// The ecosystem is named first when both are refused.
	assert.ErrorIs(t, ValidateMCPServerPackage("foo", "a\x00b"), ErrMCPServerPackageEcosystem)
}

func TestNormalizeMCPServerPackageName(t *testing.T) {
	assert.Equal(t, "@scope/name", NormalizeMCPServerPackageName("  @scope/name\t"))
	assert.Equal(t, "", NormalizeMCPServerPackageName("   "))
}
