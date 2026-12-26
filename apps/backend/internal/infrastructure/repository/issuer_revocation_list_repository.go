package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// IssuerRevocationListRepository reads what the issuer's signed revocation
// list is built from: the revoked agents whose entry is still alive, the
// deleted agents whose entry is still alive, and the number of the next list.
// A revoked agent's entry is its row in agents; a deleted agent has no row
// there, and its entry is the row the delete wrote in
// deleted_agent_revocations. It reads the agents of every organization, as
// AgentRepository.ListRevokedIDs does: the list is the issuer's, not an
// organization's.
type IssuerRevocationListRepository struct {
	db *sql.DB
}

// NewIssuerRevocationListRepository returns the repository over db.
func NewIssuerRevocationListRepository(db *sql.DB) *IssuerRevocationListRepository {
	return &IssuerRevocationListRepository{db: db}
}

// liveRevokedQuery selects the revoked agents whose revoked_at is later than
// the database's clock less $1 seconds, and the deleted agents whose entry in
// deleted_agent_revocations is, oldest first. The clock is read where
// revoked_at was written, in the database, so the server's clock has no part
// in it. statement_timestamp() is NOW() for a statement on its own and, in
// NextList, the time the statement starts with the head row locked. A revoked
// row with no revoked_at is alive and dated at the read. An id is selected
// once: a deleted agent's entry whose id a revoked row holds is left out.
const liveRevokedQuery = `
	SELECT id, revoked
	  FROM (
		SELECT id, COALESCE(revoked_at, statement_timestamp()) AS revoked
		  FROM agents
		 WHERE status = 'revoked'
		   AND (revoked_at IS NULL OR revoked_at > statement_timestamp() - $1::double precision * INTERVAL '1 second')
		UNION ALL
		SELECT d.agent_id, d.revoked_at
		  FROM deleted_agent_revocations d
		 WHERE d.revoked_at > statement_timestamp() - $1::double precision * INTERVAL '1 second'
		   AND NOT EXISTS (SELECT 1 FROM agents a WHERE a.id = d.agent_id AND a.status = 'revoked')
	  ) listed
	 ORDER BY revoked, id`

// queryer is the part of *sql.DB and *sql.Tx liveRevoked reads through.
type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func liveRevoked(ctx context.Context, q queryer, life time.Duration) ([]domain.RevokedAgent, error) {
	rows, err := q.QueryContext(ctx, liveRevokedQuery, life.Seconds())
	if err != nil {
		return nil, fmt.Errorf("reading the live revoked agents: %w", err)
	}
	defer rows.Close()

	agents := make([]domain.RevokedAgent, 0)
	for rows.Next() {
		var agent domain.RevokedAgent
		if err := rows.Scan(&agent.ID, &agent.RevokedAt); err != nil {
			return nil, fmt.Errorf("reading the live revoked agents: %w", err)
		}
		agents = append(agents, agent)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading the live revoked agents: %w", err)
	}
	return agents, nil
}

// LiveRevoked returns, in one statement, the agents revoked less than life
// ago by the database's clock and the deleted agents whose entry is younger
// than life, ordered by the time of the entry and then by id.
func (r *IssuerRevocationListRepository) LiveRevoked(ctx context.Context, life time.Duration) ([]domain.RevokedAgent, error) {
	return liveRevoked(ctx, r.db, life)
}

// NextList returns the number of the next list and the agents it holds. In
// one transaction it adds one to issuer_revocation_list_head.number, which
// takes that row's lock, reads the live revoked and deleted agents and commits: a build
// that got a higher number read the agents later, on one server and on
// several.
func (r *IssuerRevocationListRepository) NextList(ctx context.Context, life time.Duration) (int64, []domain.RevokedAgent, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, nil, fmt.Errorf("numbering the revocation list: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var number int64
	err = tx.QueryRowContext(ctx, `
		UPDATE issuer_revocation_list_head
		   SET number = number + 1
		 WHERE only_row
		RETURNING number`).Scan(&number)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil, errors.New("numbering the revocation list: issuer_revocation_list_head holds no row")
	}
	if err != nil {
		return 0, nil, fmt.Errorf("numbering the revocation list: %w", err)
	}
	agents, err := liveRevoked(ctx, tx, life)
	if err != nil {
		return 0, nil, err
	}
	if err := tx.Commit(); err != nil {
		return 0, nil, fmt.Errorf("numbering the revocation list: %w", err)
	}
	return number, agents, nil
}

// SweepDeletedAgentEntries deletes the entries of deleted agents that are
// older than olderThan by the database's clock, the clock the list reads
// with, and returns how many it deleted. The list reads an entry for its
// entry life; the caller passes a longer time, so the sweep removes no entry
// the list still reads. An olderThan of zero or less deletes nothing.
func (r *IssuerRevocationListRepository) SweepDeletedAgentEntries(ctx context.Context, olderThan time.Duration) (int64, error) {
	if olderThan <= 0 {
		return 0, nil
	}
	res, err := r.db.ExecContext(ctx, `
		DELETE FROM deleted_agent_revocations
		 WHERE revoked_at < statement_timestamp() - $1::double precision * INTERVAL '1 second'`,
		olderThan.Seconds())
	if err != nil {
		return 0, fmt.Errorf("sweeping the entries of deleted agents: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("sweeping the entries of deleted agents: %w", err)
	}
	return n, nil
}
