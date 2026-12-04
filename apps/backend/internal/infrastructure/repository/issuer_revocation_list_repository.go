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
// list is built from: the revoked agents whose entry is still alive, and the
// number of the next list. It reads the agents of every organization, as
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
// the database's clock less $1 seconds, oldest first. The clock is read where
// revoked_at was written, in the database, so the server's clock has no part
// in it. statement_timestamp() is NOW() for a statement on its own and, in
// NextList, the time the statement starts with the head row locked. A revoked
// row with no revoked_at is alive and dated at the read.
const liveRevokedQuery = `
	SELECT id, COALESCE(revoked_at, statement_timestamp()) AS revoked
	  FROM agents
	 WHERE status = 'revoked'
	   AND (revoked_at IS NULL OR revoked_at > statement_timestamp() - $1::double precision * INTERVAL '1 second')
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

// LiveRevoked returns, in one statement, the revoked agents revoked less than
// life ago by the database's clock, ordered by the time of the revocation and
// then by id.
func (r *IssuerRevocationListRepository) LiveRevoked(ctx context.Context, life time.Duration) ([]domain.RevokedAgent, error) {
	return liveRevoked(ctx, r.db, life)
}

// NextList returns the number of the next list and the agents it holds. In
// one transaction it adds one to issuer_revocation_list_head.number, which
// takes that row's lock, reads the live revoked agents and commits: a build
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
