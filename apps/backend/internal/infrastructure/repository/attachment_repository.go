package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/opena2a-org/agent-identity-management/apps/backend/ext/attach"
)

// AttachmentRepository implements attach.Store with the extension_attachments
// table (migration 146). Each method runs one statement, and that statement
// names the whole key: the organization id, the kind of record, the record's
// id and the namespace. A key with a part missing is refused before any
// statement runs.
type AttachmentRepository struct {
	db *sql.DB
}

// NewAttachmentRepository creates the repository.
func NewAttachmentRepository(db *sql.DB) *AttachmentRepository {
	return &AttachmentRepository{db: db}
}

var _ attach.Store = (*AttachmentRepository)(nil)

// checkAttachmentKey refuses a key with a part missing and names the part.
func checkAttachmentKey(k attach.Key) error {
	switch {
	case k.OrganizationID == uuid.Nil:
		return errors.New("attachment key: the organization id is missing")
	case k.Kind == "":
		return errors.New("attachment key: the kind of record is missing")
	case k.RecordID == uuid.Nil:
		return errors.New("attachment key: the record id is missing")
	case k.Namespace == "":
		return errors.New("attachment key: the namespace is missing")
	}
	return nil
}

// Put stores value under k and replaces the value that was there.
func (r *AttachmentRepository) Put(ctx context.Context, k attach.Key, value json.RawMessage) error {
	if err := checkAttachmentKey(k); err != nil {
		return err
	}
	if len(value) == 0 {
		return errors.New("attachment value: the value is empty")
	}
	if !json.Valid(value) {
		return errors.New("attachment value: the value is not valid JSON")
	}
	// The value is passed as text: a byte slice would be sent as bytea.
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO extension_attachments (organization_id, record_kind, record_id, namespace, value)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (organization_id, record_kind, record_id, namespace) DO UPDATE
		SET value = EXCLUDED.value, updated_at = NOW()
	`, k.OrganizationID, k.Kind, k.RecordID, k.Namespace, string(value))
	if err != nil {
		return fmt.Errorf("put attachment: %w", err)
	}
	return nil
}

// Get returns the value under k. With no row it returns found false and no
// error. The column is JSONB, so the value is the JSON value that was put,
// not always the same bytes.
func (r *AttachmentRepository) Get(ctx context.Context, k attach.Key) (json.RawMessage, bool, error) {
	if err := checkAttachmentKey(k); err != nil {
		return nil, false, err
	}
	var value []byte
	err := r.db.QueryRowContext(ctx, `
		SELECT value
		FROM extension_attachments
		WHERE organization_id = $1 AND record_kind = $2 AND record_id = $3 AND namespace = $4
	`, k.OrganizationID, k.Kind, k.RecordID, k.Namespace).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("get attachment: %w", err)
	}
	return json.RawMessage(value), true, nil
}

// Delete removes the value under k. A key with no row is no error.
func (r *AttachmentRepository) Delete(ctx context.Context, k attach.Key) error {
	if err := checkAttachmentKey(k); err != nil {
		return err
	}
	_, err := r.db.ExecContext(ctx, `
		DELETE FROM extension_attachments
		WHERE organization_id = $1 AND record_kind = $2 AND record_id = $3 AND namespace = $4
	`, k.OrganizationID, k.Kind, k.RecordID, k.Namespace)
	if err != nil {
		return fmt.Errorf("delete attachment: %w", err)
	}
	return nil
}
