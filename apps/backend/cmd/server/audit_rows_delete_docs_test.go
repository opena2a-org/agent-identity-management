package main

import (
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	auditRowsDeleteColumn = regexp.MustCompile("`([a-z_]+)`")
	auditRowsDeleteAssign = regexp.MustCompile(`(?:NEW\.)?([a-z_]+) :?= (NULL|CASE WHEN NOT c\.refers)`)
)

// auditRowsDeleteBlock returns the text of sql from the first start after
// after to the next end.
func auditRowsDeleteBlock(t *testing.T, sql, after, start, end string) string {
	t.Helper()

	at := strings.Index(sql, after)
	require.GreaterOrEqual(t, at, 0, "migration 154 has no %q", after)
	rest := sql[at:]
	from := strings.Index(rest, start)
	require.GreaterOrEqual(t, from, 0, "migration 154 has no %q after %q", start, after)
	rest = rest[from:]
	to := strings.Index(rest, end)
	require.GreaterOrEqual(t, to, 0, "migration 154 has no %q after %q", end, start)
	return rest[:to]
}

// TestDeploymentGuideNamesTheColumnsADeleteClears holds the "Set to NULL"
// column of the deployment guide's table of audit rows to the statements of
// migration 154 that clear them, column by column.
func TestDeploymentGuideNamesTheColumnsADeleteClears(t *testing.T) {
	requirePublicRepositoryFiles(t)

	sql := aim03ReadRepoFile(t, "apps/backend/migrations/154_audit_rows_stay_when_a_user_or_organization_is_deleted.sql")
	guide := aim03ReadRepoFile(t, "docs/DEPLOYMENT.md")

	const users = "FUNCTION user_delete_clears_text_about_user()"
	started := auditRowsDeleteBlock(t, sql, users, "SET initiator_id = NULL", "FROM (")
	for _, c := range []struct {
		row   string
		block string
		// references are the columns a foreign key sets, which no statement names.
		references []string
	}{
		{"| A user | The user's audit log rows |",
			auditRowsDeleteBlock(t, sql, "FUNCTION audit_log_clears_text_with_reference()", "NEW.ip_address", "RETURN NEW"),
			[]string{"user_id"}},
		{"| A user | The verification events the user started |", started, nil},
		{"| A user | The verification events of the user's organization that someone else started",
			auditRowsDeleteBlock(t, sql, users, "SET initiator_ip = CASE", "FROM ("), nil},
		{"| A user | The audit log rows of the user's organization that another user or no user wrote",
			auditRowsDeleteBlock(t, sql, users, "SET ip_address = CASE", "FROM ("), nil},
		{"| An organization | Every audit log row of the organization |",
			auditRowsDeleteBlock(t, sql, "FUNCTION audit_log_clears_text_with_reference()", "NEW.ip_address", "RETURN NEW"),
			[]string{"organization_id", "user_id", "agent_id"}},
	} {
		at := strings.Index(guide, c.row)
		require.GreaterOrEqual(t, at, 0, "docs/DEPLOYMENT.md has no row %q", c.row)
		cells := strings.Split(strings.SplitN(guide[at:], "\n", 2)[0], " | ")
		require.Len(t, cells, 4, "the row %q", c.row)

		documented := []string{}
		for _, m := range auditRowsDeleteColumn.FindAllStringSubmatch(cells[2], -1) {
			documented = append(documented, m[1])
		}
		cleared := append([]string{}, c.references...)
		for _, m := range auditRowsDeleteAssign.FindAllStringSubmatch(c.block, -1) {
			if m[1] != "action" {
				cleared = append(cleared, m[1])
			}
		}
		sort.Strings(documented)
		sort.Strings(cleared)
		assert.Equal(t, cleared, documented, "docs/DEPLOYMENT.md, row %q", c.row)
	}

	// The organization's events lose what the row names and what an event a
	// deleted user started loses.
	names := func(block string) map[string]bool {
		set := map[string]bool{}
		for _, m := range auditRowsDeleteAssign.FindAllStringSubmatch(block, -1) {
			if m[1] != "action" {
				set[m[1]] = true
			}
		}
		return set
	}
	organization := names(auditRowsDeleteBlock(t, sql, "FUNCTION verification_event_clears_text_with_organization()", "NEW.agent_name", "RETURN NEW"))
	want := names(started)
	want["agent_name"], want["mcp_server_name"] = true, true
	assert.Equal(t, want, organization, "an event that loses its organization")
}
