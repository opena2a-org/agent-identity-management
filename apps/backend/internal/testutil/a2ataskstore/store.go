// Package a2ataskstore models, behind database/sql, the four tables an A2A
// task state report reads and writes: a2a_tasks, a2a_trust_scores,
// a2a_peer_trust and a2a_cross_org_task_reports. The tests of A2AService.UpdateA2ATaskState and of its
// handler run the real repositories over it.
//
// It answers the statements of that path only: the task read by ID, the task
// state update, the task counter upsert, the peer row read and upsert and the
// cross-organization report upsert; and the trust score read by agent, which
// the agent card makes. Any other statement is refused and kept in Refused, so a statement that changes
// shape fails a test instead of matching no row.
//
// The database's trigger on a2a_peer_trust is modelled too: a peer row that is
// written sets peer_trust_average and unique_peers_count on the
// a2a_trust_scores row of the peer row's agent, and makes that row when there
// is none.
//
// Transactions are modelled one at a time: a second one waits for the first to
// end, and a rollback takes back what its transaction wrote. A read outside a
// transaction does not wait.
package a2ataskstore

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// Task is an a2a_tasks row.
type Task struct {
	ID            uuid.UUID
	ClientAgentID uuid.UUID
	RemoteAgentID uuid.UUID
	State         domain.A2ATaskState
	CreatedAt     time.Time
	StartedAt     *time.Time
	CompletedAt   *time.Time
	DurationMs    int64
	ErrorCode     string
	ErrorMessage  string
}

// Score is an a2a_trust_scores row.
type Score struct {
	TotalTasksAsClient int
	TotalTasksAsRemote int
	TasksCompleted     int
	TasksFailed        int
	DataPoints         int
	PeerTrustAverage   *float64
	UniquePeersCount   int
}

// Peer is an a2a_peer_trust row.
type Peer struct {
	ID                      uuid.UUID
	AgentID                 uuid.UUID
	PeerAgentID             uuid.UUID
	TasksInitiated          int64
	TasksInitiatedCompleted int64
	TasksInitiatedFailed    int64
	TasksReceived           int64
	TasksReceivedCompleted  int64
	TasksReceivedFailed     int64
	SuccessRate             *float64
	PeerTrustScore          *float64
	TrustComputedAt         *time.Time
	TrustDataPoints         int64
	FirstInteractionAt      *time.Time
	LastInteractionAt       *time.Time
	CreatedAt               time.Time
	UpdatedAt               time.Time
}

// Report is an a2a_cross_org_task_reports row.
type Report struct {
	TasksCompleted int
	TasksFailed    int
}

// The statements the model answers, as a test names one to fail.
const (
	TaskRead     = "task read"
	TaskWrite    = "task write"
	CounterWrite = "counter write"
	PeerRead     = "peer read"
	PeerWrite    = "peer write"
	ReportWrite  = "cross-organization report write"
	Commit       = "commit"
)

type peerKey struct{ agent, peer uuid.UUID }

// Store holds the rows. Its zero value is not usable; call New.
type Store struct {
	mu     sync.Mutex
	tasks  map[uuid.UUID]*Task
	scores map[uuid.UUID]*Score
	peers  map[peerKey]*Peer
	// reports holds a2a_cross_org_task_reports, and orgs the organization of
	// each agent a test placed in one.
	reports map[uuid.UUID]*Report
	orgs    map[uuid.UUID]uuid.UUID

	// txMu is held by the open transaction.
	txMu sync.Mutex

	statements int
	writes     int
	refused    []string
	fail       map[string]error

	// BeforeTaskWrite, when set, runs before each task update is applied,
	// outside the store's lock: a test uses it to change the task between
	// the service's read and its write, as a second report would.
	BeforeTaskWrite func()
}

// New returns an empty store.
func New() *Store {
	return &Store{
		tasks:   map[uuid.UUID]*Task{},
		scores:  map[uuid.UUID]*Score{},
		peers:   map[peerKey]*Peer{},
		reports: map[uuid.UUID]*Report{},
		orgs:    map[uuid.UUID]uuid.UUID{},
		fail:    map[string]error{},
	}
}

// DB opens the store as a database.
func (s *Store) DB() *sql.DB { return sql.OpenDB(connector{s}) }

// AddTask stores a task between client and remote in state and returns its ID.
func (s *Store) AddTask(client, remote uuid.UUID, state domain.A2ATaskState) uuid.UUID {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := uuid.New()
	s.tasks[id] = &Task{ID: id, ClientAgentID: client, RemoteAgentID: remote, State: state, CreatedAt: time.Now().UTC()}
	return id
}

// SetOrganization places an agent in an organization. Two agents are of
// different organizations only when both were placed.
func (s *Store) SetOrganization(agent, org uuid.UUID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.orgs[agent] = org
}

// Report returns a copy of the agent's a2a_cross_org_task_reports row, and
// whether there is one.
func (s *Store) Report(agent uuid.UUID) (Report, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok := s.reports[agent]
	if !ok {
		return Report{}, false
	}
	return *row, true
}

// PutScore stores a trust score row as it is.
func (s *Store) PutScore(agent uuid.UUID, score Score) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.scores[agent] = &score
}

// SetTaskState writes a task's state as another report would have.
func (s *Store) SetTaskState(id uuid.UUID, state domain.A2ATaskState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tasks[id].State = state
}

// PutPeer stores a peer row as it is.
func (s *Store) PutPeer(p Peer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p.ID == uuid.Nil {
		p.ID = uuid.New()
	}
	s.peers[peerKey{p.AgentID, p.PeerAgentID}] = &p
}

// Task returns a copy of the task row.
func (s *Store) Task(id uuid.UUID) Task {
	s.mu.Lock()
	defer s.mu.Unlock()
	return *s.tasks[id]
}

// Score returns a copy of the agent's a2a_trust_scores row, and whether there
// is one.
func (s *Store) Score(agent uuid.UUID) (Score, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok := s.scores[agent]
	if !ok {
		return Score{}, false
	}
	return *row, true
}

// Peer returns a copy of agent's peer row for peer, and whether there is one.
func (s *Store) Peer(agent, peer uuid.UUID) (Peer, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok := s.peers[peerKey{agent, peer}]
	if !ok {
		return Peer{}, false
	}
	return *row, true
}

// PeerRows is the number of a2a_peer_trust rows.
func (s *Store) PeerRows() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.peers)
}

// ScoreRows is the number of a2a_trust_scores rows.
func (s *Store) ScoreRows() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.scores)
}

// Statements is the number of statements the store has been sent.
func (s *Store) Statements() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.statements
}

// Writes is the number of statements that changed a row and were not rolled
// back.
func (s *Store) Writes() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writes
}

// Refused holds each statement the model does not know.
func (s *Store) Refused() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.refused...)
}

// Fail makes each later statement of the named kind fail with err; a nil err
// lets it through again.
func (s *Store) Fail(statement string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		delete(s.fail, statement)
		return
	}
	s.fail[statement] = err
}

type connector struct{ store *Store }

func (c connector) Connect(context.Context) (driver.Conn, error) { return &conn{store: c.store}, nil }
func (c connector) Driver() driver.Driver                        { return drv{} }

type drv struct{}

func (drv) Open(string) (driver.Conn, error) {
	return nil, errors.New("a2ataskstore is opened with Store.DB")
}

type conn struct {
	store *Store
	tx    *tx
}

func (*conn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("a2ataskstore prepares no statement")
}
func (*conn) Close() error { return nil }
func (c *conn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}
func (c *conn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	c.store.txMu.Lock()
	c.tx = &tx{conn: c}
	return c.tx, nil
}

// tx is the open transaction: undo takes back its writes, last one first.
type tx struct {
	conn *conn
	undo []func()
}

func (t *tx) Commit() error {
	s := t.conn.store
	s.mu.Lock()
	err := s.fail[Commit]
	s.mu.Unlock()
	if err != nil {
		_ = t.Rollback()
		return err
	}
	t.end()
	return nil
}

func (t *tx) Rollback() error {
	s := t.conn.store
	s.mu.Lock()
	for i := len(t.undo) - 1; i >= 0; i-- {
		t.undo[i]()
	}
	s.mu.Unlock()
	t.end()
	return nil
}

func (t *tx) end() {
	t.conn.tx = nil
	t.conn.store.txMu.Unlock()
}

// wrote counts one statement that changed a row.
func (c *conn) wrote() {
	c.store.writes++
	if c.tx != nil {
		c.tx.undo = append(c.tx.undo, func() { c.store.writes-- })
	}
}

// keep records the row rows holds for key, so that a rollback puts it back.
func keep[K comparable, V any](c *conn, rows map[K]*V, key K) {
	if c.tx == nil {
		return
	}
	row, ok := rows[key]
	if !ok {
		c.tx.undo = append(c.tx.undo, func() { delete(rows, key) })
		return
	}
	before := *row
	c.tx.undo = append(c.tx.undo, func() { rows[key] = &before })
}

func has(query string, parts ...string) bool {
	flat := strings.Join(strings.Fields(query), " ")
	for _, part := range parts {
		if !strings.Contains(flat, part) {
			return false
		}
	}
	return true
}

func (s *Store) refuse(query string) error {
	s.refused = append(s.refused, query)
	return fmt.Errorf("a2ataskstore: a statement the model does not know: %s", strings.Join(strings.Fields(query), " "))
}

func (c *conn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	s := c.store
	s.mu.Lock()
	defer s.mu.Unlock()
	s.statements++
	switch {
	case has(query, "SELECT", "FROM a2a_tasks WHERE id = $1"):
		if err := s.fail[TaskRead]; err != nil {
			return nil, err
		}
		task, ok := s.tasks[argUUID(args[0])]
		if !ok {
			return &rows{}, nil
		}
		return &rows{rows: [][]driver.Value{{
			task.ID.String(), "external-" + task.ID.String()[:8], nil,
			task.ClientAgentID.String(), task.RemoteAgentID.String(), nil,
			string(task.State), task.CreatedAt, timeValue(task.StartedAt), timeValue(task.CompletedAt),
			intValue(task.DurationMs), nil, nil, nil, nil, int64(0),
			stringValue(task.ErrorCode), stringValue(task.ErrorMessage),
		}}}, nil

	case has(query, "SELECT agent_id, total_tasks_as_client,", "FROM a2a_trust_scores WHERE agent_id = $1"):
		agent := argUUID(args[0])
		row, ok := s.scores[agent]
		if !ok {
			return &rows{}, nil
		}
		return &rows{rows: [][]driver.Value{{
			agent.String(), int64(row.TotalTasksAsClient), int64(row.TotalTasksAsRemote),
			int64(row.TasksCompleted), int64(row.TasksFailed), int64(0),
			nil, nil, nil,
			nil, floatValue(row.PeerTrustAverage), int64(row.UniquePeersCount),
			int64(0), int64(0),
			nil, int64(row.DataPoints), time.Time{}, time.Time{},
		}}}, nil

	case has(query, "SELECT", "FROM a2a_peer_trust WHERE agent_id = $1 AND peer_agent_id = $2"):
		if err := s.fail[PeerRead]; err != nil {
			return nil, err
		}
		p, ok := s.peers[peerKey{argUUID(args[0]), argUUID(args[1])}]
		if !ok {
			return &rows{}, nil
		}
		return &rows{rows: [][]driver.Value{{
			p.ID.String(), p.AgentID.String(), p.PeerAgentID.String(),
			p.TasksInitiated, p.TasksInitiatedCompleted, p.TasksInitiatedFailed,
			p.TasksReceived, p.TasksReceivedCompleted, p.TasksReceivedFailed,
			floatValue(p.SuccessRate), nil, nil,
			floatValue(p.PeerTrustScore), timeValue(p.TrustComputedAt), p.TrustDataPoints,
			timeValue(p.FirstInteractionAt), timeValue(p.LastInteractionAt), p.CreatedAt, p.UpdatedAt,
		}}}, nil

	case has(query, "INSERT INTO a2a_peer_trust", "ON CONFLICT (agent_id, peer_agent_id) DO UPDATE", "RETURNING id, created_at, updated_at"):
		if err := s.fail[PeerWrite]; err != nil {
			return nil, err
		}
		if len(args) != 19 {
			return nil, s.refuse(query)
		}
		key := peerKey{argUUID(args[1]), argUUID(args[2])}
		keep(c, s.peers, key)
		keep(c, s.scores, key.agent)
		now := argTime(args[18])
		p, ok := s.peers[key]
		if !ok {
			p = &Peer{ID: argUUID(args[0]), AgentID: key.agent, PeerAgentID: key.peer, FirstInteractionAt: argTime(args[15]), CreatedAt: *now}
			s.peers[key] = p
		}
		p.TasksInitiated, p.TasksInitiatedCompleted, p.TasksInitiatedFailed = argInt(args[3]), argInt(args[4]), argInt(args[5])
		p.TasksReceived, p.TasksReceivedCompleted, p.TasksReceivedFailed = argInt(args[6]), argInt(args[7]), argInt(args[8])
		p.SuccessRate, p.PeerTrustScore = argFloat(args[9]), argFloat(args[12])
		p.TrustComputedAt, p.TrustDataPoints = argTime(args[13]), argInt(args[14])
		p.LastInteractionAt, p.UpdatedAt = argTime(args[16]), *now
		c.wrote()
		s.recomputePeerAggregates(key.agent)
		return &rows{rows: [][]driver.Value{{p.ID.String(), p.CreatedAt, p.UpdatedAt}}}, nil
	}
	return nil, s.refuse(query)
}

// recomputePeerAggregates is the trigger on a2a_peer_trust: the trust score
// row of the peer row's agent takes the average of its scored peer rows and
// the number of its peers, and is made when there is none.
func (s *Store) recomputePeerAggregates(agent uuid.UUID) {
	var sum float64
	var scored, peers int
	for key, p := range s.peers {
		if key.agent != agent {
			continue
		}
		peers++
		if p.PeerTrustScore != nil {
			sum += *p.PeerTrustScore
			scored++
		}
	}
	row, ok := s.scores[agent]
	if !ok {
		row = &Score{}
		s.scores[agent] = row
	}
	row.UniquePeersCount = peers
	row.PeerTrustAverage = nil
	if scored > 0 {
		avg := sum / float64(scored)
		row.PeerTrustAverage = &avg
	}
}

func (c *conn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	s := c.store
	taskWrite := has(query, "UPDATE a2a_tasks SET", "WHERE id = $7 AND state = $8") && len(args) == 8
	if taskWrite && s.BeforeTaskWrite != nil {
		s.BeforeTaskWrite()
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.statements++
	switch {
	case taskWrite:
		if err := s.fail[TaskWrite]; err != nil {
			return nil, err
		}
		id := argUUID(args[6])
		task, ok := s.tasks[id]
		if !ok || string(task.State) != argString(args[7]) {
			return driver.RowsAffected(0), nil
		}
		keep(c, s.tasks, id)
		task.State = domain.A2ATaskState(argString(args[0]))
		task.StartedAt, task.CompletedAt = argTime(args[1]), argTime(args[2])
		task.DurationMs = argInt(args[3])
		task.ErrorCode, task.ErrorMessage = argString(args[4]), argString(args[5])
		c.wrote()
		return driver.RowsAffected(1), nil

	case has(query, "INSERT INTO a2a_trust_scores (agent_id, total_tasks_as_client,", "VALUES ($1, 1, $2, $3, 1, $4, $4)",
		"ON CONFLICT (agent_id) DO UPDATE",
		"total_tasks_as_client = a2a_trust_scores.total_tasks_as_client + 1",
		"tasks_completed = a2a_trust_scores.tasks_completed + EXCLUDED.tasks_completed",
		"tasks_failed = a2a_trust_scores.tasks_failed + EXCLUDED.tasks_failed"):
		if err := s.fail[CounterWrite]; err != nil {
			return nil, err
		}
		agent := argUUID(args[0])
		keep(c, s.scores, agent)
		row, ok := s.scores[agent]
		if !ok {
			row = &Score{}
			s.scores[agent] = row
		}
		row.TotalTasksAsClient++
		row.TasksCompleted += int(argInt(args[1]))
		row.TasksFailed += int(argInt(args[2]))
		row.DataPoints++
		c.wrote()
		return driver.RowsAffected(1), nil

	case has(query, "INSERT INTO a2a_cross_org_task_reports", "remote.organization_id <> client.organization_id",
		"ON CONFLICT (agent_id) DO UPDATE",
		"tasks_completed = a2a_cross_org_task_reports.tasks_completed + EXCLUDED.tasks_completed",
		"tasks_failed = a2a_cross_org_task_reports.tasks_failed + EXCLUDED.tasks_failed"):
		if err := s.fail[ReportWrite]; err != nil {
			return nil, err
		}
		remote := argUUID(args[0])
		remoteOrg, remotePlaced := s.orgs[remote]
		clientOrg, clientPlaced := s.orgs[argUUID(args[1])]
		if !remotePlaced || !clientPlaced || remoteOrg == clientOrg {
			return driver.RowsAffected(0), nil
		}
		keep(c, s.reports, remote)
		row, ok := s.reports[remote]
		if !ok {
			row = &Report{}
			s.reports[remote] = row
		}
		row.TasksCompleted += int(argInt(args[2]))
		row.TasksFailed += int(argInt(args[3]))
		c.wrote()
		return driver.RowsAffected(1), nil
	}
	return nil, s.refuse(query)
}

type rows struct {
	rows [][]driver.Value
	next int
}

// Columns names as many columns as the row holds; the repositories scan by
// position.
func (r *rows) Columns() []string {
	if len(r.rows) == 0 {
		return []string{"none"}
	}
	names := make([]string, len(r.rows[0]))
	for i := range names {
		names[i] = fmt.Sprintf("c%d", i)
	}
	return names
}

func (r *rows) Close() error { return nil }

func (r *rows) Next(dest []driver.Value) error {
	if r.next >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.next])
	r.next++
	return nil
}

func argString(arg driver.NamedValue) string {
	switch v := arg.Value.(type) {
	case string:
		return v
	case []byte:
		return string(v)
	}
	return ""
}

func argUUID(arg driver.NamedValue) uuid.UUID {
	id, _ := uuid.Parse(argString(arg))
	return id
}

func argInt(arg driver.NamedValue) int64 {
	v, _ := arg.Value.(int64)
	return v
}

func argFloat(arg driver.NamedValue) *float64 {
	v, ok := arg.Value.(float64)
	if !ok {
		return nil
	}
	return &v
}

func argTime(arg driver.NamedValue) *time.Time {
	v, ok := arg.Value.(time.Time)
	if !ok {
		return nil
	}
	return &v
}

func timeValue(t *time.Time) driver.Value {
	if t == nil {
		return nil
	}
	return *t
}

func floatValue(f *float64) driver.Value {
	if f == nil {
		return nil
	}
	return *f
}

func intValue(i int64) driver.Value {
	if i == 0 {
		return nil
	}
	return i
}

func stringValue(s string) driver.Value {
	if s == "" {
		return nil
	}
	return s
}
