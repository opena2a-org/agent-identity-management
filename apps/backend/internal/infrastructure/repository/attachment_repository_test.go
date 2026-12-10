package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opena2a-org/agent-identity-management/apps/backend/ext/attach"
)

// attachmentTable is the table of migration 146.
const attachmentTable = "extension_attachments"

// attachmentMock returns a mock database and the list of the statements it
// was handed. The list holds the text of every statement the mock compared
// with an expectation, so an empty list after a call means the call ran no
// statement.
func attachmentMock(t *testing.T) (*sql.DB, sqlmock.Sqlmock, *[]string) {
	t.Helper()
	seen := &[]string{}
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherFunc(
		func(expected, actual string) error {
			*seen = append(*seen, actual)
			return sqlmock.QueryMatcherRegexp.Match(expected, actual)
		})))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db, mock, seen
}

func attachmentTestKey() attach.Key {
	return attach.Key{
		OrganizationID: uuid.New(),
		Kind:           "agent",
		RecordID:       uuid.New(),
		Namespace:      "sample",
	}
}

// Put, Get and Delete each run one statement on the table, and its arguments
// begin with the organization id, the kind, the record id and the namespace
// of the key, in that order. Get on no rows is found false with no error,
// and Get on a row returns the row's value.
func TestAttachmentRepository_StatementsCarryTheWholeKey(t *testing.T) {
	ctx := context.Background()
	const whereTheWholeKey = `WHERE organization_id = $1 AND record_kind = $2 AND record_id = $3 AND namespace = $4`

	// oneStatement checks that the mock saw one statement and that it names
	// the table.
	oneStatement := func(t *testing.T, mock sqlmock.Sqlmock, seen *[]string) {
		t.Helper()
		require.NoError(t, mock.ExpectationsWereMet())
		require.Len(t, *seen, 1, "the method runs one statement")
		assert.Contains(t, (*seen)[0], attachmentTable)
	}

	t.Run("Put", func(t *testing.T) {
		db, mock, seen := attachmentMock(t)
		k := attachmentTestKey()
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO extension_attachments (organization_id, record_kind, record_id, namespace, value)`)).
			WithArgs(k.OrganizationID, k.Kind, k.RecordID, k.Namespace, `{"count":1}`).
			WillReturnResult(sqlmock.NewResult(0, 1))

		require.NoError(t, NewAttachmentRepository(db).Put(ctx, k, json.RawMessage(`{"count":1}`)))
		oneStatement(t, mock, seen)
		statement := strings.Join(strings.Fields((*seen)[0]), " ")
		assert.Contains(t, statement, `VALUES ($1, $2, $3, $4, $5)`)
		assert.Contains(t, statement, `ON CONFLICT (organization_id, record_kind, record_id, namespace) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()`)
	})

	t.Run("Get on no rows", func(t *testing.T) {
		db, mock, seen := attachmentMock(t)
		k := attachmentTestKey()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT value FROM extension_attachments `+whereTheWholeKey)).
			WithArgs(k.OrganizationID, k.Kind, k.RecordID, k.Namespace).
			WillReturnRows(sqlmock.NewRows([]string{"value"}))

		value, found, err := NewAttachmentRepository(db).Get(ctx, k)
		require.NoError(t, err)
		assert.False(t, found)
		assert.Nil(t, value)
		oneStatement(t, mock, seen)
	})

	t.Run("Get on a row", func(t *testing.T) {
		db, mock, seen := attachmentMock(t)
		k := attachmentTestKey()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT value FROM extension_attachments `+whereTheWholeKey)).
			WithArgs(k.OrganizationID, k.Kind, k.RecordID, k.Namespace).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow([]byte(`{"count": 1}`)))

		value, found, err := NewAttachmentRepository(db).Get(ctx, k)
		require.NoError(t, err)
		assert.True(t, found)
		assert.Equal(t, `{"count": 1}`, string(value), "the value is the row's value")
		oneStatement(t, mock, seen)
	})

	t.Run("Delete", func(t *testing.T) {
		db, mock, seen := attachmentMock(t)
		k := attachmentTestKey()
		mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM extension_attachments `+whereTheWholeKey)).
			WithArgs(k.OrganizationID, k.Kind, k.RecordID, k.Namespace).
			WillReturnResult(sqlmock.NewResult(0, 0))

		require.NoError(t, NewAttachmentRepository(db).Delete(ctx, k), "a key with no row is no error")
		oneStatement(t, mock, seen)
	})
}

// A key with a part missing is refused by each method, and so is a Put of a
// value that is empty or not valid JSON. The error names what is missing and
// the mock saw no statement.
func TestAttachmentRepository_RefusesAnIncompleteKey(t *testing.T) {
	ctx := context.Background()

	// refused runs call against a mock that would accept any statement, and
	// checks that the call failed with an error holding want before the mock
	// was handed one.
	refused := func(t *testing.T, want string, call func(*AttachmentRepository) error) {
		t.Helper()
		db, mock, seen := attachmentMock(t)
		mock.MatchExpectationsInOrder(false)
		mock.ExpectExec(".*").WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(".*").WillReturnRows(sqlmock.NewRows([]string{"value"}))

		err := call(NewAttachmentRepository(db))
		require.Error(t, err)
		assert.Contains(t, err.Error(), want)
		assert.Empty(t, *seen, "a statement ran")
	}

	parts := []struct {
		name   string
		want   string
		remove func(*attach.Key)
	}{
		{"no organization id", "the organization id is missing", func(k *attach.Key) { k.OrganizationID = uuid.Nil }},
		{"no kind", "the kind of record is missing", func(k *attach.Key) { k.Kind = "" }},
		{"no record id", "the record id is missing", func(k *attach.Key) { k.RecordID = uuid.Nil }},
		{"no namespace", "the namespace is missing", func(k *attach.Key) { k.Namespace = "" }},
	}
	for _, part := range parts {
		k := attachmentTestKey()
		part.remove(&k)
		t.Run("Put with "+part.name, func(t *testing.T) {
			refused(t, part.want, func(r *AttachmentRepository) error {
				return r.Put(ctx, k, json.RawMessage(`{"count":1}`))
			})
		})
		t.Run("Get with "+part.name, func(t *testing.T) {
			refused(t, part.want, func(r *AttachmentRepository) error {
				value, found, err := r.Get(ctx, k)
				assert.Nil(t, value)
				assert.False(t, found)
				return err
			})
		})
		t.Run("Delete with "+part.name, func(t *testing.T) {
			refused(t, part.want, func(r *AttachmentRepository) error {
				return r.Delete(ctx, k)
			})
		})
	}

	values := []struct {
		name  string
		want  string
		value json.RawMessage
	}{
		{"invalid JSON", "the value is not valid JSON", json.RawMessage(`{"count":`)},
		{"an empty value", "the value is empty", json.RawMessage(``)},
		{"no value", "the value is empty", nil},
	}
	for _, tc := range values {
		t.Run("Put of "+tc.name, func(t *testing.T) {
			refused(t, tc.want, func(r *AttachmentRepository) error {
				return r.Put(ctx, attachmentTestKey(), tc.value)
			})
		})
	}

	t.Run("the mock records a statement that does run", func(t *testing.T) {
		db, mock, seen := attachmentMock(t)
		mock.MatchExpectationsInOrder(false)
		mock.ExpectExec(".*").WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(".*").WillReturnRows(sqlmock.NewRows([]string{"value"}))

		require.NoError(t, NewAttachmentRepository(db).Delete(ctx, attachmentTestKey()))
		assert.NotEmpty(t, *seen, "a whole key runs its statement, and the mock records it")
	})
}

// No existing query changes: of the server's code, only the repository's
// statements name the table. The one other place that holds the name is the
// table's entry in the list the row security census reads, which is not a
// statement. The test reads every Go file under the module that is not a
// test file.
func TestAttachmentTableIsNamedByTheRepositoryOnly(t *testing.T) {
	const (
		repositoryFile = "internal/infrastructure/repository/attachment_repository.go"
		censusListFile = "internal/infrastructure/database/tenant_scope.go"
		censusListLine = `{Table: "extension_attachments", TenantColumn: "organization_id"},`
	)
	root := filepath.Join("..", "..", "..")
	_, err := os.Stat(filepath.Join(root, "go.mod"))
	require.NoError(t, err, "the walk starts at the module's folder")

	named := map[string][]string{} // file -> its lines that hold the name
	read := 0
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		read++
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		for _, line := range strings.Split(string(src), "\n") {
			if strings.Contains(line, attachmentTable) {
				named[filepath.ToSlash(rel)] = append(named[filepath.ToSlash(rel)], strings.TrimSpace(line))
			}
		}
		return nil
	})
	require.NoError(t, err)
	require.Greater(t, read, 100, "the module holds more Go files than the walk read, so the walk is wrong")

	assert.NotEmpty(t, named[repositoryFile], "the repository names the table in its statements")
	assert.Equal(t, []string{censusListLine}, named[censusListFile],
		"the census list names the table once, in its entry")
	for file, lines := range named {
		if file != repositoryFile && file != censusListFile {
			t.Errorf("%s names %s: %q; only the repository's statements may", file, attachmentTable, lines)
		}
	}
}
