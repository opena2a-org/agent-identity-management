package sqlnamecheck

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// What a delete of an agent does to the records about the agent, held against
// the migrations and the backend's own statements. Nothing is run: no
// database, no network, no clock.
//
// What the server does today. DELETE /api/v1/agents/:id
// (handlers.AgentHandler.DeleteAgent) calls AgentService.DeleteAgent, which
// runs one statement, deleteAgentListedQuery in
// internal/infrastructure/repository/agent_transition_statements.go: it
// deletes the row of agents and writes the agent's entry in
// deleted_agent_revocations. With a transition recorder set it runs in one
// transaction with an agent_deleted record, a row of audit_records, which has
// no foreign key to agents. The agents of an organization that is deleted go
// by the cascade from organizations, with no statement that names them, and
// the same foreign keys decide what goes with them. No statement of the code
// names another table for the delete, so what else goes or changes is decided
// by the foreign keys that reach agents and by the triggers of the tables they
// stand on. The handler then writes an audit row of the delete, with the
// agent's id as its resource_id.
//
// So the test reads, in the order the migration tool applies them, every
// foreign key the migrations leave standing with its ON DELETE rule, and
// works out for each table whether its rows go with the agent (ON DELETE
// CASCADE, straight to agents or through a table that itself goes), stay with
// the column that named the agent set to NULL (ON DELETE SET NULL), or stay as
// they are (a column no foreign key stands on).
//
// TestAgentDeleteKeepsAuditRows holds that reading, and the code, against the
// lists further down:
//
//   - agentDeleteForeignKeys: every foreign key to agents, with its rule, and
//     agentDeleteThrough: the tables that go through another table.
//   - agentDeleteTriggers: the triggers that fire in the delete.
//   - agentRecordTables: the tables that keep a record of what an agent did or
//     of what was done to it, each with what the delete does to its rows.
//   - agentDeleteKnownGaps: the records of that list that do not survive the
//     delete with the agent's id. It can only shrink.
//   - agentDeleteStatementFiles: where the code deletes an agent.
//   - agentActionAuditRows: where the code writes an audit row with the agent
//     that acted in agent_id, each with where the row names an agent afterwards.
//   - agentAuditRowsLosingID: the files of that list whose row names the agent
//     nowhere afterwards.
//   - agentEventWrites: where the code gives a verification event its agent
//     and its initiator, each with what the event says of the agent afterwards.
//
// What it finds today: an audit row written about an agent stays and gives
// the agent's id in resource_id. An audit row of an act the agent made itself
// stays and loses the id in agent_id; its resource_id and its metadata stay as
// written, and by them most of these rows still name the agent and two name
// it nowhere: the row of a triggered honeytoken capability and the row of a
// refused workload enrollment (agentActionAuditRows, agentAuditRowsLosingID).
// A verification event stays and loses
// the id in agent_id too; an event the agent started still gives the id in
// initiator_id, which no foreign key stands on, and an event written with no
// initiator id keeps no id of the agent (agentEventWrites). A2A security
// violations, the A2A call chain and API calls stay without the id.
// Capability violations, the tool call history, the trust score history,
// detections and the other tables marked as going are deleted with the agent.
//
// The test of the same kind for a user's and an organization's delete,
// audit_rows_outlive_delete_integration_test.go in
// internal/infrastructure/repository, runs against PostgreSQL and only with
// the integration build tag, which the repository's check does not set. This
// one reads the same migrations as text so that it runs in the check.

// ---------------------------------------------------------------------------
// The foreign keys the migrations leave standing
// ---------------------------------------------------------------------------

// The rules a foreign key can have for a delete of the row it points at.
const (
	ruleCascade  = "CASCADE"     // the row goes with it
	ruleSetNull  = "SET NULL"    // the row stays, the column becomes NULL
	ruleNoAction = "NO ACTION"   // the delete is refused while the row stands; the rule when none is written
	ruleRestrict = "RESTRICT"    // the delete is refused while the row stands
	ruleDefault  = "SET DEFAULT" // the row stays, the column takes its default
)

// foreignKey is one foreign key as the migrations leave it.
type foreignKey struct {
	table   string
	name    string
	columns []string
	refers  string // the table it points at
	rule    string
}

// foreignKeys holds the foreign keys of each table by constraint name.
type foreignKeys map[string]map[string]*foreignKey

func (f foreignKeys) put(k *foreignKey) {
	if f[k.table] == nil {
		f[k.table] = map[string]*foreignKey{}
	}
	f[k.table][k.name] = k
}

// has reports whether the table has a foreign key of that name. A table the
// reader has seen created has an entry, with or without foreign keys.
func (f foreignKeys) has(table, name string) bool {
	return f[table] != nil && f[table][name] != nil
}

// columnList reads the names of a parenthesised list opening at i and returns
// them with the index after the closing parenthesis.
func columnList(toks []tok, i, hi int) ([]string, int) {
	if i >= hi || !toks[i].punct("(") {
		return nil, i
	}
	closing := match(toks, i, hi)
	var names []string
	for _, t := range toks[i+1 : closing] {
		if t.kind == kWord {
			names = append(names, t.text)
		}
	}
	if closing < hi {
		closing++
	}
	return names, closing
}

// reference reads a REFERENCES clause at i (the word itself) to the end of the
// part: the table pointed at and the ON DELETE rule, NO ACTION when none is
// written.
func reference(part []tok, i int) (refers, rule string, ok bool) {
	n := len(part)
	_, refers, next, dynamic, ok := readName(part, i+1, n)
	if !ok || dynamic {
		return "", "", false
	}
	rule = ruleNoAction
	for j := next; j+2 < n; j++ {
		if !part[j].is("on") || !part[j+1].is("delete") {
			continue
		}
		switch {
		case part[j+2].is("cascade"):
			rule = ruleCascade
		case part[j+2].is("restrict"):
			rule = ruleRestrict
		case part[j+2].is("set") && j+3 < n && part[j+3].is("null"):
			rule = ruleSetNull
		case part[j+2].is("set") && j+3 < n && part[j+3].is("default"):
			rule = ruleDefault
		case part[j+2].is("no"):
			rule = ruleNoAction
		}
	}
	return refers, rule, true
}

// definition reads one part of a CREATE TABLE's list, or one ADD of an ALTER
// TABLE with the ADD and COLUMN words taken off: a column with a REFERENCES
// clause, or a FOREIGN KEY constraint with or without a name. A constraint
// with no name gets the name PostgreSQL gives it, table_columns_fkey.
func definition(table string, part []tok) *foreignKey {
	n := len(part)
	if n == 0 || part[0].kind != kWord {
		return nil
	}
	i, name := 0, ""
	if part[0].is("constraint") {
		if n < 2 || part[1].kind != kWord {
			return nil
		}
		name = part[1].text
		i = 2
	}
	var columns []string
	switch {
	case i+1 < n && part[i].is("foreign") && part[i+1].is("key"):
		columns, i = columnList(part, i+2, n)
		if len(columns) == 0 || i >= n || !part[i].is("references") {
			return nil
		}
	case name != "" || part[i].is("primary", "unique", "check", "exclude", "like"):
		return nil
	default:
		columns = []string{part[i].text}
		depth := 0
		for i++; i < n; i++ {
			if part[i].punct("(") {
				depth++
			} else if part[i].punct(")") {
				depth--
			} else if depth == 0 && part[i].is("references") {
				break
			}
		}
		if i >= n {
			return nil
		}
	}
	refers, rule, ok := reference(part, i)
	if !ok {
		return nil
	}
	if name == "" {
		name = table + "_" + strings.Join(columns, "_") + "_fkey"
	}
	return &foreignKey{table: table, name: name, columns: columns, refers: refers, rule: rule}
}

// apply follows the statements of one migration that add, change or remove a
// foreign key.
//
// A constraint added under a name a constraint of the table already has takes
// its place. PostgreSQL refuses a second constraint of a name on one table, so
// a migration that adds one, and that the tool applied, dropped the first:
// migrations 120 and 154 drop theirs in a DO block, by a name read from the
// catalog, which is not in the text to follow.
func (f foreignKeys) apply(toks []tok) {
	n := len(toks)
	for i := 0; i < n; i++ {
		switch {
		case toks[i].is("create"):
			j := i + 1
			temporary := false
			for j < n && toks[j].is("global", "local", "temp", "temporary", "unlogged") {
				temporary = temporary || toks[j].is("temp", "temporary")
				j++
			}
			if j >= n || !toks[j].is("table") {
				continue
			}
			j = skipWords(toks, j+1, n, "if", "not", "exists")
			_, table, next, dynamic, ok := readName(toks, j, n)
			if !ok || dynamic || temporary || next >= n || !toks[next].punct("(") {
				continue
			}
			closing := match(toks, next, n)
			if _, standing := f[table]; !standing {
				f[table] = map[string]*foreignKey{}
				for _, part := range splitTop(toks[next+1 : closing]) {
					if k := definition(table, part); k != nil {
						f.put(k)
					}
				}
			}
			i = closing
		case toks[i].is("alter") && i+1 < n && toks[i+1].is("table"):
			j := skipWords(toks, i+2, n, "if", "exists", "only")
			_, table, next, dynamic, ok := readName(toks, j, n)
			if !ok || dynamic {
				continue
			}
			end, depth := next, 0
			for ; end < n; end++ {
				if toks[end].punct("(") {
					depth++
				} else if toks[end].punct(")") {
					depth--
				} else if toks[end].punct(";") && depth <= 0 {
					break
				}
			}
			for _, action := range splitTop(toks[next:end]) {
				table = f.alter(table, action)
			}
			i = end
		case toks[i].is("drop") && i+1 < n && toks[i+1].is("table"):
			j := skipWords(toks, i+2, n, "if", "exists")
			for {
				_, table, next, dynamic, ok := readName(toks, j, n)
				if !ok {
					break
				}
				if !dynamic {
					f.dropTable(table)
				}
				if next < n && toks[next].punct(",") {
					j = next + 1
					continue
				}
				break
			}
		}
	}
}

// dropTable removes a table, its foreign keys and those that point at it.
func (f foreignKeys) dropTable(table string) {
	delete(f, table)
	for _, keys := range f {
		for name, k := range keys {
			if k.refers == table {
				delete(keys, name)
			}
		}
	}
}

// alter follows one action of an ALTER TABLE and returns the table's name
// after it.
func (f foreignKeys) alter(table string, a []tok) string {
	n := len(a)
	if n < 2 {
		return table
	}
	switch {
	case a[0].is("add"):
		k := 1
		ifNotExists := false
		if a[k].is("column") {
			k++
			if k+2 < n && a[k].is("if") && a[k+1].is("not") && a[k+2].is("exists") {
				ifNotExists = true
				k += 3
			}
		}
		def := definition(table, a[k:])
		if def == nil {
			return table
		}
		if ifNotExists && f.has(table, def.name) {
			return table // the column stands, and nothing is added
		}
		f.put(def)
	case a[0].is("drop"):
		switch {
		case a[1].is("constraint"):
			k := skipWords(a, 2, n, "if", "exists")
			if k < n && a[k].kind == kWord && f[table] != nil {
				delete(f[table], a[k].text)
			}
		default:
			k := skipWords(a, 1, n, "column")
			k = skipWords(a, k, n, "if", "exists")
			if k >= n || a[k].kind != kWord {
				return table
			}
			for name, key := range f[table] {
				for _, c := range key.columns {
					if c == a[k].text {
						delete(f[table], name)
					}
				}
			}
		}
	case a[0].is("rename"):
		switch {
		case a[1].is("constraint"):
			if n > 4 && a[3].is("to") && f.has(table, a[2].text) {
				key := f[table][a[2].text]
				delete(f[table], key.name)
				key.name = a[4].text
				f.put(key)
			}
		case a[1].is("to"):
			if n > 2 && a[2].kind == kWord {
				to := a[2].text
				f[to] = f[table]
				delete(f, table)
				for _, keys := range f {
					for _, key := range keys {
						if key.table == table {
							key.table = to
						}
						if key.refers == table {
							key.refers = to
						}
					}
				}
				return to
			}
		default:
			k := skipWords(a, 1, 2, "column")
			if k+2 < n && a[k+1].is("to") {
				for _, key := range f[table] {
					for c := range key.columns {
						if key.columns[c] == a[k].text {
							key.columns[c] = a[k+2].text
						}
					}
				}
			}
		}
	}
	return table
}

// ---------------------------------------------------------------------------
// The triggers the migrations leave standing
// ---------------------------------------------------------------------------

// trigger is one trigger as the migrations leave it: the events it fires on,
// and for an update the columns it is limited to, none when it fires on any.
type trigger struct {
	table    string
	name     string
	events   map[string]bool
	updateOf []string
}

type triggers map[string]map[string]*trigger

// apply follows the CREATE TRIGGER and DROP TRIGGER statements of one migration.
func (g triggers) apply(toks []tok) {
	n := len(toks)
	for i := 0; i < n; i++ {
		switch {
		case toks[i].is("create"):
			j := skipWords(toks, i+1, n, "or", "replace", "constraint")
			if j+1 >= n || !toks[j].is("trigger") || toks[j+1].kind != kWord {
				continue
			}
			tr := &trigger{name: toks[j+1].text, events: map[string]bool{}}
			j += 2
			for ; j < n && !toks[j].is("on") && !toks[j].punct(";"); j++ {
				switch {
				case toks[j].is("insert", "delete", "truncate"):
					tr.events[toks[j].text] = true
				case toks[j].is("update"):
					tr.events["update"] = true
					if j+1 < n && toks[j+1].is("of") {
						for j += 2; j < n && !toks[j].is("on", "or"); j++ {
							if toks[j].kind == kWord {
								tr.updateOf = append(tr.updateOf, toks[j].text)
							}
						}
						j--
					}
				}
			}
			_, table, next, dynamic, ok := readName(toks, j+1, n)
			if j >= n || !toks[j].is("on") || !ok || dynamic {
				continue
			}
			tr.table = table
			if g[table] == nil {
				g[table] = map[string]*trigger{}
			}
			g[table][tr.name] = tr
			i = next - 1
		case toks[i].is("drop") && i+1 < n && toks[i+1].is("trigger"):
			j := skipWords(toks, i+2, n, "if", "exists")
			if j+2 < n && toks[j].kind == kWord && toks[j+1].is("on") {
				if _, table, _, dynamic, ok := readName(toks, j+2, n); ok && !dynamic && g[table] != nil {
					delete(g[table], toks[j].text)
				}
			}
		}
	}
}

// constraintsAfter applies the migrations of a folder in their order and
// returns the foreign keys and the triggers they leave standing.
func constraintsAfter(dir string) (foreignKeys, triggers, int, error) {
	names, err := migrationFiles(dir)
	if err != nil {
		return nil, nil, 0, err
	}
	f, g := foreignKeys{}, triggers{}
	for _, name := range names {
		text, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, nil, 0, err
		}
		toks := lex(string(text))
		f.apply(toks)
		g.apply(toks)
	}
	return f, g, len(names), nil
}

// ---------------------------------------------------------------------------
// What a delete of a row does, by the foreign keys
// ---------------------------------------------------------------------------

// deletion is what the foreign keys make of a delete of one row of a table.
type deletion struct {
	of string
	// gone holds each table whose rows go with the row, with the foreign key
	// that takes them: ON DELETE CASCADE to the table or to a table that goes.
	gone map[string]*foreignKey
	// cleared holds the foreign keys with ON DELETE SET NULL or SET DEFAULT
	// that point at the table or at a table that goes, on a table that stays.
	cleared []*foreignKey
	// refusing holds the foreign keys with no rule or RESTRICT that point at
	// the table or at a table that goes, on a table that stays: the delete
	// fails while a row of theirs points at what would go.
	refusing []*foreignKey
}

func (f foreignKeys) all() []*foreignKey {
	var out []*foreignKey
	for _, keys := range f {
		for _, k := range keys {
			out = append(out, k)
		}
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].table != out[b].table {
			return out[a].table < out[b].table
		}
		return out[a].name < out[b].name
	})
	return out
}

func (f foreignKeys) deletionOf(table string) deletion {
	d := deletion{of: table, gone: map[string]*foreignKey{}}
	keys := f.all()
	goes := func(name string) bool { return name == table || d.gone[name] != nil }
	for grew := true; grew; {
		grew = false
		for _, k := range keys {
			if k.rule == ruleCascade && goes(k.refers) && !goes(k.table) {
				d.gone[k.table] = k
				grew = true
			}
		}
	}
	for _, k := range keys {
		if !goes(k.refers) || goes(k.table) {
			continue
		}
		switch k.rule {
		case ruleSetNull, ruleDefault:
			d.cleared = append(d.cleared, k)
		case ruleNoAction, ruleRestrict:
			d.refusing = append(d.refusing, k)
		}
	}
	return d
}

func (k *foreignKey) String() string {
	return fmt.Sprintf("%s(%s) -> %s ON DELETE %s [%s]", k.table, strings.Join(k.columns, ", "), k.refers, k.rule, k.name)
}

// ---------------------------------------------------------------------------
// The lists
// ---------------------------------------------------------------------------

// agentKey is one foreign key to agents: its table, its column and its ON
// DELETE rule. Each has the name PostgreSQL gives it, table_column_fkey.
type agentKey struct {
	table, column, rule string
}

// agentDeleteForeignKeys lists every foreign key to agents the migrations
// leave standing. It is what goes with an agent and what is cut loose from it:
// a row of a CASCADE table is deleted with the agent it names, a row of a SET
// NULL table stays and its column becomes NULL. No foreign key to agents has
// another rule, so none refuses the delete.
//
// A migration that adds, drops or changes a foreign key to agents fails the
// test until this list says the same. Before adding a table of records here
// with CASCADE or SET NULL, read agentDeleteKnownGaps.
var agentDeleteForeignKeys = []agentKey{
	// The row stays, the column becomes NULL.
	{"a2a_call_chain", "callee_agent_id", ruleSetNull},
	{"a2a_call_chain", "caller_agent_id", ruleSetNull},
	{"a2a_security_violations", "requesting_agent_id", ruleSetNull},
	{"a2a_security_violations", "target_agent_id", ruleSetNull},
	{"api_calls", "agent_id", ruleSetNull},
	{"audit_logs", "agent_id", ruleSetNull},
	{"bootstrap_tokens", "agent_id", ruleSetNull},
	{"mcp_servers", "registered_by_agent", ruleSetNull},
	{"verification_events", "agent_id", ruleSetNull},

	// The row goes with the agent.
	{"a2a_agent_attestations", "attested_agent_id", ruleCascade},
	{"a2a_agent_attestations", "attesting_agent_id", ruleCascade},
	{"a2a_agent_cards", "agent_id", ruleCascade},
	{"a2a_agent_dependencies", "agent_id", ruleCascade},
	{"a2a_agent_dependencies", "depends_on_agent_id", ruleCascade},
	{"a2a_consent_records", "grantor_agent_id", ruleCascade},
	{"a2a_consent_records", "recipient_agent_id", ruleCascade},
	{"a2a_cross_org_task_reports", "agent_id", ruleCascade},
	{"a2a_delegation", "delegate_agent_id", ruleCascade},
	{"a2a_delegation", "delegator_agent_id", ruleCascade},
	{"a2a_messages", "sender_agent_id", ruleCascade},
	{"a2a_peer_trust", "agent_id", ruleCascade},
	{"a2a_peer_trust", "peer_agent_id", ruleCascade},
	{"a2a_request_nonces", "agent_id", ruleCascade},
	{"a2a_revoked_agents", "agent_id", ruleCascade},
	{"a2a_skills", "agent_id", ruleCascade},
	{"a2a_tasks", "client_agent_id", ruleCascade},
	{"a2a_tasks", "remote_agent_id", ruleCascade},
	{"a2a_trust_scores", "agent_id", ruleCascade},
	{"agent_actions", "agent_id", ruleCascade},
	{"agent_activity_metrics", "agent_id", ruleCascade},
	{"agent_behavior_baselines", "agent_id", ruleCascade},
	{"agent_behavioral_baselines", "agent_id", ruleCascade},
	{"agent_capabilities", "agent_id", ruleCascade},
	{"agent_capability_reports", "agent_id", ruleCascade},
	{"agent_compliance_events", "agent_id", ruleCascade},
	{"agent_health_checks", "agent_id", ruleCascade},
	{"agent_identity_challenges", "agent_id", ruleCascade},
	{"agent_mcp_connections", "agent_id", ruleCascade},
	{"agent_mcp_detections", "agent_id", ruleCascade},
	{"agent_request_nonces", "agent_id", ruleCascade},
	{"agent_security_contexts", "agent_id", ruleCascade},
	{"agent_tags", "agent_id", ruleCascade},
	{"agent_user_feedback", "agent_id", ruleCascade},
	{"api_keys", "agent_id", ruleCascade},
	{"attestation_challenges", "agent_id", ruleCascade},
	{"behavioral_anomalies", "agent_id", ruleCascade},
	{"capability_requests", "agent_id", ruleCascade},
	{"capability_violations", "agent_id", ruleCascade},
	{"certification_decisions", "agent_id", ruleCascade},
	{"data_transfer_aggregates", "agent_id", ruleCascade},
	{"data_transfers", "agent_id", ruleCascade},
	{"detections", "agent_id", ruleCascade},
	{"fga_policies", "agent_id", ruleCascade},
	{"isolation_attestations", "agent_id", ruleCascade},
	{"mcp_attestations", "agent_id", ruleCascade},
	{"nanomind_tme_evaluations", "agent_id", ruleCascade},
	{"pending_approvals", "agent_id", ruleCascade},
	{"secret_backend_configs", "agent_id", ruleCascade},
	{"secret_namespaces", "agent_id", ruleCascade},
	{"tool_call_history", "agent_id", ruleCascade},
	{"trust_score_history", "agent_id", ruleCascade},
	{"trust_scores", "agent_id", ruleCascade},
	{"user_feedback", "agent_id", ruleCascade},
}

// agentDeleteThrough lists the tables that have no CASCADE foreign key to
// agents and whose rows go with an agent all the same, through a table that
// goes: table, and the foreign key that takes its rows.
var agentDeleteThrough = map[string]string{
	"secret_audit_log":   "secret_audit_log_namespace_id_fkey",   // -> secret_namespaces, which goes with its agent
	"secret_credentials": "secret_credentials_namespace_id_fkey", // -> secret_namespaces
}

// agentDeleteTriggers lists the triggers that fire in the statement that
// deletes an agent: a trigger on agents that fires on DELETE (there is none),
// a trigger on a table that goes that fires on DELETE, and a trigger on a table
// that stays that fires on the UPDATE which sets its column to NULL. None is
// on a table of agentRecordTables that stays, so none rewrites a record.
var agentDeleteTriggers = []string{
	// Recomputes the peer counts of a2a_trust_scores when a peer row goes.
	"a2a_peer_trust.trg_recompute_a2a_peer_aggregates",
	// Fires on any UPDATE of mcp_servers; it clears the copies of a user's
	// name when the row's user reference becomes NULL, and an agent's delete
	// changes no user reference.
	"mcp_servers.trg_user_copies_follow_reference",
}

// What a delete of an agent does to a record that names it.
const (
	fateKept    = "stays and still gives the agent's id"
	fateCleared = "stays, and the column that gave the agent's id is NULL"
	fateGone    = "is deleted with the agent"
)

// agentRecord is one column that names an agent in a table that keeps a
// record of what an agent did or of what was done to it.
type agentRecord struct {
	table, column string
	fate          string
}

// agentRecordTables lists the tables that keep a record about an agent, each
// with the column that names the agent and what a delete of the agent does to
// the row. A table with two entries names an agent in two columns.
//
// The audit rows. audit_logs names an agent in two columns. resource_id is
// what the row is about: a row a handler writes about an agent through
// AuditService.LogAction, as the row of the delete itself, has
// resource_type 'agent' (or a type of the agent's own, as 'agent_audit_logs')
// and the agent's id there. No foreign key stands on resource_id, so the row
// and the id outlive the agent. agent_id is who acted. It is set by
// AuditService.LogAgentAction for an act the agent made itself, and by the
// places that write out a domain.AuditLog with AgentID themselves: the
// capability service for an unregistered capability, the verification handler
// for a verification it decided or refused, and the honeytoken alert. It has
// ON DELETE SET NULL, so that row stays too and agent_id no longer says which
// agent acted (the first of agentDeleteKnownGaps). The rest of such a row is
// left as written: resource_id, and metadata, where some writers put an
// agent's id under a key. No foreign key stands on either, no trigger fires on
// audit_logs when an agent is deleted, and no statement of the code changes an
// audit row. agentActionAuditRows lists the places under apps/backend/internal
// that give an audit row its AgentID, as agentIDWrites finds them, each with
// where its row names an agent after the delete. Two of them write a row that
// names it nowhere: the triggered honeytoken capability's and the refused
// workload enrollment's. Migration 154's trigger
// trg_audit_log_clears_text_with_reference sets metadata to NULL in a row that
// loses its user or its organization: it fires on an update of user_id or
// organization_id, which the delete of an agent alone does not make and the
// delete of the agent's organization does.
//
// The verification events. verification_events names an agent in two columns
// as well. agent_id is the agent the event is about, with ON DELETE SET NULL
// since migration 154. initiator_id is who started the event, with
// initiator_type saying what kind; no foreign key stands on it, so it stays as
// written. It is the agent's id in the events an agent started that
// agentEventWrites marks so, and those events still give the agent's id after
// the delete. An event written with no initiator id loses the id with agent_id.
// Migration 154's trigger trg_verification_event_clears_text_with_organization
// sets initiator_id to NULL in an event that loses its organization: it fires
// on an update of organization_id, which the delete of an agent alone does not
// make and the delete of the agent's organization does.
var agentRecordTables = []agentRecord{
	// Stay as they are: no foreign key stands on the column.
	{"audit_logs", "resource_id", fateKept},
	{"audit_logs", "metadata", fateKept}, // an agent's id under a key, in the rows agentActionAuditRows marks so
	{"alerts", "resource_id", fateKept},
	{"security_anomalies", "resource_id", fateKept},
	{"access_attestations", "agent_id", fateKept},
	{"intent_check_results", "agent_id", fateKept},
	{"record_debts", "subject_agent_id", fateKept},
	{"registry_atc_revocations", "agent_id", fateKept},
	{"deleted_agent_revocations", "agent_id", fateKept}, // written by the delete itself
	{"verification_events", "initiator_id", fateKept},   // the agent's id in an event the agent started

	// Stay, and this column no longer says which agent.
	{"audit_logs", "agent_id", fateCleared},
	{"verification_events", "agent_id", fateCleared},
	{"a2a_security_violations", "requesting_agent_id", fateCleared},
	{"a2a_security_violations", "target_agent_id", fateCleared},
	{"a2a_call_chain", "caller_agent_id", fateCleared},
	{"a2a_call_chain", "callee_agent_id", fateCleared},
	{"api_calls", "agent_id", fateCleared},

	// Go with the agent.
	{"capability_violations", "agent_id", fateGone},
	{"tool_call_history", "agent_id", fateGone},
	{"agent_actions", "agent_id", fateGone},
	{"agent_compliance_events", "agent_id", fateGone},
	{"trust_score_history", "agent_id", fateGone},
	{"detections", "agent_id", fateGone},
	{"agent_mcp_detections", "agent_id", fateGone},
	{"behavioral_anomalies", "agent_id", fateGone},
	{"data_transfers", "agent_id", fateGone},
	{"secret_audit_log", "agent_id", fateGone},
	{"mcp_attestations", "agent_id", fateGone},
	{"isolation_attestations", "agent_id", fateGone},
	{"certification_decisions", "agent_id", fateGone},
	{"capability_requests", "agent_id", fateGone},
	{"pending_approvals", "agent_id", fateGone},
	{"a2a_tasks", "client_agent_id", fateGone},
	{"a2a_tasks", "remote_agent_id", fateGone},
	{"a2a_messages", "sender_agent_id", fateGone},
}

// agentDeleteGap is one record about an agent that does not survive the
// agent's delete with the agent's id: the table and column, the constraint
// that does it, and what happens.
type agentDeleteGap struct {
	table, column string
	constraint    string
	what          string
}

// agentDeleteKnownGaps lists the records of agentRecordTables that a delete
// of the agent removes or cuts loose from the agent. They are how the server
// behaves today and nothing here mends them: each is a way to lose, by
// deleting an agent, part of the record of what it did. The test passes with
// exactly this list. It fails for a gap the list does not hold, and for an
// entry that is no longer a gap, so the list can only shrink: mend the
// constraint in a migration, then delete the entry and move the table's line
// in agentRecordTables.
var agentDeleteKnownGaps = []agentDeleteGap{
	// The audit rows written with the agent that acted in agent_id (through
	// LogAgentAction: an MCP attestation, an A2A act, a workload enrollment;
	// written out with AgentID: an unregistered capability, a verification
	// decided or refused, a triggered honeytoken capability) stay and lose the
	// agent's id in agent_id. A row whose resource is the agent still gives it
	// in resource_id. A row about another resource gives an agent's id where
	// its writer put one in metadata: the MCP attestation's row and the
	// replaced A2A card's row do, under agentId. Two rows are lost to the
	// agent, with its id in no column:
	//   - internal/application/honeytoken_alert.go, the row of a triggered
	//     honeytoken capability: resource_id is the capability's id, the
	//     metadata holds the capability's id and the agent's name, and the
	//     capability's own row goes with the agent (agent_capabilities).
	//   - internal/application/workload_enrollment_service.go, the row of a
	//     refused workload enrollment: resource_id is the enrollment rule's id
	//     or the nil id.
	// agentActionAuditRows has each writer.
	{"audit_logs", "agent_id", "audit_logs_agent_id_fkey", fateCleared},
	// Migration 154 moved this key from CASCADE to SET NULL: the event stays
	// with agent_name as text and agent_id NULL. An event the agent started
	// still gives the agent's id in initiator_id, listed in agentRecordTables
	// as kept; an event agentEventWrites marks eventLosesID keeps no id.
	{"verification_events", "agent_id", "verification_events_agent_id_fkey", fateCleared},
	{"a2a_security_violations", "requesting_agent_id", "a2a_security_violations_requesting_agent_id_fkey", fateCleared},
	{"a2a_security_violations", "target_agent_id", "a2a_security_violations_target_agent_id_fkey", fateCleared},
	{"a2a_call_chain", "caller_agent_id", "a2a_call_chain_caller_agent_id_fkey", fateCleared},
	{"a2a_call_chain", "callee_agent_id", "a2a_call_chain_callee_agent_id_fkey", fateCleared},
	{"api_calls", "agent_id", "api_calls_agent_id_fkey", fateCleared},

	{"capability_violations", "agent_id", "capability_violations_agent_id_fkey", fateGone},
	{"tool_call_history", "agent_id", "tool_call_history_agent_id_fkey", fateGone},
	{"agent_actions", "agent_id", "agent_actions_agent_id_fkey", fateGone},
	{"agent_compliance_events", "agent_id", "agent_compliance_events_agent_id_fkey", fateGone},
	{"trust_score_history", "agent_id", "trust_score_history_agent_id_fkey", fateGone},
	{"detections", "agent_id", "detections_agent_id_fkey", fateGone},
	{"agent_mcp_detections", "agent_id", "agent_mcp_detections_agent_id_fkey", fateGone},
	{"behavioral_anomalies", "agent_id", "behavioral_anomalies_agent_id_fkey", fateGone},
	{"data_transfers", "agent_id", "data_transfers_agent_id_fkey", fateGone},
	// No foreign key stands on secret_audit_log.agent_id; the rows go with the
	// agent's namespaces, which go with the agent.
	{"secret_audit_log", "agent_id", "secret_audit_log_namespace_id_fkey", fateGone},
	{"mcp_attestations", "agent_id", "mcp_attestations_agent_id_fkey", fateGone},
	{"isolation_attestations", "agent_id", "isolation_attestations_agent_id_fkey", fateGone},
	{"certification_decisions", "agent_id", "certification_decisions_agent_id_fkey", fateGone},
	{"capability_requests", "agent_id", "capability_requests_agent_id_fkey", fateGone},
	{"pending_approvals", "agent_id", "pending_approvals_agent_id_fkey", fateGone},
	{"a2a_tasks", "client_agent_id", "a2a_tasks_client_agent_id_fkey", fateGone},
	{"a2a_tasks", "remote_agent_id", "a2a_tasks_remote_agent_id_fkey", fateGone},
	{"a2a_messages", "sender_agent_id", "a2a_messages_sender_agent_id_fkey", fateGone},
}

// agentDeleteStatementFiles lists the Go files, as paths from apps/backend,
// that hold a statement deleting rows of agents. The one statement is
// deleteAgentListedQuery, which every delete that names an agent runs.
var agentDeleteStatementFiles = []string{
	"internal/infrastructure/repository/agent_transition_statements.go",
}

// Where an audit row written with agent_id names an agent once the agent is
// deleted and agent_id is NULL. auditPassesOn is for a place that writes the
// row of its callers, which are listed themselves.
const (
	auditNamesInResource = "resource_id"
	auditNamesInMetadata = "metadata"
	auditNamesNowhere    = "nowhere"
	auditPassesOn        = "as its caller gave"
)

// agentActionAuditRow is one place that gives an audit row its AgentID, as
// agentIDWrites reads it from the code: a call of AuditService.LogAgentAction,
// or a domain.AuditLog written out with AgentID (its line has "domain.AuditLog"
// after the file). The line holds the expression given as the acting agent,
// the resource type and id, and the metadata keys whose name holds "agent"
// with what is written under each. where and what say where the row it writes
// names an agent after the agent's delete.
type agentActionAuditRow struct {
	call  string
	where string
	what  string
}

// agentActionAuditRows lists the places agentIDWrites finds under
// apps/backend/internal: the calls of LogAgentAction, the domain.AuditLog
// values written out with AgentID, and any assignment to the AgentID of one
// (there is none today). Each writes a row of audit_logs with agent_id, which
// the delete of the agent sets to NULL; the row's resource_id and metadata
// stay as the place wrote them. A place added or changed fails the test until
// this list says what its row keeps.
var agentActionAuditRows = []agentActionAuditRow{
	// An enrolled workload: the resource is the agent.
	{"internal/application/workload_enrollment_service.go: agent agent.ID, resource \"agent\" agent.ID, no metadata key of an agent",
		auditNamesInResource, "resource_id is the acting agent's id"},
	// A refused enrollment of a workload that was matched to an agent.
	{"internal/application/workload_enrollment_service.go: agent record.agent.ID, resource resourceType resourceID, no metadata key of an agent",
		auditNamesNowhere, "resource_id is the enrollment rule's id or the nil id, and the metadata holds the token's issuer and subject and no id of the agent"},
	// A signature asked for by an agent, to sign as an agent.
	{"internal/interfaces/http/handlers/a2a_handler.go: agent callerAgentID, resource \"a2a_request_signature\" agentID, metadata agentId=agentID, callerAgentId=callerAgentID",
		auditNamesInMetadata, "metadata callerAgentId is the acting agent's id; resource_id and metadata agentId are the id of the agent to sign as"},
	// An A2A card replaced by an agent.
	{"internal/interfaces/http/handlers/a2a_handler.go: agent callerID, resource \"a2a_agent_card\" resp.CardID, metadata agentId=agentID",
		auditNamesInMetadata, "metadata agentId is the id of the agent whose card was replaced; resource_id is the card's id"},
	// An agent's read of its own audit log: the route binds the agent in the
	// path to the caller (middleware.BindAgentID).
	{"internal/interfaces/http/handlers/agent_security_endpoints.go: agent callerAgentID, resource \"agent_audit_logs\" agentID, metadata agentName=agent.Name",
		auditNamesInResource, "resource_id is the acting agent's id, and metadata agentName its name"},
	// An agent's attestation of an MCP server.
	{"internal/interfaces/http/handlers/mcp_attestation_handler.go: agent agentID, resource \"mcp_server\" mcpServerID, metadata agentId=req.Attestation.AgentID",
		auditNamesInMetadata, "metadata agentId is the agent id the attestation gave; resource_id is the MCP server's id"},
	// An agent's isolation attestation of itself.
	{"internal/interfaces/http/handlers/trust_score_handler.go: agent agentID, resource \"isolation_attestation\" agentID, metadata agentName=agent.Name",
		auditNamesInResource, "resource_id is the acting agent's id, and metadata agentName its name"},

	// The rows written out as a domain.AuditLog with AgentID, not through
	// LogAgentAction.

	// LogAgentAction itself: the row of each call above.
	{"internal/application/audit_service.go: domain.AuditLog, agent &agentID, resource resourceType resourceID, metadata not read (metadata)",
		auditPassesOn, "writes the agent, the resource and the metadata its caller gave"},
	// An agent's try at a capability it is not registered for
	// (CapabilityService.VerifyAction). The metadata is the caller's, with the
	// capability, a severity and a description added.
	{"internal/application/capability_service.go: domain.AuditLog, agent &agentID, resource \"agent\" agentID, metadata not read (metadataWithViolation)",
		auditNamesInResource, "resource_id is the acting agent's id"},
	// An agent's use of a capability marked as a honeytoken
	// (raiseHoneytokenAlert).
	{"internal/application/honeytoken_alert.go: domain.AuditLog, agent &agent.ID, resource \"capability\" cap.ID, metadata agentName=agent.DisplayName",
		auditNamesNowhere, "resource_id is the capability's id, and the metadata holds the capability's id and type, what was asked and the agent's name, and no id of the agent; the capability's row goes with the agent"},
	// A verification request refused for the agent's status
	// (VerificationHandler.statusRefusalAuditEntry).
	{"internal/interfaces/http/handlers/verification_handler.go: domain.AuditLog, agent &agentID, resource \"agent_action\" agentID, metadata agentStatus=string(agent.Status)",
		auditNamesInResource, "resource_id is the acting agent's id"},
	// A verification request the handler decided
	// (VerificationHandler.decideAndRecord). The request's own metadata is
	// added to the row's afterwards, key by key.
	{"internal/interfaces/http/handlers/verification_handler.go: domain.AuditLog, agent &agentID, resource \"agent_action\" agentID, no metadata key of an agent",
		auditNamesInResource, "resource_id is the acting agent's id"},
}

// auditLogAgentActionRow is the line of LogAgentAction's own domain.AuditLog,
// the one place that writes the row of its callers.
const auditLogAgentActionRow = "internal/application/audit_service.go: domain.AuditLog, agent &agentID, resource resourceType resourceID, metadata not read (metadata)"

// agentAuditRowsLosingID names the files whose audit row of an act of an
// agent keeps the agent's id in no column after the agent's delete: agent_id
// is NULL, and neither resource_id nor the metadata holds it. They are gaps
// of the kind agentDeleteKnownGaps lists, by the code that writes the row and
// not by a constraint, and are not mended here. The test fails for a row
// marked auditNamesNowhere whose file is not here, and for a file here with no
// such row.
var agentAuditRowsLosingID = []string{
	"internal/application/honeytoken_alert.go",            // raiseHoneytokenAlert: a triggered honeytoken capability
	"internal/application/workload_enrollment_service.go", // a refused workload enrollment
}

// auditResourceIsAgent reports whether a line of agentActionAuditRows gives
// as the resource id the same expression it gives as the acting agent, with or
// without the & of a pointer: such a row names the agent in resource_id.
func auditResourceIsAgent(line string) bool {
	_, rest, ok := strings.Cut(line, ": agent ")
	if !ok {
		_, rest, ok = strings.Cut(line, ": domain.AuditLog, agent ")
	}
	if !ok {
		return false
	}
	agent, rest, ok := strings.Cut(rest, ", resource ")
	if !ok {
		return false
	}
	resource, _, _ := strings.Cut(rest, ", ")
	fields := strings.Fields(resource)
	if len(fields) == 0 {
		return false
	}
	return strings.TrimPrefix(agent, "&") == fields[len(fields)-1]
}

// What a verification event says of its agent once the agent is deleted and
// agent_id is NULL, by what the place that wrote it gave as the initiator.
const (
	eventKeepsID  = "initiator_id is the agent's id, and stays"
	eventLosesID  = "no initiator id is written: the event keeps no id of the agent"
	eventPassesOn = "writes the agent and the initiator its caller gave"
	eventNoAgent  = "is about an MCP server and names no agent"
)

// agentEventWrite is one place the code gives a verification event its agent
// and its initiator, as agentIDWrites reads it from the code, with what the
// event says of the agent after the agent's delete.
type agentEventWrite struct {
	write string
	after string
}

// agentEventWrites lists every such place. All of them reach the one INSERT
// into verification_events, in
// internal/infrastructure/repository/verification_event_repository.go, which
// writes initiator_id. A place added or changed fails the test until this list
// says what its events keep.
var agentEventWrites = []agentEventWrite{
	// An agent's request to verify an action (VerificationHandler).
	{"internal/interfaces/http/handlers/verification_handler.go: application.CreateVerificationEventRequest, agent agentID, initiator domain.InitiatorTypeAgent &agentID", eventKeepsID},
	// An agent's report of an action's result (AgentService).
	{"internal/application/agent_service.go: LogVerificationEvent, agent agentID, initiator domain.InitiatorTypeAgent &agentID", eventKeepsID},

	// The server's capability check of an agent's action (AgentHandler).
	{"internal/interfaces/http/handlers/agent_handler.go: LogVerificationEvent, agent agentID, initiator domain.InitiatorTypeAgent nil", eventLosesID},
	// The automatic verification at an agent's registration.
	{"internal/application/agent_service.go: CreateVerificationEventRequest, agent agent.ID, initiator domain.InitiatorTypeSystem none", eventLosesID},

	// LogVerificationEvent and CreateVerificationEvent themselves.
	{"internal/application/verification_event_service.go: domain.VerificationEvent, agent agentIDPtr, initiator initiatorType initiatorID", eventPassesOn},
	{"internal/application/verification_event_service.go: domain.VerificationEvent, agent agentIDPtr, initiator req.InitiatorType req.InitiatorID", eventPassesOn},

	{"internal/application/mcp_service.go: domain.VerificationEvent, agent none, initiator domain.InitiatorTypeSystem none", eventNoAgent},
	{"internal/application/mcp_service.go: domain.VerificationEvent, agent none, initiator domain.InitiatorTypeUser &userID", eventNoAgent},
}

// ---------------------------------------------------------------------------
// The test
// ---------------------------------------------------------------------------

// holdList fails for a found entry the list does not hold and for a listed
// entry that was not found.
func holdList(t *testing.T, listName, what string, listed, found []string) {
	t.Helper()
	known := map[string]bool{}
	for _, l := range listed {
		if known[l] {
			t.Errorf("%s lists %q twice", listName, l)
		}
		known[l] = true
	}
	seen := map[string]bool{}
	for _, f := range found {
		seen[f] = true
		if !known[f] {
			t.Errorf("%s: %s, and %s does not list it. If this is meant, add it to the list; if a record about an agent is lost by it, read agentDeleteKnownGaps first", what, f, listName)
		}
	}
	for _, l := range listed {
		if !seen[l] {
			t.Errorf("%s lists %q, which no longer holds: delete or correct the entry", listName, l)
		}
	}
}

// namesTable reports whether the statement has the words in a row followed by
// the table's name, as DELETE FROM audit_logs.
func namesTable(toks []tok, table string, words ...string) bool {
	for i := 0; i+len(words) < len(toks); i++ {
		hit := true
		for w, word := range words {
			if !toks[i+w].is(word) {
				hit = false
				break
			}
		}
		if !hit {
			continue
		}
		j := skipWords(toks, i+len(words), len(toks), "only")
		if _, name, _, dynamic, ok := readName(toks, j, len(toks)); ok && !dynamic && name == table {
			return true
		}
	}
	return false
}

// namesWord reports whether the statement has the word.
func namesWord(toks []tok, word string) bool {
	for _, tk := range toks {
		if tk.is(word) {
			return true
		}
	}
	return false
}

// agentDeleteFate works out what a delete of an agent does to one column that
// names the agent, and the constraint that does it.
func agentDeleteFate(f foreignKeys, d deletion, table, column string) (fate, constraint string) {
	if through := d.gone[table]; through != nil {
		// The key on the column itself when it is one that takes the row.
		for _, k := range f.all() {
			if k.table == table && k.rule == ruleCascade && len(k.columns) == 1 && k.columns[0] == column &&
				(k.refers == d.of || d.gone[k.refers] != nil) {
				return fateGone, k.name
			}
		}
		return fateGone, through.name
	}
	for _, k := range d.cleared {
		if k.table == table && len(k.columns) == 1 && k.columns[0] == column {
			return fateCleared, k.name
		}
	}
	return fateKept, ""
}

// ---------------------------------------------------------------------------
// Where the code writes an agent's id into a column no foreign key stands on
// ---------------------------------------------------------------------------

// metadataAgentKeys reads the metadata argument of a call inside fn and
// returns the keys whose name holds "agent", each with the expression written
// under it, as agentId=agentID. The argument is a map written in the call, or a
// variable of fn that is given a map and, further on, single keys.
func metadataAgentKeys(fn *ast.FuncDecl, arg ast.Expr) string {
	var keys []string
	read := false
	add := func(key, value ast.Expr) {
		lit, ok := key.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return
		}
		name, err := strconv.Unquote(lit.Value)
		if err != nil || !strings.Contains(strings.ToLower(name), "agent") {
			return
		}
		keys = append(keys, name+"="+types.ExprString(value))
	}
	literal := func(e ast.Expr) {
		lit, ok := e.(*ast.CompositeLit)
		if !ok {
			return
		}
		read = true
		for _, el := range lit.Elts {
			if kv, ok := el.(*ast.KeyValueExpr); ok {
				add(kv.Key, kv.Value)
			}
		}
	}
	switch a := arg.(type) {
	case *ast.CompositeLit:
		literal(a)
	case *ast.Ident:
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			as, ok := n.(*ast.AssignStmt)
			if !ok {
				return true
			}
			for i, lhs := range as.Lhs {
				if i >= len(as.Rhs) {
					break
				}
				switch l := lhs.(type) {
				case *ast.Ident:
					if l.Name == a.Name {
						literal(as.Rhs[i])
					}
				case *ast.IndexExpr:
					if x, ok := l.X.(*ast.Ident); ok && x.Name == a.Name {
						add(l.Index, as.Rhs[i])
					}
				}
			}
			return true
		})
	}
	switch {
	case !read:
		return "metadata not read (" + types.ExprString(arg) + ")"
	case len(keys) == 0:
		return "no metadata key of an agent"
	}
	return "metadata " + strings.Join(keys, ", ")
}

// agentIDWrites reads the non-test Go files under apps/backend/internal and
// returns, each as one line of text that starts with its file:
//
//   - auditCalls: every call of LogAgentAction, every domain.AuditLog written
//     out with the field AgentID, and every assignment to the AgentID of a
//     variable or parameter of the function that holds a domain.AuditLog; the
//     first two with the expression given as the acting agent, the resource
//     type and id, and the metadata keys of an agent;
//   - eventWrites: every place a verification event is given its agent and its
//     initiator: a call of LogVerificationEvent, and a VerificationEvent or a
//     CreateVerificationEventRequest written out with one of those fields.
func agentIDWrites(t *testing.T) (auditCalls, eventWrites []string) {
	t.Helper()
	root, err := filepath.Abs(backendDir)
	if err != nil {
		t.Fatalf("reading the code: %v", err)
	}
	eventTypes := map[string]bool{
		"domain.VerificationEvent": true, "VerificationEvent": true,
		"application.CreateVerificationEventRequest": true, "CreateVerificationEventRequest": true,
	}
	auditTypes := map[string]bool{"domain.AuditLog": true, "AuditLog": true}
	// isAudit reports whether the expression is a domain.AuditLog or a pointer
	// to one, as a type or as a value written out or made with new.
	isAudit := func(e ast.Expr) bool {
		for {
			switch x := e.(type) {
			case *ast.StarExpr:
				e = x.X
				continue
			case *ast.UnaryExpr:
				e = x.X
				continue
			case *ast.ParenExpr:
				e = x.X
				continue
			case *ast.CompositeLit:
				return x.Type != nil && auditTypes[types.ExprString(x.Type)]
			case *ast.CallExpr:
				if fun, ok := x.Fun.(*ast.Ident); ok && fun.Name == "new" && len(x.Args) == 1 {
					return auditTypes[types.ExprString(x.Args[0])]
				}
				return false
			case *ast.Ident, *ast.SelectorExpr:
				return auditTypes[types.ExprString(x)]
			}
			return false
		}
	}
	err = filepath.WalkDir(internalDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if path != internalDir && (name == "testdata" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			return fmt.Errorf("parsing %s: %w", path, err)
		}
		abs, err := filepath.Abs(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, abs)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			// The names that hold an audit row in this function: a parameter
			// or a result of the type, a variable declared with it, and a
			// variable given one written out.
			holdsAudit := map[string]bool{}
			fieldNames := func(list *ast.FieldList) {
				if list == nil {
					return
				}
				for _, field := range list.List {
					if isAudit(field.Type) {
						for _, id := range field.Names {
							holdsAudit[id.Name] = true
						}
					}
				}
			}
			ast.Inspect(fn, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.FuncType:
					fieldNames(x.Params)
					fieldNames(x.Results)
				case *ast.ValueSpec:
					for i, id := range x.Names {
						if (x.Type != nil && isAudit(x.Type)) || (i < len(x.Values) && isAudit(x.Values[i])) {
							holdsAudit[id.Name] = true
						}
					}
				case *ast.AssignStmt:
					for i, lhs := range x.Lhs {
						if id, ok := lhs.(*ast.Ident); ok && i < len(x.Rhs) && isAudit(x.Rhs[i]) {
							holdsAudit[id.Name] = true
						}
					}
				}
				return true
			})
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.AssignStmt:
					for i, lhs := range x.Lhs {
						sel, ok := lhs.(*ast.SelectorExpr)
						if !ok || sel.Sel.Name != "AgentID" {
							continue
						}
						if id, ok := sel.X.(*ast.Ident); ok && holdsAudit[id.Name] {
							given := "a value of the statement"
							if i < len(x.Rhs) {
								given = types.ExprString(x.Rhs[i])
							}
							auditCalls = append(auditCalls, fmt.Sprintf("%s: domain.AuditLog, the AgentID of %s set to %s, not read", rel, id.Name, given))
						}
					}
				case *ast.CallExpr:
					sel, ok := x.Fun.(*ast.SelectorExpr)
					if !ok {
						return true
					}
					switch {
					case sel.Sel.Name == "LogAgentAction" && len(x.Args) == 9:
						auditCalls = append(auditCalls, fmt.Sprintf("%s: agent %s, resource %s %s, %s", rel,
							types.ExprString(x.Args[2]), types.ExprString(x.Args[4]), types.ExprString(x.Args[5]), metadataAgentKeys(fn, x.Args[8])))
					case sel.Sel.Name == "LogAgentAction":
						auditCalls = append(auditCalls, fmt.Sprintf("%s: a call of LogAgentAction with %d arguments, not read", rel, len(x.Args)))
					case sel.Sel.Name == "LogVerificationEvent" && len(x.Args) >= 11 && onlyWarningMarks(x.Args[11:]):
						eventWrites = append(eventWrites, fmt.Sprintf("%s: LogVerificationEvent, agent %s, initiator %s %s", rel,
							types.ExprString(x.Args[3]), types.ExprString(x.Args[8]), types.ExprString(x.Args[9])))
					case sel.Sel.Name == "LogVerificationEvent":
						eventWrites = append(eventWrites, fmt.Sprintf("%s: a call of LogVerificationEvent with %d arguments, not read", rel, len(x.Args)))
					}
				case *ast.CompositeLit:
					if x.Type != nil && auditTypes[types.ExprString(x.Type)] {
						fields := map[string]ast.Expr{}
						for _, el := range x.Elts {
							kv, ok := el.(*ast.KeyValueExpr)
							if !ok {
								// Written without field names: which value is
								// the agent's is not read.
								auditCalls = append(auditCalls, fmt.Sprintf("%s: domain.AuditLog written without field names, not read", rel))
								return true
							}
							if key, ok := kv.Key.(*ast.Ident); ok {
								fields[key.Name] = kv.Value
							}
						}
						if fields["AgentID"] == nil {
							return true // a row with no acting agent
						}
						text := func(name string) string {
							if fields[name] == nil {
								return "none"
							}
							return types.ExprString(fields[name])
						}
						metadata := "no metadata"
						if fields["Metadata"] != nil {
							metadata = metadataAgentKeys(fn, fields["Metadata"])
						}
						auditCalls = append(auditCalls, fmt.Sprintf("%s: domain.AuditLog, agent %s, resource %s %s, %s", rel,
							text("AgentID"), text("ResourceType"), text("ResourceID"), metadata))
						return true
					}
					if x.Type == nil || !eventTypes[types.ExprString(x.Type)] {
						return true
					}
					fields := map[string]string{"AgentID": "none", "InitiatorType": "none", "InitiatorID": "none"}
					named := false
					for _, el := range x.Elts {
						kv, ok := el.(*ast.KeyValueExpr)
						if !ok {
							continue
						}
						if key, ok := kv.Key.(*ast.Ident); ok && fields[key.Name] != "" {
							fields[key.Name] = types.ExprString(kv.Value)
							named = true
						}
					}
					if named {
						eventWrites = append(eventWrites, fmt.Sprintf("%s: %s, agent %s, initiator %s %s", rel,
							types.ExprString(x.Type), fields["AgentID"], fields["InitiatorType"], fields["InitiatorID"]))
					}
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatalf("reading the code: %v", err)
	}
	sort.Strings(auditCalls)
	sort.Strings(eventWrites)
	return auditCalls, eventWrites
}

// agentDeleteSample is a small schema written the ways the migrations write
// theirs, which no program applies. holdReaderOnSample reads it with the
// readers above, so a reader that stops following one of these forms fails the
// test here and not by reading the real migrations as safer than they are.
const agentDeleteSample = `
CREATE TABLE IF NOT EXISTS things (id UUID PRIMARY KEY);
CREATE TABLE IF NOT EXISTS notes (
    id UUID PRIMARY KEY,
    thing_id UUID NOT NULL REFERENCES things(id) ON DELETE CASCADE,
    amount DECIMAL(5,2) DEFAULT 0.00,
    about UUID
);
CREATE TABLE lines (
    id UUID PRIMARY KEY,
    note_id UUID,
    CONSTRAINT lines_note FOREIGN KEY (note_id) REFERENCES notes (id) ON DELETE CASCADE
);
CREATE TABLE marks (
    id UUID PRIMARY KEY,
    thing_id UUID REFERENCES public.things(id) ON DELETE CASCADE,
    other_id UUID REFERENCES things(id)
);
CREATE TABLE logs (id UUID PRIMARY KEY, thing_id UUID REFERENCES things(id) ON DELETE CASCADE, about UUID);
ALTER TABLE logs ADD COLUMN IF NOT EXISTS actor_id UUID REFERENCES things(id) ON DELETE SET NULL;
ALTER TABLE logs ADD COLUMN IF NOT EXISTS actor_id UUID REFERENCES things(id) ON DELETE CASCADE;
-- Dropped by a name read from the catalog, and added again with another rule.
DO $$
BEGIN
    EXECUTE format('ALTER TABLE %s DROP CONSTRAINT %I', 'logs', 'logs_thing_id_fkey');
END
$$;
ALTER TABLE logs
    ADD CONSTRAINT logs_thing_id_fkey
        FOREIGN KEY (thing_id) REFERENCES things(id) ON DELETE SET NULL;
ALTER TABLE marks DROP CONSTRAINT IF EXISTS marks_other_id_fkey;
ALTER TABLE marks ADD FOREIGN KEY (other_id) REFERENCES things(id) ON DELETE RESTRICT;
CREATE TABLE gone (id UUID PRIMARY KEY, thing_id UUID REFERENCES things(id) ON DELETE CASCADE);
DROP TABLE IF EXISTS gone;
CREATE TRIGGER trg_logs_any BEFORE UPDATE ON logs FOR EACH ROW EXECUTE FUNCTION f();
CREATE TRIGGER trg_logs_about BEFORE INSERT OR UPDATE OF about, id ON logs FOR EACH ROW EXECUTE FUNCTION f();
CREATE TRIGGER trg_things_gone AFTER DELETE ON things FOR EACH ROW EXECUTE FUNCTION f();
CREATE TRIGGER trg_dropped AFTER DELETE ON things FOR EACH ROW EXECUTE FUNCTION f();
DROP TRIGGER IF EXISTS trg_dropped ON things;
`

func holdReaderOnSample(t *testing.T) {
	t.Helper()
	f, g := foreignKeys{}, triggers{}
	toks := lex(agentDeleteSample)
	f.apply(toks)
	g.apply(toks)
	d := f.deletionOf("things")

	var got []string
	for table, k := range d.gone {
		got = append(got, "gone "+table+" by "+k.name)
	}
	for _, k := range d.cleared {
		got = append(got, "cleared "+k.String())
	}
	for _, k := range d.refusing {
		got = append(got, "refusing "+k.String())
	}
	for table, trs := range g {
		for _, tr := range trs {
			events := make([]string, 0, len(tr.events))
			for e := range tr.events {
				events = append(events, e)
			}
			sort.Strings(events)
			got = append(got, fmt.Sprintf("trigger %s.%s on %s of %s", table, tr.name, strings.Join(events, "+"), strings.Join(tr.updateOf, "+")))
		}
	}
	sort.Strings(got)
	want := []string{
		"cleared logs(actor_id) -> things ON DELETE SET NULL [logs_actor_id_fkey]",
		"cleared logs(thing_id) -> things ON DELETE SET NULL [logs_thing_id_fkey]",
		"gone lines by lines_note",
		"gone marks by marks_thing_id_fkey",
		"gone notes by notes_thing_id_fkey",
		"trigger logs.trg_logs_about on insert+update of about+id",
		"trigger logs.trg_logs_any on update of ",
		"trigger things.trg_things_gone on delete of ",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("the readers of this file read their own sample wrongly, so what they read from the migrations cannot be held.\nread:\n  %s\nwant:\n  %s",
			strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	if fate, by := agentDeleteFate(f, d, "logs", "about"); fate != fateKept || by != "" {
		t.Fatalf("the sample's logs.about, a column no foreign key stands on, reads as %q by %q", fate, by)
	}
}

// TestAgentDeleteKeepsAuditRows holds that the audit rows written about an
// agent are still there after the agent is deleted and still give the agent's
// id, and holds the lists above of what does go or is cut loose: see the top
// of this file.
func TestAgentDeleteKeepsAuditRows(t *testing.T) {
	holdReaderOnSample(t)

	f, g, files, err := constraintsAfter(migrationsDir)
	if err != nil {
		t.Fatalf("reading the migrations: %v", err)
	}
	if len(f["agents"]) == 0 || len(f["audit_logs"]) == 0 {
		t.Fatalf("the %d migration files under apps/backend/migrations leave no foreign key on agents or on audit_logs: the reader read nothing to hold", files)
	}
	tables := migratedSchema(t)
	d := f.deletionOf("agents")

	// Two foreign keys on one column to one table would be a constraint the
	// reader did not see dropped, and its rule could be either.
	once := map[string]string{}
	for _, k := range f.all() {
		at := k.table + "(" + strings.Join(k.columns, ", ") + ") -> " + k.refers
		if first, twice := once[at]; twice {
			t.Errorf("the migrations read as leaving two foreign keys %s, %s and %s: the reader cannot tell which stands", at, first, k.name)
		}
		once[at] = k.name
	}

	// The audit rows are still there. No chain of ON DELETE CASCADE leads from
	// agents to audit_logs, and nothing refuses the delete.
	if k := d.gone["audit_logs"]; k != nil {
		t.Errorf("audit rows go with an agent's delete: %s", k)
	}
	for _, k := range d.refusing {
		t.Errorf("a delete of an agent is refused while a row points at what goes: %s", k)
	}

	// They still give the agent's id: resource_id stands, and no foreign key
	// stands on it that could delete the row or clear the column.
	audit := tables["audit_logs"]
	if audit == nil || !audit.columns["resource_id"] || !audit.columns["agent_id"] {
		t.Fatalf("the migrations leave audit_logs without resource_id or agent_id: the audit rows no longer name an agent as this test reads them")
	}
	for _, k := range f.all() {
		for _, c := range k.columns {
			if k.table == "audit_logs" && c == "resource_id" {
				t.Errorf("a foreign key stands on audit_logs.resource_id, the column that gives the agent's id after the delete: %s", k)
			}
		}
	}

	// No trigger rewrites them in the delete.
	var fires []string
	for table, trs := range g {
		for _, tr := range trs {
			switch {
			case table == d.of || d.gone[table] != nil:
				if tr.events["delete"] {
					fires = append(fires, table+"."+tr.name)
				}
			case tr.events["update"]:
				for _, k := range d.cleared {
					if k.table != table {
						continue
					}
					hit := len(tr.updateOf) == 0
					for _, c := range tr.updateOf {
						hit = hit || c == k.columns[0]
					}
					if hit {
						fires = append(fires, table+"."+tr.name)
						break
					}
				}
			}
		}
	}
	sort.Strings(fires)
	holdList(t, "agentDeleteTriggers", "a trigger fires in the statement that deletes an agent", agentDeleteTriggers, fires)
	for _, name := range fires {
		if strings.HasPrefix(name, "audit_logs.") || strings.HasPrefix(name, d.of+".") {
			t.Errorf("the trigger %s fires when an agent is deleted, on the agent's row or on its audit rows: what it does to the audit rows is not read here, so this test can no longer say they are kept", name)
		}
	}
	// Nor a verification event: the update that sets agent_id to NULL fires
	// no trigger, so initiator_id is left as it was written.
	for _, name := range fires {
		if strings.HasPrefix(name, "verification_events.") {
			t.Errorf("the trigger %s fires when an agent is deleted, on the agent's verification events: what it does to initiator_id is not read here, so this test can no longer say an event the agent started still gives the agent's id", name)
		}
	}

	// The code. One statement deletes an agent, and no statement of the
	// backend deletes or changes an audit row; every statement that writes one
	// writes resource_id.
	var deleting []string
	inserts, eventInserts := 0, 0
	for _, s := range codeStatements(t) {
		// An audit row is written with its metadata.
		if namesTable(s.toks, "audit_logs", "insert", "into") && !namesWord(s.toks, "metadata") {
			t.Errorf("%s:%d: a statement writes an audit row without metadata, where the rows agentActionAuditRows marks so give an agent's id after the agent is deleted", s.file, s.line)
		}
		// A verification event is written with initiator_id, and no statement
		// of the backend rewrites that column.
		if namesTable(s.toks, "verification_events", "insert", "into") {
			eventInserts++
			if !namesWord(s.toks, "initiator_id") {
				t.Errorf("%s:%d: a statement writes a verification event without initiator_id, the column that gives the agent's id after the agent is deleted", s.file, s.line)
			}
		}
		if namesTable(s.toks, "verification_events", "update") && namesWord(s.toks, "initiator_id") {
			t.Errorf("%s:%d: a statement that changes rows of verification_events names initiator_id: this test holds that the code leaves the column as it was written", s.file, s.line)
		}
		if namesTable(s.toks, "agents", "delete", "from") {
			deleting = append(deleting, s.file)
		}
		if namesTable(s.toks, "audit_logs", "delete", "from") || namesTable(s.toks, "audit_logs", "update") {
			t.Errorf("%s:%d: a statement deletes or changes rows of audit_logs: this test holds that an audit row, once written, is left as it is by the code", s.file, s.line)
		}
		if namesTable(s.toks, "audit_logs", "insert", "into") {
			inserts++
			writes := false
			for _, tk := range s.toks {
				writes = writes || tk.is("resource_id")
			}
			if !writes {
				t.Errorf("%s:%d: a statement writes an audit row without resource_id, the column that gives the agent's id after the agent is deleted", s.file, s.line)
			}
		}
	}
	if inserts == 0 {
		t.Errorf("no statement under apps/backend/internal writes a row of audit_logs: the audit rows this test is about are not written as it reads them")
	}
	if eventInserts == 0 {
		t.Errorf("no statement under apps/backend/internal writes a row of verification_events: the events this test is about are not written as it reads them")
	}
	sort.Strings(deleting)
	holdList(t, "agentDeleteStatementFiles", "a statement deletes rows of agents", agentDeleteStatementFiles, deleting)

	// The verification events an agent started give the agent's id in
	// initiator_id: every place that gives an event its agent and its
	// initiator is listed with what it writes, and one at least writes the
	// agent's id.
	auditCalls, eventWrites := agentIDWrites(t)

	// The audit rows written with the agent that acted in agent_id: every
	// place agentIDWrites finds that gives an audit row its AgentID is listed
	// with where its row names an agent once agent_id is NULL.
	var listedCalls, lost []string
	inMetadata := 0
	for _, r := range agentActionAuditRows {
		listedCalls = append(listedCalls, r.call)
		// A metadata key that holds an id: its name ends in Id, as agentId.
		// agentName and agentStatus are keys of an agent and hold no id.
		idKey := strings.Contains(r.call, "Id=")
		sameAsAgent := auditResourceIsAgent(r.call)
		switch r.where {
		case auditNamesInResource:
		case auditNamesInMetadata:
			inMetadata++
			if !idKey {
				t.Errorf("agentActionAuditRows says the row of %q names an agent in its metadata, and the call writes no agent's id there", r.call)
			}
		case auditNamesNowhere:
			lost = append(lost, r.call[:strings.Index(r.call, ":")])
			if idKey {
				t.Errorf("agentActionAuditRows says the row of %q names an agent nowhere, and the place writes an agent's id in its metadata", r.call)
			}
		case auditPassesOn:
			if r.call != auditLogAgentActionRow {
				t.Errorf("agentActionAuditRows says of %q that it writes what its caller gave: that is LogAgentAction alone, whose callers are listed", r.call)
			}
		default:
			t.Errorf("agentActionAuditRows gives %q for %q, which is none of the places a row can name an agent", r.where, r.call)
		}
		if sameAsAgent && r.where != auditNamesInResource && r.where != auditPassesOn {
			t.Errorf("agentActionAuditRows gives %q for %q, whose resource id is the expression given as the acting agent: the row names the agent in resource_id", r.where, r.call)
		}
	}
	holdList(t, "agentActionAuditRows", "the code writes an audit row with the agent that acted in agent_id", listedCalls, auditCalls)
	// The rows that keep the agent's id in no column, by the file that writes
	// each: exactly these.
	sort.Strings(lost)
	holdList(t, "agentAuditRowsLosingID", "agentActionAuditRows marks a row as naming the agent nowhere", agentAuditRowsLosingID, lost)
	if inMetadata == 0 {
		t.Errorf("agentRecordTables lists audit_logs.metadata as giving an agent's id, and agentActionAuditRows has no call that writes one there")
	}
	var listedEvents []string
	keeping := 0
	for _, w := range agentEventWrites {
		listedEvents = append(listedEvents, w.write)
		switch w.after {
		case eventKeepsID:
			keeping++
			if !strings.HasSuffix(w.write, " &agentID") || !strings.Contains(w.write, ", agent agentID, ") {
				t.Errorf("agentEventWrites says of %q that its initiator_id is the agent's id, and it does not give the event's own agent as the initiator", w.write)
			}
		case eventLosesID:
			if !strings.HasSuffix(w.write, " nil") && !strings.HasSuffix(w.write, " none") {
				t.Errorf("agentEventWrites says of %q that it writes no initiator id, and it gives one", w.write)
			}
		case eventPassesOn, eventNoAgent:
		default:
			t.Errorf("agentEventWrites gives %q for %q, which is none of the four things an event can say of its agent", w.after, w.write)
		}
	}
	holdList(t, "agentEventWrites", "the code gives a verification event its agent and its initiator", listedEvents, eventWrites)
	if keeping == 0 {
		t.Errorf("agentRecordTables lists verification_events.initiator_id as giving the agent's id, and agentEventWrites has no place that writes the agent's id there")
	}

	// Every foreign key to agents, with its rule.
	var listedKeys, foundKeys []string
	for _, k := range agentDeleteForeignKeys {
		listedKeys = append(listedKeys, fmt.Sprintf("%s(%s) -> agents ON DELETE %s [%s_%s_fkey]", k.table, k.column, k.rule, k.table, k.column))
	}
	for _, k := range f.all() {
		if k.refers == "agents" {
			foundKeys = append(foundKeys, k.String())
		}
	}
	holdList(t, "agentDeleteForeignKeys", "the migrations leave a foreign key to agents", listedKeys, foundKeys)

	// The tables that go through another table.
	var listedThrough, foundThrough []string
	for table, name := range agentDeleteThrough {
		listedThrough = append(listedThrough, table+" by "+name)
	}
	for table, k := range d.gone {
		if k.refers != d.of {
			foundThrough = append(foundThrough, table+" by "+k.name)
		}
	}
	sort.Strings(foundThrough)
	holdList(t, "agentDeleteThrough", "rows go with an agent through another table", listedThrough, foundThrough)

	// The records about an agent: each as the list says, and the gaps exactly
	// the known ones.
	var listedGaps, foundGaps []string
	for _, gp := range agentDeleteKnownGaps {
		listedGaps = append(listedGaps, fmt.Sprintf("%s.%s %s, by %s", gp.table, gp.column, gp.what, gp.constraint))
	}
	for _, r := range agentRecordTables {
		rel := tables[r.table]
		if rel == nil || (!rel.open && !rel.columns[r.column]) {
			t.Errorf("agentRecordTables lists %s.%s, which the migrations do not leave standing: delete or correct the entry", r.table, r.column)
			continue
		}
		fate, constraint := agentDeleteFate(f, d, r.table, r.column)
		if fate != r.fate {
			t.Errorf("agentRecordTables says a row of %s %s (by %s); by the migrations it %s", r.table, r.fate, r.column, fate)
		}
		if fate != fateKept {
			foundGaps = append(foundGaps, fmt.Sprintf("%s.%s %s, by %s", r.table, r.column, fate, constraint))
		}
	}
	holdList(t, "agentDeleteKnownGaps", "a record about an agent does not survive the agent's delete with its id", listedGaps, foundGaps)

	if t.Failed() {
		return
	}
	kept, cleared, gone := 0, 0, 0
	for _, r := range agentRecordTables {
		switch r.fate {
		case fateKept:
			kept++
		case fateCleared:
			cleared++
		case fateGone:
			gone++
		}
	}
	t.Logf("after an agent's delete: audit rows stay and give the agent's id in resource_id; of %d record columns in %d migrations, %d stay with the id, %d stay with the column NULL, %d go with the agent",
		len(agentRecordTables), files, kept, cleared, gone)
}

// onlyWarningMarks reports whether every argument a call of
// LogVerificationEvent gives after its eleven named ones is a call of
// LetThroughWithWarning, the mark that sets the event's warning flag and
// neither its agent nor its initiator. A call with any other mark is not read.
func onlyWarningMarks(marks []ast.Expr) bool {
	for _, mark := range marks {
		call, ok := mark.(*ast.CallExpr)
		if !ok {
			return false
		}
		name := ""
		switch fn := call.Fun.(type) {
		case *ast.SelectorExpr:
			name = fn.Sel.Name
		case *ast.Ident:
			name = fn.Name
		}
		if name != "LetThroughWithWarning" {
			return false
		}
	}
	return true
}
