// Package core is the facade: what the server hands an extension. It holds a
// logger, a handle for queries and typed reads of a few records.
//
// The logger writes where the server's log goes, with the extension's name
// on every line. The handle runs statements on the extension's own tables,
// a rule the handle does not check. It has three methods and nothing else:
// no transaction, no pool setting, no close.
//
// A read takes the organisation's id and the record's id. A record that is
// missing and one of another organisation give one answer, ErrNotFound, so a
// read cannot be used to probe.
//
// No exported name of this package has a type from the module's internal
// tree in it. The server builds a facade for each extension of its list, and
// builds none when the list is empty.
package core

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"
)

// Core is what an extension is handed.
type Core interface {
	// Logger returns the extension's logger.
	Logger() *slog.Logger
	// DB returns the handle for queries on the extension's own tables.
	DB() Queries
	// Agent reads one agent of the organisation. It returns ErrNotFound for
	// an agent that is missing and for one of another organisation.
	Agent(ctx context.Context, organizationID, agentID uuid.UUID) (Agent, error)
}

// Queries runs statements on the extension's own tables. The caller closes
// the rows QueryContext returns.
type Queries interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Agent is the public read of one agent.
type Agent struct {
	ID             uuid.UUID
	OrganizationID uuid.UUID
	Name           string
	DisplayName    string
	AgentType      string
	Status         string
	CreatedAt      time.Time
}

// ErrNotFound answers for a record that is missing or belongs to another
// organisation.
var ErrNotFound = errors.New("core: not found")
