// Package attach is the attached-data point. An extension keeps a JSON value
// of its own beside a record of the server, such as an agent, through a
// Store. The value lives in one table of its own: the record's table gains
// no column and no constraint.
//
// The organisation id is part of the key and of every statement, so a value
// kept under one organisation is never read, replaced or removed through
// another. No query of the server reads a value.
//
// The namespace is the extension's name by rule. The store does not check
// who calls: it keeps two extensions apart only while each uses its own
// name.
//
// A value is not removed when its record is. An extension that wants it gone
// deletes it. Removing the organisation removes every value kept under it.
package attach

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
)

// Key names one attached value. Every part is required: a store refuses a
// key with a nil OrganizationID, a nil RecordID, an empty Kind or an empty
// Namespace.
type Key struct {
	OrganizationID uuid.UUID // the organisation the record belongs to
	Kind           string    // the kind of record, for example "agent"
	RecordID       uuid.UUID // the record's id
	Namespace      string    // the extension's name
}

// Store reads and writes attached values, one for each Key.
//
// Put stores value under k and replaces the value that was there. The value
// is JSON: one that is empty or not valid JSON is refused.
//
// Get returns the value under k. With no value it returns found false and
// no error. The value is the JSON value that was put, not always the same
// bytes: a store may write it with other spacing or another order of an
// object's keys.
//
// Delete removes the value under k. A key with no value is no error.
type Store interface {
	Put(ctx context.Context, k Key, value json.RawMessage) error
	Get(ctx context.Context, k Key) (value json.RawMessage, found bool, err error)
	Delete(ctx context.Context, k Key) error
}
