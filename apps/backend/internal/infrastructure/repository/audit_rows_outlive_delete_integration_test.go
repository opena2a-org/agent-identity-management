//go:build integration

package repository

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Audit log rows and verification event rows stay when their user or their
// organization is deleted, held against PostgreSQL with every migration applied.
// Before migration 154 the five foreign keys of the two tables had ON DELETE
// CASCADE and the rows went with the delete. They now stay, with the reference
// set to NULL, and the columns that can hold text about the user or the
// organization are cleared in the transaction of the delete.
//
//	TEST_DATABASE_URL=postgres://... go test -tags=integration \
//	  -run TestAuditRowsOutlive ./internal/infrastructure/repository/...

// auditRowsOutliveWhen is the time the seeded rows carry, so a test can tell
// that a delete left it alone.
var auditRowsOutliveWhen = time.Date(2026, 3, 14, 9, 26, 53, 0, time.UTC)

// auditRowsOutliveSeedAudit writes an audit row of user about agent, with the
// given words in every column that takes free text. The row is deleted when
// the test ends.
func auditRowsOutliveSeedAudit(t *testing.T, db *sql.DB, ctx context.Context, orgID uuid.UUID, userID *uuid.UUID, agentID uuid.UUID, words string) uuid.UUID {
	t.Helper()

	id := uuid.New()
	_, err := db.ExecContext(ctx, `
		INSERT INTO audit_logs (id, organization_id, user_id, agent_id, action, resource_type,
		                        resource_id, ip_address, user_agent, metadata, "timestamp")
		VALUES ($1, $2, $3, $4, 'update', 'agent', $4, '203.0.113.7', $5::text,
		        jsonb_build_object('email', $5::text, 'note', jsonb_build_object('by', $5::text)), $6)`,
		id, orgID, userID, agentID, words, auditRowsOutliveWhen)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = db.ExecContext(ctx, `DELETE FROM audit_logs WHERE id = $1`, id) })
	return id
}

// auditRowsOutliveSeedVerification writes a verification event of agent that
// the given initiator started, with the given words in every column that takes
// free text, resource_type and resource_id among them: resource_type holds the
// resource an agent's request names, as much of the words as its 100
// characters take. The row is deleted when the test ends.
func auditRowsOutliveSeedVerification(t *testing.T, db *sql.DB, ctx context.Context, orgID, agentID uuid.UUID, agentName, initiatorType string, initiatorID uuid.UUID, words string) uuid.UUID {
	t.Helper()

	id := uuid.New()
	_, err := db.ExecContext(ctx, `
		INSERT INTO verification_events (
			id, organization_id, agent_id, agent_name, protocol, verification_type, status, result,
			error_code, error_reason, initiator_type, initiator_id, initiator_name, initiator_ip,
			action, resource_type, resource_id, location, started_at, completed_at, created_at,
			details, metadata, reason, execution_error, source)
		VALUES ($1, $2, $3, $4, 'MCP', 'identity', 'failed', 'denied',
		        'E_DENIED', $7::text, $5, $6, $7::text, '203.0.113.7',
		        'read_database', left($7::text, 100), $7::text, $7::text, $8, $8, $8,
		        $7::text, jsonb_build_object('email', $7::text), $7::text, $7::text, 'service')`,
		id, orgID, agentID, agentName, initiatorType, initiatorID, words, auditRowsOutliveWhen)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = db.ExecContext(ctx, `DELETE FROM verification_events WHERE id = $1`, id) })
	return id
}

// auditRowsOutliveRow returns the whole row of table with the id as JSON text,
// every column in it, and whether the row exists.
func auditRowsOutliveRow(t *testing.T, db *sql.DB, ctx context.Context, table string, id uuid.UUID) (string, bool) {
	t.Helper()

	var row string
	err := db.QueryRowContext(ctx, `SELECT to_jsonb(r)::text FROM `+table+` r WHERE r.id = $1`, id).Scan(&row)
	if err == sql.ErrNoRows {
		return "", false
	}
	require.NoError(t, err)
	return row, true
}

// auditRowsOutliveAssertNames fails for each of the words the row still holds,
// compared without case.
func auditRowsOutliveAssertNames(t *testing.T, what, row string, words map[string]string) {
	t.Helper()

	lower := strings.ToLower(row)
	for name, word := range words {
		assert.NotContains(t, lower, strings.ToLower(word), "%s must not hold %s", what, name)
	}
}

// Deleting a user keeps the user's audit rows and the verification events the
// user started. Each loses its reference to the user and every column that held
// the user's name, email or address, and keeps what happened, when, and the
// agent and the organization, which still exist. The rows of another user are
// left as they were, and the organization's lists still read the kept rows.
func TestAuditRowsOutliveAUserDelete(t *testing.T) {
	db := userDeleteTestDB(t)
	ctx := context.Background()

	f := seedTenant(t, db, ctx, "rows-outlive-user")
	name := "Outlive Person " + uuid.NewString()[:8]
	email := userDeleteUniqueEmail("outlive")
	deleted := userDeleteSeedNamedUser(t, db, ctx, f.orgID, email, name)
	words := name + " <" + email + ">"
	agentName := "rows-outlive-agent"

	audit := auditRowsOutliveSeedAudit(t, db, ctx, f.orgID, &deleted, f.agentID, words)
	event := auditRowsOutliveSeedVerification(t, db, ctx, f.orgID, f.agentID, agentName, "user", deleted, words)
	keptAudit := auditRowsOutliveSeedAudit(t, db, ctx, f.orgID, &f.userID, f.agentID, "colleague words")
	keptEvent := auditRowsOutliveSeedVerification(t, db, ctx, f.orgID, f.agentID, agentName, "user", f.userID, "colleague words")
	keptAuditBefore, _ := auditRowsOutliveRow(t, db, ctx, "audit_logs", keptAudit)
	keptEventBefore, _ := auditRowsOutliveRow(t, db, ctx, "verification_events", keptEvent)

	require.NoError(t, NewUserRepository(db).Delete(deleted))

	gone := map[string]string{"the user's name": name, "the user's email": email, "the user's id": deleted.String(), "the user's address": "203.0.113.7"}

	row, ok := auditRowsOutliveRow(t, db, ctx, "audit_logs", audit)
	require.True(t, ok, "the user's audit row must stay when the user is deleted")
	auditRowsOutliveAssertNames(t, "the audit row", row, gone)
	var userID, orgID, agentID uuid.NullUUID
	var action, resourceType string
	var resourceID uuid.UUID
	var ip, userAgent, metadata sql.NullString
	var when time.Time
	require.NoError(t, db.QueryRowContext(ctx, `
		SELECT user_id, organization_id, agent_id, action, resource_type, resource_id,
		       ip_address, user_agent, metadata::text, "timestamp"
		FROM audit_logs WHERE id = $1`, audit).
		Scan(&userID, &orgID, &agentID, &action, &resourceType, &resourceID, &ip, &userAgent, &metadata, &when))
	assert.False(t, userID.Valid, "audit_logs.user_id must be NULL")
	assert.False(t, ip.Valid, "audit_logs.ip_address must be NULL")
	assert.False(t, userAgent.Valid, "audit_logs.user_agent must be NULL")
	assert.False(t, metadata.Valid, "audit_logs.metadata must be NULL")
	assert.Equal(t, f.orgID, orgID.UUID, "the organization still exists and stays on the row")
	assert.Equal(t, f.agentID, agentID.UUID, "the agent still exists and stays on the row")
	assert.Equal(t, "update agent "+f.agentID.String(), action+" "+resourceType+" "+resourceID.String())
	assert.True(t, auditRowsOutliveWhen.Equal(when), "the row keeps its time")

	row, ok = auditRowsOutliveRow(t, db, ctx, "verification_events", event)
	require.True(t, ok, "the verification event the user started must stay when the user is deleted")
	auditRowsOutliveAssertNames(t, "the verification event", row, gone)
	var initiatorID uuid.NullUUID
	var initiatorType, status, result, errorCode, eventAction, eventAgent string
	var cleared int
	require.NoError(t, db.QueryRowContext(ctx, `
		SELECT initiator_id, initiator_type, organization_id, agent_id, agent_name, status, result,
		       error_code, action, started_at,
		       num_nonnulls(initiator_name, initiator_ip, resource_type, resource_id, location, details, metadata,
		                    error_reason, reason, execution_error)
		FROM verification_events WHERE id = $1`, event).
		Scan(&initiatorID, &initiatorType, &orgID, &agentID, &eventAgent, &status, &result, &errorCode, &eventAction, &when, &cleared))
	assert.False(t, initiatorID.Valid, "verification_events.initiator_id must be NULL")
	assert.Zero(t, cleared, "the text columns of the verification event must be NULL")
	assert.Equal(t, "user", initiatorType)
	assert.Equal(t, f.orgID, orgID.UUID, "the organization still exists and stays on the event")
	assert.Equal(t, f.agentID, agentID.UUID, "the agent still exists and stays on the event")
	assert.Equal(t, agentName, eventAgent, "the agent's name stays while its organization exists")
	assert.Equal(t, "failed denied E_DENIED read_database", status+" "+result+" "+errorCode+" "+eventAction)
	assert.True(t, auditRowsOutliveWhen.Equal(when), "the event keeps its time")

	keptAuditAfter, _ := auditRowsOutliveRow(t, db, ctx, "audit_logs", keptAudit)
	assert.Equal(t, keptAuditBefore, keptAuditAfter, "another user's audit row is left as it was")
	keptEventAfter, _ := auditRowsOutliveRow(t, db, ctx, "verification_events", keptEvent)
	assert.Equal(t, keptEventBefore, keptEventAfter, "another user's verification event is left as it was")

	logs, err := NewAuditLogRepository(db).GetByOrganization(f.orgID, 50, 0)
	require.NoError(t, err, "the organization's audit list reads the kept row")
	listed := false
	for _, l := range logs {
		if l.ID == audit {
			listed = true
			assert.Nil(t, l.UserID)
			assert.Empty(t, l.UserName)
		}
	}
	assert.True(t, listed, "the organization's audit list holds the kept row")
	events, _, err := NewVerificationEventRepository(db).GetByOrganization(f.orgID, 50, 0)
	require.NoError(t, err, "the organization's verification list reads the kept event")
	listed = false
	for _, e := range events {
		if e.ID == event {
			listed = true
			assert.Nil(t, e.InitiatorID)
			assert.Nil(t, e.InitiatorName)
		}
	}
	assert.True(t, listed, "the organization's verification list holds the kept event")
}

// Deleting an organization keeps its audit rows and verification events: those
// of its users, and those no user wrote. Each loses its references to the
// organization, the user and the agent, which are deleted with the
// organization, and every column that held text, and keeps what happened and
// when. The readers by id no longer return them.
func TestAuditRowsOutliveAnOrganizationDelete(t *testing.T) {
	db := userDeleteTestDB(t)
	ctx := context.Background()

	f := seedTenant(t, db, ctx, "rows-outlive-org")
	var userName, userEmail, orgName, orgDomain, agentName string
	require.NoError(t, db.QueryRowContext(ctx, `
		SELECT u.name, u.email, o.name, o.domain, a.name
		FROM users u, organizations o, agents a
		WHERE u.id = $1 AND o.id = $2 AND a.id = $3`, f.userID, f.orgID, f.agentID).
		Scan(&userName, &userEmail, &orgName, &orgDomain, &agentName))
	words := userName + " <" + userEmail + "> of " + orgName + " at " + orgDomain

	audits := []uuid.UUID{
		auditRowsOutliveSeedAudit(t, db, ctx, f.orgID, &f.userID, f.agentID, words),
		auditRowsOutliveSeedAudit(t, db, ctx, f.orgID, nil, f.agentID, words),
	}
	events := []uuid.UUID{
		auditRowsOutliveSeedVerification(t, db, ctx, f.orgID, f.agentID, agentName, "user", f.userID, words),
		auditRowsOutliveSeedVerification(t, db, ctx, f.orgID, f.agentID, agentName, "agent", f.agentID, words),
	}

	require.NoError(t, NewOrganizationRepository(db).Delete(f.orgID))

	gone := map[string]string{
		"the user's name": userName, "the user's email": userEmail, "the user's id": f.userID.String(),
		"the organization's name": orgName, "the organization's domain": orgDomain,
		"the organization's id": f.orgID.String(), "the agent's name": agentName,
		"an address": "203.0.113.7",
	}

	for _, id := range audits {
		row, ok := auditRowsOutliveRow(t, db, ctx, "audit_logs", id)
		require.True(t, ok, "an audit row must stay when its organization is deleted")
		auditRowsOutliveAssertNames(t, "the audit row", row, gone)
		var references, text int
		var action, resourceType string
		var when time.Time
		require.NoError(t, db.QueryRowContext(ctx, `
			SELECT num_nonnulls(organization_id, user_id, agent_id),
			       num_nonnulls(ip_address, user_agent, metadata),
			       action, resource_type, "timestamp"
			FROM audit_logs WHERE id = $1`, id).Scan(&references, &text, &action, &resourceType, &when))
		assert.Zero(t, references, "organization_id, user_id and agent_id must be NULL")
		assert.Zero(t, text, "ip_address, user_agent and metadata must be NULL")
		assert.Equal(t, "update agent", action+" "+resourceType)
		assert.True(t, auditRowsOutliveWhen.Equal(when), "the row keeps its time")

		got, err := NewAuditLogRepository(db).GetByID(id)
		require.NoError(t, err)
		assert.Nil(t, got, "a row with no organization is not returned by id")
	}

	for _, id := range events {
		row, ok := auditRowsOutliveRow(t, db, ctx, "verification_events", id)
		require.True(t, ok, "a verification event must stay when its organization is deleted")
		auditRowsOutliveAssertNames(t, "the verification event", row, gone)
		var references, text int
		var status, result, errorCode, action string
		var when time.Time
		require.NoError(t, db.QueryRowContext(ctx, `
			SELECT num_nonnulls(organization_id, agent_id, mcp_server_id, initiator_id),
			       num_nonnulls(agent_name, mcp_server_name, initiator_name, initiator_ip, location,
			                    resource_type, resource_id, details, metadata, error_reason, reason, execution_error),
			       status, result, error_code, action, started_at
			FROM verification_events WHERE id = $1`, id).Scan(&references, &text, &status, &result, &errorCode, &action, &when))
		assert.Zero(t, references, "organization_id, agent_id, mcp_server_id and initiator_id must be NULL")
		assert.Zero(t, text, "the text columns of the verification event must be NULL")
		assert.Equal(t, "failed denied E_DENIED read_database", status+" "+result+" "+errorCode+" "+action)
		assert.True(t, auditRowsOutliveWhen.Equal(when), "the event keeps its time")

		_, err := NewVerificationEventRepository(db).GetByID(id)
		assert.ErrorIs(t, err, sql.ErrNoRows, "an event with no organization is not returned by id")
	}
}

// The five foreign keys of audit_logs and verification_events keep their rows:
// each has ON DELETE SET NULL, and none of the two tables' foreign keys
// cascades.
func TestAuditRowsOutliveEveryForeignKeyOfTheTwoTablesKeepsTheRow(t *testing.T) {
	db := userDeleteTestDB(t)
	ctx := context.Background()

	rows, err := db.QueryContext(ctx, `
		SELECT c.conrelid::regclass::text || '.' || a.attname::text, c.confdeltype::text
		FROM pg_constraint c
		JOIN pg_attribute a
		  ON a.attrelid = c.conrelid
		 AND a.attnum = ANY (c.conkey)
		WHERE c.contype = 'f'
		  AND c.conrelid IN ('audit_logs'::regclass, 'verification_events'::regclass)
		ORDER BY 1`)
	require.NoError(t, err)
	defer rows.Close()

	rules := map[string]string{}
	for rows.Next() {
		var ref, rule string
		require.NoError(t, rows.Scan(&ref, &rule))
		rules[ref] = userDeleteRuleName(rule)
	}
	require.NoError(t, rows.Err())

	assert.Equal(t, map[string]string{
		"audit_logs.organization_id":          "SET NULL",
		"audit_logs.user_id":                  "SET NULL",
		"audit_logs.agent_id":                 "SET NULL",
		"verification_events.organization_id": "SET NULL",
		"verification_events.agent_id":        "SET NULL",
		"verification_events.mcp_server_id":   "SET NULL",
	}, rules)
}

// Deleting an agent keeps its verification events, with no agent id and with
// the agent's name, and the organization's verification list still reads them.
func TestAuditRowsOutliveAnAgentDelete(t *testing.T) {
	db := userDeleteTestDB(t)
	ctx := context.Background()

	f := seedTenant(t, db, ctx, "rows-outlive-agent")
	event := auditRowsOutliveSeedVerification(t, db, ctx, f.orgID, f.agentID, "rows-outlive-agent", "agent", f.agentID, "agent words")

	_, err := db.ExecContext(ctx, `DELETE FROM agents WHERE id = $1`, f.agentID)
	require.NoError(t, err)

	var agentID, orgID uuid.NullUUID
	var agentName, details sql.NullString
	require.NoError(t, db.QueryRowContext(ctx,
		`SELECT agent_id, organization_id, agent_name, details FROM verification_events WHERE id = $1`, event).
		Scan(&agentID, &orgID, &agentName, &details), "the agent's verification event must stay when the agent is deleted")
	assert.False(t, agentID.Valid, "verification_events.agent_id must be NULL")
	assert.Equal(t, f.orgID, orgID.UUID)
	assert.Equal(t, "rows-outlive-agent", agentName.String)
	assert.Equal(t, "agent words", details.String, "an agent's delete clears no text")

	events, _, err := NewVerificationEventRepository(db).GetByOrganization(f.orgID, 50, 0)
	require.NoError(t, err)
	listed := false
	for _, e := range events {
		if e.ID == event {
			listed = true
			assert.Nil(t, e.AgentID)
		}
	}
	assert.True(t, listed, "the organization's verification list holds the kept event")
}

// auditRowsOutliveDecide records a user's decision on a verification event the
// way the approve and deny handlers do, through UpdateResult: the user's name,
// id and typed reason go into the event's metadata, and a denial's reason into
// error_reason too.
func auditRowsOutliveDecide(t *testing.T, db *sql.DB, event, userID uuid.UUID, userName, reason string, approve bool) {
	t.Helper()

	repo := NewVerificationEventRepository(db)
	if approve {
		require.NoError(t, repo.UpdateResult(event, domain.VerificationResultVerified, nil, map[string]interface{}{
			"approvedBy": userName, "approvedById": userID.String(),
			"approvedAt": auditRowsOutliveWhen.Format(time.RFC3339), "approvalReason": reason, "manualApproval": true,
		}))
		return
	}
	require.NoError(t, repo.UpdateResult(event, domain.VerificationResultDenied, &reason, map[string]interface{}{
		"deniedBy": userName, "deniedById": userID.String(),
		"deniedAt": auditRowsOutliveWhen.Format(time.RFC3339), "denialReason": reason, "manualDenial": true,
	}))
}

// Deleting a user also clears the verification events the user approved or
// denied but did not start. An agent started them, so initiator_id is the
// agent; the user's id, name and typed reason are in metadata and, for a
// denial, in error_reason. The events stay with their result, their time and
// their agent, and hold nothing of the user. The events a colleague decided
// are left as they were.
func TestAuditRowsOutliveAUserDeleteClearsTheEventsTheUserDecided(t *testing.T) {
	db := userDeleteTestDB(t)
	ctx := context.Background()

	f := seedTenant(t, db, ctx, "rows-outlive-decided")
	// The name has quotes in it, which metadata holds with a backslash before each.
	surname := "Person " + uuid.NewString()[:8]
	name := `Deciding "Dee" ` + surname
	email := userDeleteUniqueEmail("decided")
	deleted := userDeleteSeedNamedUser(t, db, ctx, f.orgID, email, name)
	agentName := "rows-outlive-agent"
	approveReason := "approved after a call, " + uuid.NewString()[:8]
	denyReason := "denied, out of hours, " + uuid.NewString()[:8]

	approved := auditRowsOutliveSeedVerification(t, db, ctx, f.orgID, f.agentID, agentName, "agent", f.agentID, "agent words")
	denied := auditRowsOutliveSeedVerification(t, db, ctx, f.orgID, f.agentID, agentName, "agent", f.agentID, "agent words")
	auditRowsOutliveDecide(t, db, approved, deleted, name, approveReason, true)
	auditRowsOutliveDecide(t, db, denied, deleted, name, denyReason, false)

	kept := auditRowsOutliveSeedVerification(t, db, ctx, f.orgID, f.agentID, agentName, "agent", f.agentID, "agent words")
	auditRowsOutliveDecide(t, db, kept, f.userID, "A Colleague", "colleague reason", false)
	keptBefore, _ := auditRowsOutliveRow(t, db, ctx, "verification_events", kept)
	require.Contains(t, keptBefore, "colleague reason")

	require.NoError(t, NewUserRepository(db).Delete(deleted))

	gone := map[string]string{
		"the user's name": name, "the user's surname": surname, "the user's email": email, "the user's id": deleted.String(),
		"the approval reason the user typed": approveReason, "the denial reason the user typed": denyReason,
	}
	for id, want := range map[uuid.UUID]string{approved: "success verified", denied: "failed denied"} {
		row, ok := auditRowsOutliveRow(t, db, ctx, "verification_events", id)
		require.True(t, ok, "an event the user decided must stay when the user is deleted")
		auditRowsOutliveAssertNames(t, "the decided event", row, gone)

		var orgID, agentID, initiatorID uuid.NullUUID
		var initiatorType, eventAgent, status, result string
		var text int
		var when time.Time
		require.NoError(t, db.QueryRowContext(ctx, `
			SELECT organization_id, agent_id, initiator_id, initiator_type, agent_name, status, result, started_at,
			       num_nonnulls(initiator_ip, resource_type, resource_id, location, details, metadata, error_reason, reason, execution_error)
			FROM verification_events WHERE id = $1`, id).
			Scan(&orgID, &agentID, &initiatorID, &initiatorType, &eventAgent, &status, &result, &when, &text))
		assert.Zero(t, text, "the text columns of the decided event must be NULL")
		assert.Equal(t, want, status+" "+result, "the event keeps the decision")
		assert.Equal(t, f.orgID, orgID.UUID, "the organization still exists and stays on the event")
		assert.Equal(t, f.agentID, agentID.UUID, "the agent still exists and stays on the event")
		assert.Equal(t, "agent", initiatorType)
		assert.Equal(t, f.agentID, initiatorID.UUID, "the agent that started the event still exists and stays on it")
		assert.Equal(t, agentName, eventAgent)
		assert.True(t, auditRowsOutliveWhen.Equal(when), "the event keeps its time")
	}

	keptAfter, _ := auditRowsOutliveRow(t, db, ctx, "verification_events", kept)
	assert.Equal(t, keptBefore, keptAfter, "an event a colleague decided is left as it was")
}

// Deleting a user also clears the audit rows that someone else wrote and that
// hold the user: a row of an administrator or of no user whose metadata holds
// the user's id, alone or with the name beside it, or the user's email. user_id
// of such a row was never the deleted user, so the foreign key does not reach
// it. The rows stay with their action, resource, time and the administrator. A
// row that holds the email and not the id loses the metadata the email stands
// in, and keeps the administrator's address and user agent. A row that holds
// the name alone is left as it was. An administrator's row about the user
// loses user_email through migration 137's trigger and keeps the rest; a row
// that says nothing of the user is left as it was, and so are the rows of
// another organization.
func TestAuditRowsOutliveAUserDeleteClearsTheRowsOthersWroteAboutTheUser(t *testing.T) {
	db := userDeleteTestDB(t)
	ctx := context.Background()

	f := seedTenant(t, db, ctx, "rows-outlive-about")
	other := seedTenant(t, db, ctx, "rows-outlive-about-other")
	name := "Subject Person " + uuid.NewString()[:8]
	email := userDeleteUniqueEmail("about")
	deleted := userDeleteSeedNamedUser(t, db, ctx, f.orgID, email, name)

	seed := func(orgID uuid.UUID, userID *uuid.UUID, resourceType string, resourceID uuid.UUID, metadata string) uuid.UUID {
		id := uuid.New()
		_, err := db.ExecContext(ctx, `
			INSERT INTO audit_logs (id, organization_id, user_id, action, resource_type, resource_id,
			                        ip_address, user_agent, metadata, "timestamp")
			VALUES ($1, $2, $3, 'update', $4, $5, '198.51.100.9', 'browser', $6::jsonb, $7)`,
			id, orgID, userID, resourceType, resourceID, metadata, auditRowsOutliveWhen)
		require.NoError(t, err)
		t.Cleanup(func() { _, _ = db.ExecContext(ctx, `DELETE FROM audit_logs WHERE id = $1`, id) })
		return id
	}

	about := map[string]uuid.UUID{
		"the administrator's row that holds the user's email": seed(f.orgID, &f.userID, "agent", f.agentID,
			`{"action": "transfer", "note": "asked for by `+strings.ToUpper(email)+`"}`),
		"the row with no user that holds the user's id": seed(f.orgID, nil, "verification", f.agentID,
			`{"decision": {"deniedById": "`+deleted.String()+`"}}`),
		"the row with no user that holds the user's id and name": seed(f.orgID, nil, "verification", f.agentID,
			`{"decision": {"deniedBy": "`+name+`", "deniedById": "`+deleted.String()+`"}}`),
	}
	approval := seed(f.orgID, &f.userID, "user", deleted,
		`{"action": "approve_user", "user_email": "`+email+`", "user_name": "`+name+`"}`)
	untouched := map[string]uuid.UUID{
		"a row that holds the user's name alone": seed(f.orgID, nil, "verification", f.agentID,
			`{"decision": {"deniedBy": "`+name+`"}}`),
		"a row that says nothing of the user": seed(f.orgID, &f.userID, "agent", f.agentID, `{"action": "rename"}`),
		"a row of another organization":       seed(other.orgID, &other.userID, "agent", other.agentID, `{"action": "rename"}`),
		"the administrator's row about the user that copies nothing of the user": seed(f.orgID, &f.userID, "user", deleted,
			`{"action": "change_role", "old_role": "member", "new_role": "viewer"}`),
	}
	before := map[string]string{}
	for what, id := range untouched {
		before[what], _ = auditRowsOutliveRow(t, db, ctx, "audit_logs", id)
	}

	require.NoError(t, NewUserRepository(db).Delete(deleted))

	for what, id := range about {
		row, ok := auditRowsOutliveRow(t, db, ctx, "audit_logs", id)
		require.True(t, ok, "%s must stay when the user is deleted", what)
		auditRowsOutliveAssertNames(t, what, row, map[string]string{"the user's name": name, "the user's email": email})

		var orgID uuid.NullUUID
		var action, writerText string
		var held bool
		var when time.Time
		require.NoError(t, db.QueryRowContext(ctx, `
			SELECT organization_id, action, "timestamp", metadata IS NOT NULL, concat_ws(' ', ip_address, user_agent)
			FROM audit_logs WHERE id = $1`, id).Scan(&orgID, &action, &when, &held, &writerText))
		assert.False(t, held, "metadata of %s must be NULL", what)
		if what == "the administrator's row that holds the user's email" {
			assert.Equal(t, "198.51.100.9 browser", writerText, "%s keeps the administrator's address and user agent", what)
		} else {
			assert.Empty(t, writerText, "ip_address and user_agent of %s must be NULL", what)
		}
		assert.Equal(t, f.orgID, orgID.UUID, "%s keeps its organization", what)
		assert.Equal(t, "update", action)
		assert.True(t, auditRowsOutliveWhen.Equal(when), "%s keeps its time", what)
	}
	var writer uuid.NullUUID
	require.NoError(t, db.QueryRowContext(ctx, `SELECT user_id FROM audit_logs WHERE id = $1`,
		about["the administrator's row that holds the user's email"]).Scan(&writer))
	assert.Equal(t, f.userID, writer.UUID, "the administrator still exists and stays on the row")

	row, ok := auditRowsOutliveRow(t, db, ctx, "audit_logs", approval)
	require.True(t, ok, "the administrator's approval of the user must stay when the user is deleted")
	auditRowsOutliveAssertNames(t, "the administrator's approval of the user", row,
		map[string]string{"the user's name": name, "the user's email": email})
	var approvalMetadata string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT metadata::text FROM audit_logs WHERE id = $1`, approval).Scan(&approvalMetadata))
	assert.JSONEq(t, `{"action": "approve_user"}`, approvalMetadata, "the approval keeps the rest of its metadata")

	for what, id := range untouched {
		after, _ := auditRowsOutliveRow(t, db, ctx, "audit_logs", id)
		assert.Equal(t, before[what], after, "%s is left as it was", what)
	}
}

// auditRowsOutliveAgentEvent writes, through Create, the verification event the
// verification route records for an agent's request that names capability and
// resource: the resource goes into resource_type and into metadata as the agent
// wrote it. The row is deleted when the test ends.
func auditRowsOutliveAgentEvent(t *testing.T, db *sql.DB, ctx context.Context, f tenantFixture, capability, resource string, requestContext map[string]interface{}) uuid.UUID {
	t.Helper()

	agentName := "rows-outlive-agent"
	result := domain.VerificationResultVerified
	event := &domain.VerificationEvent{
		OrganizationID: f.orgID, AgentID: &f.agentID, AgentName: &agentName,
		Protocol: domain.VerificationProtocolA2A, VerificationType: domain.VerificationTypeCapability,
		Status: domain.VerificationEventStatusSuccess, Result: &result,
		InitiatorType: domain.InitiatorTypeAgent, InitiatorID: &f.agentID, InitiatorName: &agentName,
		Action: &capability, ResourceType: &resource,
		StartedAt: auditRowsOutliveWhen, CompletedAt: &auditRowsOutliveWhen,
		Metadata: map[string]interface{}{"actionType": capability, "resource": resource, "context": requestContext},
		Source:   domain.VerificationEventSourceService,
	}
	require.NoError(t, NewVerificationEventRepository(db).Create(event))
	t.Cleanup(func() { _, _ = db.ExecContext(ctx, `DELETE FROM verification_events WHERE id = $1`, event.ID) })
	return event.ID
}

// auditRowsOutliveAuditRow writes an audit row through Create, as the audit
// service does. The row is deleted when the test ends.
func auditRowsOutliveAuditRow(t *testing.T, db *sql.DB, ctx context.Context, row domain.AuditLog) uuid.UUID {
	t.Helper()

	row.IPAddress, row.Timestamp = "198.51.100.9", auditRowsOutliveWhen
	if row.UserAgent == "" {
		row.UserAgent = "browser"
	}
	require.NoError(t, NewAuditLogRepository(db).Create(&row))
	t.Cleanup(func() { _, _ = db.ExecContext(ctx, `DELETE FROM audit_logs WHERE id = $1`, row.ID) })
	return row.ID
}

// auditRowsOutliveUntouched deletes the user and fails for each row, given as
// table and id under what it is, that is not as it was before the delete.
func auditRowsOutliveUntouched(t *testing.T, db *sql.DB, ctx context.Context, deleted uuid.UUID, table map[string]string, rows map[string]uuid.UUID) {
	t.Helper()

	before := map[string]string{}
	for what, id := range rows {
		row, ok := auditRowsOutliveRow(t, db, ctx, table[what], id)
		require.True(t, ok)
		before[what] = row
	}
	require.NoError(t, NewUserRepository(db).Delete(deleted))
	for what, id := range rows {
		after, _ := auditRowsOutliveRow(t, db, ctx, table[what], id)
		assert.Equal(t, before[what], after, "%s is left as it was", what)
	}
}

// Deleting a user clears the user's email address from the columns an agent's
// request fills: the resource it names, which verification_events.resource_type
// and metadata hold, and the capability, which is the action. The agent started
// these events and they hold no id of the user. Only the columns the address
// stands in are cleared, whatever stands around the address.
func TestAuditRowsOutliveAUserDeleteClearsTheAddressFromWhatAnAgentNamed(t *testing.T) {
	db := userDeleteTestDB(t)
	ctx := context.Background()

	f := seedTenant(t, db, ctx, "rows-outlive-resource")
	tag := uuid.NewString()[:8]
	name := "Resource Person " + tag
	email := "res+" + tag + "@example.com"
	deleted := userDeleteSeedNamedUser(t, db, ctx, f.orgID, email, name)
	encoded := "res%2B" + tag + "%40example.com"

	named := map[string]uuid.UUID{}
	for what, resource := range map[string]string{
		"the address alone":              email,
		"the address in upper case":      strings.ToUpper(email),
		"a path":                         "crm/contacts/" + email + "/notes",
		"a query":                        "https://crm.example/find?email=" + email + "&page=2",
		"a query with the URL's escapes": "https://crm.example/find?q=to%3A" + encoded,
		"a quoted address":               "SELECT * FROM users WHERE email='" + email + "'",
		"an address in brackets":         name + " <" + email + ">",
		"an address that ends a line":    "mail to\n" + email + ".",
	} {
		named[what] = auditRowsOutliveAgentEvent(t, db, ctx, f, "crm:read", resource, nil)
	}

	inContext := auditRowsOutliveAgentEvent(t, db, ctx, f, "crm:read", "contacts", map[string]interface{}{"to": email})
	inAction := auditRowsOutliveAgentEvent(t, db, ctx, f, "mail:"+email, "outbox", nil)
	auditAction := auditRowsOutliveAuditRow(t, db, ctx, domain.AuditLog{
		OrganizationID: f.orgID, UserID: &f.userID, AgentID: &f.agentID, Action: domain.AuditAction("mail:" + email),
		ResourceType: "agent_action", ResourceID: f.agentID, Metadata: map[string]interface{}{"resource": "outbox"},
	})

	require.NoError(t, NewUserRepository(db).Delete(deleted))

	for what, id := range named {
		row, ok := auditRowsOutliveRow(t, db, ctx, "verification_events", id)
		require.True(t, ok, "%s: the event must stay", what)
		auditRowsOutliveAssertNames(t, what, row, map[string]string{"the user's email": email, "the user's name": name, "the escaped email": encoded})
		var cleared int
		var rest string
		require.NoError(t, db.QueryRowContext(ctx, `
			SELECT num_nonnulls(resource_type, metadata), concat_ws(' ', action, agent_name, initiator_name, initiator_id)
			FROM verification_events WHERE id = $1`, id).Scan(&cleared, &rest))
		assert.Zero(t, cleared, "%s: resource_type and metadata must be NULL", what)
		assert.Equal(t, "crm:read rows-outlive-agent rows-outlive-agent "+f.agentID.String(), rest, "%s: the rest stays", what)
	}

	var resource, action, kept sql.NullString
	require.NoError(t, db.QueryRowContext(ctx, `SELECT resource_type, action, metadata::text FROM verification_events WHERE id = $1`, inContext).Scan(&resource, &action, &kept))
	assert.Equal(t, "contacts crm:read", resource.String+" "+action.String, "the columns the address does not stand in stay")
	assert.False(t, kept.Valid, "the metadata the address stands in must be NULL")

	require.NoError(t, db.QueryRowContext(ctx, `SELECT resource_type, action FROM verification_events WHERE id = $1`, inAction).Scan(&resource, &action))
	assert.Equal(t, "outbox", resource.String)
	assert.False(t, action.Valid, "an action the address stands in must be NULL")

	require.NoError(t, db.QueryRowContext(ctx, `
		SELECT action, metadata ->> 'resource', concat_ws(' ', ip_address, user_agent, user_id) FROM audit_logs WHERE id = $1`, auditAction).Scan(&action, &resource, &kept))
	assert.Equal(t, "removed", action.String, "audit_logs.action takes no NULL and names nothing")
	assert.Equal(t, "outbox", resource.String)
	assert.Equal(t, "198.51.100.9 browser "+f.userID.String(), kept.String)
}

// Deleting a user leaves the rows of a person whose longer address ends with,
// or begins with, the deleted user's: the sign-in rows and the events with
// their address in them are as they were.
func TestAuditRowsOutliveAUserDeleteKeepsTheRowsOfALongerAddress(t *testing.T) {
	db := userDeleteTestDB(t)
	ctx := context.Background()

	f := seedTenant(t, db, ctx, "rows-outlive-longer")
	email := "ann" + uuid.NewString()[:8] + "@example.com"
	deleted := userDeleteSeedNamedUser(t, db, ctx, f.orgID, email, "Longer Person "+uuid.NewString()[:8])

	table, rows := map[string]string{}, map[string]uuid.UUID{}
	for _, longer := range []string{
		"jo" + email, "jo." + email, "jo-" + email, "jo_" + email, "jo+" + email, "o'" + email, email + ".au", email + "-pany.example",
	} {
		colleague := userDeleteSeedNamedUser(t, db, ctx, f.orgID, longer, "Colleague")
		what := "the sign-in row of " + longer
		table[what], rows[what] = "audit_logs", auditRowsOutliveAuditRow(t, db, ctx, domain.AuditLog{
			OrganizationID: f.orgID, UserID: &colleague, Action: domain.AuditActionLogin,
			ResourceType: "user", ResourceID: colleague, Metadata: map[string]interface{}{"email": longer, "auth_method": "local"},
		})
		what = "the event with the resource " + longer
		table[what], rows[what] = "verification_events", auditRowsOutliveAgentEvent(t, db, ctx, f, "crm:read", "crm/"+longer, nil)
	}

	auditRowsOutliveUntouched(t, db, ctx, deleted, table, rows)
}

// Deleting a user leaves the rows of a second person with the same name, and
// the rows where the name is another recorded value: a name alone does not make
// a row the deleted user's.
func TestAuditRowsOutliveAUserDeleteKeepsTheRowsOfANamesake(t *testing.T) {
	db := userDeleteTestDB(t)
	ctx := context.Background()

	f := seedTenant(t, db, ctx, "rows-outlive-namesake")
	name := "Same Person " + uuid.NewString()[:8]
	deleted := userDeleteSeedNamedUser(t, db, ctx, f.orgID, userDeleteUniqueEmail("first"), name)
	email := userDeleteUniqueEmail("second")
	namesake := userDeleteSeedNamedUser(t, db, ctx, f.orgID, email, name)

	decided := auditRowsOutliveAgentEvent(t, db, ctx, f, "crm:read", "contacts", nil)
	auditRowsOutliveDecide(t, db, decided, namesake, name, "out of hours", false)

	auditRowsOutliveUntouched(t, db, ctx, deleted,
		map[string]string{
			"the namesake's sign-in row": "audit_logs", "an event the namesake started": "verification_events",
			"an event the namesake denied": "verification_events", "an event whose resource is the name": "verification_events",
		},
		map[string]uuid.UUID{
			"the namesake's sign-in row": auditRowsOutliveAuditRow(t, db, ctx, domain.AuditLog{
				OrganizationID: f.orgID, UserID: &namesake, Action: domain.AuditActionLogin,
				ResourceType: "user", ResourceID: namesake, Metadata: map[string]interface{}{"email": email, "name": name},
			}),
			"an event the namesake started":       auditRowsOutliveSeedVerification(t, db, ctx, f.orgID, f.agentID, "rows-outlive-agent", "user", namesake, name+" <"+email+">"),
			"an event the namesake denied":        decided,
			"an event whose resource is the name": auditRowsOutliveAgentEvent(t, db, ctx, f, "crm:read", name, nil),
		})
}

// Deleting a user clears the user's name from the rows that refer to the user:
// the agent's name on an event the user started or decided, and an
// administrator's row whose resource is the user. The rest of those rows stays.
func TestAuditRowsOutliveAUserDeleteClearsTheNameFromTheRowsThatReferToTheUser(t *testing.T) {
	db := userDeleteTestDB(t)
	ctx := context.Background()

	f := seedTenant(t, db, ctx, "rows-outlive-named")
	name := "Named Person " + uuid.NewString()[:8]
	deleted := userDeleteSeedNamedUser(t, db, ctx, f.orgID, userDeleteUniqueEmail("named"), name)
	agentName := name + "'s agent"

	started := auditRowsOutliveSeedVerification(t, db, ctx, f.orgID, f.agentID, agentName, "user", deleted, "words")
	decided := auditRowsOutliveSeedVerification(t, db, ctx, f.orgID, f.agentID, agentName, "agent", f.agentID, "words")
	auditRowsOutliveDecide(t, db, decided, deleted, name, "fine", true)
	free := auditRowsOutliveAgentEvent(t, db, ctx, f, "write to "+name, "contacts", nil)
	auditRowsOutliveDecide(t, db, free, deleted, name, "fine", true)
	own := auditRowsOutliveAuditRow(t, db, ctx, domain.AuditLog{
		OrganizationID: f.orgID, UserID: &deleted, AgentID: &f.agentID, Action: domain.AuditAction("write to " + name),
		ResourceType: "agent_action", ResourceID: f.agentID, Metadata: map[string]interface{}{"resource": "contacts"},
	})
	about := auditRowsOutliveAuditRow(t, db, ctx, domain.AuditLog{
		OrganizationID: f.orgID, UserID: &f.userID, Action: domain.AuditActionUpdate,
		ResourceType: "user", ResourceID: deleted, Metadata: map[string]interface{}{"note": "asked for by " + name},
	})

	require.NoError(t, NewUserRepository(db).Delete(deleted))

	for what, id := range map[string]uuid.UUID{"the event the user started": started, "the event the user decided": decided, "the event with a free-text action": free} {
		row, ok := auditRowsOutliveRow(t, db, ctx, "verification_events", id)
		require.True(t, ok, "%s must stay", what)
		auditRowsOutliveAssertNames(t, what, row, map[string]string{"the user's name": name, "the user's id": deleted.String()})
		assert.Contains(t, row, f.agentID.String(), "%s keeps its agent", what)
	}
	for what, id := range map[string]uuid.UUID{"the user's own row": own, "the administrator's row about the user": about} {
		row, ok := auditRowsOutliveRow(t, db, ctx, "audit_logs", id)
		require.True(t, ok, "%s must stay", what)
		auditRowsOutliveAssertNames(t, what, row, map[string]string{"the user's name": name})
	}
	var action, kept string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT action FROM audit_logs WHERE id = $1`, own).Scan(&action))
	assert.Equal(t, "removed", action)
	require.NoError(t, db.QueryRowContext(ctx, `SELECT concat_ws(' ', action, ip_address, user_agent, user_id) FROM audit_logs WHERE id = $1`, about).Scan(&kept))
	assert.Equal(t, "update 198.51.100.9 browser "+f.userID.String(), kept, "the administrator's row keeps what holds nothing of the user")
}

// Deleting an organization clears an action that is free text, as a capability
// an agent named can be, and keeps one that is a plain word.
func TestAuditRowsOutliveAnOrganizationDeleteClearsAFreeTextAction(t *testing.T) {
	db := userDeleteTestDB(t)
	ctx := context.Background()

	f := seedTenant(t, db, ctx, "rows-outlive-action")
	email := userDeleteUniqueEmail("action")
	userDeleteSeedNamedUser(t, db, ctx, f.orgID, email, "Action Person")

	event := auditRowsOutliveAgentEvent(t, db, ctx, f, "mail:"+email, email, nil)
	plain := auditRowsOutliveAgentEvent(t, db, ctx, f, "crm:read", email, nil)
	audit := auditRowsOutliveAuditRow(t, db, ctx, domain.AuditLog{
		OrganizationID: f.orgID, UserID: &f.userID, AgentID: &f.agentID, Action: domain.AuditAction("mail:" + email),
		ResourceType: "agent_action", ResourceID: f.agentID, Metadata: map[string]interface{}{"resource": email},
	})

	require.NoError(t, NewOrganizationRepository(db).Delete(f.orgID))

	for id, table := range map[uuid.UUID]string{event: "verification_events", plain: "verification_events", audit: "audit_logs"} {
		row, ok := auditRowsOutliveRow(t, db, ctx, table, id)
		require.True(t, ok, "the row must stay when its organization is deleted")
		auditRowsOutliveAssertNames(t, table, row, map[string]string{"the user's email": email})
	}
	var action string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT action FROM verification_events WHERE id = $1`, plain).Scan(&action))
	assert.Equal(t, "crm:read", action)
	require.NoError(t, db.QueryRowContext(ctx, `SELECT action FROM audit_logs WHERE id = $1`, audit).Scan(&action))
	assert.Equal(t, "removed", action)
}

// A new verification event with neither an agent nor an MCP server is refused
// and not stored, as before migration 154. The event is the one
// MCPService.VerifyMCPServer builds: it names an MCP server, which Create does
// not write, and holds the user's id, email and address.
func TestAuditRowsOutliveANewEventNeedsATarget(t *testing.T) {
	db := userDeleteTestDB(t)
	ctx := context.Background()

	f := seedTenant(t, db, ctx, "rows-outlive-target")
	serverID, serverName, email, ip := uuid.New(), "a server", userDeleteUniqueEmail("target"), "203.0.113.7"
	result := domain.VerificationResultVerified
	event := &domain.VerificationEvent{
		OrganizationID: f.orgID, MCPServerID: &serverID, MCPServerName: &serverName,
		Protocol: domain.VerificationProtocolMCP, VerificationType: domain.VerificationTypeIdentity,
		Status: domain.VerificationEventStatusSuccess, Result: &result, Confidence: 0.95,
		InitiatorType: domain.InitiatorTypeUser, InitiatorID: &f.userID, InitiatorName: &email, InitiatorIP: &ip,
		StartedAt: auditRowsOutliveWhen, CompletedAt: &auditRowsOutliveWhen, Source: domain.VerificationEventSourceService,
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(ctx, `DELETE FROM verification_events WHERE organization_id = $1`, f.orgID)
	})

	err := NewVerificationEventRepository(db).Create(event)
	var refused *pq.Error
	require.ErrorAs(t, err, &refused, "an event with neither target must be refused")
	assert.Equal(t, "check_violation", refused.Code.Name())
	assert.Equal(t, "verification_events_check", refused.Constraint)

	var stored int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM verification_events WHERE organization_id = $1`, f.orgID).Scan(&stored))
	assert.Zero(t, stored, "nothing of the refused event is stored")
}
