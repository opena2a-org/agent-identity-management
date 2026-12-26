package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The server stores an agent key's expiry date and the key a rotation replaced,
// and acts on neither: nothing calls AgentService.EnforceKeyExpiry, and no
// verifier reads the date or the previous key. These tests hold the two
// authentication pages to that, and fail when the code starts to do either, so
// the pages are rewritten in the same change.

const (
	authTroubleshootingPage = "docs/troubleshooting/authentication.md"
	sdkAuthenticationPage   = "docs/sdk/authentication.md"
)

// verifierDirs hold the code that decides whether an agent's credential is
// accepted, relative to this package.
var verifierDirs = []string{"../../internal/agentauth", "../../internal/interfaces/http/middleware"}

var (
	keyExpiryReads   = regexp.MustCompile(`^(KeyExpiresAt|PQCKeyExpiresAt|KeyRotationGraceUntil)$|\b(key_expires_at|pqc_key_expires_at|key_rotation_grace_until)\b`)
	previousKeyReads = regexp.MustCompile(`^(PreviousPublicKey|PreviousPQCPublicKey)$|\b(previous_public_key|previous_pqc_public_key)\b`)
	enforceKeyExpiry = regexp.MustCompile(`^EnforceKeyExpiry$`)

	// expirySuspensionClaims match text that says an expired key suspends its agent.
	expirySuspensionClaims = regexp.MustCompile(`(?i)suspended automatically|automatically suspend|suspended by key expiry|rotation grace period`)
	// previousKeyGraceClaims match text that says a replaced key is still accepted.
	previousKeyGraceClaims = regexp.MustCompile(`(?i)grace period|(old|previous)( public)? key (still|keeps|continues|remains)`)
)

// goUses returns file:line for each selected name (a method called or passed as
// a value, a field read) and each string literal in file that pattern matches.
// Comments and declarations are not uses.
func goUses(fset *token.FileSet, file *ast.File, pattern *regexp.Regexp) []string {
	var uses []string
	ast.Inspect(file, func(n ast.Node) bool {
		var text string
		switch n := n.(type) {
		case *ast.SelectorExpr:
			text = n.Sel.Name
		case *ast.BasicLit:
			if n.Kind == token.STRING {
				text = n.Value
			}
		}
		if text != "" && pattern.MatchString(text) {
			pos := fset.Position(n.Pos())
			uses = append(uses, fmt.Sprintf("%s:%d", pos.Filename, pos.Line))
		}
		return true
	})
	return uses
}

// goUsesUnder runs goUses on every non-test Go file under dirs.
func goUsesUnder(t *testing.T, pattern *regexp.Regexp, dirs ...string) []string {
	t.Helper()
	var uses []string
	for _, dir := range dirs {
		read := 0
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			read++
			uses = append(uses, goUses(fset, file, pattern)...)
			return nil
		})
		require.NoError(t, err, "read the Go files under %s", dir)
		require.NotZero(t, read, "no Go file under %s", dir)
	}
	return uses
}

// docText reads a page with its line breaks and runs of spaces folded, so a
// sentence matches however it is wrapped.
func docText(t *testing.T, page string) string {
	t.Helper()
	return strings.Join(strings.Fields(aim03ReadRepoFile(t, page)), " ")
}

func TestGoUsesFindsCallsAndReadsOnly(t *testing.T) {
	const src = `package p

// EnforceKeyExpiry( in a comment is not a use.
func (s *S) EnforceKeyExpiry() {}

func f(s *S, a *A) {
	s.EnforceKeyExpiry()
	run(s.EnforceKeyExpiry)
	_ = a.PreviousPublicKey
	query("SELECT public_key, previous_public_key FROM agents")
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "p.go", src, parser.ParseComments)
	require.NoError(t, err)
	assert.Equal(t, []string{"p.go:7", "p.go:8"}, goUses(fset, file, enforceKeyExpiry))
	assert.Equal(t, []string{"p.go:9", "p.go:10"}, goUses(fset, file, previousKeyReads))
}

func TestAuthenticationTroubleshootingSaysTheKeyExpiryDateIsNotEnforced(t *testing.T) {
	requirePublicRepositoryFiles(t)

	require.Empty(t, goUsesUnder(t, enforceKeyExpiry, "../../cmd", "../../internal"),
		"EnforceKeyExpiry now has a caller: rewrite %s and %s to say when an expired key suspends its agent, and this test with them",
		authTroubleshootingPage, sdkAuthenticationPage)
	require.Empty(t, goUsesUnder(t, keyExpiryReads, verifierDirs...),
		"a verifier now reads a key's expiry date: rewrite %s and %s to say what it refuses, and this test with them",
		authTroubleshootingPage, sdkAuthenticationPage)

	page := docText(t, authTroubleshootingPage)
	assert.Empty(t, expirySuspensionClaims.FindAllString(page, -1),
		"%s says an expired key suspends its agent; nothing in the server does that", authTroubleshootingPage)
	assert.True(t, strings.Contains(page, "the date is not enforced: the server does not refuse a request and does not suspend an agent because the date has passed"),
		"%s must say the server does not act on keyExpiresAt", authTroubleshootingPage)
}

func TestSDKAuthenticationPromisesNoGracePeriodForThePreviousKey(t *testing.T) {
	requirePublicRepositoryFiles(t)

	require.Empty(t, goUsesUnder(t, previousKeyReads, verifierDirs...),
		"a verifier now reads an agent's previous public key: rewrite the Key Rotation section of %s to say how long that key is accepted, and this test with it",
		sdkAuthenticationPage)

	page := docText(t, sdkAuthenticationPage)
	assert.Empty(t, previousKeyGraceClaims.FindAllString(page, -1),
		"%s says a replaced key is still accepted; no verifier accepts it", sdkAuthenticationPage)
	assert.True(t, strings.Contains(page, "a request signed with the old key is refused from then on"),
		"%s must say a rotation stops the old key at once", sdkAuthenticationPage)
}
