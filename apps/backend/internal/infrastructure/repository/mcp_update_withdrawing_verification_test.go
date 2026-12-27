package repository

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// UpdateWithdrawingVerification decides what to do with the verification inside
// its statements, from the stored columns: no statement takes the caller's copy
// of status, is_verified or last_verified_at as an argument, and none writes
// trust_score or last_verified_at. The copy below says verified; the row is
// pending and stays so. What the statements do on a database is tested in
// internal/application/mcp_verified_mark_integration_test.go.
func TestMCPServerRepository_UpdateWithdrawingVerificationWritesNothingFromTheCallersCopyOfTheVerification(t *testing.T) {
	var statements []string
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherFunc(
		func(_, actual string) error {
			statements = append(statements, actual)
			return nil
		})))
	require.NoError(t, err)
	defer db.Close()
	repo := NewMCPServerRepository(db)

	verifiedAt := time.Now().UTC().Add(-time.Hour)
	snapshot := &domain.MCPServer{
		ID:              uuid.New(),
		Name:            "files",
		Description:     "file access",
		URL:             "https://mcp.example.com",
		Version:         "1.2.0",
		PublicKey:       "FAKE-PUBLIC-KEY",
		Status:          domain.MCPServerStatusVerified,
		IsVerified:      true,
		LastVerifiedAt:  &verifiedAt,
		TrustScore:      0.9,
		VerificationURL: "https://mcp.example.com/.well-known/mcp/verify",
		Capabilities:    []string{"tools"},
		// The package identity is written from the caller's copy, as the name is.
		PackageEcosystem: domain.MCPPackageEcosystemPyPI,
		PackageName:      "files-server",
	}
	now := time.Now().UTC()

	mock.ExpectBegin()
	mock.ExpectQuery("locked read").
		WithArgs(snapshot.ID, snapshot.URL, snapshot.PublicKey, snapshot.VerificationURL, "verified").
		WillReturnRows(sqlmock.NewRows([]string{"url", "public_key", "verification_url", "a", "b", "c", "d"}).
			AddRow(snapshot.URL, snapshot.PublicKey, snapshot.VerificationURL, false, false, false, false))
	mock.ExpectExec("write").
		WithArgs(snapshot.Name, snapshot.Description, snapshot.URL, snapshot.Version,
			snapshot.PublicKey, snapshot.VerificationURL, []byte(`["tools"]`),
			sqlmock.AnyArg(), snapshot.ID, "verified", "pending",
			snapshot.PackageEcosystem, snapshot.PackageName).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("stored row").WithArgs(snapshot.ID).WillReturnRows(sqlmock.NewRows([]string{
		"id", "organization_id", "name", "description", "url", "version",
		"public_key", "status", "is_verified", "last_verified_at", "verification_url",
		"capabilities", "trust_score", "registered_by_agent", "created_by", "created_at", "updated_at",
		"verification_method", "attestation_count", "confidence_score", "last_attested_at",
		"created_by_name", "created_by_email", "created_by_sdk_token_id", "created_by_api_key_id",
		"updated_by", "updated_by_name", "updated_by_email",
		"package_ecosystem", "package_name",
	}).AddRow(
		snapshot.ID, uuid.New(), snapshot.Name, snapshot.Description, snapshot.URL, snapshot.Version,
		snapshot.PublicKey, "pending", false, nil, snapshot.VerificationURL,
		[]byte(`["tools"]`), 0.4, nil, uuid.New(), now, now,
		"manual", 0, 0.0, nil,
		"", "", nil, nil,
		nil, "", "",
		"", "",
	))
	mock.ExpectCommit()

	outcome, err := repo.UpdateWithdrawingVerification(t.Context(), snapshot)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())

	assert.False(t, outcome.EndpointChanged())
	assert.False(t, outcome.VerificationWithdrawn)
	assert.Equal(t, domain.MCPServerStatusPending, outcome.Server.Status, "the row as stored, not the caller's copy")
	assert.False(t, outcome.Server.IsVerified)
	assert.Equal(t, 0.4, outcome.Server.TrustScore)

	require.Len(t, statements, 3, "no statement on mcp_attestations when the endpoint did not change")
	write := statements[1]
	require.True(t, strings.HasPrefix(strings.TrimSpace(write), "UPDATE mcp_servers"))
	set := regexp.MustCompile(`(?s)\bSET\b(.*)\bWHERE id = \$9`).FindStringSubmatch(write)
	require.Len(t, set, 2)
	assert.NotContains(t, set[1], "trust_score")
	assert.NotContains(t, set[1], "last_verified_at")
	for _, column := range []string{"name", "description", "url", "version", "public_key", "verification_url", "capabilities", "updated_at", "package_ecosystem", "package_name"} {
		assert.Regexp(t, `(?m)^\s*`+column+` = \$\d`, set[1], "the column the update writes: %s", column)
	}
}
