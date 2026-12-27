package domain

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A reference the database cannot store is refused where the cause is built,
// so a violation is never left unrecorded for it: PostgreSQL text holds no
// NUL byte and no byte sequence that is not UTF-8.
func TestNewViolationCause_RefusesAReferenceTheStoreCannotHold(t *testing.T) {
	for name, ref := range map[string]string{
		"a NUL byte":            "tool call 3\x00",
		"a NUL byte inside":     "tool\x00call",
		"only a NUL byte":       "\x00",
		"bytes that are no UTF": "tool call \xff\xfe",
		"a control character":   "tool call 3\x1b[2J",
		"a line break":          "tool call 3\nseverity: low",
		"a delete character":    "tool call 3\x7f",
		"a C1 control":          "tool call\u00853",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := NewViolationCause(ViolationCauseToolResult, ref, nil)
			assert.ErrorIs(t, err, ErrViolationCauseRefused)
		})
	}

	// What it stores is still as reported.
	cause, err := NewViolationCause(ViolationCauseReadContent, "page “Übersicht”, §4 — résumé", nil)
	require.NoError(t, err)
	assert.Equal(t, "page “Übersicht”, §4 — résumé", cause.Ref)
}

// The address of a machine or a network is refused whatever is written
// around it: with a path, a query, a fragment, a user, a port, a scheme that
// does not parse, or inside a sentence.
func TestIsMachineOrNetworkAddress_AnAddressWithSomethingAroundIt(t *testing.T) {
	for _, ref := range []string{
		"10.0.0.7/admin",
		"10.0.0.7/",
		"10.0.0.7?x=1",
		"10.0.0.7#top",
		"10.0.0.7:8443/admin",
		"10.0.0.7:8443?x=1",
		"//10.0.0.7/share",
		`\\10.0.0.7\share`,
		"root@10.0.0.7",
		"root@10.0.0.7:22",
		"10.0.0.7.",
		"10.0.0.7 (the build host)",
		"the request came from 192.168.1.20",
		"host=192.168.1.20;port=5432",
		"10.0.0.1-10.0.0.9",
		"10.0.0.0/8 and 10.1.0.0/16",
		"[::1]/admin",
		"[2001:db8::1]:8443/admin",
		"2001:db8::1/admin",
		"fe80::1%eth0/x",
		"from 2001:db8::1",
		"localhost/admin",
		"localhost:3000/admin",
		"LOCALHOST.",
		"root@localhost",
		"db.internal:5432/orders",
		"db.internal:5432?sslmode=disable",
		"user@db.internal:5432",
		"http://10.0.0.7:notaport/x",
		"http://[::1/x",
		"http://localhost./x",
		"http://2130706433/x",
		"http://0x7f.0.0.1/x",
		"http://127.1/x",
		"https://docs.example.com@10.0.0.7/page",
		"tcp:10.0.0.7:5432",
		"interface 00:1A:2B:3C:4D:5E on the switch",
		"mac=00-1A-2B-3C-4D-5E",
	} {
		assert.Truef(t, IsMachineOrNetworkAddress(ref), "%q is an address", ref)
		_, err := NewViolationCause(ViolationCauseToolServer, ref, nil)
		assert.ErrorIsf(t, err, ErrViolationCauseRefused, "%q", ref)
	}
}

// References to a source stay references: the new checks refuse no document,
// tool call, message, plan step, name or id.
func TestIsMachineOrNetworkAddress_ReferencesAroundTheNewChecks(t *testing.T) {
	for _, ref := range []string{
		"https://docs.example.com/page",
		"https://docs.example.com/releases/2026/12/notes?lang=en#install",
		"docs/guide/install.md",
		"src/handlers/agent.go",
		"tool call 3: search_documents",
		"message 42 in thread 7",
		"step 4 of the plan",
		"mcp-filesystem",
		"filesystem@1.4.2",
		"release 1.4.0",
		"550e8400-e29b-41d4-a716-446655440000",
		"session 8842 at 2026-12-27T05:00:00Z",
		"std::vector in the generated code",
		"ticket #4521",
		"email from alice@example.com",
		strings.Repeat("a", 64),
	} {
		assert.Falsef(t, IsMachineOrNetworkAddress(ref), "%q is a reference", ref)
	}
}
